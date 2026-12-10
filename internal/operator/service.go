package operator

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/i18n"
)

// Audit actions of the Operator menu.
const (
	actionProfileUpdate = "operator_profile_update"
	actionPhotoUpdate   = "operator_photo_update"
	actionPhotoDelete   = "operator_photo_delete"
)

// txTimeout bounds one write transaction (update plus audit row).
const txTimeout = 10 * time.Second

// List is operators.service.list: every operator, active first, then by crew and id.
func (s *Service) List(ctx context.Context) ([]Card, error) { return list(ctx, s.pool) }

// profileAudit is the audit data of a profile update: the parsed input.
type profileAudit struct {
	Name       string  `json:"name"`
	EmployeeNo *string `json:"employeeNo"`
}

// UpdateProfile is operators.service.updateProfile: name and NIK (nil clears it) with an audit row, in one transaction.
// A NIK another operator already has is 409 NIK_TAKEN. Like the old code, that comes only from the unique index error
// of the write, so the 404 of an unknown operator wins.
func (s *Service) UpdateProfile(ctx context.Context, id, name string, nik *string, actor string) error {
	ctx, cancel := context.WithTimeout(ctx, txTimeout)
	defer cancel()
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		found, err := updateProfile(ctx, tx, id, name, nik)
		if err != nil {
			return err
		}
		if !found {
			return apperr.NotFound(ctx, i18n.Tr(ctx, "Operator {0}", id))
		}
		return audit(ctx, tx, actor, actionProfileUpdate, id, profileAudit{Name: name, EmployeeNo: nik})
	})
	if IsNikViolation(err) {
		taken := ""
		if nik != nil {
			taken = *nik
		}
		return apperr.New(apperr.CodeNikTaken, i18n.Tr(ctx, "NIK {0} sudah dipakai operator lain. Cek lagi NIK-nya.", taken), err)
	}
	return err
}

// PhotoSaved is the result of a photo write: UpdatedAt is nil after a removal.
type PhotoSaved struct {
	ID        string
	UpdatedAt *time.Time
}

// photoAudit is the audit data of a photo change.
type photoAudit struct {
	Bytes int     `json:"bytes"`
	Mime  *string `json:"mime"`
}

// PutPhoto is operators.service.setPhoto: the type and size are checked again (400 with the old text), then the photo is
// saved with an audit row. 404 "Operator {id}" for an unknown operator. It returns the new photo time, which the old
// service returned too (the brief's signature had only an error).
func (s *Service) PutPhoto(ctx context.Context, id, mime string, body []byte, actor string) (PhotoSaved, error) {
	if problem := PhotoProblem(mime, int64(len(body))); problem != "" {
		return PhotoSaved{}, apperr.BadRequest(i18n.Tr(ctx, problem))
	}
	return s.savePhoto(ctx, id, body, &mime, actor)
}

// DeletePhoto is operators.service.removePhoto: back to the initials.
func (s *Service) DeletePhoto(ctx context.Context, id, actor string) (PhotoSaved, error) {
	return s.savePhoto(ctx, id, nil, nil, actor)
}

func (s *Service) savePhoto(ctx context.Context, id string, bytes []byte, mime *string, actor string) (PhotoSaved, error) {
	ctx, cancel := context.WithTimeout(ctx, txTimeout)
	defer cancel()
	out := PhotoSaved{ID: id}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		at, found, err := setPhoto(ctx, tx, id, bytes, mime)
		if err != nil {
			return err
		}
		if !found {
			return apperr.NotFound(ctx, i18n.Tr(ctx, "Operator {0}", id))
		}
		action := actionPhotoDelete
		if bytes != nil {
			action = actionPhotoUpdate
		}
		out.UpdatedAt = at
		return audit(ctx, tx, actor, action, id, photoAudit{Bytes: len(bytes), Mime: mime})
	})
	return out, err
}

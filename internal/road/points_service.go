package road

// Manual STA of the Site Editor (M:roads/road-points.service.ts): a point on a road with a label, by default the
// chainage of the road ("STA 1+250"). The automatic STA every 50 m are not stored, they are counted from the geometry.

import (
	"context"

	"github.com/jackc/pgx/v5"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/format"
	"github.com/perspective-team/fms-be/internal/geo"
	"github.com/perspective-team/fms-be/internal/i18n"
)

const (
	// staSnapM is STA_SNAP_M: how far a manual STA reaches the nearest active segment (m).
	staSnapM = 30

	auditStaCreate = "road_sta_create"
	auditStaUpdate = "road_sta_update"
	auditStaDelete = "road_sta_delete"
	staNotFound    = "STA"
)

// CreateStaInput is a manual STA after validation. Label nil means the chainage label.
type CreateStaInput struct {
	Lon, Lat float64
	Label    *string
}

// CreatedSta is what createSta answers: the STA now on the road (an existing one when the same point was clicked twice).
type CreatedSta struct {
	ID, SegmentID string
	OffsetM       float64
	Label         string
}

// CreateSta is createSta. The point sticks to the nearest active segment within 30 m (400 STA_NO_ROAD). A second click
// or a retry on the same point gives the STA that is already there and announces nothing.
func (s *EditorService) CreateSta(ctx context.Context, in CreateStaInput, actor string) (CreatedSta, error) {
	var out CreatedSta
	fresh := false
	err := s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, fresh, err = s.createSta(ctx, tx, in, actor)
		return err
	})
	if err != nil {
		return CreatedSta{}, err
	}
	if fresh {
		s.Announce(ctx, []string{out.SegmentID}, actor)
	}
	return out, nil
}

func (s *EditorService) createSta(ctx context.Context, tx pgx.Tx, in CreateStaInput, actor string) (out CreatedSta, fresh bool, err error) {
	if err = lockIDs(ctx, tx); err != nil {
		return CreatedSta{}, false, err
	}
	at, err := nearestSegment(ctx, tx, in.Lon, in.Lat, staSnapM)
	if err != nil {
		return CreatedSta{}, false, err
	}
	if at == nil {
		return CreatedSta{}, false, apperr.New(apperr.CodeStaNoRoad,
			i18n.Tr(ctx, "Titik STA lebih dari 30 m dari jalan. Klik lebih dekat ke jalan."), nil)
	}
	same, err := samePointAt(ctx, tx, samePointKey{SegmentID: at.SegmentID, Kind: "sta", OffsetM: at.OffsetM})
	if err != nil {
		return CreatedSta{}, false, err
	}
	if same != nil {
		label := ""
		if same.Label != nil {
			label = *same.Label
		}
		return CreatedSta{ID: same.ID, SegmentID: at.SegmentID, OffsetM: at.OffsetM, Label: label}, false, nil
	}
	chain, err := roadChainSegments(ctx, tx, at.RoadCode)
	if err != nil {
		return CreatedSta{}, false, err
	}
	m, ok := geo.ChainOffsetAt(chain, at.SegmentID, at.OffsetM, s.proj)
	if !ok {
		m = at.OffsetM
	}
	label := format.Sta(m)
	if in.Label != nil {
		label = *in.Label
	}
	id, err := nextStaID(ctx, tx)
	if err != nil {
		return CreatedSta{}, false, err
	}
	err = insertSta(ctx, tx, staWrite{
		ID: id, SegmentID: at.SegmentID, OffsetM: at.OffsetM, Label: label, Source: sourceEditor, Lon: at.Lon, Lat: at.Lat, Actor: actor,
	})
	if err != nil {
		return CreatedSta{}, false, err
	}
	data := struct {
		ID    string `json:"id"`
		Label string `json:"label"`
	}{id, label}
	if err := audit(ctx, tx, actor, auditStaCreate, at.SegmentID, data); err != nil {
		return CreatedSta{}, false, err
	}
	return CreatedSta{ID: id, SegmentID: at.SegmentID, OffsetM: at.OffsetM, Label: label}, true, nil
}

// UpdateStaInput is a change of a manual STA; Fields lists the given keys in schema order (label, isActive).
type UpdateStaInput struct {
	Label    *string
	IsActive *bool
	Fields   []string
}

// UpdateSta is updateSta: 404 for an unknown STA.
func (s *EditorService) UpdateSta(ctx context.Context, id string, patch UpdateStaInput, actor string) (string, error) {
	segmentID, err := s.changeSta(ctx, id, actor, auditStaUpdate, func(ctx context.Context, tx pgx.Tx) error {
		return updateSta(ctx, tx, id, patch.Label, patch.IsActive)
	}, struct {
		ID     string   `json:"id"`
		Fields []string `json:"fields"`
	}{id, patch.Fields})
	if err != nil {
		return "", err
	}
	s.Announce(ctx, []string{segmentID}, actor)
	return id, nil
}

// RemoveSta is removeSta: a STA has no history, it is deleted for good (404 for an unknown STA).
func (s *EditorService) RemoveSta(ctx context.Context, id, actor string) (string, error) {
	segmentID, err := s.changeSta(ctx, id, actor, auditStaDelete, func(ctx context.Context, tx pgx.Tx) error {
		return deleteSta(ctx, tx, id)
	}, struct {
		ID string `json:"id"`
	}{id})
	if err != nil {
		return "", err
	}
	s.Announce(ctx, []string{segmentID}, actor)
	return id, nil
}

// changeSta locks the STA, runs the write and the audit row (entity id: the segment of the STA) in one transaction and
// returns that segment.
func (s *EditorService) changeSta(ctx context.Context, id, actor, action string, write func(context.Context, pgx.Tx) error, data any) (string, error) {
	var segmentID string
	err := s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		if segmentID, err = staSegment(ctx, tx, id); err != nil {
			return err
		}
		if segmentID == "" {
			return apperr.NotFound(ctx, staNotFound)
		}
		if err = write(ctx, tx); err != nil {
			return err
		}
		return audit(ctx, tx, actor, action, segmentID, data)
	})
	return segmentID, err
}

// ListSta is listSta: every manual STA, active or not.
func (s *EditorService) ListSta(ctx context.Context) ([]StaRow, error) { return listSta(ctx, s.pool) }

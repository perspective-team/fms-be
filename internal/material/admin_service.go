package material

// The material admin (M:materials/materials.service.ts): the list with payloads and usage, create, update (with the
// payload table) and delete. Writes run in one transaction; the worker and the browsers are told after the commit.

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/format"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/jsstr"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/siteclock"
)

const (
	txTimeout      = 10 * time.Second
	publishTimeout = 5 * time.Second
	// usageWindow is the "cycles30d" window of the list.
	usageWindow = 30 * 24 * time.Hour
	// fkViolation is the Postgres error code foreign_key_violation.
	fkViolation = "23503"

	auditCreate = "material_create"
	auditUpdate = "material_update"
	auditDelete = "material_delete"

	opsMaterialsChanged = "materials_changed"
	uiSiteChanged       = "site_changed"
	siteKindMaterials   = "materials"
)

// AdminService is materials.service.ts.
type AdminService struct {
	pool *pgxpool.Pool
	rdb  redis.Cmdable
	read *Service
	// usageOf is the repository's usageOf; a field so a test can fake the race of a cycle that lands between the usage
	// check and the DELETE (the old test mocks the repository the same way).
	usageOf func(ctx context.Context, q dbtx, code string) (Usage, error)
}

// NewAdminService returns the service on the pool and Redis (site clock and publishes).
func NewAdminService(pool *pgxpool.Pool, rdb redis.Cmdable) *AdminService {
	return &AdminService{pool: pool, rdb: rdb, read: NewService(pool), usageOf: usageOf}
}

// List is list(): materials with payloads and usage, and the hauler models. The four reads run one after another (the
// old Promise.all).
func (s *AdminService) List(ctx context.Context) (MaterialsListDTO, error) {
	now := siteclock.Now(ctx, s.rdb)
	materials, err := s.read.List(ctx)
	if err != nil {
		return MaterialsListDTO{}, err
	}
	payloads, err := modelPayloads(ctx, s.pool)
	if err != nil {
		return MaterialsListDTO{}, err
	}
	usage, err := usageByCode(ctx, s.pool, now.Add(-usageWindow))
	if err != nil {
		return MaterialsListDTO{}, err
	}
	models, err := truckModels(ctx, s.pool)
	if err != nil {
		return MaterialsListDTO{}, err
	}
	byMaterial := map[string][]MaterialPayloadDTO{}
	for _, p := range payloads {
		byMaterial[p.MaterialCode] = append(byMaterial[p.MaterialCode], MaterialPayloadDTO{ModelID: p.ModelID, Payload: jsjson.Num(p.Payload)})
	}
	out := MaterialsListDTO{Materials: make([]AdminMaterialDTO, 0, len(materials)), TruckModels: models}
	for _, m := range materials {
		list := byMaterial[m.Code]
		if list == nil {
			list = []MaterialPayloadDTO{}
		}
		slices.SortStableFunc(list, func(a, b MaterialPayloadDTO) int { return jsstr.LocaleCompare(a.ModelID, b.ModelID) })
		u, ok := usage[m.Code]
		if !ok {
			u = zeroUsage
		}
		out.Materials = append(out.Materials, AdminMaterialDTO{MaterialDTO: m, Payloads: list, Usage: MaterialUsageDTO(u)})
	}
	return out, nil
}

func notFound(ctx context.Context, code string) *apperr.Error {
	return apperr.NotFound(ctx, i18n.Tr(ctx, "Material {0}", code))
}

// checkModels refuses a payload row of a model that is not a hauler model (400 MATERIAL_MODEL_UNKNOWN).
func checkModels(ctx context.Context, tx dbtx, list []PayloadInput) error {
	if len(list) == 0 {
		return nil
	}
	known, err := truckModels(ctx, tx)
	if err != nil {
		return err
	}
	for _, p := range list {
		if !slices.ContainsFunc(known, func(m MaterialTruckModelDTO) bool { return m.ID == p.ModelID }) {
			return apperr.New(apperr.CodeMaterialModelUnknown,
				i18n.Tr(ctx, "Model truk {0} tidak dikenal. Muat ulang halaman lalu pilih model dari daftar.", p.ModelID), nil)
		}
	}
	return nil
}

// checkPayloadLast keeps every model that had a payload before the change with at least one (the fallback payload is
// never 0): 409 PAYLOAD_LAST naming the first model that lost its last.
func checkPayloadLast(ctx context.Context, tx dbtx, before []string) error {
	after, err := modelsWithPayload(ctx, tx)
	if err != nil {
		return err
	}
	for _, m := range before {
		if !slices.Contains(after, m) {
			return apperr.New(apperr.CodePayloadLast, i18n.Tr(ctx,
				"Model {0} harus punya payload minimal untuk satu material. Isi payload material lain dulu sebelum mengosongkan yang ini.", m), nil)
		}
	}
	return nil
}

// siteChanged is the data of the UI event `site_changed` (S:ui-events.ts).
type siteChanged struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

// announce runs after the commit: the worker reloads materials and payloads (evt:ops materials_changed), the browsers
// fetch the list again (ui:events site_changed). A failure is only logged, the data is saved (old announce).
func (s *AdminService) announce(ctx context.Context, code, actor string) {
	ctx, cancel := context.WithTimeout(ctx, publishTimeout)
	defer cancel()
	ev := realtime.OpsMaterialsChanged{
		OpsBase: realtime.OpsBase{TS: jsjson.ISO(siteclock.Now(ctx, s.rdb)), Actor: actor, Type: opsMaterialsChanged},
		Code:    code,
	}
	if err := realtime.PublishOps(ctx, s.rdb, ev); err != nil {
		slog.WarnContext(ctx, "material saved, notification failed", "code", code, "err", err)
		return
	}
	if err := realtime.Publish(ctx, s.rdb, realtime.Event{Type: uiSiteChanged, Data: siteChanged{Kind: siteKindMaterials, ID: code}}, ""); err != nil {
		slog.WarnContext(ctx, "material saved, notification failed", "code", code, "err", err)
	}
}

// tx runs fn in one transaction bounded by txTimeout (the old db().begin).
func (s *AdminService) tx(ctx context.Context, fn func(ctx context.Context, tx pgx.Tx) error) error {
	ctx, cancel := context.WithTimeout(ctx, txTimeout)
	defer cancel()
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error { return fn(ctx, tx) })
}

// Create is create(): 409 MATERIAL_EXISTS for a used code, 400 MATERIAL_MODEL_UNKNOWN for a model that is not a hauler.
func (s *AdminService) Create(ctx context.Context, in CreateInput, actor string) (string, error) {
	at := siteclock.Now(ctx, s.rdb)
	err := s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		taken, err := exists(ctx, tx, in.Code)
		if err != nil {
			return err
		}
		if taken {
			return apperr.New(apperr.CodeMaterialExists,
				i18n.Tr(ctx, "Kode {0} sudah dipakai material lain. Pakai kode lain.", in.Code), nil)
		}
		if err := checkModels(ctx, tx, in.Payloads); err != nil {
			return err
		}
		if err := insert(ctx, tx, in, actor, at); err != nil {
			return err
		}
		if err := replacePayloads(ctx, tx, in.Code, in.Payloads); err != nil {
			return err
		}
		return audit(ctx, tx, actor, auditCreate, in.Code, in)
	})
	if err != nil {
		return "", err
	}
	s.announce(ctx, in.Code, actor)
	return in.Code, nil
}

// materialLocks is materialLocks (D:material.ts:69): kind and unit are locked once there is a cycle or a target; a
// material can be deleted only when nothing uses it.
func materialLocks(u Usage) (unitKindLocked, deletable bool) {
	return u.Cycles > 0 || u.Targets > 0, u.Fleets+u.Geofences+u.Cycles+u.Targets == 0
}

// usageText is "2 fleet, 3 geofence, 1.240 ritase, target shift" (A:lib/material-text.ts:7), parts at 0 left out.
func usageText(ctx context.Context, u Usage) string {
	loc := i18n.LocaleFrom(ctx)
	var parts []string
	if u.Fleets > 0 {
		parts = append(parts, i18n.Tr(ctx, "{0} fleet", format.Number(loc, float64(u.Fleets), 0)))
	}
	if u.Geofences > 0 {
		parts = append(parts, i18n.Tr(ctx, "{0} geofence", format.Number(loc, float64(u.Geofences), 0)))
	}
	if u.Cycles > 0 {
		parts = append(parts, i18n.Tr(ctx, "{0} ritase", format.Number(loc, float64(u.Cycles), 0)))
	}
	if u.Targets > 0 {
		parts = append(parts, i18n.Tr(ctx, "target shift"))
	}
	return strings.Join(parts, ", ")
}

// checkPatch is the part of update() before the write: the merged kind and unit must go together (400), a lock on
// kind and unit (409) and an active fleet that blocks deactivating (409), in that order.
func (s *AdminService) checkPatch(ctx context.Context, tx dbtx, row materialRow, patch PatchInput) error {
	kind, unit := row.Kind, row.Unit
	if patch.Kind != nil {
		kind = *patch.Kind
	}
	if patch.Unit != nil {
		unit = *patch.Unit
	}
	if !unitAllowed(kind, unit) {
		return apperr.New(apperr.CodeMaterialUnitKind, i18n.Tr(ctx, msgUnitKind), nil)
	}
	usage, err := s.usageOf(ctx, tx, row.Code)
	if err != nil {
		return err
	}
	if locked, _ := materialLocks(usage); (kind != row.Kind || unit != row.Unit) && locked {
		return apperr.New(apperr.CodeMaterialLocked, i18n.Tr(ctx,
			"Satuan dan jenis {0} tidak bisa diubah karena sudah dipakai ({1}). Buat material baru kalau satuannya beda.",
			row.Code, usageText(ctx, usage)), nil)
	}
	if patch.IsActive != nil && !*patch.IsActive && len(usage.ActiveFleetIDs) > 0 {
		return apperr.New(apperr.CodeMaterialInActiveFleet, i18n.Tr(ctx,
			"{0} masih dipakai fleet aktif {1}. Ganti material fleet itu atau nonaktifkan fleetnya dulu.",
			row.Code, strings.Join(usage.ActiveFleetIDs, ", ")), nil)
	}
	return nil
}

// Update is update(): the patch is laid over the row; checks in the old order (404, unit and kind 400, lock 409,
// active fleet 409, unknown model 400, last payload 409).
func (s *AdminService) Update(ctx context.Context, code string, patch PatchInput, actor string) (string, error) {
	at := siteclock.Now(ctx, s.rdb)
	err := s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		row, found, err := findForUpdate(ctx, tx, code)
		if err != nil {
			return err
		}
		if !found {
			return notFound(ctx, code)
		}
		if err := s.checkPatch(ctx, tx, row, patch); err != nil {
			return err
		}
		before, err := modelsWithPayload(ctx, tx)
		if err != nil {
			return err
		}
		if err := update(ctx, tx, code, row, patch, actor, at); err != nil {
			return err
		}
		if patch.Payloads != nil {
			if err := checkModels(ctx, tx, *patch.Payloads); err != nil {
				return err
			}
			if err := replacePayloads(ctx, tx, code, *patch.Payloads); err != nil {
				return err
			}
		}
		if err := checkPayloadLast(ctx, tx, before); err != nil {
			return err
		}
		return audit(ctx, tx, actor, auditUpdate, code, patch.auditData())
	})
	if err != nil {
		return "", err
	}
	s.announce(ctx, code, actor)
	return code, nil
}

func inUse(ctx context.Context, code, detail string) *apperr.Error {
	return apperr.New(apperr.CodeMaterialInUse,
		i18n.Tr(ctx, "{0} tidak bisa dihapus. Dipakai di {1}. Nonaktifkan saja.", code, detail), nil)
}

// Remove is remove(): 404, 409 MATERIAL_IN_USE with what uses it, 409 PAYLOAD_LAST. A cycle, fleet or geofence that
// lands between the usage check and the DELETE trips the foreign key: still the 409, not a 500.
func (s *AdminService) Remove(ctx context.Context, code, actor string) (string, error) {
	err := s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		row, found, err := findForUpdate(ctx, tx, code)
		if err != nil {
			return err
		}
		if !found {
			return notFound(ctx, code)
		}
		usage, err := s.usageOf(ctx, tx, code)
		if err != nil {
			return err
		}
		if _, deletable := materialLocks(usage); !deletable {
			return inUse(ctx, code, usageText(ctx, usage))
		}
		before, err := modelsWithPayload(ctx, tx)
		if err != nil {
			return err
		}
		if err := removeMaterial(ctx, tx, code); err != nil {
			return err
		}
		if err := checkPayloadLast(ctx, tx, before); err != nil {
			return err
		}
		return audit(ctx, tx, actor, auditDelete, code, struct {
			Name string `json:"name"`
		}{row.Name})
	})
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == fkViolation {
		usage, uerr := s.usageOf(ctx, s.pool, code)
		if uerr != nil {
			return "", uerr
		}
		detail := usageText(ctx, usage)
		if detail == "" {
			detail = i18n.Tr(ctx, "data lain")
		}
		return "", inUse(ctx, code, detail)
	}
	if err != nil {
		return "", err
	}
	s.announce(ctx, code, actor)
	return code, nil
}

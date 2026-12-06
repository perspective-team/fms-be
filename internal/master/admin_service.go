package master

// The Master Data editor (M:master/master.service.ts): create, update and delete of units, operators, delay codes and
// quick messages, one generic flow for the four kinds (transaction, audit row, delete only when safe), and the overview
// the editor loads. The data that the site files hold (data/master/*.json) is used by the simulator, the demo scenarios
// and the worker, so it cannot be deleted: deactivate it.

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
	"golang.org/x/crypto/bcrypt"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/mining"
	"github.com/perspective-team/fms-be/internal/operator"
	"github.com/perspective-team/fms-be/internal/platform/redisx"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/siteclock"
)

const (
	txTimeout = 10 * time.Second
	// announceLimit is how long a save waits for the worker notice (afterCommit, 1 s): the data is saved already.
	announceLimit = time.Second
	// pinCost is the bcrypt cost of a PIN (bcryptjs hash(pin, 10)).
	pinCost = 10
	// fkViolation is the Postgres error code foreign_key_violation.
	fkViolation = "23503"
	roleLoader  = "loader"

	opsUnitsChanged = "units_changed"
	verbCreate      = "create"
	verbUpdate      = "update"
	verbDelete      = "delete"
)

// AdminService is master.service.ts.
type AdminService struct {
	pool *pgxpool.Pool
	rdb  redis.Cmdable
}

// NewAdminService returns the service on the pool and Redis (site clock and the notice to the worker).
func NewAdminService(pool *pgxpool.Pool, rdb redis.Cmdable) *AdminService {
	return &AdminService{pool: pool, rdb: rdb}
}

// ---- generic flow ----

// kind is what differs between the four kinds in the generic flow.
type kind struct {
	entity  string                // audit_log.entity, and the first part of the action
	builtIn func(BuiltInSets) Set // the ids of the site files
}

// action is the audit action of a verb: unit_create, delay_code_update, ...
func (k kind) action(verb string) string { return k.entity + "_" + verb }

func exists409(ctx context.Context, what string) *apperr.Error {
	return apperr.New(apperr.CodeMasterExists, i18n.Tr(ctx, "Kode {0} sudah dipakai. Pakai kode lain.", what), nil)
}

func builtIn409(ctx context.Context, what string) *apperr.Error {
	return apperr.New(apperr.CodeMasterBuiltIn, i18n.Tr(ctx,
		"{0} data bawaan site, dipakai simulator dan skenario demo. Tidak bisa dihapus, nonaktifkan saja.", what), nil)
}

func inUse409(ctx context.Context, what string) *apperr.Error {
	return apperr.New(apperr.CodeMasterInUse, i18n.Tr(ctx, "{0} tidak bisa dihapus karena sudah punya riwayat. Nonaktifkan saja.", what), nil)
}

// notFound is Errors.notFound(what); what is already the text that names the record.
func notFound(ctx context.Context, what string) *apperr.Error { return apperr.NotFound(ctx, what) }

func isFKViolation(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == fkViolation
}

// tx runs fn in one transaction bounded by txTimeout (the old db().begin).
func (s *AdminService) tx(ctx context.Context, fn func(ctx context.Context, tx pgx.Tx) error) error {
	ctx, cancel := context.WithTimeout(ctx, txTimeout)
	defer cancel()
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error { return fn(ctx, tx) })
}

// safeDelete runs the delete in a transaction; a foreign key from the history (cycles, status, chat, sessions) is the
// clear 409, not a 500, and a record that is not there is 404 named by `what`.
func (s *AdminService) safeDelete(ctx context.Context, what string, fn func(ctx context.Context, tx pgx.Tx) (bool, error)) error {
	err := s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		ok, err := fn(ctx, tx)
		if err != nil {
			return err
		}
		if !ok {
			return notFound(ctx, what)
		}
		return nil
	})
	if isFKViolation(err) {
		return inUse409(ctx, what)
	}
	return err
}

// remove is the delete of every kind: a record of the site files is refused before anything else (409, even for an id
// that has no row), then the delete with its audit row.
func (s *AdminService) remove(ctx context.Context, k kind, profile, key, actor string, del func(ctx context.Context, tx pgx.Tx) (bool, error)) error {
	sets, err := BuiltIn(profile)
	if err != nil {
		return err
	}
	if k.builtIn(sets).Has(key) {
		return builtIn409(ctx, key)
	}
	return s.safeDelete(ctx, key, func(ctx context.Context, tx pgx.Tx) (bool, error) {
		ok, err := del(ctx, tx)
		if err != nil || !ok {
			return ok, err
		}
		return true, audit(ctx, tx, actor, k.action(verbDelete), k.entity, key, struct{}{})
	})
}

var (
	unitKind     = kind{entity: entityUnit, builtIn: func(b BuiltInSets) Set { return b.Unit }}
	operatorKind = kind{entity: entityOperator, builtIn: func(b BuiltInSets) Set { return b.Operator }}
	delayKind    = kind{entity: entityDelay, builtIn: func(b BuiltInSets) Set { return b.Delay }}
	quickKind    = kind{entity: entityQuick, builtIn: func(b BuiltInSets) Set { return b.Quick }}
)

// checkVersion locks the row and compares its version with the one the form was opened with: a form opened before
// another admin saved is a 409, not a silent overwrite. A row that is not there is left to the update (404). An
// updatedAt that JS cannot read (Invalid Date) never equals the row's version.
func checkVersion(ctx context.Context, tx pgx.Tx, entity, id string, expect *string) error {
	if expect == nil {
		return nil
	}
	cur, ok, err := lockVersion(ctx, tx, entity, id)
	if err != nil || !ok {
		return err
	}
	if at, perr := time.Parse(time.RFC3339, *expect); perr != nil || at.UnixMilli() != cur.UnixMilli() {
		return apperr.New(apperr.CodeMasterStale,
			i18n.Tr(ctx, "Data {0} baru diubah pengguna lain. Muat ulang lalu ulangi perubahan.", id), nil)
	}
	return nil
}

// taken is the exists check of a create: 409 MASTER_EXISTS.
func taken(ctx context.Context, tx pgx.Tx, entity, key string) error {
	used, err := exists(ctx, tx, entity, key)
	if err != nil {
		return err
	}
	if used {
		return exists409(ctx, key)
	}
	return nil
}

// ---- unit ----

// announceUnit tells the worker to reload the unit list: a new unit is tracked from its first sample, a changed model
// applies at once. It runs after the commit and waits at most announceLimit; a failure is only logged (the data is
// saved, a retry would double it: old afterCommit).
func (s *AdminService) announceUnit(ctx context.Context, unitID, actor string) {
	_, err := redisx.Race(ctx, announceLimit, func(ctx context.Context) (struct{}, error) {
		ev := realtime.OpsUnitsChanged{
			OpsBase: realtime.OpsBase{TS: jsjson.ISO(siteclock.Now(ctx, s.rdb)), Actor: actor, Type: opsUnitsChanged},
			UnitID:  unitID,
		}
		return struct{}{}, realtime.PublishOps(ctx, s.rdb, ev)
	})
	if err != nil {
		slog.WarnContext(ctx, "master: unit saved, notice to the worker failed", "unit", unitID, "err", err)
	}
}

// unitClass is the class of the model of a unit: 400 MASTER_MODEL_UNKNOWN for a model that does not exist.
func unitClass(ctx context.Context, tx pgx.Tx, modelID string) (string, error) {
	cls, ok, err := modelClass(ctx, tx, modelID)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", apperr.New(apperr.CodeMasterModelUnknown,
			i18n.Tr(ctx, "Model {0} tidak dikenal. Muat ulang halaman lalu pilih model dari daftar.", modelID), nil)
	}
	return cls, nil
}

// checkUnitDeactivate refuses to deactivate a unit that is the loader of an active fleet or is in use on a tablet.
func checkUnitDeactivate(ctx context.Context, tx pgx.Tx, id string) error {
	fleets, err := activeFleetsOfLoader(ctx, tx, id)
	if err != nil {
		return err
	}
	if len(fleets) > 0 {
		return apperr.New(apperr.CodeUnitLoaderActive, i18n.Tr(ctx,
			"{0} masih alat muat {1} yang aktif. Ganti alat muat di Setting fleet dulu.", id, strings.Join(fleets, ", ")), nil)
	}
	_, operatorID, open, err := openSession(ctx, tx, entityUnit, id)
	if err != nil {
		return err
	}
	if open {
		return apperr.New(apperr.CodeUnitInSession, i18n.Tr(ctx,
			"{0} sedang dipakai operator {1} di tablet. Minta operator Shift selesai dulu.", id, operatorID), nil)
	}
	return nil
}

// CreateUnit is createUnit: 409 MASTER_EXISTS, 400 MASTER_MODEL_UNKNOWN.
func (s *AdminService) CreateUnit(ctx context.Context, in UnitInput, actor string) (string, error) {
	err := s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if err := taken(ctx, tx, entityUnit, in.ID); err != nil {
			return err
		}
		cls, err := unitClass(ctx, tx, in.ModelID)
		if err != nil {
			return err
		}
		if err := insertUnit(ctx, tx, in, cls, mining.IsLoader(cls)); err != nil {
			return err
		}
		return audit(ctx, tx, actor, unitKind.action(verbCreate), entityUnit, in.ID, in)
	})
	if err != nil {
		return "", err
	}
	s.announceUnit(ctx, in.ID, actor)
	return in.ID, nil
}

// UpdateUnit is updateUnit: version check (409 MASTER_STALE), the deactivate checks (409), the model (400), then 404.
func (s *AdminService) UpdateUnit(ctx context.Context, id string, in UnitInput, actor string) (string, error) {
	err := s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if err := checkVersion(ctx, tx, entityUnit, id, in.ExpectUpdatedAt); err != nil {
			return err
		}
		if !in.IsActive {
			if err := checkUnitDeactivate(ctx, tx, id); err != nil {
				return err
			}
		}
		cls, err := unitClass(ctx, tx, in.ModelID)
		if err != nil {
			return err
		}
		ok, err := updateUnit(ctx, tx, id, in, cls)
		if err != nil {
			return err
		}
		if !ok {
			return notFound(ctx, i18n.Tr(ctx, "Unit {0}", id))
		}
		return audit(ctx, tx, actor, unitKind.action(verbUpdate), entityUnit, id, in)
	})
	if err != nil {
		return "", err
	}
	s.announceUnit(ctx, id, actor)
	return id, nil
}

// RemoveUnit is removeUnit: a unit of the site files is 409 MASTER_BUILT_IN, history is 409 MASTER_IN_USE.
func (s *AdminService) RemoveUnit(ctx context.Context, profile, id, actor string) (string, error) {
	err := s.remove(ctx, unitKind, profile, id, actor, func(ctx context.Context, tx pgx.Tx) (bool, error) {
		return deleteUnit(ctx, tx, id)
	})
	if err != nil {
		return "", err
	}
	s.announceUnit(ctx, id, actor)
	return id, nil
}

// ---- operator ----

// nikTaken is nikTaken(e, nik): a write that the unique index of the NIK refused is the 409 NIK_TAKEN. Every other
// answer of the old service (404, MASTER_STALE, MASTER_EXISTS, OPERATOR_IN_SESSION) comes first, because it only maps the
// error of the write.
func nikTaken(ctx context.Context, err error, nik *string) error {
	if !operator.IsNikViolation(err) {
		return err
	}
	n := ""
	if nik != nil {
		n = *nik
	}
	return apperr.New(apperr.CodeNikTaken, i18n.Tr(ctx, "NIK {0} sudah dipakai operator lain. Cek lagi NIK-nya.", n), nil)
}

func hashPIN(pin string) (string, error) {
	h, err := bcrypt.GenerateFromPassword([]byte(pin), pinCost)
	return string(h), err
}

// CreateOperator is createOperator: the PIN is hashed first, the audit row has no PIN.
func (s *AdminService) CreateOperator(ctx context.Context, in OperatorInput, actor string) (string, error) {
	hash, err := hashPIN(*in.PIN)
	if err != nil {
		return "", err
	}
	err = s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if err := taken(ctx, tx, entityOperator, in.ID); err != nil {
			return err
		}
		if err := insertOperator(ctx, tx, in, hash); err != nil {
			return err
		}
		return audit(ctx, tx, actor, operatorKind.action(verbCreate), entityOperator, in.ID, in)
	})
	if err != nil {
		return "", nikTaken(ctx, err, in.EmployeeNo)
	}
	return in.ID, nil
}

// operatorUpdateAudit is `{ ...input without pin, pinChanged }`.
type operatorUpdateAudit struct {
	OperatorInput
	PinChanged bool `json:"pinChanged"`
}

// UpdateOperator is updateOperator: a PIN of null keeps the old one; deactivating an operator who is logged in on a
// tablet is 409 OPERATOR_IN_SESSION.
func (s *AdminService) UpdateOperator(ctx context.Context, id string, in OperatorInput, actor string) (string, error) {
	var hash *string
	if in.PIN != nil && *in.PIN != "" {
		h, err := hashPIN(*in.PIN)
		if err != nil {
			return "", err
		}
		hash = &h
	}
	err := s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if err := checkVersion(ctx, tx, entityOperator, id, in.ExpectUpdatedAt); err != nil {
			return err
		}
		if !in.IsActive {
			unitID, _, open, err := openSession(ctx, tx, entityOperator, id)
			if err != nil {
				return err
			}
			if open {
				return apperr.New(apperr.CodeOperatorInSession, i18n.Tr(ctx,
					"{0} masih login di tablet {1}. Minta operator Shift selesai dulu.", id, unitID), nil)
			}
		}
		ok, err := updateOperator(ctx, tx, id, in, hash)
		if err != nil {
			return err
		}
		if !ok {
			return notFound(ctx, i18n.Tr(ctx, "Operator {0}", id))
		}
		return audit(ctx, tx, actor, operatorKind.action(verbUpdate), entityOperator, id,
			operatorUpdateAudit{OperatorInput: in, PinChanged: hash != nil})
	})
	if err != nil {
		return "", nikTaken(ctx, err, in.EmployeeNo)
	}
	return id, nil
}

// RemoveOperator is removeOperator.
func (s *AdminService) RemoveOperator(ctx context.Context, profile, id, actor string) (string, error) {
	err := s.remove(ctx, operatorKind, profile, id, actor, func(ctx context.Context, tx pgx.Tx) (bool, error) {
		return deleteOperator(ctx, tx, id)
	})
	return id, err
}

// ---- delay code ----

// CreateDelayCode is createDelayCode.
func (s *AdminService) CreateDelayCode(ctx context.Context, in DelayCodeInput, actor string) (string, error) {
	err := s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if err := taken(ctx, tx, entityDelay, in.Code); err != nil {
			return err
		}
		if err := insertDelayCode(ctx, tx, in); err != nil {
			return err
		}
		return audit(ctx, tx, actor, delayKind.action(verbCreate), entityDelay, in.Code, in)
	})
	return in.Code, err
}

// UpdateDelayCode is updateDelayCode.
func (s *AdminService) UpdateDelayCode(ctx context.Context, code string, in DelayCodeInput, actor string) (string, error) {
	err := s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		ok, err := updateDelayCode(ctx, tx, code, in)
		if err != nil {
			return err
		}
		if !ok {
			return notFound(ctx, i18n.Tr(ctx, "Kode delay {0}", code))
		}
		return audit(ctx, tx, actor, delayKind.action(verbUpdate), entityDelay, code, in)
	})
	return code, err
}

// RemoveDelayCode is removeDelayCode.
func (s *AdminService) RemoveDelayCode(ctx context.Context, profile, code, actor string) (string, error) {
	err := s.remove(ctx, delayKind, profile, code, actor, func(ctx context.Context, tx pgx.Tx) (bool, error) {
		return deleteDelayCode(ctx, tx, code)
	})
	return code, err
}

// ---- quick message ----

// CreateQuickMessage is createQuickMessage.
func (s *AdminService) CreateQuickMessage(ctx context.Context, in QuickMessageInput, actor string) (string, error) {
	err := s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if err := taken(ctx, tx, entityQuick, in.Code); err != nil {
			return err
		}
		if err := insertQuickMessage(ctx, tx, in); err != nil {
			return err
		}
		return audit(ctx, tx, actor, quickKind.action(verbCreate), entityQuick, in.Code, in)
	})
	return in.Code, err
}

// UpdateQuickMessage is updateQuickMessage.
func (s *AdminService) UpdateQuickMessage(ctx context.Context, code string, in QuickMessageInput, actor string) (string, error) {
	err := s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		ok, err := updateQuickMessage(ctx, tx, code, in)
		if err != nil {
			return err
		}
		if !ok {
			return notFound(ctx, i18n.Tr(ctx, "Pesan cepat {0}", code))
		}
		return audit(ctx, tx, actor, quickKind.action(verbUpdate), entityQuick, code, in)
	})
	return code, err
}

// RemoveQuickMessage is removeQuickMessage.
func (s *AdminService) RemoveQuickMessage(ctx context.Context, profile, code, actor string) (string, error) {
	err := s.remove(ctx, quickKind, profile, code, actor, func(ctx context.Context, tx pgx.Tx) (bool, error) {
		return deleteQuickMessage(ctx, tx, code)
	})
	return code, err
}

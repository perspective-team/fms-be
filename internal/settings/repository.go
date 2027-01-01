package settings

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/perspective-team/fms-be/internal/dbgen"
	"github.com/perspective-team/fms-be/internal/platform/pgnum"
	"github.com/perspective-team/fms-be/internal/siteconfig"
)

// queryTimeout bounds one statement.
const queryTimeout = 5 * time.Second

// The site_setting keys of Pengaturan.
const (
	keyRules   = "rules"
	keyTargets = "targets"

	keyFleetLimit = "fleet_limit"
)

// The fleet limit (S:site-settings.ts): what applies when nothing valid is stored, and the most Pengaturan accepts.
const (
	defaultFleetTrucks = 60
	fleetTrucksCeiling = 200
)

// FleetLimit is loadFleetLimit: the most haulers one fleet of the site may have. A stored value the schema refuses
// counts as not set.
func FleetLimit(ctx context.Context, db dbgen.DBTX) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	raw, err := dbgen.New(db).SettingsOne(ctx, keyFleetLimit)
	if errors.Is(err, pgx.ErrNoRows) {
		return defaultFleetTrucks, nil
	}
	if err != nil {
		return 0, fmt.Errorf("settings: fleet limit: %w", err)
	}
	var v FleetLimitBody
	if json.Unmarshal(raw, &v) != nil || v.MaxTrucks == nil || fleetLimitText(*v.MaxTrucks) != "" {
		return defaultFleetTrucks, nil
	}
	return int(*v.MaxTrucks), nil
}

// lockFleetLimit makes two saves of the fleet limit wait for each other, so the audit row has the right "from".
func lockFleetLimit(ctx context.Context, tx dbgen.DBTX) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	if err := dbgen.New(tx).SettingsLockFleetLimit(ctx); err != nil {
		return fmt.Errorf("settings: lock fleet limit: %w", err)
	}
	return nil
}

func auditFleetLimit(ctx context.Context, tx dbgen.DBTX, actor string, data []byte) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	if err := dbgen.New(tx).SettingsAuditFleetLimit(ctx, dbgen.SettingsAuditFleetLimitParams{Actor: actor, Data: data}); err != nil {
		return fmt.Errorf("settings: audit fleet limit: %w", err)
	}
	return nil
}

// overrides are the raw values of the site_setting rows `rules` and `targets`; nil when the row is missing.
type overrides struct{ rules, targets json.RawMessage }

// loadOverrides is loadSettings (DB:settings.ts:15) without the validation, which siteconfig.MergeRules and MergeTargets
// do (a value they refuse is ignored as a whole, like safeParse).
func loadOverrides(ctx context.Context, db dbgen.DBTX) (overrides, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(db).SettingsLoad(ctx)
	if err != nil {
		return overrides{}, fmt.Errorf("settings: load: %w", err)
	}
	var o overrides
	for _, r := range rows {
		switch r.Key {
		case keyRules:
			o.rules = r.Value
		case keyTargets:
			o.targets = r.Value
		}
	}
	return o, nil
}

// materialCodes is the code of every material, active or not, in sort then code order.
func materialCodes(ctx context.Context, db dbgen.DBTX) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	codes, err := dbgen.New(db).SettingsMaterialCodes(ctx)
	if err != nil {
		return nil, fmt.Errorf("settings: kode material: %w", err)
	}
	return codes, nil
}

// lastUpdate is when the rules or targets were last saved and by whom; both nil when nothing was ever saved.
func lastUpdate(ctx context.Context, db dbgen.DBTX) (*time.Time, *string, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	r, err := dbgen.New(db).SettingsLastUpdate(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("settings: terakhir diubah: %w", err)
	}
	return &r.UpdatedAt, r.UpdatedBy, nil
}

// saveSetting is saveSetting (DB:settings.ts:33): insert or replace one key.
func saveSetting(ctx context.Context, db dbgen.DBTX, key string, value []byte, actor string) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	if err := dbgen.New(db).SettingsSave(ctx, dbgen.SettingsSaveParams{Key: key, Value: value, UpdatedBy: actor}); err != nil {
		return fmt.Errorf("settings: simpan %s: %w", key, err)
	}
	return nil
}

// Hand-written pgx (CLAUDE.md rule 4, batch): sqlc cannot parse unnest. The old code ran these two statements once per
// material; the materials are independent rows, so one statement over arrays gives the same rows.
//
// updateTargetsFromSQL replaces the target of the running shift and the later ones (history is not changed). The
// comparison `shift_code >= 'DS'` is safe for a versioned shift schedule: on one shift_date DS always starts before NS.
const updateTargetsFromSQL = `
UPDATE shift_target st SET target = v.target::numeric
FROM unnest($1::text[], $2::float8[]) AS v(code, target)
WHERE st.material_code = v.code
  AND (st.shift_date > $3::date OR (st.shift_date = $3::date AND st.shift_code >= $4::text))`

// insertTargetsSQL gives a material that has no row for the running shift yet one (a new material). A target of 0
// never creates a row.
const insertTargetsSQL = `
INSERT INTO shift_target (shift_date, shift_code, material_code, target)
SELECT $3::date, $4::text, v.code, v.target::numeric
FROM unnest($1::text[], $2::float8[]) AS v(code, target)
WHERE v.target > 0
ON CONFLICT DO NOTHING`

// updateTargetsFrom is updateTargetsFrom (M:settings/settings.repository.ts:19): perShift is every material with its
// target for the running shift, from shiftDate and shiftCode on.
func updateTargetsFrom(ctx context.Context, db dbgen.DBTX, shiftDate, shiftCode string, perShift []siteconfig.Target) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	codes := make([]string, len(perShift))
	targets := make([]float64, len(perShift))
	for i, t := range perShift {
		codes[i], targets[i] = t.Code, t.Value
	}
	date := pgnum.Date(shiftDate)
	for _, q := range []string{updateTargetsFromSQL, insertTargetsSQL} {
		if _, err := db.Exec(ctx, q, codes, targets, date, shiftCode); err != nil {
			return fmt.Errorf("settings: target per shift: %w", err)
		}
	}
	return nil
}

// audit is the `settings_update` audit row.
func audit(ctx context.Context, db dbgen.DBTX, actor string, data []byte) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	if err := dbgen.New(db).SettingsAudit(ctx, dbgen.SettingsAuditParams{Actor: actor, Data: data}); err != nil {
		return fmt.Errorf("settings: audit: %w", err)
	}
	return nil
}

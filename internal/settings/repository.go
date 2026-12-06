package settings

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/perspective-team/fms-be/internal/dbgen"
)

// queryTimeout bounds one statement.
const queryTimeout = 5 * time.Second

// The site_setting keys EffectiveConfig reads (the third key, `display`, is read by internal/sitestate).
const (
	keyRules   = "rules"
	keyTargets = "targets"
)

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

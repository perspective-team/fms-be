package sitestate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/perspective-team/fms-be/internal/dbgen"
)

const queryTimeout = 5 * time.Second

// DisplayTimeZones is DISPLAY_TIME_ZONES (S:site-settings.ts:43), the zones Pengaturan > Umum accepts. Read only.
var DisplayTimeZones = []string{"Asia/Jakarta", "Asia/Makassar", "Asia/Jayapura"}

// displayTimeZone is loadSettings(db).display.timezone (DB:settings.ts): "" when there is no row or the value fails
// displaySettingsSchema (`{timezone?: enum}`); only a query error is an error.
func displayTimeZone(ctx context.Context, db dbgen.DBTX) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	raw, err := dbgen.New(db).SiteStateDisplay(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("sitestate: zona waktu tampilan: %w", err)
	}
	var v struct {
		Timezone *string `json:"timezone"`
	}
	if json.Unmarshal(raw, &v) != nil || v.Timezone == nil || !slices.Contains(DisplayTimeZones, *v.Timezone) {
		return "", nil
	}
	return *v.Timezone, nil
}

// Package pgnum holds the Go types sqlc uses for Postgres columns that pgx would otherwise
// hand back in a different shape than the old backend's driver did (real as shortest text, date as a string).
package pgnum

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

// dateLayout is how the old driver returned a date column.
const dateLayout = time.DateOnly

// Real is a Postgres real. It keeps the value the way its shortest float32 text reads:
// 12.3 stays 12.3, where the raw float32 widened to float64 would be 12.300000190734863.
type Real float64

// ScanFloat64 implements pgtype.Float64Scanner.
func (r *Real) ScanFloat64(v pgtype.Float8) error {
	if !v.Valid {
		return errors.New("pgnum: cannot scan NULL into Real, use *Real")
	}
	f, err := strconv.ParseFloat(strconv.FormatFloat(float64(float32(v.Float64)), 'g', -1, 32), 64)
	if err != nil {
		return fmt.Errorf("pgnum: real: %w", err)
	}
	*r = Real(f)
	return nil
}

// Float64Value implements pgtype.Float64Valuer.
func (r Real) Float64Value() (pgtype.Float8, error) {
	return pgtype.Float8{Float64: float64(r), Valid: true}, nil
}

// MarshalJSON writes NaN and +-Inf as null, like the old JS (JSON.stringify(NaN) is "null"); encoding/json would fail.
func (r Real) MarshalJSON() ([]byte, error) {
	f := float64(r)
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return []byte("null"), nil
	}
	if f == 0 { // JSON.stringify(-0) is "0", Go would write "-0"
		return []byte("0"), nil
	}
	return json.Marshal(f)
}

// Date is a Postgres date as YYYY-MM-DD.
type Date string

// ScanDate implements pgtype.DateScanner.
func (d *Date) ScanDate(v pgtype.Date) error {
	if !v.Valid {
		return errors.New("pgnum: cannot scan NULL into Date, use *Date")
	}
	if v.InfinityModifier != pgtype.Finite {
		return errors.New("pgnum: infinite date has no YYYY-MM-DD form")
	}
	*d = Date(v.Time.Format(dateLayout))
	return nil
}

// DateValue implements pgtype.DateValuer.
func (d Date) DateValue() (pgtype.Date, error) {
	t, err := time.Parse(dateLayout, string(d))
	if err != nil {
		return pgtype.Date{}, fmt.Errorf("pgnum: date %q is not YYYY-MM-DD: %w", string(d), err)
	}
	return pgtype.Date{Time: t, Valid: true}, nil
}

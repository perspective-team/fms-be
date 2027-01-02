package ingest

import "github.com/perspective-team/fms-be/internal/jsstr"

// UnitRef names one FMS unit: its site, the Redis number of that site and the unit code.
type UnitRef struct {
	SiteID  string
	RedisDB int
	UnitID  string
}

// UnitEntry is an active unit with its GPS IMEI from Master Data ("" when it has none).
type UnitEntry struct {
	UnitRef
	IMEI string
}

// Index finds the unit of a GPS point. A nil value is a key that more than one unit uses: refused, not guessed, because a
// wrong guess puts the position on another unit or another site.
type Index struct {
	byIMEI, byCode map[string]*UnitRef
}

// NewIndex indexes the active units of every site.
func NewIndex(units []UnitEntry) *Index {
	x := &Index{byIMEI: map[string]*UnitRef{}, byCode: map[string]*UnitRef{}}
	for _, u := range units {
		if k := jsstr.Trim(u.IMEI); k != "" {
			put(x.byIMEI, k, u.UnitRef)
		}
		put(x.byCode, u.UnitID, u.UnitRef)
	}
	return x
}

func put(m map[string]*UnitRef, key string, ref UnitRef) {
	if _, used := m[key]; used {
		m[key] = nil
		return
	}
	m[key] = &ref
}

// Match is the result of Index.Find.
type Match string

// Match values; they are also part of the warn-once keys.
const (
	MatchOK        Match = "ok"
	MatchUnknown   Match = "unknown"
	MatchAmbiguous Match = "ambiguous"
)

// Find looks for the GPS IMEI of Master Data first. When no unit has it: the unit whose code is the hull number or the
// license plate at McEasy.
func (x *Index) Find(p Point) (UnitRef, Match) {
	hit, found := x.byIMEI[p.IMEI]
	for i := 0; !found && i < len(p.Codes); i++ {
		hit, found = x.byCode[p.Codes[i]]
	}
	switch {
	case !found:
		return UnitRef{}, MatchUnknown
	case hit == nil:
		return UnitRef{}, MatchAmbiguous
	default:
		return *hit, MatchOK
	}
}

// Package siteconfig is the site data the worker reads at start: site.json (zone, rules, shift targets)
// and the initial status of each unit from units.json, plus the Pengaturan overrides on top of them.
// Port of loadSiteConfig (S:config.ts), masterFiles.units() (S:master.ts) and mergeRules (S:site-settings.ts).
// The files are copies of the old repo made by tools/sitedata/sync.sh and embedded in the binary.
package siteconfig

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
)

//go:embed data
var dataFS embed.FS

const (
	defaultProfile = "bka"
	siteFile       = "site.json"
	unitsFile      = "units.json"
)

// profileDirs is SITE_PROFILE_DIRS[id].master (S:site-profile.ts:17), relative to the old repo's data/ folder.
var profileDirs = map[string]string{"bka": "master", "wbn": "profiles/wbn"}

// ErrUnknownProfile is returned for a profile id other than bka and wbn.
var ErrUnknownProfile = errors.New("profil site tidak dikenal")

// profileFile reads `name` of the profile folder; a profile without that file uses the bka one (S:config.ts:67 profilePath).
func profileFile(profile, name string) ([]byte, error) {
	dir, ok := profileDirs[profile]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrUnknownProfile, profile)
	}
	b, err := dataFS.ReadFile(path.Join("data", dir, name))
	if errors.Is(err, fs.ErrNotExist) && profile != defaultProfile {
		b, err = dataFS.ReadFile(path.Join("data", profileDirs[defaultProfile], name))
	}
	return b, err
}

// Site is `site` of site.json, the part the worker reads.
type Site struct {
	Name     string `json:"name"`
	Timezone string `json:"timezone"`
}

// Targets is `targets` of site.json, the part the worker reads. PerShift keeps the key order of the file.
type Targets struct {
	PerShift []Target `json:"per_shift"`
}

// Shift is one entry of `shifts`, the part the tablet state reads. TabletTheme is nil when the entry has none.
type Shift struct {
	Code        string  `json:"code"`
	TabletTheme *string `json:"tablet_theme"`
}

// IshomaRule is one entry of `schedule.ishoma`, the part the shift schedule screen reads.
type IshomaRule struct {
	Shift           string `json:"shift"`
	DurationMin     int    `json:"duration_min"`
	StaggeredGroups int    `json:"staggered_groups"`
}

// Schedule is `schedule` of site.json, the part the shift schedule screen reads.
type Schedule struct {
	Ishoma []IshomaRule `json:"ishoma"`
}

// IshomaWindowMin is ishomaWindowMinutes (S:shift-schedule.ts): the widest ISHOMA window, duration times staggered
// groups, never below 0.
func (s Schedule) IshomaWindowMin() int {
	w := 0
	for _, i := range s.Ishoma {
		w = max(w, i.DurationMin*i.StaggeredGroups)
	}
	return w
}

// Config is the parsed site.json (the fields the worker and the api read) of one profile.
type Config struct {
	Site     Site     `json:"site"`
	Shifts   []Shift  `json:"shifts"`
	Schedule Schedule `json:"schedule"`
	Rules    Rules    `json:"rules"`
	Targets  Targets  `json:"targets"`
}

// Load reads site.json of the profile. Every call returns a fresh value, so the caller may keep it.
func Load(profile string) (Config, error) {
	b, err := profileFile(profile, siteFile)
	if err != nil {
		return Config{}, err
	}
	var f struct {
		Site     Site     `json:"site"`
		Shifts   []Shift  `json:"shifts"`
		Schedule Schedule `json:"schedule"`
		Rules    Rules    `json:"rules"`
		Targets  struct {
			PerShift json.RawMessage `json:"per_shift"`
		} `json:"targets"`
	}
	if err := json.Unmarshal(b, &f); err != nil {
		return Config{}, fmt.Errorf("siteconfig: %s %s: %w", profile, siteFile, err)
	}
	perShift, err := decodeOrdered(f.Targets.PerShift)
	if err != nil {
		return Config{}, fmt.Errorf("siteconfig: %s %s targets.per_shift: %w", profile, siteFile, err)
	}
	return Config{Site: f.Site, Shifts: f.Shifts, Schedule: f.Schedule, Rules: f.Rules, Targets: Targets{PerShift: perShift}}, nil
}

// UnitInitial is `initial` of a unit in units.json (status and reason code before any history).
type UnitInitial struct {
	Status     string  `json:"status"`
	ReasonCode *string `json:"reason_code"`
}

// InitialStatus maps unit id to its initial status. A unit missing from the map is `operating` with no
// reason, which the caller decides (W:context.ts:203). A repeated id keeps the last entry, like `new Map(...)`.
func InitialStatus(profile string) (map[string]UnitInitial, error) {
	b, err := profileFile(profile, unitsFile)
	if err != nil {
		return nil, err
	}
	var f struct {
		Units []struct {
			ID      string      `json:"id"`
			Initial UnitInitial `json:"initial"`
		} `json:"units"`
	}
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, fmt.Errorf("siteconfig: %s %s: %w", profile, unitsFile, err)
	}
	out := make(map[string]UnitInitial, len(f.Units))
	for _, u := range f.Units {
		out[u.ID] = u.Initial
	}
	return out, nil
}

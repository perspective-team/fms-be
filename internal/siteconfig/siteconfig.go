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

// siteDirs is SITE_PROFILE_DIRS[id].site, the map files of a profile, relative to the old repo's data/ folder.
var siteDirs = map[string]string{"bka": "site", "wbn": "profiles/wbn/site"}

// profileFile reads `name` of the profile folder; a profile without that file uses the bka one (S:config.ts:67 profilePath).
func profileFile(profile, name string) ([]byte, error) {
	return readProfileFile(profileDirs, profile, name)
}

// readProfileFile is profilePath over one kind of folder (master or site).
func readProfileFile(dirs map[string]string, profile, name string) ([]byte, error) {
	dir, ok := dirs[profile]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrUnknownProfile, profile)
	}
	b, err := dataFS.ReadFile(path.Join("data", dir, name))
	if errors.Is(err, fs.ErrNotExist) && profile != defaultProfile {
		b, err = dataFS.ReadFile(path.Join("data", dirs[defaultProfile], name))
	}
	return b, err
}

// Layout is the raw site-layout.geojson of the profile (siteFiles.layout() before its zod parse).
func Layout(profile string) ([]byte, error) {
	return readProfileFile(siteDirs, profile, "site-layout.geojson")
}

// CommodityLabel is `commodities[cfg.commodity_profile]?.label ?? cfg.commodity_profile` of the site profile list.
func CommodityLabel(profile string) (string, error) {
	cfg, err := Load(profile)
	if err != nil {
		return "", err
	}
	b, err := profileFile(profile, "commodity-profiles.json")
	if err != nil {
		return "", err
	}
	var all map[string]struct {
		Label *string `json:"label"`
	}
	if err := json.Unmarshal(b, &all); err != nil {
		return "", fmt.Errorf("siteconfig: %s commodity-profiles.json: %w", profile, err)
	}
	if l := all[cfg.CommodityProfile].Label; l != nil {
		return *l, nil
	}
	return cfg.CommodityProfile, nil
}

// Site is `site` of site.json, the part the worker and the api read.
type Site struct {
	Name     string `json:"name"`
	Timezone string `json:"timezone"`
}

// Availability is `targets.availability_pct`: the PA, MA, UA and EU targets in percent.
type Availability struct {
	PA float64 `json:"PA"`
	MA float64 `json:"MA"`
	UA float64 `json:"UA"`
	EU float64 `json:"EU"`
}

// Targets is `targets` of site.json, the part the worker and the reports read. PerShift and FuelRatio keep the key
// order of the file. StripRatioPlan, AvailabilityPct and FuelRatio are never overridden by Pengaturan.
type Targets struct {
	PerShift        []Target     `json:"per_shift"`
	StripRatioPlan  float64      `json:"strip_ratio_plan"`
	AvailabilityPct Availability `json:"availability_pct"`
	FuelRatio       []Target     `json:"fuel_ratio"`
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

	// Region is `site.region` and CommodityProfile `commodity_profile`, for the profile list of Pengaturan.
	Region, CommodityProfile string
}

// Load reads site.json of the profile. Every call returns a fresh value, so the caller may keep it.
func Load(profile string) (Config, error) {
	b, err := profileFile(profile, siteFile)
	if err != nil {
		return Config{}, err
	}
	var f struct {
		Site struct {
			Site
			Region string `json:"region"`
		} `json:"site"`
		CommodityProfile string   `json:"commodity_profile"`
		Shifts           []Shift  `json:"shifts"`
		Schedule         Schedule `json:"schedule"`
		Rules            Rules    `json:"rules"`
		Targets          struct {
			PerShift        json.RawMessage `json:"per_shift"`
			StripRatioPlan  float64         `json:"strip_ratio_plan"`
			AvailabilityPct Availability    `json:"availability_pct"`
			FuelRatio       json.RawMessage `json:"fuel_ratio"`
		} `json:"targets"`
	}
	if err := json.Unmarshal(b, &f); err != nil {
		return Config{}, fmt.Errorf("siteconfig: %s %s: %w", profile, siteFile, err)
	}
	perShift, err := decodeOrdered(f.Targets.PerShift)
	if err != nil {
		return Config{}, fmt.Errorf("siteconfig: %s %s targets.per_shift: %w", profile, siteFile, err)
	}
	fuelRatio, err := decodeOrdered(f.Targets.FuelRatio)
	if err != nil {
		return Config{}, fmt.Errorf("siteconfig: %s %s targets.fuel_ratio: %w", profile, siteFile, err)
	}
	t := Targets{PerShift: perShift, StripRatioPlan: f.Targets.StripRatioPlan, AvailabilityPct: f.Targets.AvailabilityPct, FuelRatio: fuelRatio}
	return Config{
		Site: f.Site.Site, Region: f.Site.Region, CommodityProfile: f.CommodityProfile, Shifts: f.Shifts,
		Schedule: f.Schedule, Rules: f.Rules, Targets: t,
	}, nil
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

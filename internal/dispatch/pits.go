package dispatch

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"sync"

	"github.com/perspective-team/fms-be/internal/geo"
)

// layoutFS holds the map layout files copied from the old repo by tools/sitedata/sync.sh: bka (data/site) flat in data/,
// wbn (data/profiles/wbn/site) in data/wbn/.
//
//go:embed data
var layoutFS embed.FS

const (
	layoutFile     = "site-layout.geojson"
	defaultProfile = "bka"
	pitLayer       = "pit"
)

// pitCache keeps the parsed pits per profile: the files never change at runtime (the old readJsonFile cached them too).
type pitCache struct {
	mu   sync.Mutex
	byID map[string][]geo.PitArea
}

// pitsOf are the named pit polygons of the profile's layout (layer `pit` of site-layout.geojson, old `pits()`). A
// profile without its own layout file reads the bka one, like profilePath (S:config.ts:67).
func (c *pitCache) pitsOf(profile string) ([]geo.PitArea, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if p, ok := c.byID[profile]; ok {
		return p, nil
	}
	b, err := fs.ReadFile(layoutFS, path.Join("data", profile, layoutFile))
	if profile == defaultProfile || errors.Is(err, fs.ErrNotExist) {
		b, err = fs.ReadFile(layoutFS, path.Join("data", layoutFile))
	}
	if err != nil {
		return nil, fmt.Errorf("dispatch: %s: %w", layoutFile, err)
	}
	var fc struct {
		Features []struct {
			Properties struct {
				Layer string `json:"layer"`
				Name  string `json:"name"`
			} `json:"properties"`
			Geometry json.RawMessage `json:"geometry"`
		} `json:"features"`
	}
	if err := json.Unmarshal(b, &fc); err != nil {
		return nil, fmt.Errorf("dispatch: %s: %w", layoutFile, err)
	}
	pits := []geo.PitArea{}
	for _, f := range fc.Features {
		if f.Properties.Layer != pitLayer || f.Properties.Name == "" {
			continue
		}
		g, err := geo.ParsePolygonal(f.Geometry)
		if err != nil {
			return nil, fmt.Errorf("dispatch: pit %s: %w", f.Properties.Name, err)
		}
		pits = append(pits, geo.PitArea{Name: f.Properties.Name, Geometry: g})
	}
	if c.byID == nil {
		c.byID = map[string][]geo.PitArea{}
	}
	c.byID[profile] = pits
	return pits, nil
}

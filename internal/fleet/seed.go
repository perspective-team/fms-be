package fleet

import (
	"embed"
	"encoding/json"
	"fmt"
	"slices"
)

// The seed fleets of the site profile (masterFiles.fleets() of S:master.ts): Setting fleet cannot delete one. Only the
// ids are read. The files are copies of data/master/fleets.json (bka) and data/profiles/<profile>/fleets.json
// (tools/sitedata/sync.sh).

//go:embed data/fleets.json data/wbn/fleets.json data/mbma/fleets.json
var seedFiles embed.FS

// seedPaths are the profiles with their own fleets.json; every other profile uses the bka file.
var seedPaths = map[string]string{"wbn": "data/wbn/fleets.json", "mbma": "data/mbma/fleets.json"}

// SeedFleetIDs are the ids of the seed fleets of the profile, in file order.
func SeedFleetIDs(profile string) ([]string, error) {
	path, ok := seedPaths[profile]
	if !ok {
		path = "data/fleets.json"
	}
	raw, err := seedFiles.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("fleet: read %s: %w", path, err)
	}
	var f struct {
		Fleets []struct {
			ID string `json:"id"`
		} `json:"fleets"`
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, fmt.Errorf("fleet: parse %s: %w", path, err)
	}
	ids := make([]string, len(f.Fleets))
	for i, x := range f.Fleets {
		ids[i] = x.ID
	}
	return ids, nil
}

// isSeed reports whether id is a seed fleet of the profile.
func isSeed(profile, id string) (bool, error) {
	ids, err := SeedFleetIDs(profile)
	if err != nil {
		return false, err
	}
	return slices.Contains(ids, id), nil
}

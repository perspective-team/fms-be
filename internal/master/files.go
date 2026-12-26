package master

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"

	"github.com/perspective-team/fms-be/internal/siteconfig"
)

// dataFS holds the master files copied from the old repo by tools/sitedata/sync.sh: the bka (data/master) files flat in
// data/, the wbn and mbma (data/profiles/<id>) ones in data/wbn/ and data/mbma/.
//
//go:embed data
var dataFS embed.FS

const (
	defaultProfile   = "bka"
	operatorsFile    = "operators.json"
	delayCodesFile   = "delay-codes.json"
	quickMessageFile = "quick-messages.json"
)

// Set is a set of codes or ids.
type Set map[string]struct{}

// Has reports whether code is in the set.
func (s Set) Has(code string) bool {
	_, ok := s[code]
	return ok
}

// BuiltInSets are the records of the site files that the simulator, the demo scenarios and the worker use, so Master Data
// can neither reuse their codes nor delete them (the `builtIn` table of M:master/master.service.ts:31).
type BuiltInSets struct {
	Unit     Set // unit ids of units.json
	Operator Set // operator and staff ids of operators.json
	Delay    Set // codes of delay-codes.json
	Quick    Set // codes of every kind of quick-messages.json
}

// BuiltIn reads the sets of the profile (bka, wbn, mbma). A file the profile does not have is read from the bka copy, like
// profilePath (S:config.ts:67); an unknown profile is siteconfig.ErrUnknownProfile.
func BuiltIn(profile string) (BuiltInSets, error) {
	// the unit ids are the keys of the initial status map of units.json (siteconfig reads that file); it also checks the profile
	units, err := siteconfig.InitialStatus(profile)
	if err != nil {
		return BuiltInSets{}, err
	}
	out := BuiltInSets{Unit: Set{}, Operator: Set{}, Delay: Set{}, Quick: Set{}}
	for id := range units {
		out.Unit[id] = struct{}{}
	}
	var ops struct {
		Operators []struct{ ID string } `json:"operators"`
		Staff     []struct{ ID string } `json:"staff"`
	}
	if err := readJSON(profile, operatorsFile, &ops); err != nil {
		return BuiltInSets{}, err
	}
	for _, o := range append(ops.Operators, ops.Staff...) {
		out.Operator[o.ID] = struct{}{}
	}
	var delay struct {
		Codes []struct{ Code string } `json:"codes"`
	}
	if err := readJSON(profile, delayCodesFile, &delay); err != nil {
		return BuiltInSets{}, err
	}
	for _, c := range delay.Codes {
		out.Delay[c.Code] = struct{}{}
	}
	var quick map[string][]struct{ Code string }
	if err := readJSON(profile, quickMessageFile, &quick); err != nil {
		return BuiltInSets{}, err
	}
	for _, list := range quick {
		for _, q := range list {
			out.Quick[q.Code] = struct{}{}
		}
	}
	return out, nil
}

// readJSON decodes `name` of the profile folder, else of the bka folder.
func readJSON(profile, name string, into any) error {
	b, err := fs.ReadFile(dataFS, path.Join("data", profile, name))
	if profile == defaultProfile || errors.Is(err, fs.ErrNotExist) {
		b, err = fs.ReadFile(dataFS, path.Join("data", name))
	}
	if err != nil {
		return fmt.Errorf("master: %s: %w", name, err)
	}
	if err := json.Unmarshal(b, into); err != nil {
		return fmt.Errorf("master: %s: %w", name, err)
	}
	return nil
}

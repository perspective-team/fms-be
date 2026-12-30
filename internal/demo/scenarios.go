package demo

// The site files the Demo Panel reads (masterFiles.demoScenarios(), fleets(), units(), quickMessages() and
// siteFiles.routes(), geofences() of S:master.ts), copies of the old repo made by tools/sitedata/sync.sh. bka is
// data/, wbn is data/wbn/, mbma is data/mbma/; a file the profile lacks falls back to the bka one (S:config.ts:67 profilePath).

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"strconv"

	"github.com/perspective-team/fms-be/internal/geo"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/mining"
	"github.com/perspective-team/fms-be/internal/sitestate"
)

//go:embed data
var dataFS embed.FS

// profileDirs is where each profile's copies live; bka has none of its own here.
var profileDirs = map[string]string{"wbn": "data/wbn/", "mbma": "data/mbma/"}

func readFile(profile, name string) ([]byte, error) {
	if dir, ok := profileDirs[profile]; ok {
		b, err := dataFS.ReadFile(dir + name)
		if !errors.Is(err, fs.ErrNotExist) {
			return b, err
		}
	}
	return dataFS.ReadFile("data/" + name)
}

func profileOf(p string) string {
	if p == "" {
		return sitestate.DefaultProfile
	}
	return p
}

const bitSize64 = 64

// scenarioShape is the key order zod's looseObject({id,title,kind}) gives: the shape keys first, then the others in file
// order (checked with zod 4.6.7 of the old repo).
var scenarioShape = []string{"id", "title", "kind"}

// scenarioFile is demo-scenarios.json: each scenario as a JS object (key order and JS numbers kept), plus its id.
type scenarioFile struct {
	list []any
	ids  []string
}

func loadScenarios(profile string) (scenarioFile, error) {
	raw, err := readFile(profile, "demo-scenarios.json")
	if err != nil {
		return scenarioFile{}, err
	}
	v, err := parseJS(raw)
	if err != nil {
		return scenarioFile{}, fmt.Errorf("demo: demo-scenarios.json: %w", err)
	}
	root, _ := v.(*jsjson.Object[any])
	var arr []any
	if root != nil {
		got, _ := root.Get("scenarios")
		arr, _ = got.([]any)
	}
	out := scenarioFile{list: make([]any, 0, len(arr))}
	for _, s := range arr {
		o, ok := s.(*jsjson.Object[any])
		if !ok {
			return scenarioFile{}, errors.New("demo: demo-scenarios.json: a scenario is not an object")
		}
		ordered := &jsjson.Object[any]{}
		for _, k := range scenarioShape {
			val, _ := o.Get(k)
			ordered.Set(k, val)
		}
		for _, k := range o.Keys() {
			val, _ := o.Get(k)
			ordered.Set(k, val)
		}
		id, _ := ordered.Get("id")
		idStr, _ := id.(string)
		out.list = append(out.list, ordered)
		out.ids = append(out.ids, idStr)
	}
	return out, nil
}

// parseJS is JSON.parse into values that encode back like JSON.stringify: objects keep their key order
// (*jsjson.Object[any]) and numbers are jsjson.Num (5.0 writes 5).
func parseJS(raw []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	return decodeValue(dec)
}

func decodeValue(dec *json.Decoder) (any, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch t := tok.(type) {
	case json.Delim:
		if t == '{' {
			o := &jsjson.Object[any]{}
			for dec.More() {
				key, err := dec.Token()
				if err != nil {
					return nil, err
				}
				v, err := decodeValue(dec)
				if err != nil {
					return nil, err
				}
				o.Set(key.(string), v) //nolint:forcetypeassert // object keys are always strings
			}
			_, err := dec.Token() // the closing brace
			return o, err
		}
		arr := []any{}
		for dec.More() {
			v, err := decodeValue(dec)
			if err != nil {
				return nil, err
			}
			arr = append(arr, v)
		}
		_, err := dec.Token() // the closing bracket
		return arr, err
	case json.Number:
		f, err := strconv.ParseFloat(t.String(), bitSize64)
		return jsjson.Num(f), err
	default: // string, bool, nil
		return tok, nil
	}
}

// stringify is JSON.stringify(JSON.parse(raw)): what the old code sent to sql.json for a value read from a file.
func stringify(raw json.RawMessage) (json.RawMessage, error) {
	v, err := parseJS(raw)
	if err != nil {
		return nil, err
	}
	return jsjson.Marshal(v)
}

// seedFleet is one fleet of fleets.json (fleetMasterSchema), the fields restoreSeedFleets writes.
type seedFleet struct {
	ID           string          `json:"id"`
	Name         string          `json:"name"`
	Material     string          `json:"material"`
	LoadGeofence string          `json:"load_geofence"`
	DumpGeofence string          `json:"dump_geofence"`
	Active       bool            `json:"active"`
	HaulGroup    *string         `json:"haul_group"`
	HaulRoute    string          `json:"haul_route"`
	ReturnRoute  string          `json:"return_route"`
	Calibration  json.RawMessage `json:"calibration"`
}

// seedRoute is one route of routes.json (routeMasterSchema).
type seedRoute struct {
	ID       string        `json:"id"`
	Fleet    *string       `json:"fleet"`
	Kind     string        `json:"kind"`
	Name     string        `json:"name"`
	FromNode string        `json:"from_node"`
	ToNode   string        `json:"to_node"`
	Nodes    []string      `json:"nodes"`
	Edges    []geo.EdgeRef `json:"edges"`
	LengthM  float64       `json:"length_m"`
}

// loadArea is one loading area of geofences.geojson (loadAreas of the old demo service): its material; the reset
// clears its excavator (fleets are keyed on a front).
type loadArea struct {
	ID           string
	MaterialCode *string
}

// seedData is everything the reset reads from the files of one profile.
type seedData struct {
	fleets    []seedFleet
	routes    []seedRoute
	loadAreas []loadArea
	// initial is the fleet of each hauler of units.json (null = none).
	initial map[string]*string
	units   []string // every unit of units.json
}

func decodeFile(profile, name string, v any) error {
	raw, err := readFile(profile, name)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return fmt.Errorf("demo: %s %s: %w", profile, name, err)
	}
	return nil
}

func loadSeed(profile string) (seedData, error) {
	var d seedData
	var fleets struct {
		Fleets []seedFleet `json:"fleets"`
	}
	if err := decodeFile(profile, "fleets.json", &fleets); err != nil {
		return d, err
	}
	for i, f := range fleets.Fleets {
		c, err := stringify(f.Calibration)
		if err != nil {
			return d, fmt.Errorf("demo: calibration of %s: %w", f.ID, err)
		}
		fleets.Fleets[i].Calibration = c
	}
	var routes struct {
		Routes []seedRoute `json:"routes"`
	}
	if err := decodeFile(profile, "routes.json", &routes); err != nil {
		return d, err
	}
	var gf struct {
		Features []struct {
			Properties map[string]any `json:"properties"`
		} `json:"features"`
	}
	if err := decodeFile(profile, "geofences.geojson", &gf); err != nil {
		return d, err
	}
	var units struct {
		Units []struct {
			ID      string  `json:"id"`
			Class   string  `json:"class"`
			FleetID *string `json:"fleet_id"`
		} `json:"units"`
	}
	if err := decodeFile(profile, "units.json", &units); err != nil {
		return d, err
	}
	d.fleets, d.routes, d.initial = fleets.Fleets, routes.Routes, map[string]*string{}
	for _, f := range gf.Features {
		if f.Properties["type"] != "loading" {
			continue
		}
		d.loadAreas = append(d.loadAreas, loadArea{
			ID: jsString(f.Properties["id"]), MaterialCode: strOrNil(f.Properties["material"]),
		})
	}
	for _, u := range units.Units {
		d.units = append(d.units, u.ID)
		if mining.IsHauler(u.Class) {
			d.initial[u.ID] = u.FleetID
		}
	}
	return d, nil
}

// jsString is String(v) for the ids of the file (always strings there).
func jsString(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	b, _ := json.Marshal(v) //nolint:errchkjson // a decoded JSON value always encodes
	return string(b)
}

// strOrNil is `(v as string | undefined) ?? null`.
func strOrNil(v any) *string {
	s, ok := v.(string)
	if !ok {
		return nil
	}
	return &s
}

// quickMessage is one entry of quick-messages.json.
type quickMessage struct {
	Code string `json:"code"`
	Text string `json:"text"`
}

var quickVarRe = regexp.MustCompile(`\{(\w+)\}`)

// quick is the old quick(code, vars): the text of the first quick message of the file with that code ("" without one),
// `{name}` replaced by vars[name] (an unknown name stays).
func quick(profile, code string, vars map[string]string) (string, error) {
	var file jsjson.Object[[]quickMessage]
	if err := decodeFile(profile, "quick-messages.json", &file); err != nil {
		return "", err
	}
	text := ""
	found := false
	for _, k := range file.Keys() {
		list, _ := file.Get(k)
		for _, m := range list {
			if m.Code == code {
				text, found = m.Text, true
				break
			}
		}
		if found {
			break
		}
	}
	return quickVarRe.ReplaceAllStringFunc(text, func(m string) string {
		if v, ok := vars[m[1:len(m)-1]]; ok {
			return v
		}
		return m
	}), nil
}

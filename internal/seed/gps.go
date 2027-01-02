package seed

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"strings"

	"github.com/perspective-team/fms-be/internal/jsstr"
	"github.com/perspective-team/fms-be/internal/site"
)

// Settings of the seed that fmsctl passes on.
const (
	GPSUnitsEnv = "SEED_GPS_UNITS"
	GPSOnlyEnv  = "GPS_ONLY_SITES"
)

// GPSUnit is a unit with a real GPS device. These are on purpose not in units.json: the simulator drives the units of
// that file and the seed gives them a made-up history. License plates and IMEIs of real vehicles are not committed.
type GPSUnit struct{ ID, IMEI, ModelID, Class string }

// equipment-models.json per profile, copied by tools/sitedata/sync.sh: bka flat, the others in a folder.
//
//go:embed data/equipment-models.json data/*/equipment-models.json
var modelsFS embed.FS

const (
	modelsFile        = "equipment-models.json"
	classLightVehicle = "light_vehicle"
	gpsUnitFields     = 4 // site, unit code, IMEI, model
)

var (
	unitIDRe = regexp.MustCompile(`^[A-Z0-9]{1,10}(?:[ -][A-Z0-9]{1,8}){1,3}$`) // UNIT_ID_RE (S:domain-enums.ts)
	imeiRe   = regexp.MustCompile(`^[0-9]{15}$`)
)

type model struct {
	ID    string `json:"id"`
	Class string `json:"cls"`
}

// allRows is the condition of a table that a GPS-only site keeps whole.
const allRows = "true"

// gpsOnlyRows is what a GPS-only site keeps of a fixture: table to condition, the tables that are not here stay empty. It
// is seedMaster with gpsOnly (DB:seed/master.ts) without the units and all that names one. {temp} is the loaded table.
var gpsOnlyRows = map[string]string{
	"breakdown_category": allRows, "camera": allRows, "delay_code": allRows, "equipment_model": allRows, "fleet": allRows,
	"geofence": allRows, "haul_plan": allRows, "km_marker": allRows, "material": allRows, "model_payload": allRows,
	"operator": allRows, "p2h_item": allRows, "p2h_template": allRows, "quick_message": allRows, "road_node": allRows,
	"road_point": allRows, "road_segment": allRows, "route": allRows, "shift_schedule": allRows, "site_setting": allRows,
	"conversation": "unit_id IS NULL",
	// the targets of today, tomorrow and the 31 days before; older ones belong to an imported history
	"shift_target": "shift_date > (SELECT max(shift_date) FROM {temp}) - 33",
}

// GPSOnly reports whether value (GPS_ONLY_SITES, site ids separated by commas) names the site: it then holds only units
// with a real GPS device. The other sites of the server do not change.
func GPSOnly(value, siteID string) bool {
	for s := range strings.SplitSeq(value, ",") {
		if jsstr.Trim(s) == siteID {
			return true
		}
	}
	return false
}

// ParseGPSUnits reads SEED_GPS_UNITS, `<site>:<unit code>:<imei>[:<model id>]` separated by commas, and returns the units
// of one site. Without a model the unit is the first light vehicle of the site. A typing mistake is an error, for the
// other sites too, never a skipped unit.
func ParseGPSUnits(value, siteID string) ([]GPSUnit, error) {
	var out []GPSUnit
	for entry := range strings.SplitSeq(value, ",") {
		entry = jsstr.Trim(entry)
		if entry == "" {
			continue
		}
		var f [gpsUnitFields]string
		for i, v := range strings.Split(entry, ":") {
			if i < len(f) {
				f[i] = jsstr.Trim(v)
			}
		}
		owner, id, imei, modelID := f[0], strings.ToUpper(f[1]), f[2], f[3]
		if !site.ValidID(owner) || !unitIDRe.MatchString(id) || !imeiRe.MatchString(imei) {
			return nil, fmt.Errorf("%s %q tidak sah. Format: <site>:<kode unit>:<imei 15 angka>[:<id model>]", GPSUnitsEnv, entry)
		}
		if owner != siteID {
			continue
		}
		models, err := siteModels(siteID)
		if err != nil {
			return nil, err
		}
		m, err := pickModel(models, modelID)
		if err != nil {
			return nil, fmt.Errorf("%s %s: %w di site %s. Sebut salah satu: %s", GPSUnitsEnv, id, err, siteID, modelIDs(models))
		}
		out = append(out, GPSUnit{ID: id, IMEI: imei, ModelID: m.ID, Class: m.Class})
	}
	return out, nil
}

func pickModel(models []model, id string) (model, error) {
	for _, m := range models {
		if (id != "" && m.ID == id) || (id == "" && m.Class == classLightVehicle) {
			return m, nil
		}
	}
	if id == "" {
		return model{}, errors.New("model kendaraan ringan tidak ada")
	}
	return model{}, fmt.Errorf("model %q tidak ada", id)
}

func modelIDs(models []model) string {
	ids := make([]string, len(models))
	for i, m := range models {
		ids[i] = m.ID
	}
	return strings.Join(ids, ", ")
}

// siteModels is masterFiles.equipmentModels() of a profile; one without its own file uses the bka file.
func siteModels(profile string) ([]model, error) {
	b, err := modelsFS.ReadFile(path.Join("data", profile, modelsFile))
	if errors.Is(err, fs.ErrNotExist) {
		b, err = modelsFS.ReadFile(path.Join("data", modelsFile))
	}
	if err != nil {
		return nil, err
	}
	var file struct {
		Models []model `json:"models"`
	}
	if err := json.Unmarshal(b, &file); err != nil {
		return nil, fmt.Errorf("%s %s: %w", profile, modelsFile, err)
	}
	return file.Models, nil
}

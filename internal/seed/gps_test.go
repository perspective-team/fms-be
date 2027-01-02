package seed

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/perspective-team/fms-be/internal/testvec"
)

func TestParseGPSUnits(t *testing.T) {
	testvec.Run(t, "gps-units", map[string]testvec.Handler{"parseGpsUnits": func(t *testing.T, in, out json.RawMessage) {
		var c struct{ Value, Site string }
		testvec.Decode(t, in, &c)
		got, err := ParseGPSUnits(c.Value, c.Site)
		var fail struct{ Throws string }
		if json.Unmarshal(out, &fail) == nil && fail.Throws != "" {
			if err == nil || err.Error() != fail.Throws {
				t.Errorf("error %v, want %s", err, fail.Throws)
			}
			return
		}
		var want []struct{ ID, IMEI, ModelID, Cls string }
		testvec.Decode(t, out, &want)
		if err != nil || len(got) != len(want) {
			t.Fatalf("got %+v, %v, want %+v", got, err, want)
		}
		for i, w := range want {
			if got[i] != (GPSUnit{w.ID, w.IMEI, w.ModelID, w.Cls}) {
				t.Errorf("unit %d = %+v, want %+v", i, got[i], w)
			}
		}
	}})
	// mbma and wbn have no light vehicle: the model must be named
	for _, site := range []string{"mbma", "wbn"} {
		if _, err := ParseGPSUnits(site+":B 1:860000000000001", site); err == nil || !strings.Contains(err.Error(), "model kendaraan ringan tidak ada di site "+site) {
			t.Errorf("%s: %v", site, err)
		}
	}
}

func TestGPSOnly(t *testing.T) {
	for _, c := range []struct {
		value, site string
		want        bool
	}{{"bka, wbn", "bka", true}, {"bka, wbn", "wbn", true}, {"bka, wbn", "mbma", false}, {"", "bka", false}} {
		if got := GPSOnly(c.value, c.site); got != c.want {
			t.Errorf("GPSOnly(%q, %s) = %v", c.value, c.site, got)
		}
	}
}

// A GPS-only site holds the map and the master data but none of the demo units or their history, and nothing left in it
// names a row that is not there (the load runs with foreign keys off).
func TestLoadGPSOnly(t *testing.T) {
	if testing.Short() {
		t.Skip("large fixture")
	}
	t.Parallel()
	pool := sitePool(t)
	gps := []GPSUnit{{ID: "B 1234 TES", IMEI: "860000000000001", ModelID: "HILUX-DC", Class: "light_vehicle"}}
	h := loadFixtureWith(t, pool, "bka", fixtureAnchor(t, "bka").Add(5*24*time.Hour), Options{GPSUnits: gps, GPSOnly: true})
	for table, want := range map[string]int64{
		"unit": 1, "unit_roster": 0, "fleet_assignment": 0, "cycle": 0, "unit_state_log": 0, "alert": 0, "message": 0,
		"operator": 88, "fleet": 5, "geofence": 40, "conversation": 6, "shift_target": 132, "road_segment": 21,
	} {
		if got := count(t, pool, table); got != want {
			t.Errorf("%s: %d rows, want %d", table, got, want)
		}
		if table != "unit" && h.Rows["public."+table] != want {
			t.Errorf("%s: header says %d, want %d", table, h.Rows["public."+table], want)
		}
	}
	var devices, rules string
	var open, chatTimes int
	var nextCycle int64
	if err := pool.QueryRow(t.Context(), `SELECT (SELECT devices::text FROM unit), (SELECT value::text FROM site_setting WHERE key = 'rules'),
		(SELECT count(*) FROM fleet WHERE is_active), (SELECT count(last_message_at) FROM conversation),
		nextval('cycle_id_seq')`).Scan(&devices, &rules, &open, &chatTimes, &nextCycle); err != nil {
		t.Fatal(err)
	}
	if devices != `{"tablet": null, "dashcam": null, "gps_imei": "860000000000001", "fuel_flow_meter": null}` ||
		rules != `{"offline": {"timeout_s": 180}}` || open != 0 || chatTimes != 0 || nextCycle != 1 {
		t.Errorf("devices %s, rules %s, %d open fleets, %d chat times, next cycle id %d", devices, rules, open, chatTimes, nextCycle)
	}
	checkForeignKeys(t, pool)
}

// On a normal site the unit is added and everything else stays as it was.
func TestLoadAddsGPSUnit(t *testing.T) {
	if testing.Short() {
		t.Skip("large fixture")
	}
	t.Parallel()
	pool := sitePool(t)
	now := fixtureAnchor(t, "bka")
	unit := GPSUnit{ID: "B 1234 TES", IMEI: "860000000000001", ModelID: "HILUX-DC", Class: "light_vehicle"}
	h := loadFixtureWith(t, pool, "bka", now, Options{GPSUnits: []GPSUnit{unit}})
	if got := count(t, pool, "unit"); got != h.Rows["public.unit"]+1 {
		t.Errorf("%d units, fixture %d", got, h.Rows["public.unit"])
	}
	if got := count(t, pool, "cycle"); got != h.Rows["public.cycle"] || got == 0 {
		t.Errorf("%d cycles, fixture %d", got, h.Rows["public.cycle"])
	}
	// a code the site already has fails whole
	unit.ID = "DT-101"
	f := openFixture(t, "bka")
	if _, err := LoadWith(t.Context(), pool, f, now, Options{GPSUnits: []GPSUnit{unit}}); err == nil || !strings.Contains(err.Error(), "DT-101") {
		t.Errorf("existing unit code: %v", err)
	}
	if got := count(t, pool, "unit"); got != h.Rows["public.unit"]+1 {
		t.Errorf("%d units after the failed load", got)
	}
}

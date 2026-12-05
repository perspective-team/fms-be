package geo

// PitArea is a named pit outline in lon/lat.
type PitArea struct {
	Name     string
	Geometry Polygons
}

// PitAt is the name of the first pit holding (lon, lat), boundary included; false outside all
// pits (for example ROM or disposal).
func PitAt(lon, lat float64, pits []PitArea) (string, bool) {
	for _, p := range pits {
		if BooleanPointInPolygon(LonLat{lon, lat}, p.Geometry) {
			return p.Name, true
		}
	}
	return "", false
}

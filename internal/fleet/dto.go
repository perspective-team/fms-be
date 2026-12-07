package fleet

import (
	"bytes"
	"encoding/json"

	"github.com/perspective-team/fms-be/internal/jsjson"
)

// Response types of Setting fleet. The names are unique across the api on purpose (Huma panics on a schema name
// clash). Field order of every struct is the order of the TS object literal (A:lib/fleet-setting.ts types and the
// literals of M:fleets/fleets.service.ts).

// FleetJSON is a stored jsonb value sent as it is: the encoder only compacts it, which equals the old JSON.parse and
// JSON.stringify of the same text (the key order is the one of jsonb, which JSON.parse keeps).
type FleetJSON struct{ raw []byte }

// MarshalJSON writes the stored value, null when the column was NULL.
func (j FleetJSON) MarshalJSON() ([]byte, error) {
	if len(j.raw) == 0 {
		return []byte("null"), nil
	}
	var buf bytes.Buffer
	if err := json.Compact(&buf, j.raw); err != nil {
		return nil, err //nolint:wrapcheck // a stored jsonb is always valid JSON; the encoder reports it
	}
	return buf.Bytes(), nil
}

// FleetCardDTO is FleetCard (A:lib/fleet-setting.ts:10): one fleet card of the editor.
type FleetCardDTO struct {
	ID              string      `json:"id"`
	Name            string      `json:"name"`
	IsActive        bool        `json:"isActive"`
	LoaderUnitID    string      `json:"loaderUnitId"`
	LoaderModel     string      `json:"loaderModel"`
	MaterialCode    string      `json:"materialCode"`
	MaterialName    string      `json:"materialName"`
	MaterialUnit    string      `json:"materialUnit"`
	LoadGeofenceID  *string     `json:"loadGeofenceId"`
	LoadName        *string     `json:"loadName"`
	DumpGeofenceID  *string     `json:"dumpGeofenceId"`
	DumpName        *string     `json:"dumpName"`
	HaulKm          *jsjson.Num `json:"haulKm"`
	LoaderCrewAName *string     `json:"loaderCrewAName"`
	LoaderCrewBName *string     `json:"loaderCrewBName"`
	TruckIDs        []string    `json:"truckIds"`
	Calibration     FleetJSON   `json:"calibration"`
	MfPlan          jsjson.Num  `json:"mfPlan"`
	Seed            bool        `json:"seed"`
	DeleteBlock     *string     `json:"deleteBlock"`
	UpdatedAt       jsjson.Time `json:"updatedAt"`
	UpdatedByName   *string     `json:"updatedByName"`
}

// FleetLoadAreaDTO is the loading area of a loader option.
type FleetLoadAreaDTO struct {
	ID           string  `json:"id"`
	Name         string  `json:"name"`
	NodeID       *string `json:"nodeId"`
	IsActive     bool    `json:"isActive"`
	MaterialCode *string `json:"materialCode"`
}

// FleetUsedByDTO is the active fleet that uses a loader.
type FleetUsedByDTO struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// FleetLoaderDTO is LoaderOption (A:lib/fleet-setting.ts:35).
type FleetLoaderDTO struct {
	UnitID   string                 `json:"unitId"`
	ModelID  string                 `json:"modelId"`
	Passes   jsjson.Object[float64] `json:"passes"`
	LoadArea *FleetLoadAreaDTO      `json:"loadArea"`
	UsedBy   *FleetUsedByDTO        `json:"usedBy"`
}

// FleetDumpDTO is DumpOption: the columns of the old dumpRows query.
type FleetDumpDTO struct {
	ID           string  `json:"id"`
	Name         string  `json:"name"`
	NodeID       *string `json:"nodeId"`
	MaterialCode *string `json:"materialCode"`
	IsActive     bool    `json:"isActive"`
}

// FleetTruckDTO is TruckOption. Status is the live status (null when the unit is not in the live snapshot).
type FleetTruckDTO struct {
	UnitID    string                 `json:"unitId"`
	ModelID   string                 `json:"modelId"`
	FleetID   *string                `json:"fleetId"`
	FleetName *string                `json:"fleetName"`
	Status    *string                `json:"status"`
	Payloads  jsjson.Object[float64] `json:"payloads"`
}

// FleetMaterialDTO is a material of the editor.
type FleetMaterialDTO struct {
	Code     string `json:"code"`
	Name     string `json:"name"`
	Unit     string `json:"unit"`
	IsActive bool   `json:"isActive"`
}

// FleetSettingDTO is FleetSetting (A:lib/fleet-setting.ts:70): everything the Setting fleet screen shows.
type FleetSettingDTO struct {
	Fleets    []FleetCardDTO     `json:"fleets"`
	Loaders   []FleetLoaderDTO   `json:"loaders"`
	Dumps     []FleetDumpDTO     `json:"dumps"`
	Trucks    []FleetTruckDTO    `json:"trucks"`
	Materials []FleetMaterialDTO `json:"materials"`
}

// FleetGeometryDTO is the `geometry` of a route.
type FleetGeometryDTO struct {
	Type        string          `json:"type"`
	Coordinates [][2]jsjson.Num `json:"coordinates"`
}

// FleetRouteGeoDTO is RouteGeo (A:lib/fleet-setting.ts:77). Edges is the list as it was saved (a stored route: the key
// order of jsonb, `dir` before `edge`) or as the road graph gave it (`edge` before `dir`).
type FleetRouteGeoDTO struct {
	Edges    FleetJSON        `json:"edges"`
	NodeIDs  []string         `json:"nodeIds"`
	LengthM  jsjson.Num       `json:"lengthM"`
	Geometry FleetGeometryDTO `json:"geometry"`
}

// FleetBaseDTO is FleetCycleBase of the plan.
type FleetBaseDTO struct {
	Passes          jsjson.Num `json:"passes"`
	LoadMin         jsjson.Num `json:"loadMin"`
	HaulLoadedMin   jsjson.Num `json:"haulLoadedMin"`
	DumpMin         jsjson.Num `json:"dumpMin"`
	ReturnEmptyMin  jsjson.Num `json:"returnEmptyMin"`
	CycleMinNoQueue jsjson.Num `json:"cycleMinNoQueue"`
	HaulKm          jsjson.Num `json:"haulKm"`
}

// FleetPlanFiguresDTO is FleetPlanFigures.
type FleetPlanFiguresDTO struct {
	Trucks                 jsjson.Num  `json:"trucks"`
	MF                     jsjson.Num  `json:"mf"`
	ProductivityPerHour    jsjson.Num  `json:"productivityPerHour"`
	PerShiftEst            jsjson.Num  `json:"perShiftEst"`
	RitasePerTruckPerShift jsjson.Num  `json:"ritasePerTruckPerShift"`
	QueueMin               jsjson.Num  `json:"queueMin"`
	HangMin                jsjson.Num  `json:"hangMin"`
	FuelRatioEst           *jsjson.Num `json:"fuelRatioEst"`
}

// FleetPreviewDTO is FleetPreview (A:lib/fleet-setting.ts:84).
type FleetPreviewDTO struct {
	RouteChanged bool                `json:"routeChanged"`
	Haul         FleetRouteGeoDTO    `json:"haul"`
	Ret          FleetRouteGeoDTO    `json:"ret"`
	Base         FleetBaseDTO        `json:"base"`
	Plan         FleetPlanFiguresDTO `json:"plan"`
	TruckModel   string              `json:"truckModel"`
	MixedModels  bool                `json:"mixedModels"`
}

// FleetOrderRefDTO is `{ id, unitId }` of an order given to a truck.
type FleetOrderRefDTO struct {
	ID     int64  `json:"id"`
	UnitID string `json:"unitId"`
}

// FleetSkippedDTO is a truck that got no order, with the reason.
type FleetSkippedDTO struct {
	UnitID string `json:"unitId"`
	Reason string `json:"reason"`
}

// FleetSaveResultDTO is FleetSaveResult (A:lib/fleet-setting.ts:94): `{ id, orders, skipped }`.
type FleetSaveResultDTO struct {
	ID      string             `json:"id"`
	Orders  []FleetOrderRefDTO `json:"orders"`
	Skipped []FleetSkippedDTO  `json:"skipped"`
}

// FleetIDDTO is `{ id }`, the answer of a delete.
type FleetIDDTO struct {
	ID string `json:"id"`
}

// FleetPlainDTO is FleetRow of M:site/site.repository.ts: a row of GET /api/fleets.
type FleetPlainDTO struct {
	ID             string  `json:"id"`
	Name           string  `json:"name"`
	LoaderUnitID   string  `json:"loaderUnitId"`
	MaterialCode   string  `json:"materialCode"`
	MaterialName   string  `json:"materialName"`
	MaterialUnit   string  `json:"materialUnit"`
	IsActive       bool    `json:"isActive"`
	LoadGeofenceID *string `json:"loadGeofenceId"`
	DumpGeofenceID *string `json:"dumpGeofenceId"`
	DumpName       *string `json:"dumpName"`
	HaulRouteID    *string `json:"haulRouteId"`
	ReturnRouteID  *string `json:"returnRouteId"`
}

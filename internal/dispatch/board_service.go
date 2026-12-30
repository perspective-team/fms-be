package dispatch

// The reads of the Dispatch screen (old board() and previewMove() of M:dispatch/dispatch.service.ts).

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/geo"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/mining"
	"github.com/perspective-team/fms-be/internal/settings"
	"github.com/perspective-team/fms-be/internal/siteclock"
	"github.com/perspective-team/fms-be/internal/sitestate"
)

// recentOrderWindow is how far back the board lists finished orders (old `2 * 3_600_000`).
const recentOrderWindow = 2 * time.Hour

// DispatchJSON is a stored jsonb value (fleet calibration, suggestion figures) sent as it is: the encoder only compacts
// it, which equals the old JSON.parse and JSON.stringify of the same text (same decision as OrderTarget).
type DispatchJSON struct{ raw []byte }

// MarshalJSON writes the stored value, null when the column was NULL.
func (j DispatchJSON) MarshalJSON() ([]byte, error) {
	if len(j.raw) == 0 {
		return []byte("null"), nil
	}
	return j.raw, nil
}

// BoardFleetDTO is a fleet of the board: the old FleetBoardRow with `pitName` (field order of the query, then pitName).
type BoardFleetDTO struct {
	ID             string       `json:"id"`
	Name           string       `json:"name"`
	MaterialCode   string       `json:"materialCode"`
	MaterialName   string       `json:"materialName"`
	MaterialUnit   string       `json:"materialUnit"`
	IsActive       bool         `json:"isActive"`
	LoadGeofenceID string       `json:"loadGeofenceId"`
	LoadName       string       `json:"loadName"`
	DumpName       *string      `json:"dumpName"`
	HaulKm         *jsjson.Num  `json:"haulKm"`
	Calibration    DispatchJSON `json:"calibration"`
	LoadLon        *jsjson.Num  `json:"loadLon"`
	LoadLat        *jsjson.Num  `json:"loadLat"`
	PitName        *string      `json:"pitName"`
}

// BoardSessionDTO is the open tablet session of a truck (the Ready / Not accepted badge).
type BoardSessionDTO struct {
	OperatorName string      `json:"operatorName"`
	LoginAt      jsjson.Time `json:"loginAt"`
	Acknowledged bool        `json:"acknowledged"`
}

// BoardTruckDTO is a dump truck of the board: the old TruckRow with `session` (null for a truck run by the simulator).
type BoardTruckDTO struct {
	ID        string           `json:"id"`
	ModelID   string           `json:"modelId"`
	FleetID   *string          `json:"fleetId"`
	CrewAName *string          `json:"crewAName"`
	CrewBName *string          `json:"crewBName"`
	Session   *BoardSessionDTO `json:"session"`
}

// SuggestionDTO is a rebalance suggestion (old SuggestionRow).
type SuggestionDTO struct {
	ID          int64        `json:"id"`
	CreatedAt   jsjson.Time  `json:"createdAt"`
	FromFleetID *string      `json:"fromFleetId"`
	ToFleetID   *string      `json:"toFleetId"`
	UnitIDs     []string     `json:"unitIds"`
	Reason      string       `json:"reason"`
	Expected    DispatchJSON `json:"expected"`
	Status      string       `json:"status"`
}

// MoveDTO is an open order that moves a truck to a fleet (old FleetMove).
type MoveDTO struct {
	UnitID  string  `json:"unitId"`
	FleetID *string `json:"fleetId"`
}

// MoveDTOs is the list for an answer; never nil.
func MoveDTOs(moves []mining.FleetMove) []MoveDTO {
	out := make([]MoveDTO, len(moves))
	for i, m := range moves {
		out[i] = MoveDTO(m)
	}
	return out
}

// BoardDTO is the Dispatch board: `{ now, fleets, trucks, orders, moves, suggestions, maxTrucks }`.
type BoardDTO struct {
	Now         jsjson.Time     `json:"now"`
	Fleets      []BoardFleetDTO `json:"fleets"`
	Trucks      []BoardTruckDTO `json:"trucks"`
	Orders      []OrderDTO      `json:"orders"`
	Moves       []MoveDTO       `json:"moves" doc:"Fleet moves that are ordered but not in force; they count for the limit."`
	Suggestions []SuggestionDTO `json:"suggestions"`
	MaxTrucks   int             `json:"maxTrucks" doc:"The most haulers one fleet of this site may have."`
}

// Board is the whole Dispatch screen in one read (old board()): the fleets with the pit of their loading area, the dump
// trucks with the badge of their tablet session, the newest open order of every truck and the orders finished in the
// last two hours, the fleet moves not in force yet, the open suggestions and the fleet limit. The reads run one after
// another, not parallel like the old Promise.all.
func (s *APIService) Board(ctx context.Context) (BoardDTO, error) {
	now := siteclock.Now(ctx, s.rdb)
	fleets, err := boardFleets(ctx, s.db)
	if err != nil {
		return BoardDTO{}, err
	}
	trucks, err := boardTrucks(ctx, s.db)
	if err != nil {
		return BoardDTO{}, err
	}
	orders, err := recentOrders(ctx, s.db, now.Add(-recentOrderWindow))
	if err != nil {
		return BoardDTO{}, err
	}
	moves, err := OpenMoves(ctx, s.db)
	if err != nil {
		return BoardDTO{}, err
	}
	maxTrucks, err := settings.FleetLimit(ctx, s.db)
	if err != nil {
		return BoardDTO{}, err
	}
	open, err := suggestions(ctx, s.db, []string{"open"})
	if err != nil {
		return BoardDTO{}, err
	}
	sessions, err := openTruckSessions(ctx, s.db)
	if err != nil {
		return BoardDTO{}, err
	}
	profile := sitestate.From(ctx).Profile
	if profile == "" {
		profile = sitestate.DefaultProfile
	}
	pits, err := s.pits.pitsOf(profile)
	if err != nil {
		return BoardDTO{}, err
	}
	out := BoardDTO{
		Now: jsjson.Time(now), Fleets: make([]BoardFleetDTO, len(fleets)), Trucks: make([]BoardTruckDTO, len(trucks)),
		Orders: orders, Moves: MoveDTOs(moves), Suggestions: make([]SuggestionDTO, len(open)), MaxTrucks: maxTrucks,
	}
	for i, f := range fleets {
		out.Fleets[i] = fleetDTO(f, pits)
	}
	// open tablet session (Ready / Not accepted badge); a truck run by the simulator has none
	bySession := make(map[string]truckSession, len(sessions))
	for _, ss := range sessions {
		bySession[ss.UnitID] = ss
	}
	for i, t := range trucks {
		out.Trucks[i] = BoardTruckDTO{ID: t.ID, ModelID: t.ModelID, FleetID: t.FleetID, CrewAName: t.CrewAName, CrewBName: t.CrewBName}
		if ss, ok := bySession[t.ID]; ok {
			out.Trucks[i].Session = &BoardSessionDTO{
				OperatorName: ss.OperatorName, LoginAt: jsjson.Time(ss.LoginAt),
				Acknowledged: mining.AssignmentAcknowledged(ss.AcknowledgedAt, ss.LoginAt),
			}
		}
	}
	for i, r := range open {
		out.Suggestions[i] = suggestionDTO(r)
	}
	return out, nil
}

func suggestionDTO(r suggestionRow) SuggestionDTO {
	unitIDs := r.UnitIds
	if unitIDs == nil {
		unitIDs = []string{}
	}
	return SuggestionDTO{
		ID: r.ID, CreatedAt: jsjson.Time(r.CreatedAt), FromFleetID: r.FromFleetID, ToFleetID: r.ToFleetID,
		UnitIDs: unitIDs, Reason: r.Reason, Expected: DispatchJSON{r.Expected}, Status: r.Status,
	}
}

func fleetDTO(f fleetBoardRow, pits []geo.PitArea) BoardFleetDTO {
	d := BoardFleetDTO{
		ID: f.ID, Name: f.Name, MaterialCode: f.MaterialCode, MaterialName: f.MaterialName, MaterialUnit: f.MaterialUnit,
		IsActive: f.IsActive, LoadGeofenceID: f.LoadGeofenceID, LoadName: f.LoadName,
		DumpName: f.DumpName, HaulKm: numPtr(f.HaulKm), Calibration: DispatchJSON{f.Calibration},
		LoadLon: numPtr(f.LoadLon), LoadLat: numPtr(f.LoadLat),
	}
	if f.LoadLon != nil && f.LoadLat != nil {
		if name, ok := geo.PitAt(*f.LoadLon, *f.LoadLat, pits); ok {
			d.PitName = &name
		}
	}
	return d
}

// FleetFiguresDTO is mf, prodPerHour, queueMin and hangMin of a fleet (old FleetFigures).
type FleetFiguresDTO struct {
	MF          jsjson.Num `json:"mf"`
	ProdPerHour jsjson.Num `json:"prodPerHour"`
	QueueMin    jsjson.Num `json:"queueMin"`
	HangMin     jsjson.Num `json:"hangMin"`
}

// PreviewFleetDTO is one fleet of a move preview: its figures now and after the move.
type PreviewFleetDTO struct {
	FleetID string          `json:"fleetId"`
	Before  FleetFiguresDTO `json:"before"`
	After   FleetFiguresDTO `json:"after"`
}

// PreviewDTO is the estimated effect of moving a truck: `{ unitId, from, to }`, a side is null without a fleet.
type PreviewDTO struct {
	UnitID string           `json:"unitId"`
	From   *PreviewFleetDTO `json:"from"`
	To     *PreviewFleetDTO `json:"to"`
}

func figuresDTO(f mining.FleetFigures) FleetFiguresDTO {
	return FleetFiguresDTO{
		MF: jsjson.Num(f.MF), ProdPerHour: jsjson.Num(f.ProdPerHour), QueueMin: jsjson.Num(f.QueueMin), HangMin: jsjson.Num(f.HangMin),
	}
}

// jsNumber is JS `Number(x)` of a calibration value read as `c.key`: a missing key is NaN, null is 0, a string is
// parsed, anything else NaN.
func jsNumber(raw json.RawMessage, present bool) float64 {
	if !present {
		return math.NaN()
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return math.NaN()
	}
	switch x := v.(type) {
	case nil:
		return 0
	case float64:
		return x
	case bool:
		if x {
			return 1
		}
		return 0
	case string:
		t := strings.TrimSpace(x)
		if t == "" {
			return 0
		}
		n, err := strconv.ParseFloat(t, 64)
		if err != nil {
			return math.NaN()
		}
		return n
	}
	return math.NaN()
}

// PreviewMove is the estimated effect of moving a truck to another fleet (or out of its fleet): the planning figures of
// the fleet calibration before and after, for the fleet the truck leaves and the one it joins (old previewMove).
func (s *APIService) PreviewMove(ctx context.Context, unitID string, toFleetID *string) (PreviewDTO, error) {
	fleets, err := boardFleets(ctx, s.db)
	if err != nil {
		return PreviewDTO{}, err
	}
	trucks, err := boardTrucks(ctx, s.db)
	if err != nil {
		return PreviewDTO{}, err
	}
	payloads, err := modelPayloads(ctx, s.db)
	if err != nil {
		return PreviewDTO{}, err
	}
	var truck *truckRow
	count := map[string]int{}
	for i, t := range trucks {
		if t.ID == unitID {
			truck = &trucks[i]
		}
		if t.FleetID != nil {
			count[*t.FleetID]++
		}
	}
	if truck == nil {
		return PreviewDTO{}, apperr.NotFound(ctx, i18n.Tr(ctx, "Truk {0}", unitID))
	}
	side := func(id *string, delta float64) (*PreviewFleetDTO, error) {
		return previewSide(ctx, fleets, payloads, *truck, count, id, delta)
	}
	from, err := side(truck.FleetID, -1)
	if err != nil {
		return PreviewDTO{}, err
	}
	to, err := side(toFleetID, +1)
	if err != nil {
		return PreviewDTO{}, err
	}
	return PreviewDTO{UnitID: unitID, From: from, To: to}, nil
}

// previewSide is the figures of one fleet of the preview before and after delta trucks join it; nil without a fleet
// (old `fig`). count is the number of trucks per fleet.
func previewSide(ctx context.Context, fleets []fleetBoardRow, payloads []mining.PayloadRow, truck truckRow, count map[string]int, id *string, delta float64) (*PreviewFleetDTO, error) {
	if id == nil {
		return nil, nil //nolint:nilnil // no fleet on this side (old null)
	}
	for _, fl := range fleets {
		if fl.ID != *id {
			continue
		}
		var cal map[string]json.RawMessage
		if len(fl.Calibration) > 0 {
			if err := json.Unmarshal(fl.Calibration, &cal); err != nil {
				return nil, fmt.Errorf("dispatch: calibration of %s: %w", fl.ID, err)
			}
		}
		loadMin, hasLoad := cal["load_min"]
		cycle, hasCycle := cal["cycle_time_min_no_queue"]
		p := mining.NominalPayloadFor(payloads, truck.ModelID, fl.MaterialCode)
		if p.Source != mining.PayloadExact {
			slog.WarnContext(ctx, "payload model + material belum diisi",
				"modelId", truck.ModelID, "materialCode", fl.MaterialCode, "source", string(p.Source))
		}
		params := mining.FleetLoadParams{
			Trucks: float64(count[fl.ID]), LoadMin: jsNumber(loadMin, hasLoad), CycleMinNoQueue: jsNumber(cycle, hasCycle),
			Payload: p.Payload,
		}
		before := mining.Figures(params)
		params.Trucks = float64(count[fl.ID]) + delta
		return &PreviewFleetDTO{FleetID: fl.ID, Before: figuresDTO(before), After: figuresDTO(mining.Figures(params))}, nil
	}
	return nil, nil //nolint:nilnil // no such fleet (old null)
}

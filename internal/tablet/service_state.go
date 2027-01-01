package tablet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/breakdown"
	"github.com/perspective-team/fms-be/internal/chat"
	"github.com/perspective-team/fms-be/internal/dispatch"
	"github.com/perspective-team/fms-be/internal/geo"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/master"
	"github.com/perspective-team/fms-be/internal/opsession"
	"github.com/perspective-team/fms-be/internal/road"
	"github.com/perspective-team/fms-be/internal/shift"
	"github.com/perspective-team/fms-be/internal/siteclock"
	"github.com/perspective-team/fms-be/internal/siteconfig"
)

const (
	// delayCodeWindow: the "most used" order of the event sheet counts the unit's last 7 days (decision 11 Nov).
	delayCodeWindow = 7 * 24 * time.Hour
	// Chat limits of state(): the unit's last 50 messages, the last 5 of each broadcast conversation and of their merge.
	unitMessages   = 50
	lastBroadcasts = 5
	// defaultTheme is used when site.json has no tablet_theme for the shift.
	defaultTheme = "dark"
	// operatorToDispatcher is the quick message kind the tablet shows.
	operatorToDispatcher = "operator_to_dispatcher"
)

// P2hTemplate is a P2H form with its items (DB:p2h.ts P2hTemplate); Notes, DangerCodes and Items are the stored JSON.
type P2hTemplate struct {
	ID          string
	DocNo       *string
	Revision    *string
	Title       string
	UnitClasses []string
	Notes       json.RawMessage
	DangerCodes json.RawMessage
	Items       json.RawMessage
}

// State is everything the tablet screen needs in one call (old state(), tablet.service.ts:709). The handler turns it
// into the response literal.
type State struct {
	SessionID   int64
	Now, EndsAt time.Time
	Shift       shift.Info
	Theme       string
	TimeZone    string       // zone of the site (IANA)
	Session     *SessionInfo // nil when the row is gone
	UnitKind    string
	Context     TabletContext
	// HaulSteps and RetSteps are the guidance of the fleet routes (only with a fleet).
	HaulSteps, RetSteps []geo.RouteStep
	Live                *UnitLive
	Ritase              opsession.Ritase
	// RitaseShift is the shift Ritase counts: the running one, or the next one after an early login.
	RitaseShift      shift.Info
	DelayCodes       []DelayCode
	QuickMessages    []master.QuickMessage
	Categories       []master.Category
	Messages         []chat.MessageDTO
	Broadcasts       []chat.MessageDTO
	Breakdown        *breakdown.BreakdownDTO
	ChatBlockOverKmh float64
	Orders           []dispatch.OrderDTO
	OrderRoute       *ActiveOrderRouteRow
	OrderSteps       []geo.RouteStep
	Assignment       dispatch.TabletAssignment
	P2H              P2HInfo
	Template         *P2hTemplate // only while the P2H is not done
	FitCheckDone     bool
	Loaders          *jsjson.Object[*string]
}

// State is old state(t). The old Promise.all failed as a whole on any error, so every read error is the 500; only the
// route guidance swallows its errors (stepsFor gives []).
func (s *Service) State(ctx context.Context, cal shift.Calendar, profile string, t auth.TabletSession) (*State, error) {
	cfg, err := siteconfig.Load(profile)
	if err != nil {
		return nil, fmt.Errorf("tablet: state: %w", err)
	}
	now := siteclock.Now(ctx, s.rdb)
	st := &State{SessionID: t.SessionID, Now: now, Shift: cal.At(now), Theme: defaultTheme, TimeZone: cal.Loc.String(), ChatBlockOverKmh: cfg.Rules.Chat.BlockFreeTextOverKmh}
	if i := slices.IndexFunc(cfg.Shifts, func(c siteconfig.Shift) bool { return c.Code == string(st.Shift.Code) }); i >= 0 &&
		cfg.Shifts[i].TabletTheme != nil {
		st.Theme = *cfg.Shifts[i].TabletTheme
	}
	r := stateReads{Service: s}
	openBd, err := r.firstReads(ctx, st, t)
	if err != nil {
		return nil, err
	}
	if err := r.derived(ctx, st, cal, t); err != nil {
		return nil, err
	}
	if err := r.rest(ctx, st, t, openBd); err != nil {
		return nil, err
	}
	return st, nil
}

// stateReads are the reads of state(), split in the old order: the Promise.all, what is derived from it, the rest.
type stateReads struct {
	*Service
}

// firstReads are the reads of the old Promise.all, run here one after another (each is a short indexed query); it
// returns the id of the open breakdown.
func (s stateReads) firstReads(ctx context.Context, st *State, t auth.TabletSession) (openBd *int64, err error) {
	now := st.Now
	if st.Context, err = tabletContext(ctx, s.pool, t.UnitID, t.OperatorID); err != nil {
		return nil, err
	}
	if st.Live, err = s.Live(ctx, t.UnitID); err != nil {
		return nil, err
	}
	if st.DelayCodes, err = delayCodesForTablet(ctx, s.pool, t.UnitID, now.Add(-delayCodeWindow), now); err != nil {
		return nil, err
	}
	if st.Messages, err = s.flow.chat.ListMessages(ctx, "unit:"+t.UnitID, unitMessages); err != nil {
		return nil, err
	}
	if st.Broadcasts, err = s.flow.chat.ListMessages(ctx, "broadcast:all", lastBroadcasts); err != nil {
		return nil, err
	}
	if openBd, err = s.openBreakdown(ctx, t.UnitID); err != nil {
		return nil, err
	}
	if st.Orders, err = s.flow.dispatch.OpenOrdersForUnit(ctx, t.UnitID); err != nil {
		return nil, err
	}
	if st.OrderRoute, err = activeOrderRoute(ctx, s.pool, t.UnitID, now); err != nil {
		return nil, err
	}
	if st.P2H, err = p2hInfo(ctx, s.pool, t.SessionID, t.UnitID); err != nil {
		return nil, err
	}
	if st.Session, err = sessionInfo(ctx, s.pool, t.SessionID); err != nil {
		return nil, err
	}
	if st.UnitKind, err = opsession.UnitKind(ctx, s.pool, t.UnitID); err != nil {
		return nil, err
	}
	if st.Assignment, err = dispatch.AssignmentFor(ctx, s.pool, t.UnitID); err != nil {
		return nil, err
	}
	return openBd, nil
}

// derived is the operator's ritase, the session's shift end, the route guidance and the merged broadcasts.
func (s stateReads) derived(ctx context.Context, st *State, cal shift.Calendar, t auth.TabletSession) error {
	st.EndsAt, st.RitaseShift = st.Shift.End, st.Shift
	if st.Session != nil {
		date, code := string(st.Session.ShiftDate), shift.Code(st.Session.ShiftCode)
		sh, err := cal.ByDate(date, code)
		if err != nil {
			return fmt.Errorf("tablet: state: shift of session %d: %w", t.SessionID, err)
		}
		st.EndsAt = sh.End
		if st.RitaseShift, err = cal.TabletShift(date, code, st.Now); err != nil {
			return fmt.Errorf("tablet: state: shift of session %d: %w", t.SessionID, err)
		}
	}
	var err error
	if st.Ritase, err = opsession.TabletRitase(ctx, s.pool, &t.OperatorID, t.UnitID, st.RitaseShift.ShiftDate, st.RitaseShift.Code); err != nil {
		return err
	}
	if f := st.Context.Fleet; f != nil {
		st.HaulSteps = s.stepsFor(ctx, f.HaulEdges, f.HaulFrom)
		st.RetSteps = s.stepsFor(ctx, f.RetEdges, f.RetFrom)
		if err := s.overrideDump(ctx, st, f); err != nil {
			return err
		}
	}
	if st.OrderRoute != nil {
		st.OrderSteps = s.stepsFor(ctx, st.OrderRoute.Edges, st.OrderRoute.FromNode)
	}
	if f := st.Context.Fleet; f != nil {
		fleet, err := s.flow.chat.ListMessages(ctx, "broadcast:"+f.ID, lastBroadcasts)
		if err != nil {
			return err
		}
		st.Broadcasts = append(st.Broadcasts, fleet...)
	}
	// stable like Array#sort; ISO strings of one format compare like localeCompare
	slices.SortStableFunc(st.Broadcasts, func(a, b chat.MessageDTO) int {
		return strings.Compare(jsjson.ISO(time.Time(a.CreatedAt)), jsjson.ISO(time.Time(b.CreatedAt)))
	})
	st.Broadcasts = st.Broadcasts[max(0, len(st.Broadcasts)-lastBroadcasts):]
	return nil
}

// rest is what the old literal awaited after the Promise.all.
func (s stateReads) rest(ctx context.Context, st *State, t auth.TabletSession, openBd *int64) error {
	quick, err := s.flow.master.QuickMessagesByKind(ctx)
	if err != nil {
		return err
	}
	st.QuickMessages, _ = quick.Get(operatorToDispatcher)
	st.Categories = master.BreakdownCategories()
	if openBd != nil {
		b, err := s.breakdowns.Get(ctx, *openBd)
		switch {
		case err == nil:
			st.Breakdown = &b
		case !errors.Is(err, breakdown.ErrNotFound): // gone in between: old getBreakdown gave null
			return err
		}
	}
	if !st.P2H.Done {
		if st.Template, err = stateP2hTemplate(ctx, s.pool, t.UnitID); err != nil {
			return err
		}
	}
	if st.FitCheckDone, err = fitCheckDone(ctx, s.pool, t.SessionID); err != nil {
		return err
	}
	st.Loaders, err = s.flow.dispatch.FleetLoaders(ctx)
	return err
}

// stepsFor is the guidance of a stored route; no route, a graph that fails to load or edges that are gone give []
// (the tablet shows no guidance card).
func (s *Service) stepsFor(ctx context.Context, edgesJSON json.RawMessage, fromNode *string) []geo.RouteStep {
	var edges []geo.EdgeRef
	if fromNode == nil || *fromNode == "" || json.Unmarshal(edgesJSON, &edges) != nil || len(edges) == 0 {
		return []geo.RouteStep{}
	}
	return s.stepsAlong(ctx, edges, *fromNode)
}

func (s *Service) stepsAlong(ctx context.Context, edges []geo.EdgeRef, fromNode string) []geo.RouteStep {
	if len(edges) == 0 || fromNode == "" {
		return []geo.RouteStep{}
	}
	g, err := s.roads.Get(ctx)
	if err != nil {
		slog.WarnContext(ctx, "graf jalan gagal dimuat untuk arahan tablet", "err", err)
		return []geo.RouteStep{}
	}
	return geo.RouteManeuvers(g, edges, fromNode)
}

// lineString is `{ type: 'LineString', coordinates }` (tablet.service.ts:758).
type lineString struct {
	Type        string       `json:"type"`
	Coordinates [][2]float64 `json:"coordinates"`
}

// overrideDump is the truck's own dump area (Assign, tablet.service.ts:750-764): with an override node and a haul
// start, the haul and return lines and their guidance become the shortest road path to that area and back, and
// dumpName its name. A graph that fails to load or a missing path in either direction leaves the fleet as it is.
func (s *Service) overrideDump(ctx context.Context, st *State, f *ContextFleet) error {
	if f.OverrideDumpNode == nil || *f.OverrideDumpNode == "" || f.HaulFrom == nil || *f.HaulFrom == "" {
		return nil
	}
	from, node := *f.HaulFrom, *f.OverrideDumpNode
	g, err := s.roads.Get(ctx)
	if err != nil {
		return nil //nolint:nilerr // old roadGraph().catch(() => null)
	}
	haul, okH := road.RouteBetween(g, from, node)
	ret, okR := road.RouteBetween(g, node, from)
	if !okH || !okR {
		return nil
	}
	haulJSON, err := jsjson.Marshal(lineString{Type: "LineString", Coordinates: haul.Coordinates})
	if err != nil {
		return fmt.Errorf("tablet: state: haul line: %w", err)
	}
	retJSON, err := jsjson.Marshal(lineString{Type: "LineString", Coordinates: ret.Coordinates})
	if err != nil {
		return fmt.Errorf("tablet: state: return line: %w", err)
	}
	f.DumpName, f.Haul, f.Ret = f.OverrideDumpName, haulJSON, retJSON
	st.HaulSteps = s.stepsAlong(ctx, haul.Edges, from)
	st.RetSteps = s.stepsAlong(ctx, ret.Edges, node)
	return nil
}

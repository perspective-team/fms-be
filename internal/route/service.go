package route

// The custom route editor (M:routes/routes.service.ts): list, preview and save a route over the road graph, delete a
// route nobody used, and send a route to units or a fleet as follow_route orders. Writes run in one transaction; the
// browsers are told after the commit. The old service never reset the road graph (a route is not part of it), so
// neither does this one: there is no TestEditResetsRoadGraph for the routes.

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/geo"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/jsmath"
	"github.com/perspective-team/fms-be/internal/platform/redisx"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/road"
)

const (
	txTimeout = 10 * time.Second
	// announceLimit is how long a save waits for the browser notice (afterCommit, 1 s): the data is saved already.
	announceLimit = time.Second

	kindCustom   = "custom"
	auditCreate  = "route_create"
	auditDelete  = "route_delete"
	uiSiteChange = "site_changed"
	siteKind     = "route"
)

// Numbers of the estimate and of the roundings of compute.
const (
	// etaSpeedShare: the trip time counts 70% of the speed limit of each segment (a loaded truck rarely runs at the limit).
	etaSpeedShare = 0.7
	etaMinKmh     = 5.0
	kmhToMs       = 3.6
	secondsInMin  = 60.0
	etaScale      = 10 // etaMin is rounded to 0.1 min
	lonLatScale   = 1e7
)

// OrderFunc gives one unit a follow_route order for the route (old createOrder({ unitId, kind: 'follow_route', routeId,
// note }, actor)). cmd/api wires it to dispatch.APIService.CreateOrder; it is a function because dispatch imports this
// package. An *apperr.Error it returns (other than a validation one) skips the unit.
type OrderFunc func(ctx context.Context, unitID, routeID string, note *string, actor string) error

// Service is routes.service.ts.
type Service struct {
	pool  *pgxpool.Pool
	rdb   redis.Cmdable
	roads *road.GraphCache
	order OrderFunc
}

// NewService returns the service on the pool, Redis (the browser notice), the process road graph cache and the order
// function of the dispatch service.
func NewService(pool *pgxpool.Pool, rdb redis.Cmdable, roads *road.GraphCache, order OrderFunc) *Service {
	return &Service{pool: pool, rdb: rdb, roads: roads, order: order}
}

// etaMin is the trip time estimate in minutes: every segment at 70% of its speed limit, at least 5 km/h.
func etaMin(p geo.Path) float64 {
	s := 0.0
	for i, seg := range p.Segs {
		length := p.Cum[i+1] - p.Cum[i]
		kmh := math.Max(etaMinKmh, seg.SpeedLimitKmh*etaSpeedShare)
		s += length / (kmh / kmhToMs)
	}
	return s / secondsInMin
}

// computed is the route over the road graph (the old compute()): the answer of the preview and what is saved.
type computed struct {
	edges   []geo.EdgeRef
	nodeIDs []string
	lengthM float64
	etaMin  float64
	coords  [][2]float64
}

func (c computed) dto() RoutePreviewDTO {
	edges := make([]RouteEdgeDTO, len(c.edges))
	for i, e := range c.edges {
		edges[i] = RouteEdgeDTO{Edge: e.Edge, Dir: string(e.Dir)}
	}
	coords := make([][2]jsjson.Num, len(c.coords))
	for i, p := range c.coords {
		coords[i] = [2]jsjson.Num{jsjson.Num(p[0]), jsjson.Num(p[1])}
	}
	return RoutePreviewDTO{
		Edges: edges, NodeIDs: c.nodeIDs, LengthM: jsjson.Num(c.lengthM), EtaMin: jsjson.Num(c.etaMin),
		Geometry: RouteGeometryDTO{Type: geoJSONLineString, Coordinates: coords},
	}
}

// compute finds the route from, through the waypoints, to to: 400 for a point that is not on the road network (the
// first one in the order from, via, to), 422 NO_ROUTE when a leg is not connected.
func (s *Service) compute(ctx context.Context, st Stops) (computed, error) {
	g, err := s.roads.Get(ctx)
	if err != nil {
		return computed{}, err
	}
	all := make([]string, 0, len(st.Via)+2) //nolint:mnd // from and to
	all = append(all, st.From)
	all = append(all, st.Via...)
	all = append(all, st.To)
	for _, id := range all {
		if _, _, ok := g.Node(id); !ok {
			return computed{}, apperr.BadRequest(i18n.Tr(ctx, "Titik {0} tidak ada di jaringan jalan. Pilih titik di peta.", id))
		}
	}
	p, ok := g.RouteVia(all)
	if !ok {
		return computed{}, apperr.New(apperr.CodeNoRoute,
			i18n.Tr(ctx, "Tidak ada jalan yang menghubungkan titik-titik ini. Ganti waypoint atau tujuan."), nil)
	}
	coords := make([][2]float64, len(p.Pts))
	for i, xy := range p.Pts {
		ll := g.Proj.ToLonLat(xy.X, xy.Y)
		coords[i] = [2]float64{
			jsmath.Round(float64(ll[0]*lonLatScale)) / lonLatScale,
			jsmath.Round(float64(ll[1]*lonLatScale)) / lonLatScale,
		}
	}
	return computed{
		edges:   p.Edges,
		nodeIDs: g.NodeSequence(p.Edges, st.From),
		lengthM: jsmath.Round(p.LengthM),
		etaMin:  jsmath.Round(float64(etaMin(p)*etaScale)) / etaScale,
		coords:  coords,
	}, nil
}

// List is list(): the routes with their line and whether a fleet or an order uses them.
func (s *Service) List(ctx context.Context) ([]RouteDTO, error) {
	rows, err := list(ctx, s.pool)
	if err != nil {
		return nil, err
	}
	out := make([]RouteDTO, len(rows))
	for i, r := range rows {
		nodeIDs := r.NodeIds
		if nodeIDs == nil {
			nodeIDs = []string{}
		}
		var length *jsjson.Num
		if r.LengthM != nil {
			n := jsjson.Num(*r.LengthM)
			length = &n
		}
		out[i] = RouteDTO{
			ID: r.ID, Name: r.Name, Kind: r.Kind, FleetID: r.FleetID, FromNode: r.FromNode, ToNode: r.ToNode, NodeIDs: nodeIDs,
			Edges: RouteJSON{r.Edges}, Waypoints: RouteJSON{r.Waypoints}, LengthM: length, Geometry: RouteJSON{r.Geometry},
			CreatedAt: jsjson.Time(r.CreatedAt), Used: r.Used,
		}
	}
	return out, nil
}

// Preview is preview(): the route without saving it.
func (s *Service) Preview(ctx context.Context, st Stops) (RoutePreviewDTO, error) {
	c, err := s.compute(ctx, st)
	if err != nil {
		return RoutePreviewDTO{}, err
	}
	return c.dto(), nil
}

// siteChanged is the data of the UI event `site_changed` (S:ui-events.ts).
type siteChanged struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

// announce runs after the commit: the browsers fetch the routes again (ui:events site_changed, kind route). It waits at
// most announceLimit; a failure is only logged (the data is saved, a retry would double it: old afterCommit).
func (s *Service) announce(ctx context.Context, id string) {
	_, err := redisx.Race(ctx, announceLimit, func(ctx context.Context) (struct{}, error) {
		ev := realtime.Event{Type: uiSiteChange, Data: siteChanged{Kind: siteKind, ID: id}}
		return struct{}{}, realtime.Publish(ctx, s.rdb, ev, "")
	})
	if err != nil {
		slog.WarnContext(ctx, "route saved, notice to the browsers failed", "route", id, "err", err)
	}
}

// tx runs fn in one transaction bounded by txTimeout (the old db().begin).
func (s *Service) tx(ctx context.Context, fn func(ctx context.Context, tx pgx.Tx) error) error {
	ctx, cancel := context.WithTimeout(ctx, txTimeout)
	defer cancel()
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error { return fn(ctx, tx) })
}

// createAudit is the data of the audit row `route_create`: `{ name, ...stops }`.
type createAudit struct {
	Name string   `json:"name"`
	From string   `json:"from"`
	To   string   `json:"to"`
	Via  []string `json:"via"`
}

// Create is create(): the route is computed first (400 or 422 before anything is written), then saved with the next
// R-C number and an audit row in one transaction.
func (s *Service) Create(ctx context.Context, in CreateInput, actor string) (RouteCreatedDTO, error) {
	c, err := s.compute(ctx, in.Stops)
	if err != nil {
		return RouteCreatedDTO{}, err
	}
	var id string
	err = s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		if id, err = nextID(ctx, tx); err != nil {
			return err
		}
		err = insert(ctx, tx, newRoute{
			ID: id, Name: in.Name, From: in.Stops.From, To: in.Stops.To, NodeIDs: c.nodeIDs, Edges: c.edges, Via: in.Stops.Via,
			LengthM: c.lengthM, Coordinates: c.coords, Actor: actor,
		})
		if err != nil {
			return err
		}
		return audit(ctx, tx, actor, auditCreate, id, createAudit{Name: in.Name, From: in.Stops.From, To: in.Stops.To, Via: in.Stops.Via})
	})
	if err != nil {
		return RouteCreatedDTO{}, err
	}
	s.announce(ctx, id)
	return RouteCreatedDTO{ID: id, RoutePreviewDTO: c.dto()}, nil
}

// Remove is remove(): 404 for an unknown route, 409 for a built-in fleet route and for a route a fleet or an order
// used (it stays as history).
func (s *Service) Remove(ctx context.Context, id, actor string) (string, error) {
	err := s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		cur, err := FindOne(ctx, tx, id)
		if err != nil {
			return err
		}
		if cur == nil {
			return apperr.NotFound(ctx, i18n.Tr(ctx, "Rute"))
		}
		if cur.Kind != kindCustom {
			return apperr.Conflict(i18n.Tr(ctx, "Rute bawaan fleet tidak bisa dihapus."))
		}
		used, err := isUsed(ctx, tx, id)
		if err != nil {
			return err
		}
		if used {
			return apperr.Conflict(i18n.Tr(ctx, "Rute ini sudah pernah dikirim ke unit, jadi disimpan sebagai riwayat."))
		}
		if err := remove(ctx, tx, id); err != nil {
			return err
		}
		return audit(ctx, tx, actor, auditDelete, id, struct{}{})
	})
	if err != nil {
		return "", err
	}
	s.announce(ctx, id)
	return id, nil
}

// SentSkipped is the answer of Send: the units that got the order and the units that were refused, with the reason.
type SentSkipped struct {
	Sent    []string
	Skipped []Skipped
}

// Skipped is a unit that got no order and why.
type Skipped struct {
	UnitID string
	Reason string
}

// Send is send(): the route must exist with a start, an end and edges (404). The units are the listed ones plus the
// trucks now in the fleet, each once (400 when there are none). A unit the order is refused for (breakdown, not live, a
// road switched off, ...) is skipped with the reason of the business error; any other error stops the send, and the
// orders already given stay (the old loop had no transaction).
func (s *Service) Send(ctx context.Context, id string, t SendTarget, actor string) (SentSkipped, error) {
	if err := s.checkSendable(ctx, id); err != nil {
		return SentSkipped{}, err
	}
	unitIDs, err := s.targetUnits(ctx, t)
	if err != nil {
		return SentSkipped{}, err
	}
	out := SentSkipped{Sent: []string{}, Skipped: []Skipped{}}
	for _, unitID := range unitIDs {
		err := s.order(ctx, unitID, id, t.Note, actor)
		var ae *apperr.Error
		switch {
		case err == nil:
			out.Sent = append(out.Sent, unitID)
		case errors.As(err, &ae) && ae.Code != apperr.CodeValidation: // a validation error stands for the old ZodError
			out.Skipped = append(out.Skipped, Skipped{UnitID: unitID, Reason: ae.Message})
		default:
			return SentSkipped{}, err
		}
	}
	return out, nil
}

// checkSendable is routeForOrder(): 404 unless the route exists with a start, an end and edges.
func (s *Service) checkSendable(ctx context.Context, id string) error {
	rt, err := FindOne(ctx, s.pool, id)
	if err != nil {
		return err
	}
	if rt == nil || rt.FromNode == nil || *rt.FromNode == "" || rt.ToNode == nil || *rt.ToNode == "" || len(rt.Edges) == 0 {
		return apperr.NotFound(ctx, i18n.Tr(ctx, "Rute"))
	}
	return nil
}

// targetUnits are the listed units plus the trucks now in the fleet, each once; 400 when there are none.
func (s *Service) targetUnits(ctx context.Context, t SendTarget) ([]string, error) {
	trucks := []string{}
	if t.FleetID != nil {
		var err error
		if trucks, err = fleetTrucks(ctx, s.pool, *t.FleetID); err != nil {
			return nil, err
		}
	}
	unitIDs := dedupe(t.UnitIDs, trucks)
	if len(unitIDs) == 0 {
		return nil, apperr.BadRequest(i18n.Tr(ctx, "Fleet ini belum punya truk. Pilih unit lain."))
	}
	return unitIDs, nil
}

// dedupe is `[...new Set([...a, ...b])]`: every id once, in first-seen order.
func dedupe(lists ...[]string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, list := range lists {
		for _, id := range list {
			if !seen[id] {
				seen[id] = true
				out = append(out, id)
			}
		}
	}
	return out
}

package activity

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/perspective-team/fms-be/internal/dbgen"
)

// queryTimeout bounds one statement; the timeline of a long period scans two tables.
const queryTimeout = 30 * time.Second

// Actor is the account or operator behind a row; Name and Role are nil when the join found nobody.
type Actor struct {
	ID   string
	Name *string
	Role *string
}

// Item is one row of the timeline (old ActivityItem).
type Item struct {
	ID       string
	At       time.Time
	Kind     string
	Actor    *Actor
	Action   string
	Entity   *string
	EntityID *string
	IP       *string
	UA       *string
	Data     jsValue
}

// Summary is the old ActivitySummary.
type Summary struct {
	Logins, Failed, Users, Changes, Tablet int32
}

// User is one choice of the User filter.
type User struct {
	ID, Name string
	Role     *string // nil: no access to this site
}

// Range is the half-open period [From, To) of a query.
type Range struct {
	From, To time.Time
}

// textOrNil reads a nullable text column that sqlc types as any (a `->>` result).
func textOrNil(v any) *string {
	if s, ok := v.(string); ok {
		return &s
	}
	return nil
}

// likePattern is the ILIKE pattern of a search text: %, _ and the backslash are searched as typed, not as wildcards.
func likePattern(q string) string {
	return "%" + strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(q) + "%"
}

// coreEvent and account are the rows of schema core as the site queries read them (as JSON).
type coreEvent struct {
	ID       int64           `json:"id"`
	TS       time.Time       `json:"ts"`
	Actor    *string         `json:"actor"`
	Action   string          `json:"action"`
	Entity   *string         `json:"entity"`
	EntityID *string         `json:"entity_id"`
	Data     json.RawMessage `json:"data"`
}

type account struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// coreRows is what the timeline of a site takes from schema core.
type coreRows struct {
	events, accounts []byte   // JSON arrays
	actors           []string // the accounts in events
}

func readCore(ctx context.Context, core *pgxpool.Pool, r Range, siteID string) (coreRows, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	q := dbgen.New(core)
	rows, err := q.ActivityCoreEvents(ctx, dbgen.ActivityCoreEventsParams{FromTs: r.From, ToTs: r.To, SiteID: siteID})
	if err != nil {
		return coreRows{}, fmt.Errorf("activity: core events: %w", err)
	}
	names, err := q.ActivityAccounts(ctx)
	if err != nil {
		return coreRows{}, fmt.Errorf("activity: accounts: %w", err)
	}
	out := coreRows{actors: []string{}}
	events := make([]coreEvent, len(rows))
	for i, x := range rows {
		events[i] = coreEvent{ID: x.ID, TS: x.Ts, Actor: x.Actor, Action: x.Action, Entity: x.Entity, EntityID: x.EntityID, Data: x.Data}
		if x.Actor != nil {
			out.actors = append(out.actors, *x.Actor)
		}
	}
	accounts := make([]account, len(names))
	for i, n := range names {
		accounts[i] = account(n)
	}
	if out.events, err = json.Marshal(events); err != nil {
		return coreRows{}, fmt.Errorf("activity: core events: %w", err)
	}
	if out.accounts, err = json.Marshal(accounts); err != nil {
		return coreRows{}, fmt.Errorf("activity: accounts: %w", err)
	}
	return out, nil
}

func list(ctx context.Context, pool *pgxpool.Pool, r Range, c coreRows, f Filter, kinds []string) ([]Item, int32, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	arg := dbgen.ActivityListParams{
		FromTs: r.From, ToTs: r.To, CoreEvents: c.events, Accounts: c.accounts, Kinds: kinds,
		RowLimit: int32(f.Limit), //nolint:gosec // Limit is at most MaxRows
	}
	if f.User != "" {
		arg.Actor = &f.User
	}
	if f.Q != "" {
		p := likePattern(f.Q)
		arg.Pattern = &p
	}
	rows, err := dbgen.New(pool).ActivityList(ctx, arg)
	if err != nil {
		return nil, 0, fmt.Errorf("activity: list: %w", err)
	}
	var total int32
	items := make([]Item, len(rows))
	for i, x := range rows {
		total = x.Total
		data, err := parseData(x.Data)
		if err != nil {
			return nil, 0, fmt.Errorf("activity: data of %s: %w", x.ID, err)
		}
		items[i] = Item{
			ID: x.ID, At: x.At, Kind: x.Kind, Action: x.Action, Entity: x.Entity, EntityID: x.EntityID,
			IP: textOrNil(x.Ip), UA: textOrNil(x.Ua), Data: data,
		}
		if x.ActorID != nil {
			items[i].Actor = &Actor{ID: *x.ActorID, Role: x.ActorRole}
			if x.ActorName != "" {
				items[i].Actor.Name = &rows[i].ActorName
			}
		}
	}
	return items, total, nil
}

func summarize(ctx context.Context, pool *pgxpool.Pool, r Range, c coreRows) (Summary, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	s, err := dbgen.New(pool).ActivitySummary(ctx, dbgen.ActivitySummaryParams{FromTs: r.From, ToTs: r.To, CoreEvents: c.events})
	if err != nil {
		return Summary{}, fmt.Errorf("activity: summary: %w", err)
	}
	return Summary(s), nil
}

func listUsers(ctx context.Context, pool *pgxpool.Pool, r Range, c coreRows) ([]User, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(pool).ActivityUsers(ctx, dbgen.ActivityUsersParams{Accounts: c.accounts, Actors: c.actors, FromTs: r.From, ToTs: r.To})
	if err != nil {
		return nil, fmt.Errorf("activity: users: %w", err)
	}
	out := make([]User, len(rows))
	for i, x := range rows {
		out[i] = User(x)
	}
	return out, nil
}

package realtime

import "github.com/perspective-team/fms-be/internal/jsjson"

// Sim command names of cmd:sim built from this package's types.
const (
	SimCmdOrder       = "order"
	SimCmdCancelOrder = "cancel_order"
)

// SimEdge is one `{edge, dir}` of a route in a sim order; zod keeps only these two keys.
type SimEdge struct {
	Edge string `json:"edge"`
	Dir  string `json:"dir"`
}

// SimOrder is `{cmd:'order'}` of simCommandSchema (S:events.ts): key order of the schema. FleetID and ReasonCode are
// always present (null stays null), the rest is left out when undefined, like JSON.stringify. Execute has the zod
// default false. DumpNode is the road node of the dump area of a next_dump/dump_now order.
type SimOrder struct {
	Cmd        string      `json:"cmd"`
	UnitID     string      `json:"unitId"`
	Kind       string      `json:"kind"`
	OrderID    int64       `json:"orderId"`
	FleetID    *string     `json:"fleetId"`
	NodeID     *string     `json:"nodeId,omitempty"`
	Lon        *jsjson.Num `json:"lon,omitempty"`
	Lat        *jsjson.Num `json:"lat,omitempty"`
	ReasonCode *string     `json:"reasonCode"`
	FromNode   *string     `json:"fromNode,omitempty"`
	Edges      *[]SimEdge  `json:"edges,omitempty"`
	DumpNode   *string     `json:"dumpNode,omitempty"`
	Execute    bool        `json:"execute"`
}

// SimCancelOrder is `{cmd:'cancel_order'}`: the simulated operator forgets a next_dump/next_load not yet run.
type SimCancelOrder struct {
	Cmd     string `json:"cmd"`
	UnitID  string `json:"unitId"`
	OrderID int64  `json:"orderId"`
}

// WorkerCommand is a cmd:worker message (workerCommandSchema, S:site-profile.ts:72). The union has
// one member: cmd "site_profile_switch".
type WorkerCommand struct {
	Cmd     string `json:"cmd"`
	Profile string `json:"profile"`
	Actor   string `json:"actor"`
}

// siteProfiles is SITE_PROFILES (S:site-profile.ts).
var siteProfiles = []string{"bka", "wbn", "mbma"}

// ParseWorkerCommand parses a cmd:worker message like workerCommandSchema.safeParse.
func ParseWorkerCommand(raw []byte) (WorkerCommand, error) {
	o, err := decodeMsgObject(raw)
	if err != nil {
		return WorkerCommand{}, err
	}
	c := WorkerCommand{Cmd: o.enum("cmd", []string{"site_profile_switch"})}
	if o.err != nil {
		return WorkerCommand{}, o.err
	}
	c.Profile = o.enum("profile", siteProfiles)
	c.Actor = o.str("actor")
	if o.err != nil {
		return WorkerCommand{}, o.err
	}
	return c, nil
}

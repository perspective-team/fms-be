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

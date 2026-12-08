package mining

// Unit assign order kinds (dump truck, Assign in the unit detail): next_* apply at the next load/dump, *_now at once.
const (
	OrderNextDump = "next_dump"
	OrderNextLoad = "next_load"
	OrderLoadNow  = "load_now"
	OrderDumpNow  = "dump_now"
)

// OrderKinds is ORDER_KINDS (S:domain-enums.ts), in order. Read only.
var OrderKinds = []string{
	orderAssignFleet, orderGoTo, orderFollowRoute, orderStandby, orderResume, "go_to_workshop", "refuel",
	OrderNextDump, OrderNextLoad, OrderLoadNow, OrderDumpNow,
}

// UnitAssignKinds is UNIT_ASSIGN_KINDS (S:domain-enums.ts): the Assign dialog choices in display order. Read only.
var UnitAssignKinds = []string{OrderNextDump, OrderNextLoad, OrderLoadNow, OrderDumpNow}

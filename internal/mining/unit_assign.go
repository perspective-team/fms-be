package mining

// Assign rules of the unit detail (dump truck), pure (D:unit-assign.ts).

// Assign blocks of AssignBlocked.
const (
	AssignBlockedLoaded = "loaded"
	AssignBlockedEmpty  = "empty"
)

// Deferred triggers of DeferredTrigger.
const (
	TriggerLoadComplete = "load_complete"
	TriggerDumpComplete = "dump_complete"
)

// IsDeferredOrder: the order applies at the next load or dump, not when it is accepted (old isDeferredOrder).
func IsDeferredOrder(kind string) bool { return kind == OrderNextDump || kind == OrderNextLoad }

// IsDumpAssign: the choice picks a dumping area (the others pick an excavator or fleet) (old isDumpAssign).
func IsDumpAssign(kind string) bool { return kind == OrderNextDump || kind == OrderDumpNow }

// AssignBlocked is the reason the choice cannot be used with the current load: load_now needs an empty truck,
// dump_now a loaded one. "" = allowed (old assignBlocked null).
func AssignBlocked(kind string, loaded bool) string {
	if kind == OrderLoadNow && loaded {
		return AssignBlockedLoaded
	}
	if kind == OrderDumpNow && !loaded {
		return AssignBlockedEmpty
	}
	return ""
}

// DeferredTrigger is the moment a deferred order applies (computed by the worker from telemetry): next_dump at the
// next load complete, next_load at the next cycle. "" = not deferred (old deferredTrigger null).
func DeferredTrigger(kind string) string {
	switch kind {
	case OrderNextDump:
		return TriggerLoadComplete
	case OrderNextLoad:
		return TriggerDumpComplete
	}
	return ""
}

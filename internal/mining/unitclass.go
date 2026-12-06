package mining

import "slices"

// HaulerClasses are the unit classes that haul material (cycles, fleets, dispatch). S:domain-enums.ts:39.
var HaulerClasses = []string{"dump_truck", "adt"}

// LoaderClasses are the fleet loader classes. S:domain-enums.ts:41.
var LoaderClasses = []string{"excavator", "wheel_loader"}

// UnitClasses are all unit classes in the order of UNIT_CLASSES (S:domain-enums.ts:19): the order of the time model per class.
var UnitClasses = []string{
	"dump_truck", "excavator", "dozer", "grader", "water_truck", "fuel_truck", "light_vehicle",
	"adt", "wheel_loader", "compactor", "tower_light", "genset", "manhaul", "support",
}

// IsHauler reports whether cls is a hauler class; "" stands for TS null and is false.
func IsHauler(cls string) bool { return slices.Contains(HaulerClasses, cls) }

// IsLoader reports whether cls is a loader class; "" stands for TS null and is false.
func IsLoader(cls string) bool { return slices.Contains(LoaderClasses, cls) }

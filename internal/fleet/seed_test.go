package fleet

import (
	"slices"
	"testing"
)

// Each profile has its own seed fleets; an unknown one reads the bka file.
func TestSeedFleetIDs(t *testing.T) {
	bka, err := SeedFleetIDs("bka")
	if err != nil || len(bka) == 0 {
		t.Fatalf("bka: %v, %v", bka, err)
	}
	if got, err := SeedFleetIDs("mbma"); err != nil || !slices.Equal(got, []string{"F1", "F2", "F3", "F4"}) {
		t.Errorf("mbma: %v, %v", got, err)
	}
	if got, err := SeedFleetIDs("xyz"); err != nil || !slices.Equal(got, bka) {
		t.Errorf("unknown: %v, %v", got, err)
	}
}

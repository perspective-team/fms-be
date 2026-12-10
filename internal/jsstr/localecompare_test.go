package jsstr

import (
	"slices"
	"testing"
)

// want is JS ['HD785-7', ...].sort((a, b) => a.localeCompare(b)) on node v24 (ICU 78) for the same input order.
func TestLocaleCompareModelIDs(t *testing.T) {
	got := []string{"HD785-7", "HD465-7R", "FMX440-8x4", "A40G", "ADT 108", "ADT-108", "hd465-7r", "HD465-7R", "HD465", "PC2000-8", "pc2000-8"}
	slices.SortStableFunc(got, LocaleCompare)
	want := []string{"A40G", "ADT 108", "ADT-108", "FMX440-8x4", "HD465", "hd465-7r", "HD465-7R", "HD465-7R", "HD785-7", "pc2000-8", "PC2000-8"}
	if !slices.Equal(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

// want is JS ['AB','A_B','A1','A_','a','B','A','ab','A-B','a_b'].sort((a, b) => a.localeCompare(b)) on node v24 (ICU 78).
func TestLocaleCompareMatchesNode(t *testing.T) {
	got := []string{"AB", "A_B", "A1", "A_", "a", "B", "A", "ab", "A-B", "a_b"}
	slices.SortStableFunc(got, LocaleCompare)
	want := []string{"a", "A", "A_", "a_b", "A_B", "A-B", "A1", "ab", "AB", "B"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

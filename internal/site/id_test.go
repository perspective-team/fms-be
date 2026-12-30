package site

import "testing"

func TestValidID(t *testing.T) {
	for id, want := range map[string]bool{
		"bka": true, "wbn": true, "mbma": true, "a1": true, "abcdefghijklmnop": true,
		"": false, "a": false, "1ab": false, "Bka": false, "b-a": false, "abcdefghijklmnopq": false, "bka\n": false,
		"core": false, "public": false, "api": false, "live": false, "users": false,
	} {
		if got := ValidID(id); got != want {
			t.Errorf("ValidID(%q) = %v, want %v", id, got, want)
		}
	}
}

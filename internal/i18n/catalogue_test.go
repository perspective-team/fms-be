package i18n

import (
	"slices"
	"strings"
	"testing"
)

// Texts only fms-be knows (zod fallbacks) live in en.go; the rest comes from data/en.json. When a key is
// in both, the two must agree, or the dump and the hand copy have drifted.
func TestGoOnlyEntriesNotShadowed(t *testing.T) {
	for k, v := range en {
		if cv, ok := cat.en[k]; ok && cv != v {
			t.Errorf("en.go key %q is %q but data/en.json says %q: delete it from en.go", k, v, cv)
		}
	}
}

// A pattern RE2 cannot compile, or a function pattern without a Go function, is reported here, never skipped.
func TestPatternsCompile(t *testing.T) {
	for _, p := range cat.problems {
		t.Error(p)
	}
	if len(cat.patterns) == 0 {
		t.Fatal("no patterns loaded")
	}
}

func TestCatalogueIsFull(t *testing.T) {
	// the dump of dev had 2405 en, 129 data and 39 P2H labels; a file far below that is a cut dump
	if len(cat.en) < 2000 || len(cat.data) < 100 || len(cat.p2hLabels) == 0 {
		t.Errorf("catalogue looks cut: %d en, %d data, %d p2h labels", len(cat.en), len(cat.data), len(cat.p2hLabels))
	}
	for _, l := range cat.p2hLabels {
		if _, ok := cat.en[l]; !ok {
			t.Errorf("P2H label %q has no English text", l)
		}
	}
}

func TestJSTemplate(t *testing.T) {
	cases := map[string]string{
		"$1 idle for more than $2 minutes": "${1} idle for more than ${2} minutes",
		"plain":                            "plain",
		"cost $$5":                         "cost $$5",
		"$& and $":                         "${0} and $$",
		"$0 stays text":                    "$$0 stays text",
		"$1x":                              "${1}x",
		"end$":                             "end$$",
		"$name":                            "$$name",
		"$3 has no group":                  "$$3 has no group",
	}
	for in, want := range cases {
		if got := jsTemplate(in, 2); got != want {
			t.Errorf("jsTemplate(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPatternFlags(t *testing.T) {
	c := loadCatalogue([]byte(`{"en":{},"data":{},"patterns":[
		["^(a+)$","i","[$1]"],
		["a","g","b"],
		["(","","x"],
		["^x$","","$1"],
		["^q(.)$","",null,"fn"],
		["^z$","y","z"]
	],"p2hLabels":[]}`))
	if len(c.patterns) != 3 || len(c.problems) != 3 {
		t.Fatalf("patterns %d, problems %v", len(c.patterns), c.problems)
	}
	if got, ok := c.patterns[0].apply(c, "AAa"); !ok || got != "[AAa]" {
		t.Errorf("flag i: %q %v", got, ok)
	}
	if got, _ := c.patterns[1].apply(c, "aaa"); got != "bbb" {
		t.Errorf("flag g: %q", got)
	}
	if got, _ := c.patterns[2].apply(c, "x"); got != "$1" {
		t.Errorf("group that does not exist: %q", got)
	}
	for _, w := range []string{"RE2 cannot compile", "function replacement has no Go function", "flag 'y'"} {
		if !slices.ContainsFunc(c.problems, func(p string) bool { return strings.Contains(p, w) }) {
			t.Errorf("no problem mentions %q: %v", w, c.problems)
		}
	}
}

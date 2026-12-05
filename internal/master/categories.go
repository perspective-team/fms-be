package master

import (
	_ "embed" // breakdown-categories.json
	"encoding/json"
	"slices"
)

// categoriesJSON is data/master/breakdown-categories.json of the old repo, copied by tools/sitedata/sync.sh. The old
// masterFiles.breakdownCategories() read it for every profile (the wbn profile has no copy and falls back to this one).
//
//go:embed data/breakdown-categories.json
var categoriesJSON []byte

// Category is a breakdown category as the tablet shows it: the part of an entry of the file that the tablet state sends
// (`{ code, name, icon }`). The file has more (mttr_min, can_move, weights, safety_alert) that the API does not use.
type Category struct {
	Code string `json:"code"`
	Name string `json:"name"`
	Icon string `json:"icon"`
}

// breakdownCategories is parsed once at start-up from the embedded file. A broken file is a build error (the test reads
// it too), so it panics instead of serving an empty list.
var breakdownCategories = mustParseCategories(categoriesJSON)

func mustParseCategories(raw []byte) []Category {
	var f struct {
		Categories []Category `json:"categories"`
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		panic("master: breakdown-categories.json: " + err.Error())
	}
	return f.Categories
}

// BreakdownCategories is masterFiles.breakdownCategories() in file order. The caller gets its own copy.
func BreakdownCategories() []Category { return slices.Clone(breakdownCategories) }

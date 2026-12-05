package jsjson

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

// recorder is a testing.TB that keeps the errors instead of failing the real test.
type recorder struct {
	testing.TB
	errs []string
}

func (r *recorder) Helper() {}

func (r *recorder) Errorf(format string, args ...any) {
	r.errs = append(r.errs, fmt.Sprintf(format, args...))
}

func checkErrs(t *testing.T, typ reflect.Type) []string {
	r := &recorder{TB: t}
	CheckType(r, typ)
	return r.errs
}

type allowed struct {
	ID     string            `json:"id"`
	Speed  Num               `json:"speed"`
	Limit  *Num              `json:"limit"`
	At     Time              `json:"at"`
	Ended  *Time             `json:"ended"`
	Zones  []string          `json:"zones"`
	Fuel   Object[Num]       `json:"fuel"`
	Nested *Object[[]*Time]  `json:"nested"`
	Note   *string           `json:"note,omitempty"`
	Data   any               `json:"data"`
	Skip   map[string]string `json:"-"`
	Self   *allowed          `json:"self"`
	hidden float64
}

func TestCheckTypeAllowed(t *testing.T) {
	if errs := checkErrs(t, reflect.TypeFor[allowed]()); len(errs) > 0 {
		t.Errorf("unexpected errors: %v", errs)
	}
	_ = allowed{}.hidden
}

func TestCheckTypeForbidden(t *testing.T) {
	cases := []struct {
		name, want string
		typ        reflect.Type
	}{
		{"float64", "use jsjson.Num", reflect.TypeFor[struct{ X float64 }]()},
		{"float32", "use jsjson.Num", reflect.TypeFor[struct{ X *float32 }]()},
		{"time.Time", "time.Time", reflect.TypeFor[struct{ X time.Time }]()},
		{"*time.Time", "time.Time", reflect.TypeFor[struct{ X *time.Time }]()},
		{"map", "use jsjson.Object", reflect.TypeFor[struct{ X map[string]int }]()},
		{"[]byte", "base64", reflect.TypeFor[struct{ X []byte }]()},
		{"omitempty", "omitempty", reflect.TypeFor[struct {
			X string `json:"x,omitempty"`
		}]()},
		{"in slice", "use jsjson.Num", reflect.TypeFor[[]struct{ X float64 }]()},
		{"in Object", "use jsjson.Num", reflect.TypeFor[Object[float64]]()},
		{"in *Object", "use jsjson.Object", reflect.TypeFor[*Object[map[string]Num]]()},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			errs := checkErrs(t, c.typ)
			if len(errs) != 1 || !strings.Contains(errs[0], c.want) {
				t.Errorf("errors %v, want one containing %q", errs, c.want)
			}
		})
	}
}

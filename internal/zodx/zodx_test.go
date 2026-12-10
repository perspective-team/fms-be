package zodx

import (
	"context"
	"testing"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/i18n"
)

// idSchema: `z.coerce.number().int().positive()` (the same rules as the tablet order accept).
func TestPositiveID(t *testing.T) {
	for in, want := range map[string]int64{"1": 1, " 42 ": 42, "1e3": 1000, "9007199254740991": 9007199254740991} {
		if got, errs := PositiveID(in); errs != nil || got != want {
			t.Errorf("PositiveID(%q) = %d, %v; want %d", in, got, errs, want)
		}
	}
	for _, in := range []string{"", "0", "-1", "1.5", "abc", "Infinity", "0x1A", "9007199254740992"} {
		if _, errs := PositiveID(in); len(errs) != 1 {
			t.Errorf("PositiveID(%q) accepted", in)
		}
	}
}

// The expected texts are what the old repo's zod 4.6.7 (locale id and en) printed for the same input (probe of
// z.coerce.number().int().min(1).max(744) and z.coerce.number().int().positive()).
func TestCoerceInt(t *testing.T) {
	const safe = "9007199254740991"
	hours := func(raw string) (int64, *Issue) { return CoerceInt(raw, 1, false, 744) }
	for _, c := range []struct {
		raw  string
		want int64
		id   string
		en   string
	}{
		{"744", 744, "", ""},
		{" 5 ", 5, "", ""},
		{"0x10", 16, "", ""},
		{"+5", 5, "", ""},
		{"5.", 5, "", ""},
		{"0", 0, "Terlalu kecil: diharapkan number menjadi >=1", "Too small: expected number to be >=1"},
		{"", 0, "Terlalu kecil: diharapkan number menjadi >=1", "Too small: expected number to be >=1"},
		{"-5", 0, "Terlalu kecil: diharapkan number menjadi >=1", "Too small: expected number to be >=1"},
		{"745", 0, "Terlalu besar: diharapkan number menjadi <=744", "Too big: expected number to be <=744"},
		{"abc", 0, "Input tidak valid: diharapkan number, diterima NaN", "Invalid input: expected number, received undefined"},
		{"true", 0, "Input tidak valid: diharapkan number, diterima NaN", "Invalid input: expected number, received undefined"},
		{"1_0", 0, "Input tidak valid: diharapkan number, diterima NaN", "Invalid input: expected number, received undefined"},
		{"1.5", 0, "Input tidak valid: diharapkan int, diterima number", "Invalid input: expected int, received undefined"},
		{".5", 0, "Input tidak valid: diharapkan int, diterima number", "Invalid input: expected int, received undefined"},
		{"1e400", 0, "Input tidak valid: diharapkan number, diterima number", "Invalid input: expected number, received undefined"},
		{"Infinity", 0, "Input tidak valid: diharapkan number, diterima number", "Invalid input: expected number, received undefined"},
		{"1e300", 0, "Terlalu besar: diharapkan int menjadi <=" + safe, "Too big: expected int to be <=" + safe},
		{"-1e300", 0, "Terlalu kecil: diharapkan int menjadi >=-" + safe, "Too small: expected int to be >=-" + safe},
	} {
		got, is := hours(c.raw)
		check(t, "hours "+c.raw, got, is, c.want, c.id, c.en)
	}
	for _, c := range []struct {
		raw  string
		want int64
		id   string
		en   string
	}{
		{"1", 1, "", ""},
		{" 7 ", 7, "", ""},
		{"0x10", 16, "", ""},
		{"0", 0, "Terlalu kecil: diharapkan number menjadi >0", "Too small: expected number to be >0"},
		{"-1", 0, "Terlalu kecil: diharapkan number menjadi >0", "Too small: expected number to be >0"},
		{"", 0, "Terlalu kecil: diharapkan number menjadi >0", "Too small: expected number to be >0"},
		{"abc", 0, "Input tidak valid: diharapkan number, diterima NaN", "Invalid input: expected number, received undefined"},
		{"12abc", 0, "Input tidak valid: diharapkan number, diterima NaN", "Invalid input: expected number, received undefined"},
		{"1.5", 0, "Input tidak valid: diharapkan int, diterima number", "Invalid input: expected int, received undefined"},
		{"1e400", 0, "Input tidak valid: diharapkan number, diterima number", "Invalid input: expected number, received undefined"},
		{"Infinity", 0, "Input tidak valid: diharapkan number, diterima number", "Invalid input: expected number, received undefined"},
		{"9007199254740993", 0, "Terlalu besar: diharapkan int menjadi <=" + safe, "Too big: expected int to be <=" + safe},
	} {
		got, is := ParseID(c.raw)
		check(t, "id "+c.raw, got, is, c.want, c.id, c.en)
	}
}

func check(t *testing.T, name string, got int64, is *Issue, want int64, id, en string) {
	t.Helper()
	if id == "" {
		if is != nil || got != want {
			t.Errorf("%s = %d, %+v, want %d and no issue", name, got, is, want)
		}
		return
	}
	if is == nil {
		t.Errorf("%s = %d, want the issue %q", name, got, id)
		return
	}
	if is.ID != id || is.EN != en {
		t.Errorf("%s\n got %q / %q\nwant %q / %q", name, is.ID, is.EN, id, en)
	}
}

func TestIssueAt(t *testing.T) {
	is := Enum([]string{"a", "b"})
	detail := func(ctx context.Context, path string) *huma.ErrorDetail {
		errs := is.At(ctx, Query, path)
		d, ok := errs[0].(*huma.ErrorDetail)
		if !ok {
			t.Fatalf("%T", errs[0])
		}
		return d
	}
	if d := detail(t.Context(), "status.1"); d.Location != "query.status.1" || d.Message != `Pilihan tidak valid: diharapkan salah satu dari "a"|"b"` {
		t.Errorf("id = %+v", d)
	}
	en := i18n.WithLocale(t.Context(), i18n.LocaleEN)
	if d := detail(en, ""); d.Location != "" || d.Message != `Invalid option: expected one of "a"|"b"` {
		t.Errorf("en = %+v", d)
	}
}

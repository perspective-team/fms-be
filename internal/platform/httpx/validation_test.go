package httpx_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/perspective-team/fms-be/internal/i18n"
)

const validBody = `{"name":"abc","age":1,"kind":"a","code":"1","on":true,"price":1,"tags":["x"]}`

func withField(t *testing.T, key string, value any) string {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(validBody), &m); err != nil {
		t.Fatal(err)
	}
	if value == nil {
		delete(m, key)
	} else {
		m[key] = value
	}
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Expected texts copy Zod v4 locales/id and locales/en for the same rule.
func TestValidationReasonsInBothLocales(t *testing.T) {
	const okPath = "/d/1?limit=1"
	cases := []struct {
		name, path, body, where, id, en string
	}{
		// English invalid_type always says "received undefined" (old zodMessage re-rendered the issue without its input)
		{"path not a number", "/d/abc?limit=1", validBody, " (id)", "Input tidak valid: diharapkan number, diterima NaN", "Invalid input: expected number, received undefined"},
		{"path not an integer", "/d/1.5?limit=1", validBody, " (id)", "Input tidak valid: diharapkan int, diterima number", "Invalid input: expected int, received undefined"},
		{"query not boolean", "/d/1?limit=1&flag=zzz", validBody, " (flag)", "Input tidak valid: diharapkan boolean, diterima string", "Invalid input: expected boolean, received undefined"},
		{"query below minimum", "/d/1?limit=0", validBody, " (limit)", "Terlalu kecil: diharapkan number menjadi >=1", "Too small: expected number to be >=1"},
		{"query above maximum", "/d/1?limit=11", validBody, " (limit)", "Terlalu besar: diharapkan number menjadi <=10", "Too big: expected number to be <=10"},
		{"string too short", okPath, withField(t, "name", "a"), " (name)", "Terlalu kecil: diharapkan string memiliki >=2 karakter", "Too small: expected string to have >=2 characters"},
		{"string too long", okPath, withField(t, "name", "abcde"), " (name)", "Terlalu besar: diharapkan string memiliki <=4 karakter", "Too big: expected string to have <=4 characters"},
		{"body below minimum", okPath, withField(t, "age", 0), " (age)", "Terlalu kecil: diharapkan number menjadi >=1", "Too small: expected number to be >=1"},
		{"body above maximum", okPath, withField(t, "age", 10), " (age)", "Terlalu besar: diharapkan number menjadi <=9", "Too big: expected number to be <=9"},
		{"array too short", okPath, withField(t, "tags", []string{}), " (tags)", "Terlalu kecil: diharapkan array memiliki >=1 item", "Too small: expected array to have >=1 items"},
		{"array too long", okPath, withField(t, "tags", []string{"a", "b", "c"}), " (tags)", "Terlalu besar: diharapkan array memiliki <=2 item", "Too big: expected array to have <=2 items"},
		{"array element type", okPath, withField(t, "tags", []int{1}), " (tags.0)", "Input tidak valid: diharapkan string, diterima number", "Invalid input: expected string, received undefined"},
		{"enum", okPath, withField(t, "kind", "z"), " (kind)", `Pilihan tidak valid: diharapkan salah satu dari "a"|"b"`, `Invalid option: expected one of "a"|"b"`},
		{"pattern", okPath, withField(t, "code", "x"), " (code)", "String tidak valid: harus sesuai pola /^[0-9]+$/", "Invalid string: must match pattern /^[0-9]+$/"},
		{"email format", okPath, withField(t, "mail", "nope"), " (mail)", "alamat email tidak valid", "Invalid email address"},
		{"datetime format", okPath, withField(t, "when", "nope"), " (when)", "tanggal dan waktu format ISO tidak valid", "Invalid ISO datetime"},
		{"expected integer got fraction", okPath, withField(t, "age", 1.5), " (age)", "Input tidak valid: diharapkan int, diterima number", "Invalid input: expected int, received undefined"},
		{"expected string got number", okPath, withField(t, "name", 5), " (name)", "Input tidak valid: diharapkan string, diterima number", "Invalid input: expected string, received undefined"},
		{"expected boolean got string", okPath, withField(t, "on", "yes"), " (on)", "Input tidak valid: diharapkan boolean, diterima string", "Invalid input: expected boolean, received undefined"},
		{"expected number got string", okPath, withField(t, "price", "x"), " (price)", "Input tidak valid: diharapkan number, diterima string", "Invalid input: expected number, received undefined"},
		{"expected object got array", okPath, `[]`, "", "Input tidak valid: diharapkan object, diterima array", "Invalid input: expected object, received undefined"},
		{"missing required names the field", okPath, withField(t, "name", nil), " (name)", "Input tidak valid: diharapkan nilai, diterima undefined", "Invalid input: expected value, received undefined"},
		{"unknown kind keeps Huma text", okPath, withField(t, "step", 3), " (step)", "expected number to be a multiple of 5", "expected number to be a multiple of 5"},
	}
	h := newHandler()
	for _, c := range cases {
		for _, loc := range []struct {
			hdr  map[string]string
			text string
			pfx  string
		}{
			{nil, c.id, "Data yang dikirim tidak valid"},
			{map[string]string{"Cookie": i18n.LocaleCookie + "=en"}, c.en, "The submitted data is not valid"},
		} {
			t.Run(c.name+"/"+loc.pfx[:3], func(t *testing.T) {
				want := `{"error":{"code":"VALIDATION","message":` + jsonString(t, loc.pfx+c.where+": "+loc.text+".") + `}}`
				rec := do(t, h, "POST", c.path, c.body, loc.hdr)
				assertJSON(t, rec, 400, want)
			})
		}
	}
}

func jsonString(t *testing.T, s string) string {
	t.Helper()
	var buf strings.Builder
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false) // like JSON.stringify (and the response): "<=" stays as is
	if err := enc.Encode(s); err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(buf.String())
}

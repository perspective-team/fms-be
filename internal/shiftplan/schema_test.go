package shiftplan

import (
	"net/http"
	"testing"
)

// The bodies are checked like shifts.schema.ts: first issue, "(path)", zod's own text, the custom hour text through the
// dictionary. Access is checked first (TestAccessShifts), so every case here has a session with the key.
// Old bug copied: the custom hour text already ends with a dot and toErrorResponse adds another, so the answer ends in "..".
func TestBodyValidationOverHTTP(t *testing.T) {
	e := newEnv(t, nowDS)
	h := e.server()
	const (
		bad   = `{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid`
		badEN = `{"error":{"code":"VALIDATION","message":"The submitted data is not valid`
		hours = `"dsStart":"07:00","nsStart":"19:00","dsIshomaStart":"12:30","nsIshomaStart":"00:30"`
	)
	for _, c := range []struct {
		path, body, lang, want string
	}{
		{"preview", `{}`, "", bad + ` (dsStart): Input tidak valid: diharapkan string, diterima undefined."}}`},
		{"preview", `{}`, "en", badEN + ` (dsStart): Invalid input: expected string, received undefined."}}`},
		{"preview", `[]`, "", bad + `: Input tidak valid: diharapkan object, diterima array."}}`},
		{"preview", `{"dsStart":7}`, "", bad + ` (dsStart): Input tidak valid: diharapkan string, diterima number."}}`},
		{"preview", `{"dsStart":null}`, "", bad + ` (dsStart): Input tidak valid: diharapkan string, diterima null."}}`},
		{"preview", `{"dsStart":"7:00"}`, "", bad + ` (dsStart): Format jam HH:MM, contoh 06:00.."}}`},
		{"preview", `{"dsStart":"7:00"}`, "en", badEN + ` (dsStart): Use the HH:MM time format, for example 06:00.."}}`},
		{"preview", `{"dsStart":"07:00"}`, "", bad + ` (nsStart): Input tidak valid: diharapkan string, diterima undefined."}}`},
		{"preview", `{"dsStart":"07:00","nsStart":"24:00"}`, "", bad + ` (nsStart): Format jam HH:MM, contoh 06:00.."}}`},
		{"preview", `{"dsStart":"07:00","nsStart":"19:00","dsIshomaStart":"12:60"}`, "", bad + ` (dsIshomaStart): Format jam HH:MM, contoh 06:00.."}}`},
		{"preview", `{"dsStart":"07:00","nsStart":"19:00","dsIshomaStart":"12:30"}`, "", bad + ` (nsIshomaStart): Input tidak valid: diharapkan string, diterima undefined."}}`},
		{"preview", `{"dsStart":" 07:00","nsStart":"19:00","dsIshomaStart":"12:30","nsIshomaStart":"00:30"}`, "", bad + ` (dsStart): Format jam HH:MM, contoh 06:00.."}}`},

		{"", `{}`, "", bad + ` (dsStart): Input tidak valid: diharapkan string, diterima undefined."}}`},
		{"", `{` + hours + `}`, "", bad + ` (expectTransitionStart): Input tidak valid: diharapkan string, diterima undefined."}}`},
		{"", `{` + hours + `,"expectTransitionStart":5}`, "", bad + ` (expectTransitionStart): Input tidak valid: diharapkan string, diterima number."}}`},
		{"", `{` + hours + `,"expectTransitionStart":"2026-11-07 10:00:00Z"}`, "", bad + ` (expectTransitionStart): tanggal dan waktu format ISO tidak valid."}}`},
		{"", `{` + hours + `,"expectTransitionStart":"2026-11-07 10:00:00Z"}`, "en", badEN + ` (expectTransitionStart): Invalid ISO datetime."}}`},
		{"", `{` + hours + `,"expectTransitionStart":"2026-11-07T10:00Z"}`, "", bad + ` (expectTransitionStart): tanggal dan waktu format ISO tidak valid."}}`},
		{"", `{` + hours + `,"expectTransitionStart":"2026-11-07T10:00:00"}`, "", bad + ` (expectTransitionStart): tanggal dan waktu format ISO tidak valid."}}`},
		{"", `{` + hours + `,"expectTransitionStart":"2026-02-30T10:00:00Z"}`, "", bad + ` (expectTransitionStart): tanggal dan waktu format ISO tidak valid."}}`},
		{"", `{` + hours + `,"expectTransitionStart":"2026-11-07T10:00:00Z"}`, "", bad + ` (expectScheduledId): Input tidak valid: diharapkan number, diterima undefined."}}`},
		{"", `{` + hours + `,"expectTransitionStart":"2026-11-07T10:00:00Z"}`, "en", badEN + ` (expectScheduledId): Invalid input: expected number, received undefined."}}`},
		{"", `{` + hours + `,"expectTransitionStart":"2026-11-07T10:00:00Z","expectScheduledId":0}`, "", bad + ` (expectScheduledId): Terlalu kecil: diharapkan number menjadi >0."}}`},
		{"", `{` + hours + `,"expectTransitionStart":"2026-11-07T10:00:00Z","expectScheduledId":0}`, "en", badEN + ` (expectScheduledId): Too small: expected number to be >0."}}`},
		{"", `{` + hours + `,"expectTransitionStart":"2026-11-07T10:00:00Z","expectScheduledId":-3}`, "", bad + ` (expectScheduledId): Terlalu kecil: diharapkan number menjadi >0."}}`},
		{"", `{` + hours + `,"expectTransitionStart":"2026-11-07T10:00:00Z","expectScheduledId":1.5}`, "", bad + ` (expectScheduledId): Input tidak valid: diharapkan int, diterima number."}}`},
		{"", `{` + hours + `,"expectTransitionStart":"2026-11-07T10:00:00Z","expectScheduledId":"5"}`, "", bad + ` (expectScheduledId): Input tidak valid: diharapkan number, diterima string."}}`},
		{"", `{` + hours + `,"expectTransitionStart":"2026-11-07T10:00:00Z","expectScheduledId":9007199254740993}`, "", bad + ` (expectScheduledId): Terlalu besar: diharapkan number menjadi <=9007199254740991."}}`},
	} {
		path := "/api/shifts"
		if c.path != "" {
			path += "/" + c.path
		}
		rec := do(t, h, call{method: http.MethodPost, path: path, body: c.body, token: e.admin, lang: c.lang})
		if rec.Code != http.StatusBadRequest || body(rec) != c.want {
			t.Errorf("POST %s %s (%s):\n got  %d %s\n want 400 %s", path, c.body, c.lang, rec.Code, body(rec), c.want)
		}
	}
	// not JSON, or no body at all: the old req.json() failure
	for _, p := range []string{"/api/shifts", "/api/shifts/preview"} {
		for _, b := range []string{`{`, ``, `x`} {
			expect(t, do(t, h, call{method: http.MethodPost, path: p, body: b, token: e.admin}), http.StatusBadRequest,
				`{"error":{"code":"BAD_REQUEST","message":"Body permintaan bukan JSON yang valid."}}`)
		}
	}
	e.published(t)
	if n := e.count(t, "true"); n != 1 {
		t.Errorf("rows = %d, want 1", n)
	}
}

// zod 4.6.7 z.iso.datetime({ offset: true }): seconds are required, Z or a +HH:MM offset, a real calendar date.
func TestDatetimeRegexIsZods(t *testing.T) {
	for s, want := range map[string]bool{
		"2026-11-07T10:00:00Z":                true,
		"2026-11-07T10:00:00.123Z":            true,
		"2026-11-07T10:00:00.123456789012Z":   true,
		"2026-11-07T18:00:00+08:00":           true,
		"2026-11-07T18:00:00.5-03:30":         true,
		"2024-02-29T00:00:00Z":                true,
		"2026-11-07T10:00Z":                   false, // no seconds
		"2026-11-07T10:00:00":                 false, // no zone
		"2026-11-07T10:00:00+0800":            false, // offset needs the colon
		"2026-11-07T10:00:00+24:00":           false,
		"2026-11-07T24:00:00Z":                false,
		"2026-11-07T10:00:60Z":                false,
		"2026-11-07 10:00:00Z":                false,
		"2026-02-29T00:00:00Z":                false, // 2026 is not a leap year
		"2026-04-31T00:00:00Z":                false,
		"2026-13-01T00:00:00Z":                false,
		"2026-11-07T10:00:00Z\n":              false,
		"2026-11-07T10:00:00z":                false,
		" 2026-11-07T10:00:00Z":               false,
		"2026-11-07T10:00:00.Z":               false,
		"٢026-11-07T10:00:00Z":                false, // JS \d is ASCII only
		"2026-11-07T10:00:00١Z":               false,
		"2100-02-29T00:00:00Z":                false, // 2100 is not a leap year
		"2000-02-29T00:00:00Z":                true,
		"0000-01-01T00:00:00Z":                true,
		"2026-11-07T10:00:00.123+05:45":       true,
		"2026-11-07T10:00:00.123+05:45:00":    false,
		"2026-11-07T10:00:00.123456789+23:59": true,
	} {
		if got := datetimeRe.MatchString(s); got != want {
			t.Errorf("%q matches = %t, want %t", s, got, want)
		}
	}
}

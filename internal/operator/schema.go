package operator

import (
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsstr"
)

// Photo limits and texts of A:lib/master-records.ts (PHOTO_MIMES, PHOTO_MAX_BYTES, photoProblem). The browser
// shrinks the photo first, the server only checks type and size.
const (
	// PhotoMaxBytes is the largest photo, 200 KiB (the table has the same CHECK).
	PhotoMaxBytes = 200 * 1024
	msgPhotoType  = "Foto harus JPG, PNG, atau WebP."
	msgPhotoEmpty = "File foto kosong. Pilih foto lain."
	msgPhotoBig   = "Foto lebih dari 200 KB. Pilih foto lain atau potong dulu."
)

var photoMimes = []string{"image/jpeg", "image/png", "image/webp"}

// PhotoProblem is photoProblem: the Indonesian text of what is wrong with a photo of this type and size, "" when it
// may be saved. The type is compared as sent (case counts, like the old includes()).
func PhotoProblem(mime string, bytes int64) string {
	switch {
	case !slices.Contains(photoMimes, mime):
		return msgPhotoType
	case bytes <= 0:
		return msgPhotoEmpty
	case bytes > PhotoMaxBytes:
		return msgPhotoBig
	}
	return ""
}

// Zod texts of master-records.ts: operatorProfileSchema (name, nik) and masterKeyParam.
const (
	msgName  = "Nama minimal 2 huruf."
	msgLong  = "Terlalu panjang."
	msgNik   = "NIK 4 sampai 30 karakter: huruf, angka, atau tanda hubung. Contoh BKA-192803."
	minName  = 2
	maxName  = 80
	minKey   = 2
	maxKey   = 20
	keyRegex = `^[A-Za-z0-9-]+(?: [A-Za-z0-9-]+){0,3}$`
)

var (
	keyRe = regexp.MustCompile(keyRegex)
	nikRe = regexp.MustCompile(`^[A-Z0-9-]{4,30}$`)
)

// missingText is zod's invalid_type text for a key that is not in the body (`undefined`), in the request language.
// English always says undefined: the old zodMessage re-rendered the issue without its input (see httpx invalidType).
func missingText(ctx huma.Context) string {
	if i18n.LocaleFrom(ctx.Context()) == i18n.LocaleEN {
		return "Invalid input: expected string, received undefined"
	}
	return "Input tidak valid: diharapkan string, diterima undefined"
}

// KeyInput is the `:id` of the routes: masterKeyParam.parse(raw).toUpperCase(), a bare parse (no "(path)" in the text).
// ID holds the upper-case key after Resolve.
type KeyInput struct {
	ID string `path:"id" doc:"Operator id, for example OPR-1001 (letters, digits and hyphens, 2 to 20 characters). Case does not matter."`
}

// Resolve checks the key in zod order (pattern, min, max) and upper-cases it. The messages are the Huma words httpx
// renders as zod's text, with no location.
func (in *KeyInput) Resolve(_ huma.Context) []error {
	var msg string
	switch n := jsstr.CodePoints(in.ID); {
	case !keyRe.MatchString(in.ID):
		msg = "expected string to match pattern " + keyRegex
	case n < minKey:
		msg = "expected length >= " + strconv.Itoa(minKey)
	case n > maxKey:
		msg = "expected length <= " + strconv.Itoa(maxKey)
	default:
		in.ID = strings.ToUpper(in.ID)
		return nil
	}
	return []error{&huma.ErrorDetail{Message: msg}}
}

// ProfileBody is operatorProfileSchema: the name and the NIK (employee_no, null clears it). Fields are optional to
// Huma so that Resolve reports a missing key with zod's text.
type ProfileBody struct {
	Name       *string `json:"name,omitempty" doc:"Required. Full name, trimmed, 2 to 80 characters."`
	EmployeeNo *string `json:"employeeNo,omitempty" nullable:"true" doc:"Required, may be null. NIK: trimmed and upper-cased, 4 to 30 of A-Z, 0-9 and hyphen."`
}

// ProfileInput is PATCH /api/operators/{id}. RawBody tells a missing employeeNo (zod: required) from null.
type ProfileInput struct {
	KeyInput
	RawBody []byte
	Body    ProfileBody
	name    string
	nik     *string
}

// Resolve checks the key, then the body like the old parse: name, then employeeNo.
// shortcut: Huma reports a wrong JSON type of a field before this runs, so a body with a wrong type and a bad key (or
// two bad fields) can name another problem than zod did; upgrade by taking the fields as any, like tablet.hmValue.
func (in *ProfileInput) Resolve(ctx huma.Context) []error {
	if errs := in.KeyInput.Resolve(ctx); errs != nil {
		return errs
	}
	issue := func(path, text string) []error {
		return []error{&huma.ErrorDetail{Location: "body." + path, Message: text}}
	}
	if in.Body.Name == nil {
		return issue("name", missingText(ctx))
	}
	in.name = jsstr.Trim(*in.Body.Name)
	switch n := jsstr.CodePoints(in.name); {
	case n < minName:
		return issue("name", i18n.Tr(ctx.Context(), msgName))
	case n > maxName:
		return issue("name", i18n.Tr(ctx.Context(), msgLong))
	}
	if in.Body.EmployeeNo == nil {
		if !hasKey(in.RawBody, "employeeNo") {
			return issue("employeeNo", missingText(ctx))
		}
		return nil // null
	}
	// shortcut: JS toUpperCase uses full case mapping ("ß" becomes "SS"), Go does not; a NIK is ASCII, so only an exotic
	// letter can differ.
	nik := strings.ToUpper(jsstr.Trim(*in.Body.EmployeeNo))
	if !nikRe.MatchString(nik) {
		return issue("employeeNo", i18n.Tr(ctx.Context(), msgNik))
	}
	in.nik = &nik
	return nil
}

// hasKey reports whether the JSON object body has this key (null counts as present).
func hasKey(body []byte, key string) bool {
	var keys map[string]json.RawMessage
	if json.Unmarshal(body, &keys) != nil {
		return false
	}
	_, ok := keys[key]
	return ok
}

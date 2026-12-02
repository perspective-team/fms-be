package apperr_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/i18n"
)

func TestStatus(t *testing.T) {
	cases := map[apperr.Code]int{
		apperr.CodeUnauthorized: http.StatusUnauthorized,
		apperr.CodeForbidden:    http.StatusForbidden,
		apperr.CodeNotFound:     http.StatusNotFound,
		apperr.CodeBadRequest:   http.StatusBadRequest,
		apperr.CodeConflict:     http.StatusConflict,
		apperr.CodeValidation:   http.StatusBadRequest,
		apperr.CodeInternal:     http.StatusInternalServerError,
		apperr.Code("WHATEVER"): http.StatusInternalServerError,
	}
	for code, want := range cases {
		if got := apperr.Status(code); got != want {
			t.Errorf("Status(%s) = %d, want %d", code, got, want)
		}
	}
}

func TestCodeValues(t *testing.T) {
	want := map[apperr.Code]string{
		apperr.CodeUnauthorized: "UNAUTHORIZED", apperr.CodeForbidden: "FORBIDDEN",
		apperr.CodeNotFound: "NOT_FOUND", apperr.CodeBadRequest: "BAD_REQUEST",
		apperr.CodeConflict: "CONFLICT", apperr.CodeValidation: "VALIDATION", apperr.CodeInternal: "INTERNAL",
	}
	for code, s := range want {
		if string(code) != s {
			t.Errorf("code %q != %q", code, s)
		}
	}
}

func marshal(t *testing.T, err *apperr.Error) string {
	t.Helper()
	b, mErr := json.Marshal(err)
	if mErr != nil {
		t.Fatal(mErr)
	}
	return string(b)
}

func TestMarshalIndonesian(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		err  *apperr.Error
		want string
	}{
		{apperr.NotFound(ctx, "Unit"), `{"error":{"code":"NOT_FOUND","message":"Unit tidak ditemukan. Muat ulang halaman lalu coba lagi."}}`},
		{apperr.Unauthorized(ctx), `{"error":{"code":"UNAUTHORIZED","message":"Sesi berakhir. Silakan masuk lagi."}}`},
		{apperr.Forbidden(ctx), `{"error":{"code":"FORBIDDEN","message":"Akun ini tidak punya akses ke fitur tersebut. Minta admin menambah akses."}}`},
		{apperr.BadRequest("Salah"), `{"error":{"code":"BAD_REQUEST","message":"Salah"}}`},
		{apperr.Conflict("Bentrok"), `{"error":{"code":"CONFLICT","message":"Bentrok"}}`},
	}
	for _, c := range cases {
		if got := marshal(t, c.err); got != c.want {
			t.Errorf("got %s\nwant %s", got, c.want)
		}
	}
}

func TestMarshalEnglish(t *testing.T) {
	ctx := i18n.WithLocale(context.Background(), i18n.LocaleEN)
	cases := []struct {
		err  *apperr.Error
		want string
	}{
		{apperr.NotFound(ctx, "Unit"), `{"error":{"code":"NOT_FOUND","message":"Unit not found. Reload the page, then try again."}}`},
		{apperr.Unauthorized(ctx), `{"error":{"code":"UNAUTHORIZED","message":"Session ended. Please log in again."}}`},
		{apperr.Forbidden(ctx), `{"error":{"code":"FORBIDDEN","message":"This account has no access to that feature. Ask an admin to add access."}}`},
	}
	for _, c := range cases {
		if got := marshal(t, c.err); got != c.want {
			t.Errorf("got %s\nwant %s", got, c.want)
		}
	}
}

func TestErrorChain(t *testing.T) {
	cause := errors.New("db down")
	e := apperr.New(apperr.CodeInternal, "x", cause)
	if !errors.Is(e, cause) {
		t.Error("Unwrap should expose the cause")
	}
	if e.Error() != "x" || e.GetStatus() != http.StatusInternalServerError {
		t.Errorf("Error()=%q status=%d", e.Error(), e.GetStatus())
	}
	var target *apperr.Error
	if !errors.As(fmt.Errorf("wrap: %w", e), &target) || target.Code != apperr.CodeInternal {
		t.Error("errors.As should find *Error through wrapping")
	}
}

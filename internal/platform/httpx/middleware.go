// Package httpx wires Huma and the shared HTTP middleware (request id, locale, panic recovery).
package httpx

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"log/slog"
	"net/http"
	"runtime/debug"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/i18n"
)

// RequestIDHeader is the response header that carries the request id.
const RequestIDHeader = "X-Request-ID"

type requestIDKey struct{}

// RequestIDFrom returns the request id stored by RequestID, or "" outside a request.
func RequestIDFrom(ctx context.Context) string {
	id, _ := ctx.Value(requestIDKey{}).(string)
	return id
}

// RequestID gives every request a fresh random id (client-sent ids are ignored, so logs cannot be forged).
func RequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := rand.Text()
		w.Header().Set(RequestIDHeader, id)
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), requestIDKey{}, id)))
	})
}

// Locale stores the display language in the request context. The old backend's cookie decides;
// Accept-Language is used only when the cookie is absent (Android).
func Locale(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		loc := i18n.FromAcceptLanguage(r.Header.Get("Accept-Language"))
		if c, err := r.Cookie(i18n.LocaleCookie); err == nil {
			loc = i18n.ParseLocale(c.Value)
		}
		next.ServeHTTP(w, r.WithContext(i18n.WithLocale(r.Context(), loc)))
	})
}

// Recover turns a panic into the INTERNAL error response and keeps the server alive.
func Recover(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer recoverPanic(w, r)
		next.ServeHTTP(w, r)
	})
}

// recoverPanic must be the deferred function itself, otherwise recover() returns nil.
func recoverPanic(w http.ResponseWriter, r *http.Request) {
	v := recover()
	if v == nil {
		return
	}
	// net/http uses this sentinel to abort silently, so pass it on untouched.
	if v == http.ErrAbortHandler {
		panic(v)
	}
	slog.ErrorContext(r.Context(), "panic recovered",
		"request_id", RequestIDFrom(r.Context()), "panic", v, "stack", string(debug.Stack()))
	writeError(w, apperr.New(apperr.CodeInternal, apperr.InternalMessage, nil))
}

func writeError(w http.ResponseWriter, e *apperr.Error) {
	b, err := json.Marshal(e)
	if err != nil { // unreachable: Error holds only strings
		http.Error(w, apperr.InternalMessage, http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(e.GetStatus())
	_, _ = w.Write(b)
}

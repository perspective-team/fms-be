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

// Wrap applies RequestID (outermost, so every log line has an id), Locale, then Recover.
func Wrap(h http.Handler) http.Handler {
	return RequestID(Locale(Recover(h)))
}

// startedWriter remembers whether the response has begun, so Recover knows if a JSON error can still be sent.
type startedWriter struct {
	http.ResponseWriter
	started bool
}

func (s *startedWriter) WriteHeader(code int) {
	s.started = true
	s.ResponseWriter.WriteHeader(code)
}

func (s *startedWriter) Write(b []byte) (int, error) {
	s.started = true
	return s.ResponseWriter.Write(b)
}

// Flush keeps streaming (SSE) working through the wrapper.
func (s *startedWriter) Flush() {
	s.started = true
	_ = http.NewResponseController(s.ResponseWriter).Flush() // not flushable means nothing to flush
}

// Unwrap lets http.ResponseController reach the real writer.
func (s *startedWriter) Unwrap() http.ResponseWriter { return s.ResponseWriter }

// Recover turns a panic into the INTERNAL error response and keeps the server alive.
// If the response already started, it logs and aborts the connection instead of appending JSON to it.
func Recover(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sw := &startedWriter{ResponseWriter: w}
		defer recoverPanic(sw, r)
		next.ServeHTTP(sw, r)
	})
}

// recoverPanic must be the deferred function itself, otherwise recover() returns nil.
func recoverPanic(w *startedWriter, r *http.Request) {
	v := recover()
	if v == nil {
		return
	}
	// net/http uses this sentinel to abort silently, so pass it on untouched.
	if v == http.ErrAbortHandler {
		panic(v)
	}
	slog.ErrorContext(r.Context(), "panic recovered", "request_id", RequestIDFrom(r.Context()),
		"response_started", w.started, "panic", v, "stack", string(debug.Stack()))
	if w.started {
		panic(http.ErrAbortHandler)
	}
	writeError(w, apperr.New(apperr.CodeInternal, apperr.InternalMessage, nil))
}

func writeError(w http.ResponseWriter, e *apperr.Error) { writeErrorStatus(w, e.GetStatus(), e) }

func writeErrorStatus(w http.ResponseWriter, status int, e *apperr.Error) {
	b, err := json.Marshal(e)
	if err != nil { // unreachable: Error holds only strings
		http.Error(w, apperr.InternalMessage, http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(b)
}

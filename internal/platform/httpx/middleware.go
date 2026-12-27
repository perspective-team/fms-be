// Package httpx wires Huma and the shared HTTP middleware (request id, locale, panic recovery).
package httpx

import (
	"context"
	"crypto/rand"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strings"
	"time"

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

// Client header of the Android app (same value and matching as tablet.AndroidClient, D-P4-3).
const (
	clientHeader  = "X-FMS-Client"
	androidClient = "android"
)

// Locale stores the display language in the request context. The old backend's cookie decides first
// (a missing or unknown value means Indonesian). Without the cookie, an Android request (D-P4-5: it has
// `Authorization: Bearer`; Q-P4-4: or the header `X-FMS-Client: android`, because the login has no Bearer yet)
// uses the primary Accept-Language tag, `en` is English. Web requests without them stay Indonesian.
func Locale(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		loc := i18n.LocaleID
		if c, err := r.Cookie(i18n.LocaleCookie); err == nil {
			loc = i18n.ParseLocale(c.Value)
		} else if isAndroid(r) {
			loc = i18n.ParseLocale(primaryLanguage(r.Header.Get("Accept-Language")))
		}
		next.ServeHTTP(w, r.WithContext(i18n.WithLocale(r.Context(), loc)))
	})
}

func isAndroid(r *http.Request) bool {
	if _, ok := BearerToken(r.Header.Get("Authorization")); ok {
		return true
	}
	return strings.EqualFold(r.Header.Get(clientHeader), androidClient)
}

// BearerToken parses an Authorization header value: ok when the scheme is Bearer (case-insensitive, RFC 9110
// section 11.1), token is the credentials with spaces trimmed (may be ""). Locale and internal/auth both use it.
func BearerToken(h string) (token string, ok bool) {
	scheme, rest, _ := strings.Cut(h, " ")
	if !strings.EqualFold(scheme, "Bearer") {
		return "", false
	}
	return strings.Trim(rest, " "), true
}

// primaryLanguage is the primary subtag of the first Accept-Language entry, lower case ("en-US;q=0.9" gives "en").
func primaryLanguage(h string) string {
	first, _, _ := strings.Cut(h, ",")
	first, _, _ = strings.Cut(first, ";")
	first, _, _ = strings.Cut(first, "-")
	return strings.ToLower(strings.TrimSpace(first))
}

// SecurityHeaders sends the same four headers as the old Next.js config on every response.
func SecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
		h.Set("X-Frame-Options", "SAMEORIGIN")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(self)")
		next.ServeHTTP(w, r)
	})
}

// statusWriter records the status for the access log (200 until a handler says otherwise, like net/http).
type statusWriter struct {
	http.ResponseWriter
	status int
}

func (s *statusWriter) WriteHeader(code int) {
	s.status = code
	s.ResponseWriter.WriteHeader(code)
}

// Unwrap lets http.ResponseController (Flush for SSE) reach the real writer.
func (s *statusWriter) Unwrap() http.ResponseWriter { return s.ResponseWriter }

// AccessLog writes one line per request when it ends, also when the handler panics.
func AccessLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		defer logRequest(r, sw, start)
		next.ServeHTTP(sw, r)
	})
}

// statusClientClosed is nginx's 499: the client left before the answer. Only in the access log, never sent.
const statusClientClosed = 499

func logRequest(r *http.Request, sw *statusWriter, start time.Time) {
	status := sw.status
	// Reads only: other methods ignore the client's cancel (detachWrites), so their 500 is real.
	if read := r.Method == http.MethodGet || r.Method == http.MethodHead; read && status == http.StatusInternalServerError && clientGone(r.Context()) {
		status = statusClientClosed
	}
	slog.InfoContext(r.Context(), "request", "request_id", RequestIDFrom(r.Context()),
		"method", r.Method, "path", r.URL.Path, "status", status, "duration", time.Since(start).String())
}

// Wrap applies RequestID (outermost, so every log line has an id), AccessLog, SecurityHeaders, Locale, then Recover.
func Wrap(h http.Handler) http.Handler {
	return RequestID(AccessLog(SecurityHeaders(Locale(Recover(h)))))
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
	// MarshalJSON, not json.Marshal, which would HTML-escape again
	b, err := e.MarshalJSON()
	if err != nil { // unreachable: Error holds only strings
		http.Error(w, apperr.InternalMessage, http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(b)
}

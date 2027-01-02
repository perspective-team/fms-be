package ingest

import (
	"crypto/subtle"
	"errors"
	"io"
	"net/http"
	"strconv"
)

const (
	// WebhookPath is the address McEasy sends to, followed by /<token> when a token is set.
	WebhookPath  = "/webhooks/mceasy"
	healthPath   = "/health"
	maxBodyBytes = 1 << 20
)

// NewHandler serves the webhook and GET /health. With a token the address is /webhooks/mceasy/<token> and the address
// without it is 404. Not a Huma api: the callers are McEasy and a health check, and the body must be read as sent.
func NewHandler(g *Ingest, token string) http.Handler {
	webhook := WebhookPath
	if token != "" {
		webhook += "/" + token
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.EscapedPath()
		if r.Method == http.MethodGet && path == healthPath {
			reply(w, http.StatusOK)
			return
		}
		if subtle.ConstantTimeCompare([]byte(path), []byte(webhook)) != 1 {
			reply(w, http.StatusNotFound)
			return
		}
		switch r.Method {
		case http.MethodGet, http.MethodHead: // McEasy can check the address before it sends events
			reply(w, http.StatusOK)
		case http.MethodPost:
			body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
			var tooLarge *http.MaxBytesError
			switch {
			case errors.As(err, &tooLarge):
				reply(w, http.StatusRequestEntityTooLarge)
			case err != nil:
				reply(w, http.StatusBadRequest) // the sender left halfway
			default:
				reply(w, g.Receive(r.Context(), r.Header, body))
			}
		default:
			reply(w, http.StatusMethodNotAllowed)
		}
	})
}

func reply(w http.ResponseWriter, status int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, `{"ok":`+strconv.FormatBool(status < http.StatusBadRequest)+`}`)
}

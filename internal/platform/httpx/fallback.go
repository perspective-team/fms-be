package httpx

import (
	"net/http"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/i18n"
)

// probe records the status and headers the mux would answer with, and drops the body.
type probe struct {
	header http.Header
	code   int
}

func (p *probe) Header() http.Header         { return p.header }
func (p *probe) Write(b []byte) (int, error) { return len(b), nil }
func (p *probe) WriteHeader(code int) {
	if p.code == 0 {
		p.code = code
	}
}

// JSONFallback serves mux, but answers an unknown path (404) or a wrong method (405) with the JSON error
// contract instead of the mux's plain text. The old Next.js backend sent an HTML 404 and an empty 405;
// Android needs JSON, so the status stays and only the body differs.
func JSONFallback(mux *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h, pattern := mux.Handler(r)
		if pattern != "" {
			mux.ServeHTTP(w, r) // not h.ServeHTTP: only the mux sets the path values
			return
		}
		p := &probe{header: http.Header{}}
		h.ServeHTTP(p, r)
		switch p.code {
		case http.StatusNotFound:
			writeError(w, apperr.New(apperr.CodeNotFound, i18n.Tr(r.Context(), "Alamat tidak ditemukan. Periksa URL yang dipanggil."), nil))
		case http.StatusMethodNotAllowed:
			allow := p.header.Get("Allow")
			w.Header().Set("Allow", allow)
			// The old backend has no code for a wrong method and fms-be adds no code outside the contract, so a 405 carries BAD_REQUEST with the right status.
			writeErrorStatus(w, http.StatusMethodNotAllowed,
				apperr.BadRequest(i18n.Tr(r.Context(), "Metode permintaan tidak didukung untuk alamat ini. Gunakan: {0}.", allow)))
		default:
			mux.ServeHTTP(w, r) // for example the mux's own redirect to a canonical path
		}
	})
}

package httpapi

import (
	"net/http"
	"strings"

	"github.com/wouterdamman/home-finance/internal/httpsec"
)

// maxJSONBody caps a JSON request body. json.Decoder buffers a whole top-level
// value before unmarshalling, so without this an uncapped body is fully
// resident in memory and a single request can OOM the pod. Generous for the
// largest legitimate payload (a category reorder carrying every category id).
const maxJSONBody = 1 << 20 // 1 MiB

// bodyLimit caps request bodies for the routes it wraps. Multipart requests are
// skipped: the xlsx-import and avatar-upload handlers install their own,
// deliberately larger, MaxBytesReader before parsing the form.
func bodyLimit(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions, http.MethodDelete:
		default:
			if !strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
				r.Body = http.MaxBytesReader(w, r.Body, maxJSONBody)
			}
		}
		next.ServeHTTP(w, r)
	})
}

// SecurityHeaders is the shared header middleware; it lives in httpsec so
// cmd/web can use it without linking the API's dependencies.
var SecurityHeaders = httpsec.SecurityHeaders

// APIPermissionsPolicy is what the API (and the SPA when served by it) sends.
const APIPermissionsPolicy = "camera=(), microphone=(), geolocation=(), interest-cohort=()"

// apiNotFound returns a JSON 404 for unmatched /api paths. chi propagates the
// root router's NotFound handler into already-registered sub-routers, so
// without this an unknown /api path falls through to the SPA handler and
// answers 200 + index.html — which a fetch client then fails to parse as JSON,
// reporting a syntax error instead of a missing endpoint.
func apiNotFound(w http.ResponseWriter, r *http.Request) {
	Error(w, http.StatusNotFound, "not_found", "no such endpoint")
}

// apiMethodNotAllowed keeps the sibling failure mode consistent: chi's default
// 405 writes an empty body, so a client sees neither JSON nor an explanation.
func apiMethodNotAllowed(w http.ResponseWriter, r *http.Request) {
	Error(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed for this endpoint")
}

// noStore keeps token-authenticated responses out of shared caches. The JSON
// helper sets it too, but the auth middleware's 401/403s bypass JSON, so
// this must run before RequireIntegrationToken.
func noStore(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

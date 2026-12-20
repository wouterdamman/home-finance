package httpapi

import (
	"github.com/wouterdamman/home-finance/internal/httpsec"

	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSecurityHeadersAPIOutputUnchanged(t *testing.T) {
	h := SecurityHeaders(APIPermissionsPolicy)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	want := map[string]string{
		"Content-Security-Policy":   httpsec.ContentSecurityPolicy,
		"X-Content-Type-Options":    "nosniff",
		"X-Frame-Options":           "DENY",
		"Referrer-Policy":           "same-origin",
		"Permissions-Policy":        "camera=(), microphone=(), geolocation=(), interest-cohort=()",
		"Strict-Transport-Security": "max-age=31536000; includeSubDomains",
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/me", nil))
	for k, v := range want {
		if got := rec.Header().Get(k); got != v {
			t.Errorf("%s = %q, want %q", k, got, v)
		}
	}
}

func TestSecurityHeadersSkipsCSPOnDocs(t *testing.T) {
	h := SecurityHeaders(APIPermissionsPolicy)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/docs", nil))
	if got := rec.Header().Get("Content-Security-Policy"); got != "" {
		t.Errorf("CSP on /api/docs = %q, want none", got)
	}
	if rec.Header().Get("X-Frame-Options") != "DENY" {
		t.Error("other headers must still be set on /api/docs")
	}
}

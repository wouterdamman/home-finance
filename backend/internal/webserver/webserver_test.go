package webserver

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	must := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.MkdirAll(filepath.Join(dir, "assets"), 0o755))
	must(os.WriteFile(filepath.Join(dir, "index.html"), []byte(`<div id="root"></div>`), 0o644))
	must(os.WriteFile(filepath.Join(dir, "sw.js"), []byte("//sw"), 0o644))
	must(os.WriteFile(filepath.Join(dir, "manifest.webmanifest"), []byte("{}"), 0o644))
	must(os.WriteFile(filepath.Join(dir, "assets", "app-abc.js"), []byte("console.log(1)"), 0o644))
	return dir
}

// backendStub records the path it saw and answers with its own headers, so the
// tests can tell proxied responses from static ones.
func backendStub(t *testing.T, seen *[]string) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*seen = append(*seen, r.URL.Path+"|"+r.Header.Get("X-Forwarded-For"))
		w.Header().Set("X-Backend", "yes")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"error":{"code":"unauthorized"}}`)
	}))
	t.Cleanup(s.Close)
	return s
}

func newHandler(t *testing.T, seen *[]string) http.Handler {
	t.Helper()
	b := backendStub(t, seen)
	u, err := url.Parse(b.URL)
	if err != nil {
		t.Fatal(err)
	}
	return New(fixture(t), u)
}

func do(h http.Handler, method, target string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(method, target, nil)
	req.RemoteAddr = "10.1.2.3:555"
	h.ServeHTTP(rec, req)
	return rec
}

func TestPrefixRouting(t *testing.T) {
	var seen []string
	h := newHandler(t, &seen)

	proxied := []string{"/api/me", "/auth/login", "/integrations/x", "/api", "/api/", "/foo/../api/x", "/foo/%2e%2e/api/x", "//api/x", "/./api/x", "/auth/../api/me"}
	for _, p := range proxied {
		seen = nil
		rec := do(h, "GET", p)
		if rec.Header().Get("X-Backend") != "yes" || len(seen) != 1 {
			t.Errorf("%s should be proxied (status %d, seen %v)", p, rec.Code, seen)
		}
	}

	static := []string{"/", "/readyz", "/healthz2", "/apix", "/api-docs", "/authx", "/dashboard", "/assets/../api2", "/foo/..%2fbar"}
	for _, p := range static {
		seen = nil
		rec := do(h, "GET", p)
		if rec.Header().Get("X-Backend") != "" || len(seen) != 0 {
			t.Errorf("%s must not be proxied (seen %v)", p, seen)
		}
		if p == "/readyz" && !strings.Contains(rec.Body.String(), `id="root"`) {
			t.Errorf("/readyz should be the SPA, got %q", rec.Body.String())
		}
	}
}

func TestForwardedPathIsCleaned(t *testing.T) {
	var seen []string
	h := newHandler(t, &seen)
	do(h, "GET", "/foo/../api/x")
	if len(seen) != 1 || !strings.HasPrefix(seen[0], "/api/x|") {
		t.Fatalf("backend saw %v, want /api/x", seen)
	}
	seen = nil
	do(h, "GET", "/api/x/")
	if !strings.HasPrefix(seen[0], "/api/x/|") {
		t.Fatalf("trailing slash lost: %v", seen)
	}
}

func TestForwardedForAppended(t *testing.T) {
	var seen []string
	h := newHandler(t, &seen)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/me", nil)
	req.RemoteAddr = "10.1.2.3:555"
	req.Header.Set("X-Forwarded-For", "203.0.113.9")
	h.ServeHTTP(rec, req)
	if !strings.HasSuffix(seen[0], "|203.0.113.9, 10.1.2.3") {
		t.Fatalf("X-Forwarded-For = %q", seen[0])
	}
}

func TestHeadersStaticVsProxied(t *testing.T) {
	var seen []string
	h := newHandler(t, &seen)

	st := do(h, "GET", "/")
	if st.Header().Get("Content-Security-Policy") == "" {
		t.Error("static response missing CSP")
	}
	if got := st.Header().Get("Permissions-Policy"); got != PermissionsPolicy || !strings.Contains(got, "geolocation=(self)") {
		t.Errorf("Permissions-Policy = %q", got)
	}

	px := do(h, "GET", "/api/me")
	if px.Code != 401 {
		t.Errorf("proxied status = %d", px.Code)
	}
	if px.Header().Get("Content-Security-Policy") != "" || px.Header().Get("Permissions-Policy") != "" {
		t.Error("proxied response must keep the backend's headers untouched")
	}
}

func TestCacheHeaders(t *testing.T) {
	var seen []string
	h := newHandler(t, &seen)
	cases := map[string]string{
		"/assets/app-abc.js":    "public, max-age=31536000, immutable",
		"/assets/missing.js":    "no-cache", // falls back to index.html
		"/":                     "no-cache",
		"/sw.js":                "no-cache",
		"/manifest.webmanifest": "no-cache",
		"/some/spa/route":       "no-cache",
	}
	for p, want := range cases {
		if got := do(h, "GET", p).Header().Get("Cache-Control"); got != want {
			t.Errorf("%s Cache-Control = %q, want %q", p, got, want)
		}
	}
}

func TestBadGatewayWhenBackendDown(t *testing.T) {
	b := httptest.NewServer(http.NotFoundHandler())
	u, _ := url.Parse(b.URL)
	b.Close()
	h := New(fixture(t), u)
	rec := do(h, "GET", "/api/me")
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("status = %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `"code":"bad_gateway"`) || !strings.Contains(rec.Header().Get("Content-Type"), "application/json") {
		t.Errorf("body = %q, ct = %q", rec.Body.String(), rec.Header().Get("Content-Type"))
	}
}

func TestHealthzIsLocal(t *testing.T) {
	var seen []string
	h := newHandler(t, &seen)
	rec := do(h, "GET", "/healthz")
	if rec.Code != 200 || len(seen) != 0 {
		t.Errorf("healthz status %d, backend hits %v", rec.Code, seen)
	}
}

func TestParseBackendURL(t *testing.T) {
	for _, bad := range []string{"", "api:8080", "ftp://x", "http://", "://x", "/relative"} {
		if _, err := ParseBackendURL(bad); err == nil {
			t.Errorf("ParseBackendURL(%q) should fail", bad)
		}
	}
	for _, ok := range []string{"http://api:8080", "https://example.com/base", "http://svc.ns.svc:80"} {
		if _, err := ParseBackendURL(ok); err != nil {
			t.Errorf("ParseBackendURL(%q): %v", ok, err)
		}
	}
}

// Package webserver is the production front door: it serves the built SPA and
// reverse-proxies the API prefixes to the backend pods. It exists so the
// frontend ships as its own image and pod, without pulling nginx (and its
// config language, CVE stream and non-distroless base) into the stack.
package webserver

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/wouterdamman/home-finance/internal/httpsec"
)

// PermissionsPolicy for static responses. Unlike the API, geolocation is
// allowed for the page itself: the theme feature uses it.
const PermissionsPolicy = "camera=(), microphone=(), geolocation=(self), interest-cohort=()"

// proxiedPrefixes are the only paths that reach the backend. Everything else
// (notably the backend's own /healthz and /readyz) is answered here.
var proxiedPrefixes = []string{"/api", "/auth"}

// ParseBackendURL validates BACKEND_URL: an absolute http(s) URL with a host.
func ParseBackendURL(raw string) (*url.URL, error) {
	if raw == "" {
		return nil, fmt.Errorf("BACKEND_URL is required")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("BACKEND_URL: %w", err)
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("BACKEND_URL must be an absolute http(s) URL, got %q", raw)
	}
	return u, nil
}

// New builds the handler. staticDir must be the built SPA; backend the API.
func New(staticDir string, backend *url.URL) http.Handler {
	static := httpsec.SecurityHeaders(PermissionsPolicy)(cacheControl(staticDir, httpsec.SPAHandler(staticDir)))

	proxy := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			// The decision and the forwarded path both use the cleaned path, so
			// the backend routes exactly what was matched here.
			cleaned := cleanPath(pr.In.URL.Path)
			pr.SetURL(backend)
			pr.Out.URL.Path = singleJoin(backend.Path, cleaned)
			// RawPath is dropped, so an encoded slash (%2F) reaches the API as a
			// real "/". No API route takes a path parameter that may contain
			// one; if one ever does, it must come in the query string instead.
			// Query parameters ReverseProxy cannot parse (e.g. with ";") are
			// dropped too.
			pr.Out.URL.RawPath = ""
			// Behind the Gateway the real client is in the incoming
			// X-Forwarded-*; keep those as the base SetXForwarded appends to
			// instead of replacing them with this pod's view (the Gateway's IP,
			// scheme http). These headers are client-controlled as far as this
			// pod knows: the API reads none of them today. If it ever does, the
			// trust boundary is the Gateway, not this proxy; other pods can
			// reach the web pods and set them too.
			pr.Out.Header["X-Forwarded-For"] = pr.In.Header["X-Forwarded-For"]
			pr.Out.Header.Del("Forwarded")
			pr.SetXForwarded()
			if v := pr.In.Header.Get("X-Forwarded-Proto"); v != "" {
				pr.Out.Header.Set("X-Forwarded-Proto", v)
			}
			if v := pr.In.Header.Get("X-Forwarded-Host"); v != "" {
				pr.Out.Header.Set("X-Forwarded-Host", v)
			}
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			// A client that went away is not an upstream failure; there is
			// nobody left to send a 502 to either.
			if errors.Is(err, context.Canceled) {
				slog.Debug("client canceled proxied request", "path", r.URL.Path)
				return
			}
			slog.Error("upstream error", "path", r.URL.Path, "err", err)
			// Same body shape as the API's own JSON errors.
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusBadGateway)
			_, _ = io.WriteString(w, `{"error":{"code":"bad_gateway","message":"backend unavailable"}}`+"\n")
		},
	}

	// A plain handler, not http.ServeMux: the mux 307-redirects any path that
	// is not already clean, so a traversal attempt would be bounced instead of
	// being decided on its cleaned form here.
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cleaned := cleanPath(r.URL.Path)
		switch {
		case cleaned == "/healthz" && (r.Method == http.MethodGet || r.Method == http.MethodHead):
			w.WriteHeader(http.StatusOK)
		case isProxied(cleaned):
			proxy.ServeHTTP(w, r)
		default:
			static.ServeHTTP(w, r)
		}
	})
}

// cleanPath normalises the path the way the router would see it after
// resolving dot segments, keeping a trailing slash (chi treats /x and /x/
// differently, and the backend must see what the client sent).
func cleanPath(p string) string {
	c := path.Clean("/" + p)
	if strings.HasSuffix(p, "/") && c != "/" {
		c += "/"
	}
	return c
}

func isProxied(cleaned string) bool {
	for _, p := range proxiedPrefixes {
		if cleaned == p || strings.HasPrefix(cleaned, p+"/") {
			return true
		}
	}
	return false
}

func singleJoin(base, p string) string {
	return strings.TrimSuffix(base, "/") + p
}

// cacheControl sets Cache-Control on static responses. Vite fingerprints
// everything under /assets/, so those are immutable for a year; everything
// else (index.html, SPA fallbacks, the service worker, the manifest) must be
// revalidated or an installed PWA would keep running a stale shell.
//
// A missing /assets/ file falls back to index.html; caching that as immutable
// would poison the URL for a year, so immutable is decided up front on the
// file actually existing (not from the response, which a 304 leaves bare).
func cacheControl(staticDir string, next http.Handler) http.Handler {
	root, err := filepath.Abs(staticDir)
	if err != nil {
		root = staticDir
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cleaned := cleanPath(r.URL.Path)
		cc := "no-cache"
		if strings.HasPrefix(cleaned, "/assets/") && !strings.HasSuffix(cleaned, "/") {
			if st, err := os.Stat(filepath.Join(root, filepath.FromSlash(cleaned))); err == nil && !st.IsDir() {
				cc = "public, max-age=31536000, immutable"
			}
		}
		w.Header().Set("Cache-Control", cc)
		next.ServeHTTP(w, r)
	})
}

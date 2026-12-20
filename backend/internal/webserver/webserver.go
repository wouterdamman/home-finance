// Package webserver is the production front door: it serves the built SPA and
// reverse-proxies the API prefixes to the backend pods. It exists so the
// frontend ships as its own image and pod, without pulling nginx (and its
// config language, CVE stream and non-distroless base) into the stack.
package webserver

import (
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path"
	"strings"

	"github.com/wouterdamman/home-finance/internal/httpapi"
)

// PermissionsPolicy for static responses. Unlike the API, geolocation is
// allowed for the page itself: the theme feature uses it.
const PermissionsPolicy = "camera=(), microphone=(), geolocation=(self), interest-cohort=()"

// proxiedPrefixes are the only paths that reach the backend. Everything else
// (notably the backend's own /healthz and /readyz) is answered here.
var proxiedPrefixes = []string{"/api", "/auth", "/integrations"}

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
	static := httpapi.SecurityHeaders(PermissionsPolicy)(cacheControl(httpapi.SPAHandler(staticDir)))

	proxy := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			// The decision and the forwarded path both use the cleaned path, so
			// the backend routes exactly what was matched here.
			cleaned := cleanPath(pr.In.URL.Path)
			pr.SetURL(backend)
			pr.Out.URL.Path = singleJoin(backend.Path, cleaned)
			pr.Out.URL.RawPath = ""
			// Behind the Gateway the real client is in the incoming
			// X-Forwarded-*; keep those as the base SetXForwarded appends to
			// instead of replacing them with this pod's view (the Gateway's IP,
			// scheme http).
			pr.Out.Header["X-Forwarded-For"] = pr.In.Header["X-Forwarded-For"]
			pr.SetXForwarded()
			if v := pr.In.Header.Get("X-Forwarded-Proto"); v != "" {
				pr.Out.Header.Set("X-Forwarded-Proto", v)
			}
			if v := pr.In.Header.Get("X-Forwarded-Host"); v != "" {
				pr.Out.Header.Set("X-Forwarded-Host", v)
			}
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			slog.Error("upstream error", "path", r.URL.Path, "err", err)
			httpapi.Error(w, http.StatusBadGateway, "bad_gateway", "backend unavailable")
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
// A missing /assets/ file falls back to index.html (HTML, 200); caching that
// as immutable would poison the URL for a year, so immutable only applies to
// non-HTML responses.
func cacheControl(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(&cacheWriter{ResponseWriter: w, assets: strings.HasPrefix(cleanPath(r.URL.Path), "/assets/")}, r)
	})
}

type cacheWriter struct {
	http.ResponseWriter
	assets bool
	done   bool
}

func (c *cacheWriter) WriteHeader(status int) {
	if !c.done {
		c.done = true
		h := c.Header()
		html := strings.HasPrefix(h.Get("Content-Type"), "text/html")
		ok := status == http.StatusOK || status == http.StatusPartialContent || status == http.StatusNotModified
		if c.assets && ok && !html {
			h.Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			h.Set("Cache-Control", "no-cache")
		}
	}
	c.ResponseWriter.WriteHeader(status)
}

func (c *cacheWriter) Write(b []byte) (int, error) {
	if !c.done {
		c.WriteHeader(http.StatusOK)
	}
	return c.ResponseWriter.Write(b)
}

// Unwrap lets http.ResponseController (and ServeContent's optimisations) reach
// the underlying writer.
func (c *cacheWriter) Unwrap() http.ResponseWriter { return c.ResponseWriter }

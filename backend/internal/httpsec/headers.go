// Package httpsec holds the HTTP pieces shared by the API and the web
// server: security headers and static SPA serving. It must import only the
// standard library, so cmd/web does not link the API's dependency tree
// (enforced by TestWebBinaryDependsOnStdlibOnly in internal/webserver).
package httpsec

import "net/http"

// contentSecurityPolicy for the SPA and API. The frontend bundle is entirely
// self-contained — no CDN, no external font, image or API host (verified across
// index.html and the whole src tree) — so 'self' needs no exceptions. Mantine
// injects runtime <style> elements, hence 'unsafe-inline' for styles only;
// scripts need no such relaxation because the Vite production build evaluates
// no inline or dynamic code.
const ContentSecurityPolicy = "default-src 'self'; " +
	"script-src 'self'; " +
	"style-src 'self' 'unsafe-inline'; " +
	"img-src 'self' data: blob:; " +
	"font-src 'self' data:; " +
	"connect-src 'self'; " +
	"object-src 'none'; " +
	"base-uri 'none'; " +
	"form-action 'self'; " +
	"frame-ancestors 'none'"

// SecurityHeaders returns middleware that sets the response headers the app previously shipped without
// entirely. frame-ancestors/X-Frame-Options is the load-bearing one: most
// mutations are not step-up-reauth gated, so without it a logged-in user can be
// clickjacked into a one-click destructive action through a framing page — and
// the X-Requested-With CSRF control does not help there, because the click
// happens inside the real origin.
//
// /api/docs sets its own policy (it renders a third-party API-reference bundle)
// and is skipped here.
//
// Used by both binaries, so the API and cmd/web send the identical set; only
// Permissions-Policy differs per binary.
func SecurityHeaders(permissionsPolicy string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/docs" {
				w.Header().Set("Content-Security-Policy", ContentSecurityPolicy)
			}
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("X-Frame-Options", "DENY")
			w.Header().Set("Referrer-Policy", "same-origin")
			w.Header().Set("Permissions-Policy", permissionsPolicy)
			w.Header().Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
			next.ServeHTTP(w, r)
		})
	}
}

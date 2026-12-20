package webserver

import (
	"os/exec"
	"strings"
	"testing"
)

// TestWebBinaryDependsOnStdlibOnly keeps cmd/web free of third-party modules.
// The web image's scan and SBOM should only ever report the Go standard
// library; importing internal/httpapi (or anything that pulls pgx, chi, oidc,
// excelize, ...) would silently put the API's whole CVE surface in it.
func TestWebBinaryDependsOnStdlibOnly(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go tool not on PATH")
	}
	out, err := exec.Command("go", "list", "-deps", "-f", "{{if not .Standard}}{{.ImportPath}}{{end}}", "../../cmd/web").CombinedOutput()
	if err != nil {
		t.Fatalf("go list: %v\n%s", err, out)
	}
	const self = "github.com/wouterdamman/home-finance/"
	for _, pkg := range strings.Fields(string(out)) {
		if !strings.HasPrefix(pkg, self) {
			t.Errorf("cmd/web depends on non-stdlib package %s", pkg)
		}
	}
}

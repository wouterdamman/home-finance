//go:build integration

package httpapi_test

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"testing"

	"github.com/wouterdamman/home-finance/internal/backup"
)

func restoreUpload(t *testing.T, c *apiClient, fields map[string]string, file []byte) *http.Response {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, v := range fields {
		if err := mw.WriteField(k, v); err != nil {
			t.Fatalf("write field: %v", err)
		}
	}
	if file != nil {
		fw, err := mw.CreateFormFile("file", "backup.json")
		if err != nil {
			t.Fatalf("create form file: %v", err)
		}
		fw.Write(file)
	}
	mw.Close()
	req, err := http.NewRequest(http.MethodPost, c.srv.URL+"/api/restore", &buf)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	resp, err := c.hc.Do(req)
	if err != nil {
		t.Fatalf("POST /api/restore: %v", err)
	}
	return resp
}

// The restore itself is exercised in internal/backup against scratch
// databases, because a successful one replaces everything. Here only what
// leaves the shared database alone: the download, and every refusal.
func TestBackupDownloadAndRestoreRefusals(t *testing.T) {
	srv, pool := newIntegrationServer(t)
	c := newAPIClient(t, srv)

	resp := c.do(http.MethodGet, "/api/backup", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/backup: want 200, got %d", resp.StatusCode)
	}
	if cd := resp.Header.Get("Content-Disposition"); cd == "" {
		t.Errorf("backup download has no Content-Disposition")
	}
	var doc backup.Document
	c.decode(resp, &doc)
	if doc.Format != backup.Format || doc.Version != backup.Version {
		t.Errorf("backup header: got format %q version %d", doc.Format, doc.Version)
	}
	for _, name := range backup.TableNames() {
		if _, ok := doc.Tables[name]; !ok {
			t.Errorf("backup has no %s table", name)
		}
	}
	for _, name := range backup.Excluded {
		if _, ok := doc.Tables[name]; ok {
			t.Errorf("backup must not carry %s", name)
		}
	}

	pots := countRows(t, pool, `SELECT count(*) FROM pots`)
	wantStatus(t, c, restoreUpload(t, c, nil, []byte(`{}`)), "restore without confirmation", http.StatusBadRequest, "confirm_replace")
	wantStatus(t, c, restoreUpload(t, c, map[string]string{"replace": "true"}, nil), "restore without a file", http.StatusBadRequest, "bad_request")
	wantStatus(t, c, restoreUpload(t, c, map[string]string{"replace": "true"}, []byte(`not a backup`)), "restore of a non-backup", http.StatusBadRequest, "restore_invalid")
	wantStatus(t, c, restoreUpload(t, c, map[string]string{"replace": "true"}, []byte(`{"format":"home-finance-backup","version":1,"schemaVersion":999999}`)),
		"restore of a newer backup", http.StatusBadRequest, "restore_invalid")
	if after := countRows(t, pool, `SELECT count(*) FROM pots`); after != pots {
		t.Errorf("refused restores changed the pots table: %d rows before, %d after", pots, after)
	}
}

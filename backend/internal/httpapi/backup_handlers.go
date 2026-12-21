package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/wouterdamman/home-finance/internal/backup"
)

// maxRestoreUploadBytes caps an uploaded backup. A year of a busy household
// is well under a megabyte of JSON, so this leaves decades of room.
const maxRestoreUploadBytes = 64 << 20

// handleBackup returns every app table as one JSON document. It needs a fresh
// reauth: the file is the household's complete financial history in one piece.
func (s *Server) handleBackup(w http.ResponseWriter, r *http.Request) {
	if !s.requireFreshReauth(w, r) {
		return
	}
	ctx := r.Context()
	doc, err := backup.Export(ctx, s.pool)
	if err != nil {
		dbError(w, "backup.export", err)
		return
	}
	body, err := json.Marshal(doc)
	if err != nil {
		dbError(w, "backup.marshal", err)
		return
	}
	s.auditLog(ctx, "backup.export", "backup", 0, map[string]any{"rows": doc.Summary.Rows, "schemaVersion": doc.SchemaVersion})

	filename := fmt.Sprintf("home-finance-backup-%s.json", time.Now().Format("2006-01-02"))
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	w.Header().Set("Cache-Control", "no-store")
	if _, err := w.Write(body); err != nil {
		slog.Warn("backup: write response", "err", err)
	}
}

// handleRestore replaces all app data with an uploaded backup.
func (s *Server) handleRestore(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxRestoreUploadBytes)
	if err := r.ParseMultipartForm(maxRestoreUploadBytes); err != nil {
		Error(w, http.StatusBadRequest, "bad_request", "file too large or malformed upload")
		return
	}
	// There is no partial restore, so there is no way to call this without
	// saying so: everything currently in the app is replaced.
	if r.FormValue("replace") != "true" {
		Error(w, http.StatusBadRequest, "confirm_replace",
			"a restore replaces all current data; send replace=true to confirm")
		return
	}
	if !s.requireFreshReauth(w, r) {
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		Error(w, http.StatusBadRequest, "bad_request", "missing file")
		return
	}
	defer file.Close()
	data, err := io.ReadAll(file)
	if err != nil {
		Error(w, http.StatusBadRequest, "bad_request", "could not read the upload")
		return
	}

	ctx := r.Context()
	fail := func(err error) {
		var ve *backup.ValidationError
		if errors.As(err, &ve) {
			// The cause can quote row content; it goes to the log only.
			slog.Warn("restore: refused", "err", errors.Unwrap(err), "reason", ve.Error(), "filename", header.Filename)
			Error(w, http.StatusBadRequest, "restore_invalid", ve.Error())
			return
		}
		slog.Error("restore: failed", "err", err, "filename", header.Filename)
		Error(w, http.StatusInternalServerError, "restore_error", "restore failed and was rolled back; no data was changed")
	}
	doc, err := backup.Parse(data)
	if err != nil {
		fail(err)
		return
	}
	result, err := backup.Restore(ctx, s.pool, doc)
	if err != nil {
		fail(err)
		return
	}
	s.auditLog(ctx, "backup.restore", "backup", 0, map[string]any{
		"filename":        header.Filename,
		"backupCreatedAt": doc.CreatedAt,
		"schemaVersion":   doc.SchemaVersion,
		"rows":            result.Rows,
	})
	JSON(w, http.StatusOK, map[string]any{"rows": result.Rows, "backupCreatedAt": doc.CreatedAt})
}

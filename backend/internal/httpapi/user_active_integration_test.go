//go:build integration

package httpapi_test

import (
	"context"
	"net/http"
	"strconv"
	"testing"
)

// The test server runs as the dev user (id 1, admin), so that is "yourself".
func TestSetUserActive(t *testing.T) {
	srv, pool := newIntegrationServer(t)
	c := newAPIClient(t, srv)
	ctx := context.Background()

	const subject = "ztest-user-active"
	pool.Exec(ctx, `DELETE FROM audit_log WHERE entity_type='user' AND entity_id IN (SELECT id FROM users WHERE oidc_subject=$1)`, subject)
	pool.Exec(ctx, `DELETE FROM users WHERE oidc_subject=$1`, subject)
	var userID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO users (oidc_subject, email, display_name, role) VALUES ($1, 'ztest-user-active@example.com', 'ZTest', 'admin') RETURNING id`,
		subject).Scan(&userID); err != nil {
		t.Fatalf("create user: %v", err)
	}
	t.Cleanup(func() {
		pool.Exec(ctx, `DELETE FROM audit_log WHERE entity_type='user' AND entity_id=$1`, userID)
		pool.Exec(ctx, `DELETE FROM users WHERE id=$1`, userID)
	})

	setActive := func(id int64, body any) *http.Response {
		return c.do(http.MethodPatch, "/api/users/"+strconv.FormatInt(id, 10)+"/active", body)
	}
	deactivated := func() bool {
		t.Helper()
		resp := c.do(http.MethodGet, "/api/users", nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("list users: want 200, got %d", resp.StatusCode)
		}
		var rows []struct {
			ID            int64   `json:"id"`
			DeactivatedAt *string `json:"deactivatedAt"`
		}
		c.decode(resp, &rows)
		for _, r := range rows {
			if r.ID == userID {
				return r.DeactivatedAt != nil
			}
		}
		t.Fatalf("user %d missing from the list", userID)
		return false
	}
	audits := func(action string) int {
		return countRows(t, pool, `SELECT count(*) FROM audit_log WHERE action=$1 AND entity_type='user' AND entity_id=$2`, action, userID)
	}

	wantStatus(t, c, setActive(userID, map[string]any{}), "missing active", http.StatusBadRequest, "bad_request")
	wantStatus(t, c, setActive(1, map[string]any{"active": false}), "deactivate yourself", http.StatusConflict, "self")
	wantStatus(t, c, setActive(999999999, map[string]any{"active": false}), "unknown user", http.StatusNotFound, "not_found")

	wantStatus(t, c, setActive(userID, map[string]any{"active": false}), "deactivate", http.StatusNoContent, "")
	if !deactivated() {
		t.Errorf("user is not listed as deactivated")
	}
	// Saying it twice changes nothing and is not logged twice.
	wantStatus(t, c, setActive(userID, map[string]any{"active": false}), "deactivate again", http.StatusNoContent, "")
	if n := audits("user.deactivate"); n != 1 {
		t.Errorf("user.deactivate audit rows: want 1, got %d", n)
	}
	// The row and what the audit log says about it stay.
	if n := countRows(t, pool, `SELECT count(*) FROM users WHERE id=$1`, userID); n != 1 {
		t.Errorf("deactivating must keep the user row")
	}

	wantStatus(t, c, setActive(userID, map[string]any{"active": true}), "reactivate", http.StatusNoContent, "")
	if deactivated() {
		t.Errorf("user is still listed as deactivated after reactivating")
	}
	if n := audits("user.reactivate"); n != 1 {
		t.Errorf("user.reactivate audit rows: want 1, got %d", n)
	}
}

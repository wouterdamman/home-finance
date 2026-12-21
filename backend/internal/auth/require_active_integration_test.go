//go:build integration

package auth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Deactivating a user has to end the sessions they already have, not just
// refuse the next login: Require checks the user row on every request.
func TestRequireRejectsADeactivatedUsersSession(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL not set, skipping integration test")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(pool.Close)

	const subject = "ztest-require-active"
	pool.Exec(ctx, `DELETE FROM users WHERE oidc_subject=$1`, subject)
	var userID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO users (oidc_subject, email, display_name) VALUES ($1, 'ztest-require-active@example.com', 'ZTest') RETURNING id`,
		subject).Scan(&userID); err != nil {
		t.Fatalf("create user: %v", err)
	}
	t.Cleanup(func() { pool.Exec(ctx, `DELETE FROM users WHERE id=$1`, userID) })

	sm := NewSessionManager(pool, false, DefaultSessionLifetime, DefaultSessionIdleTimeout)
	mux := http.NewServeMux()
	mux.HandleFunc("/login", func(w http.ResponseWriter, r *http.Request) {
		sm.Put(r.Context(), sessionUserKey, userID)
	})
	mux.Handle("/private", Require(sm, pool, false)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if id, _ := UserIDFromCtx(r.Context()); id != userID {
			t.Errorf("handler saw user %d, want %d", id, userID)
		}
	})))
	srv := httptest.NewServer(sm.LoadAndSave(mux))
	t.Cleanup(srv.Close)

	resp, err := http.Get(srv.URL + "/login")
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	resp.Body.Close()
	cookies := resp.Cookies()
	if len(cookies) == 0 {
		t.Fatalf("login set no session cookie")
	}
	t.Cleanup(func() { pool.Exec(ctx, `DELETE FROM sessions WHERE token=$1`, cookies[0].Value) })

	status := func() int {
		t.Helper()
		req, _ := http.NewRequest(http.MethodGet, srv.URL+"/private", nil)
		req.Header.Set("Cookie", cookies[0].Name+"="+cookies[0].Value)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("request: %v", err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	set := func(sql string) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, userID); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}

	if got := status(); got != http.StatusOK {
		t.Fatalf("active user: want 200, got %d", got)
	}
	set(`UPDATE users SET deactivated_at=now() WHERE id=$1`)
	if got := status(); got != http.StatusUnauthorized {
		t.Errorf("deactivated user with an open session: want 401, got %d", got)
	}
	set(`UPDATE users SET deactivated_at=NULL WHERE id=$1`)
	if got := status(); got != http.StatusOK {
		t.Errorf("reactivated user: want 200, got %d", got)
	}
	set(`DELETE FROM users WHERE id=$1`)
	if got := status(); got != http.StatusUnauthorized {
		t.Errorf("session of a user row that is gone: want 401, got %d", got)
	}
}

package auth

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/alexedwards/scs/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type ctxKey string

const ctxUserID ctxKey = "userID"

// Require lets a request through when its session belongs to an active user.
// The user row is looked up on every request, like RequireAdmin does for the
// role, so deactivating someone ends every session they have open at once:
// there is no need to find and delete their session rows.
func Require(sm *scs.SessionManager, pool *pgxpool.Pool, devFakeAuth bool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if devFakeAuth {
				ctx := context.WithValue(r.Context(), ctxUserID, int64(1))
				next.ServeHTTP(w, r.WithContext(ctx))
				return
			}
			uid, ok := sm.Get(r.Context(), sessionUserKey).(int64)
			if !ok || uid == 0 {
				http.Error(w, `{"error":{"code":"unauthorized","message":"unauthorized"}}`, http.StatusUnauthorized)
				return
			}
			var active bool
			err := pool.QueryRow(r.Context(), `SELECT deactivated_at IS NULL FROM users WHERE id=$1`, uid).Scan(&active)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				// A failed lookup is not "signed out": answering 401 would send
				// a signed-in user to the login page during a database blip.
				slog.Error("auth: user lookup", "err", err)
				http.Error(w, `{"error":{"code":"server_error","message":"internal error"}}`, http.StatusInternalServerError)
				return
			}
			if !active {
				http.Error(w, `{"error":{"code":"unauthorized","message":"unauthorized"}}`, http.StatusUnauthorized)
				return
			}
			ctx := context.WithValue(r.Context(), ctxUserID, uid)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// RequireAdmin looks the caller's role up fresh on every request (rather
// than caching it in the session) so a role change in Settings > Users
// takes effect immediately, without forcing the affected user to log out
// and back in.
func RequireAdmin(pool *pgxpool.Pool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			uid, ok := UserIDFromCtx(r.Context())
			if !ok {
				http.Error(w, `{"error":{"code":"unauthorized","message":"unauthorized"}}`, http.StatusUnauthorized)
				return
			}
			var role string
			if err := pool.QueryRow(r.Context(), `SELECT role FROM users WHERE id=$1`, uid).Scan(&role); err != nil || role != "admin" {
				http.Error(w, `{"error":{"code":"forbidden","message":"admin required"}}`, http.StatusForbidden)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func RequireCSRF(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions {
			next.ServeHTTP(w, r)
			return
		}
		if r.Header.Get("X-Requested-With") != "XMLHttpRequest" {
			http.Error(w, `{"error":{"code":"csrf","message":"missing X-Requested-With"}}`, http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func UserIDFromCtx(ctx context.Context) (int64, bool) {
	id, ok := ctx.Value(ctxUserID).(int64)
	return id, ok
}

package auth

import (
	"context"
	"encoding/gob"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/alexedwards/scs/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// scs's default GobCodec stores session data as map[string]interface{},
// gob-encoded. Any concrete type kept in that interface — beyond gob's
// built-in string/int/etc. — must be registered or encoding fails at
// Commit time with "gob: type not registered for interface: time.Time".
// reauthAt (see auth_handlers.go) is the only time.Time value put in the
// session, so this was silently breaking every reauth completion.
func init() {
	gob.Register(time.Time{})
}

const sessionUserKey = "userID"

// sessionCleanupInterval controls how often expired rows are purged from
// the sessions table. scs's built-in cleanup goroutine only fires for
// stores implementing its cleanup interface, which pgxStore doesn't, so
// without this the table (indexed via sessions_expiry_idx, migration 0001)
// grows one row per login forever.
const sessionCleanupInterval = 1 * time.Hour

// Defaults for the two session TTLs — the values this used to hardcode.
// SESSION_LIFETIME and SESSION_IDLE_TIMEOUT override them for deployments
// that want to stay signed in longer.
const (
	DefaultSessionLifetime    = 7 * 24 * time.Hour
	DefaultSessionIdleTimeout = 24 * time.Hour
)

// NewSessionManager wires up the session store. lifetime is the absolute
// cap on a session; idleTimeout expires it that long after the last
// request. Absolute lifetime alone lets a session abandoned on a shared or
// stolen device stay valid for its full length, which is why both exist —
// raising one is a reason to think about the other.
func NewSessionManager(pool *pgxpool.Pool, secure bool, lifetime, idleTimeout time.Duration) *scs.SessionManager {
	sm := scs.New()
	store := &pgxStore{pool: pool}
	store.startCleanup(sessionCleanupInterval)
	sm.Store = store
	sm.Lifetime = lifetime
	sm.IdleTimeout = idleTimeout
	sm.Cookie.HttpOnly = true
	sm.Cookie.SameSite = http.SameSiteLaxMode
	sm.Cookie.Secure = secure
	// The __Host- prefix makes the browser refuse the cookie unless it is
	// Secure, Path=/ and has no Domain — which blocks a compromised sibling
	// subdomain from tossing in a session cookie of its own.
	sm.Cookie.Name = "__Host-hf_session"
	return sm
}

type pgxStore struct {
	pool *pgxpool.Pool
}

// startCleanup runs for the lifetime of the process — the server has a
// single long-lived session manager, so there's no case where it needs to
// be stopped before process exit.
func (s *pgxStore) startCleanup(interval time.Duration) {
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for range ticker.C {
			if _, err := s.pool.Exec(context.Background(), `DELETE FROM sessions WHERE expiry < now()`); err != nil {
				slog.Error("session cleanup", "err", err)
			}
		}
	}()
}

func (s *pgxStore) Find(token string) ([]byte, bool, error) {
	ctx := context.Background()
	var data []byte
	var expiry time.Time
	err := s.pool.QueryRow(ctx,
		`SELECT data, expiry FROM sessions WHERE token = $1`, token).
		Scan(&data, &expiry)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		// Only a missing row means "no session". Reporting a failed lookup the
		// same way answered 401 during a database blip, and the frontend then
		// sent a signed-in user to the login page in the middle of their work.
		return nil, false, err
	}
	if expiry.Before(time.Now()) {
		return nil, false, nil
	}
	return data, true, nil
}

func (s *pgxStore) Commit(token string, data []byte, expiry time.Time) error {
	ctx := context.Background()
	_, err := s.pool.Exec(ctx,
		`INSERT INTO sessions (token, data, expiry) VALUES ($1, $2, $3)
		 ON CONFLICT (token) DO UPDATE SET data = EXCLUDED.data, expiry = EXCLUDED.expiry`,
		token, data, expiry)
	return err
}

func (s *pgxStore) Delete(token string) error {
	ctx := context.Background()
	_, err := s.pool.Exec(ctx, `DELETE FROM sessions WHERE token = $1`, token)
	return err
}

func GetUserID(sm *scs.SessionManager, ctx context.Context) (int64, bool) {
	id, ok := sm.Get(ctx, sessionUserKey).(int64)
	return id, ok
}

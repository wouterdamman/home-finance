//go:build integration

package auth

import (
	"context"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// An unknown token is "no session". A lookup that could not run is an error:
// answering "no session" for it logged users out whenever the database hiccuped.
func TestSessionStoreFindReportsLookupFailures(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL not set, skipping integration test")
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	store := &pgxStore{pool: pool}

	data, found, err := store.Find("ztest-token-that-does-not-exist")
	if err != nil || found || data != nil {
		t.Fatalf("unknown token: want (nil, false, nil), got (%v, %v, %v)", data, found, err)
	}

	pool.Close()
	if _, found, err := store.Find("ztest-token-that-does-not-exist"); err == nil || found {
		t.Fatalf("lookup on a closed pool: want an error and found=false, got found=%v err=%v", found, err)
	}
}

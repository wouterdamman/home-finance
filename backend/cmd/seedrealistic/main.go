// Command seedrealistic replaces a local dev database's app data with a
// realistic, anonymized multi-year dataset embedded in dataset.json.
//
// It is for manual testing and CI, never for a real database: it truncates
// every app table (keeping users, sessions, integration tokens and the audit
// log), then loads masterdata, runs the importer for each year so that
// closing, carryover and allocation behave exactly as they do in the app, and
// writes the pot and kid ledgers last.
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

func main() {
	dsn := flag.String("dsn", os.Getenv("DATABASE_URL"), "postgres DSN; must point at localhost")
	wipeAll := flag.Bool("wipe-all", false, "truncate all app data before loading (required when the database already holds data)")
	flag.Parse()

	if *dsn == "" {
		fmt.Fprintln(os.Stderr, "DATABASE_URL or --dsn required")
		os.Exit(1)
	}
	if err := requireLocalHost(*dsn); err != nil {
		slog.Error("refusing to run against a non-local database", "err", err)
		os.Exit(1)
	}

	ds, err := parseDataset(datasetJSON)
	if err != nil {
		slog.Error("dataset", "err", err)
		os.Exit(1)
	}
	if problems := ds.Validate(); len(problems) > 0 {
		for _, p := range problems {
			slog.Error("dataset invariant", "problem", p)
		}
		os.Exit(1)
	}

	ctx := context.Background()
	pool, err := pgxpool.New(ctx, *dsn)
	if err != nil {
		slog.Error("connect", "err", err)
		os.Exit(1)
	}
	defer pool.Close()
	if err := pool.Ping(ctx); err != nil {
		slog.Error("ping", "err", err)
		os.Exit(1)
	}

	if err := load(ctx, pool, ds, *wipeAll); err != nil {
		slog.Error("seedrealistic", "err", err)
		os.Exit(1)
	}
}

// requireLocalHost is the hard safety gate: this tool truncates the whole
// app. It asks pgx which hosts the DSN resolves to rather than parsing the
// string itself, because a "?host=" query parameter overrides the authority
// host in libpq and pgx, so a string-level check can pass for a host that is
// never connected to.
func requireLocalHost(dsn string) error {
	cfg, err := pgconn.ParseConfig(dsn)
	if err != nil {
		return fmt.Errorf("parse dsn: %w", err)
	}
	hosts := make([]string, 0, len(cfg.Fallbacks)+1)
	if cfg.Host != "" {
		hosts = append(hosts, cfg.Host)
	}
	for _, fb := range cfg.Fallbacks {
		if fb.Host != "" {
			hosts = append(hosts, fb.Host)
		}
	}
	if len(hosts) == 0 {
		return fmt.Errorf("could not determine host from DSN; refusing to run")
	}
	for _, host := range hosts {
		if !isLocalHost(host) {
			return fmt.Errorf("DSN host %q is not localhost/127.0.0.1; this tool only runs against a local dev database", host)
		}
	}
	return nil
}

// isLocalHost accepts loopback names and addresses, plus a Unix socket
// directory (pgx reports those as a path starting with "/").
func isLocalHost(host string) bool {
	if strings.HasPrefix(host, "/") {
		return true
	}
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}

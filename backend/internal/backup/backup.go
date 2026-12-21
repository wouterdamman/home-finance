// Package backup writes and reads a complete copy of the household's data as
// one JSON document.
//
// The Excel export is an editing format: one year at a time, and it leaves out
// what a spreadsheet has no place for (pot splits, targets, presets, closed
// and locked state, manual ledger entries). A backup is the opposite: every
// row of every app table, exactly as stored, ids included. Restoring replaces
// all app data with the document's and re-derives nothing, so what comes back
// is what was saved, also where the stored history predates today's rules.
//
// Left out on purpose: users, sessions, integration tokens, per-user
// dashboards and the audit log. They belong to the installation and its
// people, not to the bookkeeping.
package backup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	// Format marks a document as one of ours.
	Format = "home-finance-backup"
	// Version is the layout of the document itself, not of the database.
	Version = 1
)

// table is one app table and the column its rows are ordered by in a backup.
type table struct {
	name string
	key  string
}

// tables lists every table a backup carries, parents before children, so
// inserting in this order and deleting in reverse satisfies every foreign key.
// A new app table has to be added here, or a restore silently loses it: the
// round-trip test compares this list with the tables the migrations created.
var tables = []table{
	{"years", "year"},
	{"locked_years", "year"},
	{"pots", "id"},
	{"kids", "id"},
	{"categories", "id"},
	{"income_sources", "id"},
	{"category_description_presets", "id"},
	{"income_source_description_presets", "id"},
	{"periods", "id"},
	{"budget_lines", "id"},
	{"income_entries", "id"},
	{"transactions", "id"},
	{"income_transactions", "id"},
	{"pot_splits", "id"},
	{"pot_ledger", "id"},
	{"kid_savings_ledger", "id"},
}

// Excluded lists the tables a backup deliberately does not carry. Together
// with TableNames it must cover every table in the schema.
var Excluded = []string{
	"users", "sessions", "integration_tokens", "trends_dashboards",
	"audit_log", "audit_log_export_state", "goose_db_version",
}

// TableNames returns the tables a backup carries, in insert order.
func TableNames() []string {
	out := make([]string, len(tables))
	for i, t := range tables {
		out[i] = t.name
	}
	return out
}

// Document is a backup file.
type Document struct {
	Format  string `json:"format"`
	Version int    `json:"version"`
	// SchemaVersion is the newest database migration applied when the backup
	// was made. A restore into an older schema is refused; into a newer one
	// it works, because columns added since take their defaults.
	SchemaVersion int64     `json:"schemaVersion"`
	CreatedAt     time.Time `json:"createdAt"`
	// Summary is what the data added up to when it was saved. A restore
	// recomputes it from what it wrote and refuses to commit on a difference.
	Summary Summary `json:"summary"`
	// Tables holds each table's rows as a JSON array of objects keyed by
	// column name.
	Tables map[string]json.RawMessage `json:"tables"`
}

// Summary is the checksum of a backup in terms a person can read.
type Summary struct {
	Rows map[string]int64 `json:"rows"`
	// PotBalanceCents is keyed by pot id, KidBalanceCents by "<kid id>/<owner>".
	PotBalanceCents map[string]int64 `json:"potBalanceCents"`
	KidBalanceCents map[string]int64 `json:"kidBalanceCents"`
}

// ValidationError is a problem with the backup file that the person restoring
// it can act on. Its text is safe to show.
type ValidationError struct{ msg string }

func (e *ValidationError) Error() string { return e.msg }

func invalid(format string, args ...any) error {
	return &ValidationError{msg: fmt.Sprintf(format, args...)}
}

type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

func ident(name string) string { return pgx.Identifier{name}.Sanitize() }

func schemaVersion(ctx context.Context, q querier) (int64, error) {
	var v int64
	err := q.QueryRow(ctx, `SELECT COALESCE(MAX(version_id),0) FROM goose_db_version WHERE is_applied`).Scan(&v)
	if err != nil {
		return 0, fmt.Errorf("read schema version: %w", err)
	}
	return v, nil
}

func summarize(ctx context.Context, q querier) (Summary, error) {
	s := Summary{Rows: map[string]int64{}, PotBalanceCents: map[string]int64{}, KidBalanceCents: map[string]int64{}}
	for _, t := range tables {
		var n int64
		if err := q.QueryRow(ctx, `SELECT count(*) FROM `+ident(t.name)).Scan(&n); err != nil {
			return s, fmt.Errorf("count %s: %w", t.name, err)
		}
		s.Rows[t.name] = n
	}
	for _, b := range []struct {
		into map[string]int64
		sql  string
	}{
		{s.PotBalanceCents, `SELECT pot_id::text, SUM(amount_cents)::bigint FROM pot_ledger GROUP BY pot_id`},
		{s.KidBalanceCents, `SELECT kid_id::text || '/' || owner, SUM(amount_cents)::bigint FROM kid_savings_ledger GROUP BY kid_id, owner`},
	} {
		rows, err := q.Query(ctx, b.sql)
		if err != nil {
			return s, fmt.Errorf("summarize balances: %w", err)
		}
		for rows.Next() {
			var key string
			var cents int64
			if err := rows.Scan(&key, &cents); err != nil {
				rows.Close()
				return s, fmt.Errorf("summarize balances: %w", err)
			}
			b.into[key] = cents
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return s, fmt.Errorf("summarize balances: %w", err)
		}
	}
	return s, nil
}

// Export reads every app table in one snapshot, so the document is consistent
// even while someone is entering transactions.
func Export(ctx context.Context, pool *pgxpool.Pool) (*Document, error) {
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, fmt.Errorf("begin: %w", err)
	}
	defer tx.Rollback(ctx)

	doc := &Document{
		Format:    Format,
		Version:   Version,
		CreatedAt: time.Now().UTC().Truncate(time.Second),
		Tables:    make(map[string]json.RawMessage, len(tables)),
	}
	if doc.SchemaVersion, err = schemaVersion(ctx, tx); err != nil {
		return nil, err
	}
	for _, t := range tables {
		var rows string
		sql := fmt.Sprintf(`SELECT COALESCE(jsonb_agg(to_jsonb(t) ORDER BY t.%s), '[]'::jsonb)::text FROM %s t`,
			ident(t.key), ident(t.name))
		if err := tx.QueryRow(ctx, sql).Scan(&rows); err != nil {
			return nil, fmt.Errorf("read %s: %w", t.name, err)
		}
		doc.Tables[t.name] = json.RawMessage(rows)
	}
	if doc.Summary, err = summarize(ctx, tx); err != nil {
		return nil, err
	}
	return doc, nil
}

// Parse reads a backup file and checks that it is one this version can restore.
func Parse(data []byte) (*Document, error) {
	var doc Document
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, invalid("this file is not a readable backup")
	}
	if doc.Format != Format {
		return nil, invalid("this file is not a Home Finance backup")
	}
	if doc.Version != Version {
		return nil, invalid("this backup has layout version %d; this version of the app reads version %d", doc.Version, Version)
	}
	known := map[string]bool{}
	for _, t := range tables {
		known[t.name] = true
	}
	for name := range doc.Tables {
		if !known[name] {
			return nil, invalid("this backup contains a table this version of the app does not know: %s", name)
		}
	}
	return &doc, nil
}

// Result reports what a restore wrote.
type Result struct {
	Rows map[string]int64 `json:"rows"`
}

// Restore replaces all app data with the document's, in one transaction. It
// writes the rows as stored and then compares what it wrote with the
// document's own summary; any difference rolls everything back.
func Restore(ctx context.Context, pool *pgxpool.Pool, doc *Document) (*Result, error) {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin: %w", err)
	}
	defer tx.Rollback(ctx)

	current, err := schemaVersion(ctx, tx)
	if err != nil {
		return nil, err
	}
	if doc.SchemaVersion > current {
		return nil, invalid("this backup was made by a newer version of the app (database schema %d, this one is at %d); update the app first",
			doc.SchemaVersion, current)
	}

	// Keep every other writer out until the swap is complete: a transaction
	// saved halfway through would point at rows that are about to disappear.
	names := make([]string, len(tables))
	for i, t := range tables {
		names[i] = ident(t.name)
	}
	if _, err := tx.Exec(ctx, `LOCK TABLE `+strings.Join(names, ", ")+` IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return nil, fmt.Errorf("lock tables: %w", err)
	}
	for i := len(tables) - 1; i >= 0; i-- {
		if _, err := tx.Exec(ctx, `DELETE FROM `+ident(tables[i].name)); err != nil {
			return nil, fmt.Errorf("clear %s: %w", tables[i].name, err)
		}
	}

	for _, t := range tables {
		rows, ok := doc.Tables[t.name]
		if !ok {
			continue
		}
		if err := insertRows(ctx, tx, t, rows); err != nil {
			// A constraint or data error here means the file's content is
			// wrong (hand-edited, truncated), not that the server failed.
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && (strings.HasPrefix(pgErr.Code, "22") || strings.HasPrefix(pgErr.Code, "23")) {
				return nil, &restoreDataError{table: t.name, cause: err}
			}
			return nil, err
		}
	}

	got, err := summarize(ctx, tx)
	if err != nil {
		return nil, err
	}
	if diff := compareSummaries(doc.Summary, got); diff != "" {
		return nil, invalid("the restored data does not match the backup's own summary (%s); nothing was changed", diff)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit: %w", err)
	}
	return &Result{Rows: got.Rows}, nil
}

// restoreDataError is a ValidationError for the person and keeps the database
// error, which can quote row content, for the server log.
type restoreDataError struct {
	table string
	cause error
}

func (e *restoreDataError) Error() string {
	return fmt.Sprintf("the rows of %s in this backup could not be stored; nothing was changed", e.table)
}
func (e *restoreDataError) Unwrap() error { return e.cause }

// As lets errors.As(err, *ValidationError) match, so callers treat it as a
// problem with the file.
func (e *restoreDataError) As(target any) bool {
	if ve, ok := target.(**ValidationError); ok {
		*ve = &ValidationError{msg: e.Error()}
		return true
	}
	return false
}

// insertRows writes one table's rows. It names only the columns that both the
// backup and the table have: a column added since the backup takes its
// default, and one dropped since is ignored.
func insertRows(ctx context.Context, tx pgx.Tx, t table, rows json.RawMessage) error {
	var count int
	if err := tx.QueryRow(ctx, `SELECT jsonb_array_length($1::jsonb)`, string(rows)).Scan(&count); err != nil {
		return &restoreDataError{table: t.name, cause: err}
	}
	if count == 0 {
		return nil
	}
	colRows, err := tx.Query(ctx, `
		SELECT c.column_name
		FROM information_schema.columns c
		WHERE c.table_schema = current_schema() AND c.table_name = $1 AND c.is_generated = 'NEVER'
		  AND EXISTS (SELECT 1 FROM jsonb_array_elements($2::jsonb) e WHERE e ? c.column_name)
		ORDER BY c.ordinal_position`, t.name, string(rows))
	if err != nil {
		return fmt.Errorf("columns of %s: %w", t.name, err)
	}
	cols, err := pgx.CollectRows(colRows, pgx.RowTo[string])
	if err != nil {
		return fmt.Errorf("columns of %s: %w", t.name, err)
	}
	if len(cols) == 0 {
		return &restoreDataError{table: t.name, cause: errors.New("no known columns")}
	}
	quoted := make([]string, len(cols))
	for i, c := range cols {
		quoted[i] = ident(c)
	}
	list := strings.Join(quoted, ", ")
	// OVERRIDING SYSTEM VALUE keeps the stored ids on identity columns.
	sql := fmt.Sprintf(`INSERT INTO %[1]s (%[2]s) OVERRIDING SYSTEM VALUE SELECT %[2]s FROM jsonb_populate_recordset(NULL::%[1]s, $1::jsonb)`,
		ident(t.name), list)
	if _, err := tx.Exec(ctx, sql, string(rows)); err != nil {
		return fmt.Errorf("insert %s: %w", t.name, err)
	}
	if t.key == "id" {
		// New rows must continue after the restored ids. The sequence only
		// ever moves forward: winding it back to the backup's highest id would
		// hand out ids again that deleted rows once had, and the audit log
		// still refers to those rows by id.
		sql := fmt.Sprintf(`
			SELECT setval(seq, GREATEST((SELECT COALESCE(MAX(id), 0) FROM %s), nextval(seq)))
			FROM (SELECT pg_get_serial_sequence($1, 'id')::regclass AS seq) s`, ident(t.name))
		if _, err := tx.Exec(ctx, sql, t.name); err != nil {
			return fmt.Errorf("reset id sequence of %s: %w", t.name, err)
		}
	}
	return nil
}

func compareSummaries(want, got Summary) string {
	var diffs []string
	check := func(label string, w, g map[string]int64) {
		keys := map[string]bool{}
		for k := range w {
			keys[k] = true
		}
		for k := range g {
			keys[k] = true
		}
		for k := range keys {
			if w[k] != g[k] {
				diffs = append(diffs, fmt.Sprintf("%s %s: backup says %d, restored %d", label, k, w[k], g[k]))
			}
		}
	}
	check("rows in", want.Rows, got.Rows)
	check("balance of pot", want.PotBalanceCents, got.PotBalanceCents)
	check("balance of kid", want.KidBalanceCents, got.KidBalanceCents)
	sort.Strings(diffs)
	if len(diffs) > 3 {
		diffs = append(diffs[:3], fmt.Sprintf("and %d more", len(diffs)-3))
	}
	return strings.Join(diffs, "; ")
}

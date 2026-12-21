//go:build integration

package backup_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"github.com/wouterdamman/home-finance/internal/backup"
	"github.com/wouterdamman/home-finance/migrations"
)

// A restore replaces every app table, so these tests never touch the database
// the rest of the suite shares. Each one works in scratch databases it creates
// next to it and drops afterwards.
func scratchDB(t *testing.T, label string) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL not set, skipping integration test")
	}
	ctx := context.Background()
	admin, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	name := fmt.Sprintf("hf_backup_%s_%d", label, time.Now().UnixNano())
	if _, err := admin.Exec(ctx, `CREATE DATABASE `+name); err != nil {
		admin.Close()
		t.Fatalf("create scratch database: %v", err)
	}
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("parse DATABASE_URL: %v", err)
	}
	u.Path = "/" + name
	pool, err := pgxpool.New(ctx, u.String())
	if err != nil {
		t.Fatalf("connect to scratch database: %v", err)
	}
	t.Cleanup(func() {
		pool.Close()
		admin.Exec(ctx, `DROP DATABASE IF EXISTS `+name+` WITH (FORCE)`)
		admin.Close()
	})

	goose.SetBaseFS(migrations.FS)
	goose.SetLogger(goose.NopLogger())
	if err := goose.SetDialect("postgres"); err != nil {
		t.Fatalf("goose dialect: %v", err)
	}
	sqlDB := stdlib.OpenDBFromPool(pool)
	defer sqlDB.Close()
	if err := goose.Up(sqlDB, "."); err != nil {
		t.Fatalf("migrate scratch database: %v", err)
	}
	return pool
}

// fixture fills every table a backup carries, and every kind of link between
// them: a subcategory, a savings category, presets with a target, a closed and
// an open month, a carryover entry, linked pot and kid deposits, a booked
// withdrawal, a manual ledger entry, a locked year.
const fixture = `
-- Migrations create the savings system categories; the fixture brings its own.
DELETE FROM categories;
INSERT INTO years (year) VALUES (2090), (2091);
INSERT INTO locked_years (year) VALUES (2090);

INSERT INTO pots (name, kind, sort_order, target_cents, target_date) VALUES ('ZB Holiday', 'normal', 5, 250000, '2091-08-01');
INSERT INTO pots (name, kind, sort_order, archived_at) VALUES ('ZB Old pot', 'normal', 6, '2090-06-01T10:00:00Z');
INSERT INTO kids (name, sort_order, reported_balance_cents, reported_balance_date) VALUES ('ZB Mila', 0, 12345, '2090-12-31');

INSERT INTO categories (name, default_amount_cents, is_itemized, sort_order) VALUES ('ZB Groceries', 40000, false, 10);
INSERT INTO categories (name, default_amount_cents, is_itemized, sort_order, parent_id, include_in_template, autofill_actual)
  SELECT 'ZB Market', 0, true, 11, id, false, true FROM categories WHERE name = 'ZB Groceries';
INSERT INTO categories (name, default_amount_cents, is_itemized, sort_order, savings_pot_id, is_savings_deposit)
  SELECT 'ZB Saving', 0, true, 12, id, true FROM pots WHERE name = 'ZB Holiday';
INSERT INTO income_sources (name, default_amount_cents, sort_order, is_itemized) VALUES ('ZB Salary', 300000, 0, false), ('ZB Freelance', 0, 1, true);

INSERT INTO category_description_presets (category_id, description, sort_order, target_kid_id, target_owner)
  SELECT c.id, 'Pocket money', 0, k.id, 'theirs' FROM categories c, kids k WHERE c.name = 'ZB Saving' AND k.name = 'ZB Mila';
INSERT INTO income_source_description_presets (income_source_id, description, sort_order)
  SELECT id, 'Invoice', 0 FROM income_sources WHERE name = 'ZB Freelance';

INSERT INTO periods (year, month, status, closed_at) VALUES (2090, 12, 'closed', '2091-01-02T08:30:00Z'), (2091, 1, 'open', NULL);

INSERT INTO budget_lines (period_id, category_id, label, amount_cents, tracks_transactions, sort_order, target_cents_at_close)
  SELECT p.id, c.id, c.name, 40000, false, 0, 250000 FROM periods p, categories c WHERE p.year = 2090 AND c.name = 'ZB Groceries';
INSERT INTO budget_lines (period_id, category_id, label, amount_cents, tracks_transactions, sort_order)
  SELECT p.id, c.id, c.name, 0, true, 1 FROM periods p, categories c WHERE c.name = 'ZB Saving';

INSERT INTO income_entries (period_id, source_id, label, amount_cents, entry_type, notes, sort_order)
  SELECT p.id, s.id, s.name, 300000, 'normal', 'December pay', 0 FROM periods p, income_sources s WHERE p.year = 2090 AND s.name = 'ZB Salary';
INSERT INTO income_entries (period_id, label, amount_cents, entry_type, source_period_id, sort_order)
  SELECT n.id, 'Doorlopen maand December', 1234, 'carryover', p.id, 99 FROM periods n, periods p WHERE n.year = 2091 AND p.year = 2090;

INSERT INTO transactions (period_id, category_id, amount_cents, description, tx_date, status, dest_pot_id, repeats)
  SELECT p.id, c.id, 5000, 'To holiday pot', '2090-12-05', 'paid', pot.id, true
  FROM periods p, categories c, pots pot WHERE p.year = 2090 AND c.name = 'ZB Saving' AND pot.name = 'ZB Holiday';
INSERT INTO transactions (period_id, category_id, amount_cents, description, tx_date, status, dest_kid_id, dest_kid_owner, repeats)
  SELECT p.id, c.id, 750, 'Pocket money', '2090-12-06', 'paid', k.id, 'theirs', false
  FROM periods p, categories c, kids k WHERE p.year = 2090 AND c.name = 'ZB Saving' AND k.name = 'ZB Mila';
INSERT INTO transactions (period_id, category_id, amount_cents, description, tx_date, status, dest_pot_id)
  SELECT p.id, c.id, 5000, 'To holiday pot', NULL, 'expected', pot.id
  FROM periods p, categories c, pots pot WHERE p.year = 2091 AND c.name = 'ZB Saving' AND pot.name = 'ZB Holiday';
INSERT INTO income_transactions (period_id, source_id, amount_cents, description, tx_date, status)
  SELECT p.id, s.id, 45000, 'Invoice 12', '2090-12-20', 'received' FROM periods p, income_sources s WHERE p.year = 2090 AND s.name = 'ZB Freelance';

INSERT INTO pot_splits (period_id, pot_id, percentage)
  SELECT p.id, pot.id, 62.5 FROM periods p, pots pot WHERE p.year = 2090 AND pot.name = 'ZB Holiday';
INSERT INTO pot_splits (period_id, pot_id, percentage)
  SELECT p.id, pot.id, 37.5 FROM periods p, pots pot WHERE p.year = 2090 AND pot.kind = 'carryover';

INSERT INTO pot_ledger (pot_id, period_id, source_period_id, entry_type, amount_cents, description, entry_date)
  SELECT pot.id, p.id, p.id, 'allocation', 2057, 'Monthly allocation', '2091-01-02' FROM periods p, pots pot WHERE p.year = 2090 AND pot.name = 'ZB Holiday';
INSERT INTO pot_ledger (pot_id, entry_type, amount_cents, description, entry_date, transaction_id)
  SELECT t.dest_pot_id, 'deposit', t.amount_cents, t.description, t.tx_date, t.id FROM transactions t WHERE t.status = 'paid' AND t.dest_pot_id IS NOT NULL;
INSERT INTO pot_ledger (pot_id, period_id, entry_type, amount_cents, description, entry_date)
  SELECT pot.id, p.id, 'withdrawal', -1500, 'Tent', '2090-12-15' FROM periods p, pots pot WHERE p.year = 2090 AND pot.name = 'ZB Holiday';
INSERT INTO pot_ledger (pot_id, entry_type, amount_cents, description, entry_date)
  SELECT id, 'interest', 37, 'Interest 2090', '2090-12-31' FROM pots WHERE name = 'ZB Holiday';

INSERT INTO kid_savings_ledger (kid_id, owner, entry_type, amount_cents, description, entry_date, transaction_id)
  SELECT t.dest_kid_id, t.dest_kid_owner, 'deposit', t.amount_cents, t.description, t.tx_date, t.id FROM transactions t WHERE t.dest_kid_id IS NOT NULL;
INSERT INTO kid_savings_ledger (kid_id, owner, entry_type, amount_cents, description, entry_date, period_id)
  SELECT k.id, 'ours', 'withdrawal', -200, 'Ice cream', '2090-12-18', p.id FROM kids k, periods p WHERE k.name = 'ZB Mila' AND p.year = 2090;
INSERT INTO kid_savings_ledger (kid_id, owner, entry_type, amount_cents, description, entry_date)
  SELECT id, 'ours', 'opening_balance', 10000, 'Start', '2090-01-01' FROM kids WHERE name = 'ZB Mila';
`

func export(t *testing.T, pool *pgxpool.Pool) *backup.Document {
	t.Helper()
	doc, err := backup.Export(context.Background(), pool)
	if err != nil {
		t.Fatalf("export: %v", err)
	}
	return doc
}

// throughFile sends a document through its file form, as a real backup goes.
func throughFile(t *testing.T, doc *backup.Document) *backup.Document {
	t.Helper()
	data, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	parsed, err := backup.Parse(data)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	return parsed
}

func TestBackupRestoreRoundTrip(t *testing.T) {
	ctx := context.Background()
	source := scratchDB(t, "src")
	if _, err := source.Exec(ctx, fixture); err != nil {
		t.Fatalf("load fixture: %v", err)
	}
	saved := export(t, source)
	for _, name := range backup.TableNames() {
		if saved.Summary.Rows[name] == 0 {
			t.Errorf("fixture has no rows in %s: the round trip would prove nothing for it", name)
		}
	}

	// The target starts as a household's own database would: migrated, with
	// data of its own that the restore has to replace, not merge with.
	target := scratchDB(t, "dst")
	if _, err := target.Exec(ctx, `
		INSERT INTO pots (name, kind, sort_order) VALUES ('ZB Stale pot', 'normal', 1);
		INSERT INTO years (year) VALUES (2077);
		INSERT INTO periods (year, month) VALUES (2077, 3);`); err != nil {
		t.Fatalf("pre-fill target: %v", err)
	}
	// Push the target's period ids far past the backup's, as a database in
	// longer use would have.
	var stalePeriodID int64
	if err := target.QueryRow(ctx, `SELECT setval(pg_get_serial_sequence('periods', 'id'), 5000)`).Scan(&stalePeriodID); err != nil {
		t.Fatalf("advance period ids: %v", err)
	}

	result, err := backup.Restore(ctx, target, throughFile(t, saved))
	if err != nil {
		t.Fatalf("restore: %v", err)
	}
	restored := export(t, target)

	for _, name := range backup.TableNames() {
		if string(saved.Tables[name]) != string(restored.Tables[name]) {
			t.Errorf("table %s differs after the round trip\nsaved:    %.300s\nrestored: %.300s", name, saved.Tables[name], restored.Tables[name])
		}
		if result.Rows[name] != saved.Summary.Rows[name] {
			t.Errorf("result rows for %s: want %d, got %d", name, saved.Summary.Rows[name], result.Rows[name])
		}
	}
	savedSummary, _ := json.Marshal(saved.Summary)
	restoredSummary, _ := json.Marshal(restored.Summary)
	if string(savedSummary) != string(restoredSummary) {
		t.Errorf("summary differs\nsaved:    %s\nrestored: %s", savedSummary, restoredSummary)
	}

	// The app must be able to go on writing: new ids continue after the
	// restored ones, and never fall back below ids the target already handed
	// out (the audit log still names deleted rows by id).
	for _, name := range backup.TableNames() {
		if name == "years" || name == "locked_years" {
			continue
		}
		var next, max int64
		if err := target.QueryRow(ctx, `SELECT nextval(pg_get_serial_sequence($1, 'id')), (SELECT COALESCE(MAX(id), 0) FROM `+name+`)`, name).Scan(&next, &max); err != nil {
			t.Fatalf("sequence of %s: %v", name, err)
		}
		if next <= max {
			t.Errorf("%s: the next id %d would collide with restored id %d", name, next, max)
		}
		if name == "periods" && next <= stalePeriodID {
			t.Errorf("periods: the next id %d reuses id %d, which the target had handed out before the restore", next, stalePeriodID)
		}
	}
}

func TestRestoreRefusesWhatItCannotVerify(t *testing.T) {
	ctx := context.Background()
	source := scratchDB(t, "src")
	if _, err := source.Exec(ctx, fixture); err != nil {
		t.Fatalf("load fixture: %v", err)
	}
	target := scratchDB(t, "dst")
	if _, err := target.Exec(ctx, `INSERT INTO pots (name, kind, sort_order) VALUES ('ZB Keep me', 'normal', 1)`); err != nil {
		t.Fatalf("pre-fill target: %v", err)
	}
	before := export(t, target)

	refused := func(what string, change func(*backup.Document)) {
		t.Helper()
		doc := throughFile(t, export(t, source))
		change(doc)
		_, err := backup.Restore(ctx, target, doc)
		var ve *backup.ValidationError
		if !errors.As(err, &ve) {
			t.Errorf("%s: want a ValidationError, got %v", what, err)
			return
		}
		after := export(t, target)
		for _, name := range backup.TableNames() {
			if string(before.Tables[name]) != string(after.Tables[name]) {
				t.Errorf("%s: table %s changed although the restore was refused", what, name)
			}
		}
	}

	refused("a backup from a newer schema", func(d *backup.Document) { d.SchemaVersion += 1000 })
	refused("a summary that does not match the rows", func(d *backup.Document) {
		for k := range d.Summary.PotBalanceCents {
			d.Summary.PotBalanceCents[k] += 1
			break
		}
	})
	refused("rows removed from the file", func(d *backup.Document) { d.Tables["pot_ledger"] = json.RawMessage(`[]`) })
	refused("a row pointing at nothing", func(d *backup.Document) {
		d.Tables["pot_splits"] = json.RawMessage(`[{"id": 1, "period_id": 999999, "pot_id": 999999, "percentage": 100}]`)
	})
	refused("rows that are not rows", func(d *backup.Document) { d.Tables["pots"] = json.RawMessage(`{"not": "an array"}`) })

	for what, data := range map[string]string{
		"not JSON":         `PK\x03\x04 this is a spreadsheet`,
		"another format":   `{"format": "something-else", "version": 1}`,
		"a newer layout":   `{"format": "home-finance-backup", "version": 99}`,
		"an unknown table": `{"format": "home-finance-backup", "version": 1, "tables": {"users": []}}`,
	} {
		var ve *backup.ValidationError
		if _, err := backup.Parse([]byte(data)); !errors.As(err, &ve) {
			t.Errorf("parse %s: want a ValidationError, got %v", what, err)
		}
	}
}

// A table added by a later migration has to be either carried by the backup or
// excluded on purpose. Without this check it would simply be missing after a
// restore, and nobody would notice until the data was needed.
func TestEveryTableIsBackedUpOrExcluded(t *testing.T) {
	pool := scratchDB(t, "tables")
	rows, err := pool.Query(context.Background(),
		`SELECT table_name FROM information_schema.tables WHERE table_schema = current_schema() AND table_type = 'BASE TABLE'`)
	if err != nil {
		t.Fatalf("list tables: %v", err)
	}
	defer rows.Close()
	covered := map[string]bool{}
	for _, n := range append(backup.TableNames(), backup.Excluded...) {
		covered[n] = true
	}
	var missing []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan: %v", err)
		}
		if !covered[name] {
			missing = append(missing, name)
		}
		delete(covered, name)
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Errorf("tables neither backed up nor excluded: %s (add them to backup.tables or backup.Excluded)", strings.Join(missing, ", "))
	}
	for name := range covered {
		t.Errorf("backup lists table %s, which the schema does not have", name)
	}
}

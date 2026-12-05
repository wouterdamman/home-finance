//go:build integration

package importer_test

import (
	"context"
	"os"
	"sort"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/wouterdamman/home-finance/internal/importer"
	"github.com/wouterdamman/home-finance/internal/ledger"
)

// TestExportImportKeepsSavingsLinks writes a month with every link case through
// the real export handler, feeds the workbook back, and asserts the month comes
// back identical: statuses, destinations, the derived savings deposits, the
// booked withdrawal and the totals. A second import without wipe must not
// duplicate any of it.
func TestExportImportKeepsSavingsLinks(t *testing.T) {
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

	const (
		year    = 2055
		month   = 4
		potName = "ZTest RT2 Pot 2055"
		kidName = "ZTest RT2 Kid 2055"
		catName = "ZTest RT2 Boodschappen 2055"
		srcName = "ZTest RT2 Freelance 2055"
	)

	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("seed (%s): %v", sql, err)
		}
	}
	scanID := func(sql string, args ...any) int64 {
		t.Helper()
		var id int64
		if err := pool.QueryRow(ctx, sql, args...).Scan(&id); err != nil {
			t.Fatalf("seed (%s): %v", sql, err)
		}
		return id
	}

	// The ledger rows reference the transactions, which go with the periods;
	// pots and kids are not period-scoped, so they are removed explicitly.
	cleanup := func() {
		pool.Exec(ctx, `DELETE FROM periods WHERE year=$1`, year)
		pool.Exec(ctx, `DELETE FROM years WHERE year=$1`, year)
		pool.Exec(ctx, `DELETE FROM categories WHERE name=$1`, catName)
		pool.Exec(ctx, `DELETE FROM income_sources WHERE name=$1`, srcName)
		pool.Exec(ctx, `DELETE FROM pot_ledger WHERE pot_id IN (SELECT id FROM pots WHERE name=$1)`, potName)
		pool.Exec(ctx, `DELETE FROM kid_savings_ledger WHERE kid_id IN (SELECT id FROM kids WHERE name=$1)`, kidName)
		pool.Exec(ctx, `DELETE FROM pots WHERE name=$1`, potName)
		pool.Exec(ctx, `DELETE FROM kids WHERE name=$1`, kidName)
	}
	cleanup()
	t.Cleanup(cleanup)

	exec(`INSERT INTO years (year) VALUES ($1) ON CONFLICT DO NOTHING`, year)
	periodID := scanID(`INSERT INTO periods (year, month) VALUES ($1,$2) RETURNING id`, year, month)
	potID := scanID(`INSERT INTO pots (name, kind, sort_order) VALUES ($1,'normal',990) RETURNING id`, potName)
	kidID := scanID(`INSERT INTO kids (name, sort_order) VALUES ($1,990) RETURNING id`, kidName)
	srcID := scanID(`INSERT INTO income_sources (name, default_amount_cents, is_itemized, sort_order) VALUES ($1,0,true,990) RETURNING id`, srcName)
	catID := scanID(`INSERT INTO categories (name, default_amount_cents, is_itemized, sort_order) VALUES ($1,0,true,990) RETURNING id`, catName)

	exec(`INSERT INTO income_entries (period_id, source_id, label, amount_cents, entry_type, sort_order) VALUES ($1,$2,$3,0,'normal',0)`,
		periodID, srcID, srcName)
	exec(`INSERT INTO income_transactions (period_id, source_id, amount_cents, description, tx_date, status) VALUES ($1,$2,30000,'ZTest RT2 Klus','2055-04-02','received')`,
		periodID, srcID)
	exec(`INSERT INTO income_transactions (period_id, source_id, amount_cents, description, tx_date, status) VALUES ($1,$2,15000,'ZTest RT2 Klus verwacht','2055-04-15','expected')`,
		periodID, srcID)

	exec(`INSERT INTO budget_lines (period_id, category_id, label, amount_cents, tracks_transactions, sort_order) VALUES ($1,$2,$3,40000,true,0)`,
		periodID, catID, catName)

	// Each paid row with a destination goes through the app's own derivation,
	// so the seeded ledger is exactly what the app would have written.
	addTx := func(desc string, cents int64, date, status string, destPot, destKid, owner any) {
		t.Helper()
		id := scanID(`INSERT INTO transactions (period_id, category_id, amount_cents, description, tx_date, status, dest_pot_id, dest_kid_id, dest_kid_owner)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9) RETURNING id`,
			periodID, catID, cents, desc, date, status, destPot, destKid, owner)
		if _, err := ledger.SyncTransactionLedger(ctx, pool, id); err != nil {
			t.Fatalf("sync %q: %v", desc, err)
		}
	}
	addTx("ZTest RT2 AH", 10000, "2055-04-03", "paid", potID, nil, nil)
	addTx("ZTest RT2 Kind ours", 2000, "2055-04-05", "paid", nil, kidID, "ours")
	addTx("ZTest RT2 Kind theirs", 3000, "2055-04-06", "paid", nil, kidID, "theirs")
	addTx("ZTest RT2 Gepland", 5000, "2055-04-07", "expected", potID, nil, nil)
	addTx("ZTest RT2 Zonder", 1000, "2055-04-08", "paid", nil, nil, nil)

	// A booked withdrawal, as the app books one: negative, dated, in this month.
	exec(`INSERT INTO pot_ledger (pot_id, period_id, entry_type, amount_cents, description, entry_date) VALUES ($1,$2,'withdrawal',-20000,'ZTest RT2 opname','2055-04-12')`,
		potID, periodID)

	wantInc, wantExp, wantWd, err := ledger.PeriodTotals(ctx, pool, periodID)
	if err != nil {
		t.Fatalf("totals before export: %v", err)
	}

	// snapshot lists every row the round trip must preserve, scoped to this
	// test's year and pot/kid. Transaction and ledger ids change on reimport,
	// so rows are compared by their content only.
	snapshot := func() string {
		t.Helper()
		var lines []string
		collect := func(sql string, args ...any) {
			t.Helper()
			rows, err := pool.Query(ctx, sql, args...)
			if err != nil {
				t.Fatalf("snapshot (%s): %v", sql, err)
			}
			defer rows.Close()
			for rows.Next() {
				var line string
				if err := rows.Scan(&line); err != nil {
					t.Fatalf("snapshot scan: %v", err)
				}
				lines = append(lines, line)
			}
			if err := rows.Err(); err != nil {
				t.Fatalf("snapshot rows: %v", err)
			}
		}
		collect(`SELECT concat_ws('|','tx', t.description, t.amount_cents::text, t.status, COALESCE(p.name,''), COALESCE(k.name,''), COALESCE(t.dest_kid_owner,''), COALESCE(to_char(t.tx_date,'YYYY-MM-DD'),''))
			FROM transactions t JOIN periods pe ON pe.id=t.period_id
			LEFT JOIN pots p ON p.id=t.dest_pot_id LEFT JOIN kids k ON k.id=t.dest_kid_id
			WHERE pe.year=$1 AND pe.month=$2`, year, month)
		collect(`SELECT concat_ws('|','itx', it.description, it.amount_cents::text, it.status, COALESCE(to_char(it.tx_date,'YYYY-MM-DD'),''))
			FROM income_transactions it JOIN periods pe ON pe.id=it.period_id
			WHERE pe.year=$1 AND pe.month=$2`, year, month)
		collect(`SELECT concat_ws('|','pot', pl.entry_type, pl.amount_cents::text, COALESCE(pl.description,''), COALESCE(to_char(pl.entry_date,'YYYY-MM-DD'),''), COALESCE(pe.year::text,''), COALESCE(pe.month::text,''), (pl.transaction_id IS NOT NULL)::text)
			FROM pot_ledger pl LEFT JOIN periods pe ON pe.id=pl.period_id
			WHERE pl.pot_id=$1`, potID)
		collect(`SELECT concat_ws('|','kid', kl.owner, kl.entry_type, kl.amount_cents::text, COALESCE(kl.description,''), COALESCE(to_char(kl.entry_date,'YYYY-MM-DD'),''), (kl.transaction_id IS NOT NULL)::text)
			FROM kid_savings_ledger kl
			WHERE kl.kid_id=$1`, kidID)
		sort.Strings(lines)
		return strings.Join(lines, "\n")
	}
	before := snapshot()

	path := exportPeriodToFile(t, pool, year, month, "en")

	// verify runs one import and checks everything that must hold after it.
	verify := func(label string, wipe bool) {
		t.Helper()
		sheets, skipped, err := importer.DetectAndParse(path)
		if err != nil {
			t.Fatalf("%s: DetectAndParse: %v", label, err)
		}
		if len(sheets) == 0 {
			t.Fatalf("%s: no sheets parsed (skipped: %v)", label, skipped)
		}
		rep, err := importer.Run(ctx, pool, sheets, importer.ImportOptions{Year: year, Wipe: wipe})
		if err != nil {
			t.Fatalf("%s: Run: %v", label, err)
		}
		if len(rep.Problems) != 0 {
			t.Errorf("%s: problems: want none, got %v", label, rep.Problems)
		}
		if len(rep.Months) != 1 {
			t.Fatalf("%s: months: want 1, got %d", label, len(rep.Months))
		}
		mr := rep.Months[0]
		if mr.LinkedDeposits != 3 {
			t.Errorf("%s: linked deposits in report: want 3, got %d", label, mr.LinkedDeposits)
		}
		if mr.Withdrawals != 1 {
			t.Errorf("%s: withdrawals in report: want 1, got %d", label, mr.Withdrawals)
		}
		if mr.IncomeTotalCents != wantInc || mr.ExpenseTotalCents != wantExp || mr.WithdrawalCents != wantWd {
			t.Errorf("%s: totals: want income %d expense %d withdrawals %d, got %d %d %d",
				label, wantInc, wantExp, wantWd, mr.IncomeTotalCents, mr.ExpenseTotalCents, mr.WithdrawalCents)
		}

		var linked int
		if err := pool.QueryRow(ctx, `
			SELECT (SELECT count(*) FROM pot_ledger WHERE pot_id=$1 AND transaction_id IS NOT NULL)
			     + (SELECT count(*) FROM kid_savings_ledger WHERE kid_id=$2 AND transaction_id IS NOT NULL)`,
			potID, kidID).Scan(&linked); err != nil {
			t.Fatalf("%s: count linked rows: %v", label, err)
		}
		if linked != 3 {
			t.Errorf("%s: linked ledger rows: want exactly 3, got %d", label, linked)
		}

		if after := snapshot(); after != before {
			t.Errorf("%s: rows changed across the round trip\nbefore:\n%s\nafter:\n%s", label, before, after)
		}
	}

	verify("import with wipe", true)
	verify("second import without wipe", false)
}

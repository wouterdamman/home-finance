//go:build integration

package importer_test

import (
	"context"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/wouterdamman/home-finance/internal/importer"
)

// TestPotAndKidWithdrawalsSurviveWipeReimport exports a month with one pot and
// one kid booked withdrawal through the real export handler, then re-imports the
// workbook with Wipe (which deletes the year's periods, and with them their
// withdrawals) and checks both withdrawals come back into the same month. Owns 2057.
func TestPotAndKidWithdrawalsSurviveWipeReimport(t *testing.T) {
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
		year     = 2057
		month    = 7
		potName  = "ZTest KRT pot 2057"
		kidName  = "ZTest KRT kid 2057"
		incName  = "ZTest KRT salaris 2057"
		catName  = "ZTest KRT huur 2057"
		kidOwner = "ours"
	)
	cleanup := func() {
		pool.Exec(ctx, `DELETE FROM periods WHERE year=$1`, year)
		pool.Exec(ctx, `DELETE FROM pots WHERE name=$1`, potName)
		pool.Exec(ctx, `DELETE FROM kids WHERE name=$1`, kidName)
		pool.Exec(ctx, `DELETE FROM income_sources WHERE name=$1`, incName)
		pool.Exec(ctx, `DELETE FROM categories WHERE name=$1`, catName)
	}
	cleanup()
	t.Cleanup(cleanup)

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

	exec(`INSERT INTO years (year) VALUES ($1) ON CONFLICT DO NOTHING`, year)
	periodID := scanID(`INSERT INTO periods (year, month) VALUES ($1,$2) RETURNING id`, year, month)
	incID := scanID(`INSERT INTO income_sources (name, default_amount_cents, sort_order) VALUES ($1,0,0) RETURNING id`, incName)
	exec(`INSERT INTO income_entries (period_id, source_id, label, amount_cents, entry_type, sort_order) VALUES ($1,$2,$3,250000,'normal',0)`, periodID, incID, incName)
	catID := scanID(`INSERT INTO categories (name, default_amount_cents, is_itemized, sort_order) VALUES ($1,0,false,0) RETURNING id`, catName)
	exec(`INSERT INTO budget_lines (period_id, category_id, label, amount_cents, tracks_transactions, sort_order) VALUES ($1,$2,$3,100000,false,0)`, periodID, catID, catName)

	potID := scanID(`INSERT INTO pots (name, kind, sort_order) VALUES ($1,'normal',0) RETURNING id`, potName)
	kidID := scanID(`INSERT INTO kids (name, sort_order) VALUES ($1,0) RETURNING id`, kidName)
	exec(`INSERT INTO pot_ledger (pot_id, period_id, entry_type, amount_cents, description, entry_date) VALUES ($1,$2,'withdrawal',-50000,'ZTest KRT pot wd','2057-07-12')`, potID, periodID)
	exec(`INSERT INTO kid_savings_ledger (kid_id, owner, period_id, entry_type, amount_cents, description, entry_date) VALUES ($1,$2,$3,'withdrawal',-15000,'ZTest KRT kid wd','2057-07-14')`, kidID, kidOwner, periodID)

	// Income 2500, expense 1000, pot 500 and kid 150 withdrawn -> surplus 2150.
	const wantIncome, wantExpense, wantWithdrawals int64 = 250000, 100000, 65000

	path := exportPeriodToFile(t, pool, year, month, "en")

	count := func(sql string, args ...any) int64 {
		t.Helper()
		var n int64
		if err := pool.QueryRow(ctx, sql, args...).Scan(&n); err != nil {
			t.Fatalf("count: %v", err)
		}
		return n
	}
	assertBooked := func(pass string) {
		t.Helper()
		if n := count(`SELECT count(*) FROM pot_ledger pl JOIN periods p ON p.id=pl.period_id
			WHERE p.year=$1 AND pl.entry_type='withdrawal' AND pl.pot_id=$2 AND pl.amount_cents=-50000`, year, potID); n != 1 {
			t.Fatalf("%s: pot withdrawal rows = %d, want 1", pass, n)
		}
		if n := count(`SELECT count(*) FROM kid_savings_ledger kl JOIN periods p ON p.id=kl.period_id
			WHERE p.year=$1 AND kl.entry_type='withdrawal' AND kl.kid_id=$2 AND kl.owner=$3 AND kl.amount_cents=-15000`, year, kidID, kidOwner); n != 1 {
			t.Fatalf("%s: kid withdrawal rows = %d, want 1", pass, n)
		}
	}

	// Pass 1 wipes the year (both withdrawals go with it) and restores them from the workbook.
	// Pass 2 re-imports without wipe and must leave exactly one of each.
	for _, wipe := range []bool{true, false} {
		sheets, skipped, err := importer.DetectAndParse(path)
		if err != nil {
			t.Fatalf("wipe=%v: DetectAndParse: %v", wipe, err)
		}
		if len(sheets) == 0 {
			t.Fatalf("wipe=%v: no sheets parsed (skipped: %v)", wipe, skipped)
		}
		rep, err := importer.Run(ctx, pool, sheets, importer.ImportOptions{Year: year, Wipe: wipe})
		if err != nil {
			t.Fatalf("wipe=%v: Run: %v", wipe, err)
		}
		if len(rep.Problems) != 0 {
			t.Errorf("wipe=%v: problems: want none, got %v", wipe, rep.Problems)
		}
		if len(rep.Months) != 1 {
			t.Fatalf("wipe=%v: months: want 1, got %d", wipe, len(rep.Months))
		}
		mr := rep.Months[0]
		if mr.IncomeTotalCents != wantIncome || mr.ExpenseTotalCents != wantExpense || mr.WithdrawalCents != wantWithdrawals {
			t.Errorf("wipe=%v: totals income %d expense %d withdrawals %d, want %d %d %d",
				wipe, mr.IncomeTotalCents, mr.ExpenseTotalCents, mr.WithdrawalCents, wantIncome, wantExpense, wantWithdrawals)
		}
		assertBooked(map[bool]string{true: "wipe reimport", false: "second reimport"}[wipe])
	}
}

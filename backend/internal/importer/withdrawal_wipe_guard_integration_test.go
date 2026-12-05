//go:build integration

package importer_test

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/wouterdamman/home-finance/internal/importer"
)

// TestWipeRefusesBookedWithdrawalsTheWorkbookCannotRestore covers the wipe guard
// for booked pot and kid withdrawals. The wipe deletes the year's periods, and
// their withdrawal rows cascade with them. A withdrawal is only restored when its
// month's sheet has a withdrawals section, so the wipe must refuse otherwise and
// leave the rows in place. A normal export followed by a wipe re-import must still
// bring both withdrawals back. Owns 2068.
func TestWipeRefusesBookedWithdrawalsTheWorkbookCannotRestore(t *testing.T) {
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
		year     = 2068
		potName  = "ZTest WD guard pot 2068"
		kidName  = "ZTest WD guard kid 2068"
		incName  = "ZTest WD guard salaris 2068"
		catName  = "ZTest WD guard huur 2068"
		kidOwner = "ours"
		potWd    = -50000
		kidWd    = -15000
	)
	cleanup := func() {
		pool.Exec(ctx, `DELETE FROM periods WHERE year=$1`, year)
		pool.Exec(ctx, `DELETE FROM years WHERE year=$1`, year)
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
	count := func(sql string, args ...any) int64 {
		t.Helper()
		var n int64
		if err := pool.QueryRow(ctx, sql, args...).Scan(&n); err != nil {
			t.Fatalf("count: %v", err)
		}
		return n
	}

	// seed rebuilds the year with month 4 holding one pot and one kid withdrawal.
	var potID, kidID int64
	seed := func() {
		t.Helper()
		cleanup()
		exec(`INSERT INTO years (year) VALUES ($1) ON CONFLICT DO NOTHING`, year)
		periodID := scanID(`INSERT INTO periods (year, month) VALUES ($1,4) RETURNING id`, year)
		incID := scanID(`INSERT INTO income_sources (name, default_amount_cents, sort_order) VALUES ($1,0,0) RETURNING id`, incName)
		exec(`INSERT INTO income_entries (period_id, source_id, label, amount_cents, entry_type, sort_order) VALUES ($1,$2,$3,250000,'normal',0)`, periodID, incID, incName)
		catID := scanID(`INSERT INTO categories (name, default_amount_cents, is_itemized, sort_order) VALUES ($1,0,false,0) RETURNING id`, catName)
		exec(`INSERT INTO budget_lines (period_id, category_id, label, amount_cents, tracks_transactions, sort_order) VALUES ($1,$2,$3,100000,false,0)`, periodID, catID, catName)
		potID = scanID(`INSERT INTO pots (name, kind, sort_order) VALUES ($1,'normal',0) RETURNING id`, potName)
		kidID = scanID(`INSERT INTO kids (name, sort_order) VALUES ($1,0) RETURNING id`, kidName)
		exec(`INSERT INTO pot_ledger (pot_id, period_id, entry_type, amount_cents, description, entry_date) VALUES ($1,$2,'withdrawal',$3,'ZTest WD guard pot','2068-04-12')`, potID, periodID, potWd)
		exec(`INSERT INTO kid_savings_ledger (kid_id, owner, period_id, entry_type, amount_cents, description, entry_date) VALUES ($1,$2,$3,'withdrawal',$4,'ZTest WD guard kid','2068-04-14')`, kidID, kidOwner, periodID, kidWd)
	}
	assertBothBooked := func(pass string) {
		t.Helper()
		if n := count(`SELECT count(*) FROM pot_ledger pl JOIN periods p ON p.id=pl.period_id
			WHERE p.year=$1 AND pl.entry_type='withdrawal' AND pl.pot_id=$2 AND pl.amount_cents=$3`, year, potID, potWd); n != 1 {
			t.Fatalf("%s: pot withdrawal rows = %d, want 1", pass, n)
		}
		if n := count(`SELECT count(*) FROM kid_savings_ledger kl JOIN periods p ON p.id=kl.period_id
			WHERE p.year=$1 AND kl.entry_type='withdrawal' AND kl.kid_id=$2 AND kl.owner=$3 AND kl.amount_cents=$4`, year, kidID, kidOwner, kidWd); n != 1 {
			t.Fatalf("%s: kid withdrawal rows = %d, want 1", pass, n)
		}
	}
	wantRefusal := func(pass string, sheets []importer.SheetData, wantMonth int) {
		t.Helper()
		_, err := importer.Run(ctx, pool, sheets, importer.ImportOptions{Year: year, Wipe: true})
		var ve *importer.ValidationError
		if !errors.As(err, &ve) {
			t.Fatalf("%s: want a *ValidationError, got %T: %v", pass, err, err)
		}
		if ve.Month != wantMonth {
			t.Errorf("%s: ValidationError month: want %d, got %d (%s)", pass, wantMonth, ve.Month, ve.Message)
		}
		assertBothBooked(pass)
	}

	// Month 4 is in the workbook but its sheet has no withdrawals section.
	seed()
	wantRefusal("section missing", []importer.SheetData{
		{Year: year, Month: 4, Kind: "Details", HasLinkColumns: true, HasWithdrawalSection: false},
	}, 4)

	// The workbook only has month 2, so month 4 is missing from it entirely.
	seed()
	wantRefusal("month missing", []importer.SheetData{
		{Year: year, Month: 2, Kind: "Details", HasLinkColumns: true, HasWithdrawalSection: true},
		{Year: year, Month: 2, Kind: "Overview", Lines: []importer.BudgetLineRow{{Label: catName, AmountCents: 100000}}},
	}, 4)

	// A normal export of the month, then a wipe re-import, keeps both withdrawals.
	seed()
	path := exportPeriodToFile(t, pool, year, 4, "en")
	sheets, skipped, err := importer.DetectAndParse(path)
	if err != nil {
		t.Fatalf("DetectAndParse: %v", err)
	}
	if len(sheets) == 0 {
		t.Fatalf("no sheets parsed (skipped: %v)", skipped)
	}
	if _, err := importer.Run(ctx, pool, sheets, importer.ImportOptions{Year: year, Wipe: true}); err != nil {
		t.Fatalf("export round trip Run(wipe): %v", err)
	}
	assertBothBooked("export round trip")
}

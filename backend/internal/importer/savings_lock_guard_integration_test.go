//go:build integration

package importer_test

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/wouterdamman/home-finance/internal/importer"
)

// Savings rows dated in a locked year must not be deleted by an import of an
// unlocked year, and must not be inserted into one. The import reaches them
// three ways: a month's withdrawal section, a month's transaction delete (the
// cascade takes their linked deposits) and a wipe (the cascade takes every
// period's rows). Owns 2080 (the imported year) and 2082 (the locked year the
// savings rows are dated in).
const (
	lockGuardYear   = 2080
	lockGuardLocked = 2082
	lockGuardPot    = "ZTest Lock Guard Pot 2080"
	lockGuardKid    = "ZTest Lock Guard Kid 2080"
	lockGuardCat    = "ZTest Lock Guard Cat 2080"
)

type lockGuard struct {
	t        *testing.T
	ctx      context.Context
	pool     *pgxpool.Pool
	periodID int64
	potID    int64
	kidID    int64
	catID    int64
}

// setupLockGuard seeds one period (2080-04) with a pot, a kid and a category,
// and removes everything it created when the test ends.
func setupLockGuard(t *testing.T) *lockGuard {
	t.Helper()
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

	cleanup := func() {
		pool.Exec(ctx, `DELETE FROM periods WHERE year=$1`, lockGuardYear)
		pool.Exec(ctx, `DELETE FROM years WHERE year = ANY($1)`, []int{lockGuardYear, lockGuardLocked})
		pool.Exec(ctx, `DELETE FROM locked_years WHERE year=$1`, lockGuardLocked)
		pool.Exec(ctx, `DELETE FROM pot_ledger WHERE pot_id IN (SELECT id FROM pots WHERE name=$1)`, lockGuardPot)
		pool.Exec(ctx, `DELETE FROM pots WHERE name=$1`, lockGuardPot)
		pool.Exec(ctx, `DELETE FROM kid_savings_ledger WHERE kid_id IN (SELECT id FROM kids WHERE name=$1)`, lockGuardKid)
		pool.Exec(ctx, `DELETE FROM kids WHERE name=$1`, lockGuardKid)
		pool.Exec(ctx, `DELETE FROM categories WHERE name=$1`, lockGuardCat)
	}
	cleanup()
	t.Cleanup(cleanup)

	g := &lockGuard{t: t, ctx: ctx, pool: pool}
	g.exec(`INSERT INTO years (year) VALUES ($1), ($2) ON CONFLICT DO NOTHING`, lockGuardYear, lockGuardLocked)
	g.periodID = g.scanID(`INSERT INTO periods (year, month) VALUES ($1,4) RETURNING id`, lockGuardYear)
	g.potID = g.scanID(`INSERT INTO pots (name, kind, sort_order) VALUES ($1,'normal',0) RETURNING id`, lockGuardPot)
	g.kidID = g.scanID(`INSERT INTO kids (name, sort_order) VALUES ($1,0) RETURNING id`, lockGuardKid)
	g.catID = g.scanID(`INSERT INTO categories (name, default_amount_cents, is_itemized, sort_order) VALUES ($1,0,false,0) RETURNING id`, lockGuardCat)
	return g
}

func (g *lockGuard) exec(sql string, args ...any) {
	g.t.Helper()
	if _, err := g.pool.Exec(g.ctx, sql, args...); err != nil {
		g.t.Fatalf("seed (%s): %v", sql, err)
	}
}

func (g *lockGuard) scanID(sql string, args ...any) int64 {
	g.t.Helper()
	var id int64
	if err := g.pool.QueryRow(g.ctx, sql, args...).Scan(&id); err != nil {
		g.t.Fatalf("seed (%s): %v", sql, err)
	}
	return id
}

func (g *lockGuard) count(sql string, args ...any) int64 {
	g.t.Helper()
	var n int64
	if err := g.pool.QueryRow(g.ctx, sql, args...).Scan(&n); err != nil {
		g.t.Fatalf("count (%s): %v", sql, err)
	}
	return n
}

func (g *lockGuard) lock() {
	g.exec(`INSERT INTO locked_years (year) VALUES ($1) ON CONFLICT DO NOTHING`, lockGuardLocked)
}

func (g *lockGuard) unlock() {
	g.exec(`DELETE FROM locked_years WHERE year=$1`, lockGuardLocked)
}

// lockGuardSheets is an Overview and a Details sheet for month 4 of the imported
// year. withdrawalSection states whether the Details sheet carries a withdrawals
// section, and txs are the Details transactions.
func lockGuardSheets(withdrawalSection bool, txs []importer.TxRow, withdrawals ...importer.WithdrawalRow) []importer.SheetData {
	return []importer.SheetData{
		{Year: lockGuardYear, Month: 4, Kind: "Overview"},
		{
			Year: lockGuardYear, Month: 4, Kind: "Details",
			HasLinkColumns:       true,
			HasWithdrawalSection: withdrawalSection,
			Txs:                  txs,
			Withdrawals:          withdrawals,
		},
	}
}

// expectLockRefusal asserts that err is a ValidationError naming the locked
// year, and returns it for further checks.
func expectLockRefusal(t *testing.T, err error, month int) *importer.ValidationError {
	t.Helper()
	var ve *importer.ValidationError
	if !errors.As(err, &ve) {
		t.Fatalf("want a *ValidationError, got %T: %v", err, err)
	}
	if ve.Month != month {
		t.Errorf("ValidationError month: want %d, got %d (%s)", month, ve.Month, ve.Message)
	}
	if !strings.Contains(ve.Message, "locked year 2082") {
		t.Errorf("ValidationError does not name the locked year: %s", ve.Message)
	}
	return ve
}

// A month's withdrawal section that would delete a withdrawal dated in a locked
// year is refused. Once the year is unlocked the same import goes through, which
// shows the refusal came from the lock and not from the sheet.
func TestImportRefusesDeletingWithdrawalDatedInLockedYear(t *testing.T) {
	g := setupLockGuard(t)
	g.exec(`INSERT INTO pot_ledger (pot_id, period_id, entry_type, amount_cents, description, entry_date)
		VALUES ($1,$2,'withdrawal',-50000,'ZTest lock guard booked withdrawal','2082-03-05')`, g.potID, g.periodID)
	g.lock()

	_, err := importer.Run(g.ctx, g.pool, lockGuardSheets(true, nil), importer.ImportOptions{Year: lockGuardYear})
	expectLockRefusal(t, err, 4)
	if n := g.count(`SELECT count(*) FROM pot_ledger WHERE period_id=$1 AND entry_type='withdrawal'`, g.periodID); n != 1 {
		t.Fatalf("refused import left %d booked withdrawals, want 1", n)
	}

	g.unlock()
	if _, err := importer.Run(g.ctx, g.pool, lockGuardSheets(true, nil), importer.ImportOptions{Year: lockGuardYear}); err != nil {
		t.Fatalf("unlocked import: %v", err)
	}
	if n := g.count(`SELECT count(*) FROM pot_ledger WHERE period_id=$1 AND entry_type='withdrawal'`, g.periodID); n != 0 {
		t.Fatalf("unlocked import left %d booked withdrawals, want 0", n)
	}
}

// A withdrawal dated in a locked year is refused before it is inserted, for a
// pot and for a kid alike.
func TestImportRefusesWithdrawalInsertDatedInLockedYear(t *testing.T) {
	g := setupLockGuard(t)
	g.lock()

	_, err := importer.Run(g.ctx, g.pool, lockGuardSheets(true, nil, importer.WithdrawalRow{
		Date: "2082-03-05", PotName: lockGuardPot, Description: "ZTest lock guard pot in", AmountCents: 50000,
	}), importer.ImportOptions{Year: lockGuardYear})
	expectLockRefusal(t, err, 4)
	if n := g.count(`SELECT count(*) FROM pot_ledger WHERE pot_id=$1`, g.potID); n != 0 {
		t.Fatalf("refused pot withdrawal inserted %d rows", n)
	}

	_, err = importer.Run(g.ctx, g.pool, lockGuardSheets(true, nil, importer.WithdrawalRow{
		Date: "2082-03-05", KidName: lockGuardKid, KidOwner: "ours", Description: "ZTest lock guard kid in", AmountCents: 15000,
	}), importer.ImportOptions{Year: lockGuardYear})
	expectLockRefusal(t, err, 4)
	if n := g.count(`SELECT count(*) FROM kid_savings_ledger WHERE kid_id=$1`, g.kidID); n != 0 {
		t.Fatalf("refused kid withdrawal inserted %d rows", n)
	}
}

// A month's transaction delete cascades to the deposit linked to a transaction.
// A deposit dated in a locked year must refuse the import and survive it. The
// wipe reaches the same deposit through the period cascade and must refuse too.
func TestImportRefusesRemovingLinkedDepositDatedInLockedYear(t *testing.T) {
	g := setupLockGuard(t)
	txID := g.scanID(`INSERT INTO transactions (period_id, category_id, amount_cents, description, tx_date, status, dest_pot_id)
		VALUES ($1,$2,900,'ZTest lock guard linked tx','2080-04-10','paid',$3) RETURNING id`, g.periodID, g.catID, g.potID)
	g.exec(`INSERT INTO pot_ledger (pot_id, transaction_id, entry_type, amount_cents, description, entry_date)
		VALUES ($1,$2,'deposit',900,'ZTest lock guard linked tx','2082-04-10')`, g.potID, txID)
	g.lock()

	txRows := []importer.TxRow{{
		CategoryLabel: lockGuardCat, AmountCents: 900, Description: "ZTest lock guard linked tx",
		Date: "2080-04-10", Status: "paid", DestPot: lockGuardPot,
	}}
	_, err := importer.Run(g.ctx, g.pool, lockGuardSheets(false, txRows), importer.ImportOptions{Year: lockGuardYear})
	expectLockRefusal(t, err, 4)
	if n := g.count(`SELECT count(*) FROM pot_ledger WHERE transaction_id=$1`, txID); n != 1 {
		t.Fatalf("refused import left %d linked deposits, want 1", n)
	}

	_, err = importer.Run(g.ctx, g.pool, lockGuardSheets(false, nil), importer.ImportOptions{Year: lockGuardYear, Wipe: true})
	expectLockRefusal(t, err, 0)
	if n := g.count(`SELECT count(*) FROM pot_ledger WHERE transaction_id=$1`, txID); n != 1 {
		t.Fatalf("refused wipe left %d linked deposits, want 1", n)
	}
	if n := g.count(`SELECT count(*) FROM periods WHERE id=$1`, g.periodID); n != 1 {
		t.Fatalf("refused wipe removed the period")
	}
}

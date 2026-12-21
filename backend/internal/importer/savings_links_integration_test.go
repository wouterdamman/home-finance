//go:build integration

package importer

import (
	"context"
	"errors"
	"testing"

	"github.com/wouterdamman/home-finance/internal/ledger"
)

// TestReimportRefusesMonthWithLinkedTransaction: the xlsx format does not carry
// savings destinations, so re-importing a month whose transactions feed a pot
// must fail with a ValidationError and leave the month, its link and its
// deposit untouched. Covers both the per-month clear and the year wipe.
func TestReimportRefusesMonthWithLinkedTransaction(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()

	const year = 2054
	const categoryLabel = "ZTest Linked Category 2054"
	const potName = "ZTest Linked Pot 2054"

	var potID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO pots (name, kind, sort_order) VALUES ($1, 'normal', 990) RETURNING id`, potName).Scan(&potID); err != nil {
		t.Fatalf("create pot: %v", err)
	}
	t.Cleanup(func() {
		pool.Exec(ctx, `DELETE FROM periods WHERE year=$1`, year)
		pool.Exec(ctx, `DELETE FROM years WHERE year=$1`, year)
		pool.Exec(ctx, `DELETE FROM categories WHERE name=$1`, categoryLabel)
		pool.Exec(ctx, `DELETE FROM pots WHERE id=$1`, potID)
	})

	// The line sums its transactions, as the export's Type column would say.
	tracked := true
	sheets := []SheetData{
		{
			Year: year, Month: 3, Kind: "Overview",
			Lines: []BudgetLineRow{{Label: categoryLabel, AmountCents: 120000, TracksTransactions: &tracked}},
		},
		{
			Year: year, Month: 3, Kind: "Details",
			Txs: []TxRow{{CategoryLabel: categoryLabel, AmountCents: 1000, Description: "ZTest linked", Date: "2054-03-04"}},
		},
	}
	if _, err := Run(ctx, pool, sheets, ImportOptions{Year: year}); err != nil {
		t.Fatalf("initial import: %v", err)
	}

	// Link the imported transaction to the pot and book its deposit, as the app does.
	var txID int64
	if err := pool.QueryRow(ctx, `
		UPDATE transactions t SET dest_pot_id=$1, status='paid', tx_date='2054-03-04'
		FROM periods p
		WHERE p.id = t.period_id AND p.year=$2 AND p.month=3
		RETURNING t.id`, potID, year).Scan(&txID); err != nil {
		t.Fatalf("link transaction: %v", err)
	}
	if _, err := ledger.SyncTransactionLedger(ctx, pool, txID); err != nil {
		t.Fatalf("sync ledger: %v", err)
	}

	for _, wipe := range []bool{false, true} {
		_, err := Run(ctx, pool, sheets, ImportOptions{Year: year, Wipe: wipe})
		var ve *ValidationError
		if !errors.As(err, &ve) {
			t.Fatalf("Run(wipe=%v): want a *ValidationError, got %T: %v", wipe, err, err)
		}
		if !wipe && ve.Month != 3 {
			t.Errorf("Run(wipe=false): ValidationError month: want 3, got %d", ve.Month)
		}

		var txCount, depositCount int
		var stillLinked bool
		if err := pool.QueryRow(ctx,
			`SELECT count(*), bool_and(dest_pot_id = $2) FROM transactions WHERE id=$1 OR period_id IN (SELECT id FROM periods WHERE year=$3 AND month=3)`,
			txID, potID, year).Scan(&txCount, &stillLinked); err != nil {
			t.Fatalf("count transactions: %v", err)
		}
		if txCount != 1 || !stillLinked {
			t.Fatalf("Run(wipe=%v): linked transaction changed: rows=%d linked=%v", wipe, txCount, stillLinked)
		}
		if err := pool.QueryRow(ctx,
			`SELECT count(*) FROM pot_ledger WHERE transaction_id=$1`, txID).Scan(&depositCount); err != nil {
			t.Fatalf("count deposits: %v", err)
		}
		if depositCount != 1 {
			t.Fatalf("Run(wipe=%v): linked deposit: want 1, got %d", wipe, depositCount)
		}
	}
}

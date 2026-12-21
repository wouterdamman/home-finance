//go:build integration

package importer

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// A wipe deletes every period of one year, and the carryover rows between two
// years reference a month on each side. Wiping one side used to cut that chain
// without a word: the previous December kept its allocation in the carryover
// pot while the matching carryover in January was gone, or a closed January in
// the next year lost its carryover income. Owns 2036, 2037 and 2038.
func TestWipeRefusesToBreakTheCarryoverChain(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	const prev, year, next = 2036, 2037, 2038
	const incomeLabel = "ZTest Income 2037"

	t.Cleanup(func() {
		pool.Exec(ctx, `DELETE FROM periods WHERE year IN ($1,$2,$3)`, prev, year, next)
		pool.Exec(ctx, `DELETE FROM years WHERE year IN ($1,$2,$3)`, prev, year, next)
		pool.Exec(ctx, `DELETE FROM income_sources WHERE name=$1`, incomeLabel)
	})

	period := func(y, m int, status string) int64 {
		t.Helper()
		var id int64
		if err := pool.QueryRow(ctx, `INSERT INTO periods (year, month, status) VALUES ($1,$2,$3) RETURNING id`, y, m, status).Scan(&id); err != nil {
			t.Fatalf("create period %d-%d: %v", y, m, err)
		}
		return id
	}
	carryover := func(into, from int64) int64 {
		t.Helper()
		var id int64
		if err := pool.QueryRow(ctx, `
			INSERT INTO income_entries (period_id, source_id, label, amount_cents, entry_type, source_period_id, notes, sort_order)
			VALUES ($1, NULL, 'Doorlopen maand December', 12345, 'carryover', $2, '', 0) RETURNING id`, into, from).Scan(&id); err != nil {
			t.Fatalf("create carryover entry: %v", err)
		}
		return id
	}
	exists := func(entryID int64) bool {
		t.Helper()
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM income_entries WHERE id=$1`, entryID).Scan(&n); err != nil {
			t.Fatalf("count entry: %v", err)
		}
		return n == 1
	}
	sheets := []SheetData{{
		Year: year, Month: 1, Kind: "Overview",
		Incomes: []IncomeRow{{Label: incomeLabel, AmountCents: 1000}},
	}}
	wipe := func() error {
		_, err := Run(ctx, pool, sheets, ImportOptions{Year: year, Wipe: true})
		return err
	}
	wantRefusal := func(what string, err error, month int, mentions string) {
		t.Helper()
		var ve *ValidationError
		if !errors.As(err, &ve) {
			t.Fatalf("%s: want a *ValidationError, got %T: %v", what, err, err)
		}
		if ve.Month != month || !strings.Contains(ve.Message, mentions) {
			t.Errorf("%s: want month %d mentioning %s, got month %d: %s", what, month, mentions, ve.Month, ve.Message)
		}
	}

	prevDec := period(prev, 12, "closed")
	jan := period(year, 1, "open")
	dec := period(year, 12, "closed")
	nextJan := period(next, 1, "closed")
	incoming := carryover(jan, prevDec)
	outgoing := carryover(nextJan, dec)

	// The previous December carried into this year.
	wantRefusal("carryover into the year", wipe(), 1, "2036-12")
	if !exists(incoming) {
		t.Fatal("the refused wipe removed the carryover from the previous December")
	}

	// Without that, the closed January of next year still blocks the wipe.
	if _, err := pool.Exec(ctx, `DELETE FROM income_entries WHERE id=$1`, incoming); err != nil {
		t.Fatalf("drop incoming carryover: %v", err)
	}
	wantRefusal("carryover into a closed month", wipe(), 12, "2038-01")
	if !exists(outgoing) {
		t.Fatal("the refused wipe removed the carryover from next January")
	}

	// Once that January is open again the year can be wiped.
	if _, err := pool.Exec(ctx, `UPDATE periods SET status='open', closed_at=NULL WHERE id=$1`, nextJan); err != nil {
		t.Fatalf("reopen next January: %v", err)
	}
	if err := wipe(); err != nil {
		t.Fatalf("wipe with an open next January: %v", err)
	}
	if exists(outgoing) {
		t.Error("the carryover in next January should go with the December it came from")
	}
}

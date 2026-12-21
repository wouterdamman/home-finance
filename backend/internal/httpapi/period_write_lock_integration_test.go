//go:build integration

package httpapi_test

import (
	"context"
	"net/http"
	"strconv"
	"testing"
	"time"
)

// A write into a month must not slip in while that month is being closed. The
// write endpoints used to check "is this period open?" on one connection and
// write on another, so a close running in between could commit first and the
// write still landed in a closed month, after its surplus had been allocated.
//
// The test plays the close by hand: it holds the period row FOR UPDATE (as
// ledger.ClosePeriod does), fires each write, and only then closes the period
// and commits. Every write has to wait for that and then be refused. Owns 2035.
func TestWritesWaitForARunningClose(t *testing.T) {
	srv, pool := newIntegrationServer(t)
	c := newAPIClient(t, srv)
	ctx := context.Background()
	const year = 2035
	wipeTestYear(t, pool, year)

	catID := createTestCategory(t, c, pool, "ZTest Lock Cat 2035", false)
	otherCatID := createTestCategory(t, c, pool, "ZTest Lock Other 2035", false)
	srcID := createTestIncomeSource(t, c, pool, "ZTest Lock Source 2035")
	itemSrcID := createTestIncomeSource(t, c, pool, "ZTest Lock Itemized 2035")
	potID := createTestPot(t, pool, "ZTest Lock Pot 2035", "normal", 900)
	periodID := createTestPeriod(t, c, year, 5)

	// Rows the update and delete endpoints act on.
	var incomeID, lineID, incomeTxID, txID int64
	must := func(what string, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
	}
	must("income entry", pool.QueryRow(ctx,
		`INSERT INTO income_entries (period_id,source_id,label,amount_cents,entry_type,notes,sort_order) VALUES ($1,$2,'ZTest',0,'normal','',0) RETURNING id`,
		periodID, srcID).Scan(&incomeID))
	must("budget line", pool.QueryRow(ctx,
		`INSERT INTO budget_lines (period_id,category_id,amount_cents,tracks_transactions,sort_order) VALUES ($1,$2,0,true,0) RETURNING id`,
		periodID, catID).Scan(&lineID))
	must("income transaction", pool.QueryRow(ctx,
		`INSERT INTO income_transactions (period_id,source_id,amount_cents,description,tx_date,status) VALUES ($1,$2,100,'ZTest','2035-05-02','expected') RETURNING id`,
		periodID, itemSrcID).Scan(&incomeTxID))
	must("transaction", pool.QueryRow(ctx,
		`INSERT INTO transactions (period_id,category_id,amount_cents,description,tx_date,status) VALUES ($1,$2,100,'ZTest','2035-05-02','paid') RETURNING id`,
		periodID, catID).Scan(&txID))

	id := func(n int64) string { return strconv.FormatInt(n, 10) }
	writes := []struct {
		name, method, path string
		body               any
	}{
		{"create income entry", http.MethodPost, periodPath(periodID, "/incomes"), map[string]any{"label": "ZTest late", "amountCents": 100, "sortOrder": 1}},
		{"update income entry", http.MethodPut, "/api/incomes/" + id(incomeID), map[string]any{"amountCents": 500, "notes": "", "sortOrder": 0}},
		{"delete income entry", http.MethodDelete, "/api/incomes/" + id(incomeID), nil},
		{"create budget line", http.MethodPost, periodPath(periodID, "/budget-lines"), map[string]any{"categoryId": otherCatID, "amountCents": 100, "sortOrder": 1}},
		{"update budget line", http.MethodPut, "/api/budget-lines/" + id(lineID), map[string]any{"amountCents": 500, "tracksTransactions": true, "sortOrder": 0}},
		{"delete budget line", http.MethodDelete, "/api/budget-lines/" + id(lineID), nil},
		{"delete transaction", http.MethodDelete, "/api/transactions/" + id(txID), nil},
		{"create income transaction", http.MethodPost, periodPath(periodID, "/income-transactions"), map[string]any{"sourceId": itemSrcID, "amountCents": 100, "description": "ZTest late"}},
		{"update income transaction", http.MethodPut, "/api/income-transactions/" + id(incomeTxID), map[string]any{"amountCents": 500, "description": "ZTest"}},
		{"delete income transaction", http.MethodDelete, "/api/income-transactions/" + id(incomeTxID), nil},
		{"replace splits", http.MethodPut, periodPath(periodID, "/splits"), map[string]any{"splits": []map[string]any{{"potId": potID, "percentage": "100"}}}},
	}

	closing, err := pool.Begin(ctx)
	must("begin close", err)
	defer closing.Rollback(ctx)
	var status string
	must("lock period", closing.QueryRow(ctx, `SELECT status FROM periods WHERE id=$1 FOR UPDATE`, periodID).Scan(&status))

	type result struct {
		name   string
		status int
		code   string
	}
	results := make(chan result, len(writes))
	for _, w := range writes {
		go func() {
			resp := c.do(w.method, w.path, w.body)
			r := result{name: w.name, status: resp.StatusCode}
			if resp.StatusCode >= 400 {
				r.code = errorCode(t, c, resp)
			} else {
				resp.Body.Close()
			}
			results <- r
		}()
	}

	// While the close holds the row, nothing may get through.
	select {
	case r := <-results:
		t.Fatalf("%s answered %d %s while the period was being closed; it must wait for the close", r.name, r.status, r.code)
	case <-time.After(500 * time.Millisecond):
	}

	_, err = closing.Exec(ctx, `UPDATE periods SET status='closed', closed_at=now() WHERE id=$1`, periodID)
	must("close period", err)
	must("commit close", closing.Commit(ctx))

	for range writes {
		select {
		case r := <-results:
			if r.status != http.StatusConflict || r.code != "period_closed" {
				t.Errorf("%s after the close: want 409 period_closed, got %d %s", r.name, r.status, r.code)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("a write never returned after the close committed")
		}
	}

	// Nothing was written into the closed month.
	if n := countRows(t, pool, `SELECT count(*) FROM income_entries WHERE period_id=$1`, periodID); n != 1 {
		t.Errorf("income entries: want 1, got %d", n)
	}
	if n := countRows(t, pool, `SELECT count(*) FROM budget_lines WHERE period_id=$1`, periodID); n != 1 {
		t.Errorf("budget lines: want 1, got %d", n)
	}
	if n := countRows(t, pool, `SELECT count(*) FROM transactions WHERE period_id=$1`, periodID); n != 1 {
		t.Errorf("transactions: want 1, got %d", n)
	}
	if n := countRows(t, pool, `SELECT count(*) FROM income_transactions WHERE period_id=$1`, periodID); n != 1 {
		t.Errorf("income transactions: want 1, got %d", n)
	}
	if n := countRows(t, pool, `SELECT count(*) FROM pot_splits WHERE period_id=$1`, periodID); n != 0 {
		t.Errorf("pot splits: want 0, got %d", n)
	}
}

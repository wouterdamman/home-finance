//go:build integration

package httpapi_test

import (
	"context"
	"net/http"
	"strconv"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// These tests pin the guards that keep a month's totals honest: no expense
// counted twice, no archived masterdata coming back, no money appearing in a
// pot without an expense behind it. Each test owns one year (2028-2033).

func periodPath(periodID int64, suffix string) string {
	return "/api/periods/" + strconv.FormatInt(periodID, 10) + suffix
}

// createTestCategory creates a top-level category over HTTP and removes it,
// with anything still hanging off it, when the test ends.
func createTestCategory(t *testing.T, c *apiClient, pool *pgxpool.Pool, name string, itemized bool) int64 {
	t.Helper()
	resp := c.do(http.MethodPost, "/api/categories", map[string]any{
		"name": name, "defaultAmountCents": 0, "isItemized": itemized, "includeInTemplate": true, "sortOrder": 900,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create category %s: want 201, got %d", name, resp.StatusCode)
	}
	var out struct {
		ID int64 `json:"id"`
	}
	c.decode(resp, &out)
	t.Cleanup(func() {
		ctx := context.Background()
		pool.Exec(ctx, `UPDATE categories SET parent_id=NULL WHERE parent_id=$1`, out.ID)
		pool.Exec(ctx, `DELETE FROM transactions WHERE category_id=$1`, out.ID)
		pool.Exec(ctx, `DELETE FROM budget_lines WHERE category_id=$1`, out.ID)
		if _, err := pool.Exec(ctx, `DELETE FROM categories WHERE id=$1`, out.ID); err != nil {
			t.Errorf("cleanup category %d: %v", out.ID, err)
		}
	})
	return out.ID
}

func createTestIncomeSource(t *testing.T, c *apiClient, pool *pgxpool.Pool, name string) int64 {
	t.Helper()
	resp := c.do(http.MethodPost, "/api/income-sources", map[string]any{
		"name": name, "defaultAmountCents": 0, "includeInTemplate": true, "sortOrder": 900,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create income source %s: want 201, got %d", name, resp.StatusCode)
	}
	var out struct {
		ID int64 `json:"id"`
	}
	c.decode(resp, &out)
	t.Cleanup(func() {
		ctx := context.Background()
		pool.Exec(ctx, `DELETE FROM income_transactions WHERE source_id=$1`, out.ID)
		pool.Exec(ctx, `DELETE FROM income_entries WHERE source_id=$1`, out.ID)
		if _, err := pool.Exec(ctx, `DELETE FROM income_sources WHERE id=$1`, out.ID); err != nil {
			t.Errorf("cleanup income source %d: %v", out.ID, err)
		}
	})
	return out.ID
}

func createBudgetLine(c *apiClient, periodID, categoryID int64) *http.Response {
	return c.do(http.MethodPost, periodPath(periodID, "/budget-lines"), map[string]any{
		"categoryId": categoryID, "amountCents": 0, "sortOrder": 0,
	})
}

func wantStatus(t *testing.T, c *apiClient, resp *http.Response, what string, status int, code string) {
	t.Helper()
	if resp.StatusCode != status {
		t.Errorf("%s: want %d, got %d", what, status, resp.StatusCode)
		resp.Body.Close()
		return
	}
	if code == "" {
		resp.Body.Close()
		return
	}
	if got := errorCode(t, c, resp); got != code {
		t.Errorf("%s: want error code %q, got %q", what, code, got)
	}
}

func countRows(t *testing.T, pool *pgxpool.Pool, query string, args ...any) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatalf("count: %v", err)
	}
	return n
}

// A parent's budget line sums its children's transactions. When the child
// still owns a line from before it was nested, a parent line in the same
// month counts every child transaction twice.
func TestParentLineRefusedWhileChildHasLine(t *testing.T) {
	srv, pool := newIntegrationServer(t)
	c := newAPIClient(t, srv)
	ctx := context.Background()
	const year = 2028
	wipeTestYear(t, pool, year)

	parentID := createTestCategory(t, c, pool, "ZTest Guard Parent 2028", true)
	childID := createTestCategory(t, c, pool, "ZTest Guard Child 2028", true)
	marchID := createTestPeriod(t, c, year, 3)

	wantStatus(t, c, createBudgetLine(c, marchID, childID), "child line while top-level", http.StatusCreated, "")
	// Nesting is allowed here: only the child has a line in March.
	if _, err := pool.Exec(ctx, `UPDATE categories SET parent_id=$2 WHERE id=$1`, childID, parentID); err != nil {
		t.Fatalf("nest child: %v", err)
	}
	wantStatus(t, c, createBudgetLine(c, marchID, parentID), "parent line next to child line", http.StatusConflict, "in_use")

	// A month that already holds both lines must not hand both to the next one.
	if _, err := pool.Exec(ctx,
		`INSERT INTO budget_lines (period_id,category_id,amount_cents,tracks_transactions,sort_order) VALUES ($1,$2,0,true,1)`,
		marchID, parentID); err != nil {
		t.Fatalf("insert parent line: %v", err)
	}
	resp := c.do(http.MethodPost, "/api/periods", map[string]any{"year": year, "month": 4, "copyFromPeriodId": marchID})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create April: want 201, got %d", resp.StatusCode)
	}
	var april struct {
		ID int64 `json:"id"`
	}
	c.decode(resp, &april)
	if n := countRows(t, pool, `SELECT count(*) FROM budget_lines WHERE period_id=$1 AND category_id=$2`, april.ID, parentID); n != 1 {
		t.Errorf("April parent lines: want 1, got %d", n)
	}
	if n := countRows(t, pool, `SELECT count(*) FROM budget_lines WHERE period_id=$1 AND category_id=$2`, april.ID, childID); n != 0 {
		t.Errorf("April child lines: want 0 (rolls up into the parent), got %d", n)
	}
}

// Archiving a category or income source has to stop it from being copied into
// every new month.
func TestArchivedMasterdataIsNotCopiedIntoNewPeriod(t *testing.T) {
	srv, pool := newIntegrationServer(t)
	c := newAPIClient(t, srv)
	const year = 2029
	wipeTestYear(t, pool, year)

	keptCat := createTestCategory(t, c, pool, "ZTest Template Kept 2029", false)
	goneCat := createTestCategory(t, c, pool, "ZTest Template Archived 2029", false)
	keptSrc := createTestIncomeSource(t, c, pool, "ZTest Source Kept 2029")
	goneSrc := createTestIncomeSource(t, c, pool, "ZTest Source Archived 2029")
	janID := createTestPeriod(t, c, year, 1)

	for _, cat := range []int64{keptCat, goneCat} {
		wantStatus(t, c, createBudgetLine(c, janID, cat), "budget line", http.StatusCreated, "")
	}
	for _, src := range []int64{keptSrc, goneSrc} {
		resp := c.do(http.MethodPost, periodPath(janID, "/incomes"), map[string]any{"sourceId": src, "amountCents": 1000, "sortOrder": 0})
		wantStatus(t, c, resp, "income entry", http.StatusCreated, "")
	}
	wantStatus(t, c, c.do(http.MethodPost, "/api/categories/"+strconv.FormatInt(goneCat, 10)+"/archive", nil), "archive category", http.StatusNoContent, "")
	wantStatus(t, c, c.do(http.MethodPost, "/api/income-sources/"+strconv.FormatInt(goneSrc, 10)+"/archive", nil), "archive income source", http.StatusNoContent, "")

	resp := c.do(http.MethodPost, "/api/periods", map[string]any{"year": year, "month": 2, "copyFromPeriodId": janID})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create February: want 201, got %d", resp.StatusCode)
	}
	var feb struct {
		ID int64 `json:"id"`
	}
	c.decode(resp, &feb)

	if n := countRows(t, pool, `SELECT count(*) FROM budget_lines WHERE period_id=$1 AND category_id=$2`, feb.ID, keptCat); n != 1 {
		t.Errorf("February line for the live category: want 1, got %d", n)
	}
	if n := countRows(t, pool, `SELECT count(*) FROM budget_lines WHERE period_id=$1 AND category_id=$2`, feb.ID, goneCat); n != 0 {
		t.Errorf("February line for the archived category: want 0, got %d", n)
	}
	if n := countRows(t, pool, `SELECT count(*) FROM income_entries WHERE period_id=$1 AND source_id=$2`, feb.ID, keptSrc); n != 1 {
		t.Errorf("February entry for the live source: want 1, got %d", n)
	}
	if n := countRows(t, pool, `SELECT count(*) FROM income_entries WHERE period_id=$1 AND source_id=$2`, feb.ID, goneSrc); n != 0 {
		t.Errorf("February entry for the archived source: want 0, got %d", n)
	}
}

// The carryover income entry mirrors the previous month's carryover_out ledger
// row. Editing or deleting it would leave the two out of step.
func TestCarryoverIncomeEntryIsReadOnly(t *testing.T) {
	srv, pool := newIntegrationServer(t)
	c := newAPIClient(t, srv)
	ctx := context.Background()
	const year = 2030
	wipeTestYear(t, pool, year)

	novID := createTestPeriod(t, c, year, 11)
	addIncome(t, c, novID, "ZTest salary", 10000)
	insertSplit(t, pool, novID, carryoverPotID(t, pool), "100")
	wantStatus(t, c, closePeriod(t, c, novID), "close November", http.StatusNoContent, "")

	var entryID, amount int64
	if err := pool.QueryRow(ctx, `
		SELECT ie.id, ie.amount_cents FROM income_entries ie JOIN periods p ON p.id=ie.period_id
		WHERE p.year=$1 AND p.month=12 AND ie.entry_type='carryover'`, year).Scan(&entryID, &amount); err != nil {
		t.Fatalf("carryover entry in December: %v", err)
	}
	if amount != 10000 {
		t.Fatalf("carryover amount: want 10000, got %d", amount)
	}
	path := "/api/incomes/" + strconv.FormatInt(entryID, 10)
	resp := c.do(http.MethodPut, path, map[string]any{"amountCents": 1, "notes": "", "sortOrder": 0})
	wantStatus(t, c, resp, "edit carryover entry", http.StatusConflict, "carryover_entry")
	if _, err := pool.Exec(ctx, `UPDATE income_entries SET amount_cents=0 WHERE id=$1`, entryID); err != nil {
		t.Fatalf("zero the entry: %v", err)
	}
	wantStatus(t, c, c.do(http.MethodDelete, path, nil), "delete carryover entry", http.StatusConflict, "carryover_entry")
	if n := countRows(t, pool, `SELECT count(*) FROM income_entries WHERE id=$1`, entryID); n != 1 {
		t.Errorf("carryover entry rows after refused delete: want 1, got %d", n)
	}
}

// A paid transaction with a destination books a deposit. Without a budget line
// that sums the category's transactions the month records no expense for it,
// so the pot would grow out of nothing.
func TestLinkedTransactionNeedsTrackingLine(t *testing.T) {
	srv, pool := newIntegrationServer(t)
	c := newAPIClient(t, srv)
	ctx := context.Background()
	const year = 2031
	wipeTestYear(t, pool, year)

	catID := createTestCategory(t, c, pool, "ZTest Linked 2031", false)
	potID := createTestPot(t, pool, "ZTest Linked Pot 2031", "normal", 900)
	// Runs before the pot's own cleanup, which the transactions would block.
	t.Cleanup(func() { pool.Exec(ctx, `DELETE FROM transactions WHERE dest_pot_id=$1`, potID) })
	periodID := createTestPeriod(t, c, year, 2)
	create := func() *http.Response {
		return c.do(http.MethodPost, periodPath(periodID, "/transactions"), map[string]any{
			"categoryId": catID, "amountCents": 2500, "description": "ZTest deposit", "txDate": "2031-02-10",
			"status": "paid", "destination": map[string]any{"potId": potID},
		})
	}
	potRows := func() int {
		return countRows(t, pool, `SELECT count(*) FROM pot_ledger WHERE pot_id=$1`, potID)
	}

	wantStatus(t, c, create(), "linked transaction without a line", http.StatusConflict, "line_not_tracked")
	wantStatus(t, c, createBudgetLine(c, periodID, catID), "budget line", http.StatusCreated, "")
	wantStatus(t, c, create(), "linked transaction on a fixed-amount line", http.StatusConflict, "line_not_tracked")
	if n := potRows(); n != 0 {
		t.Errorf("pot ledger rows after refused transactions: want 0, got %d", n)
	}

	if _, err := pool.Exec(ctx, `UPDATE budget_lines SET tracks_transactions=true WHERE period_id=$1 AND category_id=$2`, periodID, catID); err != nil {
		t.Fatalf("track line: %v", err)
	}
	wantStatus(t, c, create(), "linked transaction on a tracking line", http.StatusCreated, "")
	if n := potRows(); n != 1 {
		t.Errorf("pot ledger rows after the accepted transaction: want 1, got %d", n)
	}

	// Settling an expected transaction books the deposit too, so it goes
	// through the same check.
	var expectedID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO transactions (period_id,category_id,amount_cents,description,tx_date,status,dest_pot_id) VALUES ($1,$2,100,'ZTest expected','2031-02-01','expected',$3) RETURNING id`,
		periodID, catID, potID).Scan(&expectedID); err != nil {
		t.Fatalf("insert expected transaction: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE budget_lines SET tracks_transactions=false WHERE period_id=$1 AND category_id=$2`, periodID, catID); err != nil {
		t.Fatalf("untrack line: %v", err)
	}
	resp := c.do(http.MethodPost, "/api/transactions/"+strconv.FormatInt(expectedID, 10)+"/mark-paid", map[string]any{"txDate": "2031-02-11"})
	wantStatus(t, c, resp, "settle a linked transaction on a fixed-amount line", http.StatusConflict, "line_not_tracked")
	if n := potRows(); n != 1 {
		t.Errorf("pot ledger rows after the refused settle: want 1, got %d", n)
	}
}

// Closing a month writes its carryover into the next one. With the month before
// it still open, that earlier month can never be closed again: its own
// carryover would have to land in a month that is already closed.
func TestCloseRefusedWhilePreviousMonthOpen(t *testing.T) {
	srv, pool := newIntegrationServer(t)
	c := newAPIClient(t, srv)
	const year = 2032
	wipeTestYear(t, pool, year)

	marchID := createTestPeriod(t, c, year, 3)
	aprilID := createTestPeriod(t, c, year, 4)

	wantStatus(t, c, closePeriod(t, c, aprilID), "close April before March", http.StatusConflict, "previous_period_open")
	if got := periodStatus(t, pool, aprilID); got != "open" {
		t.Errorf("April status after refused close: want open, got %s", got)
	}
	wantStatus(t, c, closePeriod(t, c, marchID), "close March", http.StatusNoContent, "")
	wantStatus(t, c, closePeriod(t, c, aprilID), "close April after March", http.StatusNoContent, "")
}

// The kind decides what a pot's ledger rows mean (savings versus the carryover
// buffer), so it cannot change once the pot holds history.
func TestPotKindLockedOnceInUse(t *testing.T) {
	srv, pool := newIntegrationServer(t)
	c := newAPIClient(t, srv)
	ctx := context.Background()

	usedID := createTestPot(t, pool, "ZTest Kind Used", "normal", 900)
	if _, err := pool.Exec(ctx,
		`INSERT INTO pot_ledger (pot_id,entry_type,amount_cents,description,entry_date) VALUES ($1,'adjustment',500,'ZTest',CURRENT_DATE)`, usedID); err != nil {
		t.Fatalf("insert ledger row: %v", err)
	}
	path := "/api/pots/" + strconv.FormatInt(usedID, 10)
	resp := c.do(http.MethodPut, path, map[string]any{"name": "ZTest Kind Used", "kind": "carryover", "sortOrder": 900})
	wantStatus(t, c, resp, "change kind of a pot with history", http.StatusConflict, "in_use")
	// Everything else stays editable.
	resp = c.do(http.MethodPut, path, map[string]any{"name": "ZTest Kind Used Renamed", "kind": "normal", "sortOrder": 901})
	wantStatus(t, c, resp, "rename a pot with history", http.StatusNoContent, "")
}

// Every balance screen leaves archived pots out, so archiving one that still
// holds money makes that money disappear from view.
func TestArchivePotRefusedWithBalance(t *testing.T) {
	srv, pool := newIntegrationServer(t)
	c := newAPIClient(t, srv)
	ctx := context.Background()

	potID := createTestPot(t, pool, "ZTest Archive Balance", "normal", 900)
	if _, err := pool.Exec(ctx,
		`INSERT INTO pot_ledger (pot_id,entry_type,amount_cents,description,entry_date) VALUES ($1,'adjustment',500,'ZTest',CURRENT_DATE)`, potID); err != nil {
		t.Fatalf("insert ledger row: %v", err)
	}
	path := "/api/pots/" + strconv.FormatInt(potID, 10) + "/archive"
	wantStatus(t, c, c.do(http.MethodPost, path, nil), "archive pot with a balance", http.StatusConflict, "pot_not_empty")
	if n := countRows(t, pool, `SELECT count(*) FROM pots WHERE id=$1 AND archived_at IS NULL`, potID); n != 1 {
		t.Errorf("pot must stay unarchived after the refusal")
	}

	if _, err := pool.Exec(ctx,
		`INSERT INTO pot_ledger (pot_id,entry_type,amount_cents,description,entry_date) VALUES ($1,'withdrawal',-500,'ZTest',CURRENT_DATE)`, potID); err != nil {
		t.Fatalf("insert withdrawal: %v", err)
	}
	wantStatus(t, c, c.do(http.MethodPost, path, nil), "archive empty pot", http.StatusNoContent, "")
	wantStatus(t, c, c.do(http.MethodPost, path, nil), "unarchive pot", http.StatusNoContent, "")
}

// Input the client can fix must come back as 4xx, not as a 500.
func TestWriteErrorsAreClientErrors(t *testing.T) {
	srv, pool := newIntegrationServer(t)
	c := newAPIClient(t, srv)
	const year = 2033
	wipeTestYear(t, pool, year)

	catID := createTestCategory(t, c, pool, "ZTest Errors 2033", true)
	srcID := createTestIncomeSource(t, c, pool, "ZTest Errors Source 2033")
	potID := createTestPot(t, pool, "ZTest Errors Pot 2033", "normal", 900)
	periodID := createTestPeriod(t, c, year, 6)

	income := func() *http.Response {
		return c.do(http.MethodPost, periodPath(periodID, "/incomes"), map[string]any{"sourceId": srcID, "amountCents": 100, "sortOrder": 0})
	}
	wantStatus(t, c, income(), "first income entry", http.StatusCreated, "")
	wantStatus(t, c, income(), "second income entry for the same source", http.StatusConflict, "conflict")

	wantStatus(t, c, createBudgetLine(c, periodID, catID), "first budget line", http.StatusCreated, "")
	wantStatus(t, c, createBudgetLine(c, periodID, catID), "second budget line for the same category", http.StatusConflict, "conflict")

	resp := c.do(http.MethodPost, periodPath(periodID, "/transactions"), map[string]any{
		"categoryId": catID, "amountCents": 100, "description": "ZTest", "txDate": "10-06-2033",
	})
	wantStatus(t, c, resp, "transaction with a malformed date", http.StatusBadRequest, "bad_request")
	resp = c.do(http.MethodPost, periodPath(periodID, "/transactions"), map[string]any{
		"categoryId": int64(-1), "amountCents": 100, "description": "ZTest", "txDate": "2033-06-10",
	})
	wantStatus(t, c, resp, "transaction for an unknown category", http.StatusNotFound, "not_found")
	resp = c.do(http.MethodPost, periodPath(periodID, "/income-transactions"), map[string]any{
		"sourceId": srcID, "amountCents": 100, "description": "ZTest", "txDate": "10-06-2033",
	})
	wantStatus(t, c, resp, "income transaction with a malformed date", http.StatusBadRequest, "bad_request")

	resp = c.do(http.MethodPut, periodPath(periodID, "/splits"), map[string]any{"splits": []map[string]any{
		{"potId": potID, "percentage": "30"}, {"potId": potID, "percentage": "20"},
	}})
	wantStatus(t, c, resp, "splits naming a pot twice", http.StatusBadRequest, "bad_request")
}

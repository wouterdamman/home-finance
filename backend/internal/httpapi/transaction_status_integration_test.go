//go:build integration

package httpapi_test

import (
	"context"
	"net/http"
	"strconv"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Years 2042-2044 belong to these tests alone; see the testing notes in AGENTS.md.

type txStatusRow struct {
	ID          int64   `json:"id"`
	CategoryID  int64   `json:"categoryId"`
	SourceID    int64   `json:"sourceId"`
	AmountCents int64   `json:"amountCents"`
	TxDate      *string `json:"txDate"`
	Status      string  `json:"status"`
}

// txStatusCategory creates a category and removes it, with its rows, in cleanup.
func txStatusCategory(t *testing.T, c *apiClient, pool *pgxpool.Pool, name string, itemized, template, autofill bool) int64 {
	t.Helper()
	resp := c.do(http.MethodPost, "/api/categories", map[string]any{
		"name": name, "defaultAmountCents": 0, "isItemized": itemized,
		"includeInTemplate": template, "autofillActual": autofill, "sortOrder": 980,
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
		pool.Exec(ctx, `DELETE FROM transactions WHERE category_id=$1`, out.ID)
		pool.Exec(ctx, `DELETE FROM budget_lines WHERE category_id=$1`, out.ID)
		if _, err := pool.Exec(ctx, `DELETE FROM categories WHERE id=$1`, out.ID); err != nil {
			t.Errorf("cleanup category %d: %v", out.ID, err)
		}
	})
	return out.ID
}

// txStatusIncomeSource creates an itemized income source and removes it, with its rows, in cleanup.
func txStatusIncomeSource(t *testing.T, c *apiClient, pool *pgxpool.Pool, name string) int64 {
	t.Helper()
	resp := c.do(http.MethodPost, "/api/income-sources", map[string]any{
		"name": name, "defaultAmountCents": 0, "isItemized": true,
		"includeInTemplate": false, "autofillActual": false, "sortOrder": 980,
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

func decodeTxRow(t *testing.T, c *apiClient, resp *http.Response, wantHTTP int) txStatusRow {
	t.Helper()
	if resp.StatusCode != wantHTTP {
		t.Fatalf("want HTTP %d, got %d", wantHTTP, resp.StatusCode)
	}
	var row txStatusRow
	c.decode(resp, &row)
	return row
}

func expectNoContentResp(t *testing.T, resp *http.Response) {
	t.Helper()
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("want 204, got %d", resp.StatusCode)
	}
}

func expectErrorResp(t *testing.T, c *apiClient, resp *http.Response, wantHTTP int, wantCode string) {
	t.Helper()
	if resp.StatusCode != wantHTTP {
		t.Fatalf("want HTTP %d (%s), got %d", wantHTTP, wantCode, resp.StatusCode)
	}
	if code := errorCode(t, c, resp); code != wantCode {
		t.Errorf("error code: want %s, got %q", wantCode, code)
	}
}

func itoa(id int64) string { return strconv.FormatInt(id, 10) }

func TestTransactionStatusExpenseLifecycle(t *testing.T) {
	srv, pool := newIntegrationServer(t)
	c := newAPIClient(t, srv)
	const year = 2042
	wipeTestYear(t, pool, year)

	catID := txStatusCategory(t, c, pool, "ZTest Status Expense 2042", false, false, false)
	periodID := createTestPeriod(t, c, year, 1)
	base := "/api/periods/" + itoa(periodID) + "/transactions"

	paid := decodeTxRow(t, c, c.do(http.MethodPost, base, map[string]any{
		"categoryId": catID, "amountCents": 1000, "description": "default", "txDate": "2042-01-03",
	}), http.StatusCreated)
	if paid.Status != "paid" {
		t.Errorf("create without status: want paid, got %q", paid.Status)
	}

	expected := decodeTxRow(t, c, c.do(http.MethodPost, base, map[string]any{
		"categoryId": catID, "amountCents": 2500, "description": "bill", "txDate": "2042-01-05", "status": "expected",
	}), http.StatusCreated)
	if expected.Status != "expected" {
		t.Errorf("create expected: want expected, got %q", expected.Status)
	}

	var list []txStatusRow
	c.decode(c.do(http.MethodGet, base, nil), &list)
	statuses := map[int64]string{}
	for _, row := range list {
		statuses[row.ID] = row.Status
	}
	if len(list) != 2 || statuses[paid.ID] != "paid" || statuses[expected.ID] != "expected" {
		t.Errorf("list statuses: want paid+expected for this period, got %v", statuses)
	}

	expectNoContentResp(t, c.do(http.MethodPut, "/api/transactions/"+itoa(expected.ID), map[string]any{
		"amountCents": 2600, "description": "bill edited", "txDate": "2042-01-06",
	}))
	expectErrorResp(t, c, c.do(http.MethodPut, "/api/transactions/"+itoa(paid.ID), map[string]any{
		"amountCents": 1100, "description": "nope", "txDate": "2042-01-03",
	}), http.StatusConflict, "transaction_paid")

	expectErrorResp(t, c, c.do(http.MethodPost, "/api/transactions/"+itoa(expected.ID)+"/mark-paid", map[string]any{
		"amountCents": 2700,
	}), http.StatusBadRequest, "bad_request")

	settled := decodeTxRow(t, c, c.do(http.MethodPost, "/api/transactions/"+itoa(expected.ID)+"/mark-paid", map[string]any{
		"txDate": "2042-01-07", "amountCents": 2700,
	}), http.StatusOK)
	if settled.Status != "paid" || settled.AmountCents != 2700 || settled.TxDate == nil || *settled.TxDate != "2042-01-07" {
		t.Errorf("mark-paid: want paid, 2700, 2042-01-07, got %+v", settled)
	}
	expectErrorResp(t, c, c.do(http.MethodPost, "/api/transactions/"+itoa(expected.ID)+"/mark-paid", map[string]any{
		"txDate": "2042-01-08",
	}), http.StatusConflict, "already_paid")

	keepAmount := decodeTxRow(t, c, c.do(http.MethodPost, base, map[string]any{
		"categoryId": catID, "amountCents": 500, "description": "keep", "txDate": "2042-01-09", "status": "expected",
	}), http.StatusCreated)
	kept := decodeTxRow(t, c, c.do(http.MethodPost, "/api/transactions/"+itoa(keepAmount.ID)+"/mark-paid", map[string]any{
		"txDate": "2042-01-10",
	}), http.StatusOK)
	if kept.AmountCents != 500 {
		t.Errorf("mark-paid without amount: want 500 kept, got %d", kept.AmountCents)
	}

	reopened := decodeTxRow(t, c, c.do(http.MethodPost, "/api/transactions/"+itoa(expected.ID)+"/mark-expected", nil), http.StatusOK)
	if reopened.Status != "expected" {
		t.Errorf("mark-expected: want expected, got %q", reopened.Status)
	}
	expectNoContentResp(t, c.do(http.MethodPut, "/api/transactions/"+itoa(expected.ID), map[string]any{
		"amountCents": 2800, "description": "bill edited again", "txDate": "2042-01-07",
	}))
	expectErrorResp(t, c, c.do(http.MethodPost, "/api/transactions/"+itoa(expected.ID)+"/mark-expected", nil),
		http.StatusConflict, "already_expected")

	expectNoContentResp(t, c.do(http.MethodDelete, "/api/transactions/"+itoa(paid.ID), nil))
	expectNoContentResp(t, c.do(http.MethodDelete, "/api/transactions/"+itoa(expected.ID), nil))

	expectErrorResp(t, c, c.do(http.MethodPost, base, map[string]any{
		"categoryId": catID, "amountCents": 100, "status": "bogus",
	}), http.StatusBadRequest, "invalid_status")
}

func TestTransactionStatusIncomeLifecycle(t *testing.T) {
	srv, pool := newIntegrationServer(t)
	c := newAPIClient(t, srv)
	const year = 2042
	wipeTestYear(t, pool, year)

	sourceID := txStatusIncomeSource(t, c, pool, "ZTest Status Income 2042")
	periodID := createTestPeriod(t, c, year, 2)
	base := "/api/periods/" + itoa(periodID) + "/income-transactions"

	received := decodeTxRow(t, c, c.do(http.MethodPost, base, map[string]any{
		"sourceId": sourceID, "amountCents": 10000, "description": "default", "txDate": "2042-02-01",
	}), http.StatusCreated)
	if received.Status != "received" {
		t.Errorf("create without status: want received, got %q", received.Status)
	}

	expected := decodeTxRow(t, c, c.do(http.MethodPost, base, map[string]any{
		"sourceId": sourceID, "amountCents": 20000, "description": "expected pay", "txDate": "2042-02-03", "status": "expected",
	}), http.StatusCreated)
	if expected.Status != "expected" {
		t.Errorf("create expected: want expected, got %q", expected.Status)
	}

	expectNoContentResp(t, c.do(http.MethodPut, "/api/income-transactions/"+itoa(expected.ID), map[string]any{
		"amountCents": 20500, "description": "expected pay edited", "txDate": "2042-02-03",
	}))
	expectErrorResp(t, c, c.do(http.MethodPut, "/api/income-transactions/"+itoa(received.ID), map[string]any{
		"amountCents": 1, "description": "nope", "txDate": "2042-02-01",
	}), http.StatusConflict, "transaction_paid")

	settled := decodeTxRow(t, c, c.do(http.MethodPost, "/api/income-transactions/"+itoa(expected.ID)+"/mark-received", map[string]any{
		"txDate": "2042-02-04", "amountCents": 20700,
	}), http.StatusOK)
	if settled.Status != "received" || settled.AmountCents != 20700 || settled.TxDate == nil || *settled.TxDate != "2042-02-04" {
		t.Errorf("mark-received: want received, 20700, 2042-02-04, got %+v", settled)
	}
	expectErrorResp(t, c, c.do(http.MethodPost, "/api/income-transactions/"+itoa(expected.ID)+"/mark-received", map[string]any{
		"txDate": "2042-02-05",
	}), http.StatusConflict, "already_received")

	reopened := decodeTxRow(t, c, c.do(http.MethodPost, "/api/income-transactions/"+itoa(expected.ID)+"/mark-expected", nil), http.StatusOK)
	if reopened.Status != "expected" {
		t.Errorf("mark-expected: want expected, got %q", reopened.Status)
	}
	expectNoContentResp(t, c.do(http.MethodPut, "/api/income-transactions/"+itoa(expected.ID), map[string]any{
		"amountCents": 20700, "description": "expected pay edited again", "txDate": "2042-02-04",
	}))

	expectNoContentResp(t, c.do(http.MethodDelete, "/api/income-transactions/"+itoa(received.ID), nil))
	expectNoContentResp(t, c.do(http.MethodDelete, "/api/income-transactions/"+itoa(expected.ID), nil))

	expectErrorResp(t, c, c.do(http.MethodPost, base, map[string]any{
		"sourceId": sourceID, "amountCents": 100, "status": "paid",
	}), http.StatusBadRequest, "invalid_status")
}

func TestTransactionStatusCopiedIntoNextPeriodAsExpected(t *testing.T) {
	srv, pool := newIntegrationServer(t)
	c := newAPIClient(t, srv)
	const year = 2043
	wipeTestYear(t, pool, year)

	// Itemized + include_in_template + autofill_actual: its transactions are copied forward.
	catID := txStatusCategory(t, c, pool, "ZTest Status Copy 2043", true, true, true)

	src := createTestPeriod(t, c, year, 1)
	decodeTxRow(t, c, c.do(http.MethodPost, "/api/periods/"+itoa(src)+"/transactions", map[string]any{
		"categoryId": catID, "amountCents": 4200, "description": "monthly", "txDate": "2043-01-10",
	}), http.StatusCreated)

	resp := c.do(http.MethodPost, "/api/periods", map[string]any{
		"year": year, "month": 2, "copyFromPeriodId": src,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create period via copy: want 201, got %d", resp.StatusCode)
	}
	var dest struct {
		ID int64 `json:"id"`
	}
	c.decode(resp, &dest)

	var list []txStatusRow
	c.decode(c.do(http.MethodGet, "/api/periods/"+itoa(dest.ID)+"/transactions", nil), &list)
	var copied []txStatusRow
	for _, row := range list {
		if row.CategoryID == catID {
			copied = append(copied, row)
		}
	}
	if len(copied) != 1 {
		t.Fatalf("copied transactions: want 1, got %d", len(copied))
	}
	if copied[0].Status != "expected" {
		t.Errorf("copied transaction status: want expected, got %q", copied[0].Status)
	}
	if copied[0].AmountCents != 4200 {
		t.Errorf("copied transaction amount: want 4200, got %d", copied[0].AmountCents)
	}
}

func TestTransactionStatusBlocksCloseAndBudgetLineToggle(t *testing.T) {
	srv, pool := newIntegrationServer(t)
	c := newAPIClient(t, srv)
	const year = 2044
	wipeTestYear(t, pool, year)

	catID := txStatusCategory(t, c, pool, "ZTest Status Close 2044", true, false, false)
	potID := createTestPot(t, pool, "ZTest Status Pot 2044", "normal", 950)

	periodID := createTestPeriod(t, c, year, 1)
	addIncome(t, c, periodID, "Test salary", 500000)
	insertSplit(t, pool, periodID, potID, "100")

	unpaid := decodeTxRow(t, c, c.do(http.MethodPost, "/api/periods/"+itoa(periodID)+"/transactions", map[string]any{
		"categoryId": catID, "amountCents": 10000, "description": "unpaid bill", "txDate": "2044-01-15", "status": "expected",
	}), http.StatusCreated)

	resp := closePeriod(t, c, periodID)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("close with expected transaction: want 409, got %d", resp.StatusCode)
	}
	var body struct {
		Error struct {
			Code    string `json:"code"`
			Details struct {
				Items []struct {
					Kind        string `json:"kind"`
					ID          int64  `json:"id"`
					AmountCents int64  `json:"amountCents"`
				} `json:"items"`
			} `json:"details"`
		} `json:"error"`
	}
	c.decode(resp, &body)
	if body.Error.Code != "expected_transactions" {
		t.Errorf("error code: want expected_transactions, got %q", body.Error.Code)
	}
	if n := len(body.Error.Details.Items); n != 1 {
		t.Fatalf("details.items: want 1, got %d", n)
	}
	if item := body.Error.Details.Items[0]; item.ID != unpaid.ID || item.Kind != "expense" || item.AmountCents != 10000 {
		t.Errorf("details.items[0]: want expense %d 10000, got %+v", unpaid.ID, item)
	}
	if got := periodStatus(t, pool, periodID); got != "open" {
		t.Errorf("status after rejected close: want open, got %s", got)
	}

	decodeTxRow(t, c, c.do(http.MethodPost, "/api/transactions/"+itoa(unpaid.ID)+"/mark-paid", map[string]any{
		"txDate": "2044-01-16",
	}), http.StatusOK)

	closeResp := closePeriod(t, c, periodID)
	expectNoContentResp(t, closeResp)
	if got := periodStatus(t, pool, periodID); got != "closed" {
		t.Errorf("status after close: want closed, got %s", got)
	}

	// Budget-line toggle guard, in a second open period.
	period2 := createTestPeriod(t, c, year, 2)
	resp = c.do(http.MethodPost, "/api/periods/"+itoa(period2)+"/budget-lines", map[string]any{
		"categoryId": catID, "amountCents": 0, "sortOrder": 0,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create budget line: want 201, got %d", resp.StatusCode)
	}
	var line struct {
		ID                 int64 `json:"id"`
		TracksTransactions bool  `json:"tracksTransactions"`
	}
	c.decode(resp, &line)
	if !line.TracksTransactions {
		t.Fatalf("budget line for itemized category: want tracksTransactions true")
	}

	pending := decodeTxRow(t, c, c.do(http.MethodPost, "/api/periods/"+itoa(period2)+"/transactions", map[string]any{
		"categoryId": catID, "amountCents": 300, "description": "pending", "txDate": "2044-02-03", "status": "expected",
	}), http.StatusCreated)

	toggleOff := map[string]any{"amountCents": 0, "tracksTransactions": false, "sortOrder": 0}
	expectErrorResp(t, c, c.do(http.MethodPut, "/api/budget-lines/"+itoa(line.ID), toggleOff),
		http.StatusConflict, "expected_transactions_present")

	decodeTxRow(t, c, c.do(http.MethodPost, "/api/transactions/"+itoa(pending.ID)+"/mark-paid", map[string]any{
		"txDate": "2044-02-04",
	}), http.StatusOK)
	expectNoContentResp(t, c.do(http.MethodPut, "/api/budget-lines/"+itoa(line.ID), toggleOff))
}

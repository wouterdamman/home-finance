//go:build integration

package httpapi_test

import (
	"context"
	"net/http"
	"strconv"
	"testing"
)

// A fixed budget line carries an expected/paid status: a new month copies it
// forward as expected, it does not count until marked paid, and the month
// cannot close while it is still expected. This file owns the year 2067.
func TestFixedBudgetLineExpectedUntilPaid(t *testing.T) {
	srv, pool := newIntegrationServer(t)
	c := newAPIClient(t, srv)
	const year = 2067
	wipeTestYear(t, pool, year)
	catID := createTestCategory(t, c, pool, "ZTest Mortgage 2067", false)
	if _, err := pool.Exec(context.Background(),
		`UPDATE categories SET default_amount_cents=150000, autofill_actual=true WHERE id=$1`, catID); err != nil {
		t.Fatalf("set default: %v", err)
	}
	carry := carryoverPotID(t, pool)

	// January: the line is booked paid (the API default), so it counts.
	jan := createTestPeriod(t, c, year, 1)
	addIncome(t, c, jan, "ZTest salary", 400000)
	resp := c.do(http.MethodPost, "/api/periods/"+strconv.FormatInt(jan, 10)+"/budget-lines", map[string]any{
		"categoryId": catID, "amountCents": 150000, "sortOrder": 0,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create line: want 201, got %d", resp.StatusCode)
	}
	resp.Body.Close()
	insertSplit(t, pool, jan, carry, "100")
	wantStatus(t, c, closePeriod(t, c, jan), "close January", http.StatusNoContent, "")

	// February was created by the close: its copied line is expected.
	var feb int64
	if err := pool.QueryRow(context.Background(), `SELECT id FROM periods WHERE year=$1 AND month=2`, year).Scan(&feb); err != nil {
		t.Fatalf("february: %v", err)
	}
	type line struct {
		ID             int64  `json:"id"`
		CategoryID     *int64 `json:"categoryId"`
		AmountCents    int64  `json:"amountCents"`
		EffectiveCents int64  `json:"effectiveCents"`
		ExpectedCents  int64  `json:"expectedCents"`
		Status         string `json:"status"`
		SortOrder      int    `json:"sortOrder"`
	}
	var ov struct {
		ExpenseTotalCents    int64  `json:"expenseTotalCents"`
		ExpenseExpectedCents int64  `json:"expenseExpectedCents"`
		BudgetLines          []line `json:"budgetLines"`
	}
	read := func() line {
		t.Helper()
		resp := c.do(http.MethodGet, "/api/periods/"+strconv.FormatInt(feb, 10)+"/overview", nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("overview: want 200, got %d", resp.StatusCode)
		}
		c.decode(resp, &ov)
		for _, l := range ov.BudgetLines {
			if l.CategoryID != nil && *l.CategoryID == catID {
				return l
			}
		}
		t.Fatalf("february has no line for the category: %+v", ov.BudgetLines)
		return line{}
	}

	l := read()
	if l.Status != "expected" || l.AmountCents != 150000 || l.EffectiveCents != 0 || l.ExpectedCents != 150000 {
		t.Fatalf("copied line = %+v, want expected 150000 not counted", l)
	}
	if ov.ExpenseTotalCents != 0 || ov.ExpenseExpectedCents != 150000 {
		t.Fatalf("february expense/expected = %d/%d, want 0/150000", ov.ExpenseTotalCents, ov.ExpenseExpectedCents)
	}

	// The month cannot close while the line is expected.
	wantStatus(t, c, closePeriod(t, c, feb), "close February with an expected line", http.StatusConflict, "expected_transactions")

	// Marking it paid counts it and lets the month close.
	resp = c.do(http.MethodPut, "/api/budget-lines/"+strconv.FormatInt(l.ID, 10), map[string]any{
		"amountCents": l.AmountCents, "tracksTransactions": false, "sortOrder": l.SortOrder, "status": "paid",
	})
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("mark paid: want 204, got %d", resp.StatusCode)
	}
	resp.Body.Close()
	l = read()
	if l.Status != "paid" || l.EffectiveCents != 150000 || ov.ExpenseTotalCents != 150000 || ov.ExpenseExpectedCents != 0 {
		t.Fatalf("after paid: line %+v, expense %d/%d, want paid and counted", l, ov.ExpenseTotalCents, ov.ExpenseExpectedCents)
	}
	wantStatus(t, c, closePeriod(t, c, feb), "close February", http.StatusNoContent, "")
}

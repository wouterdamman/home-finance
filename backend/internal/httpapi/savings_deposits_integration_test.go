//go:build integration

package httpapi_test

import (
	"context"
	"net/http"
	"strconv"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Savings deposits booked through the month page's "Stortingen spaargeld"
// section: a paid transaction in the savings-deposit category with a pot or kid
// destination. This file owns the years 2052 and 2059.

type sdOverview struct {
	ExpenseTotalCents  int64 `json:"expenseTotalCents"`
	SurplusCents       int64 `json:"surplusCents"`
	DepositsTotalCents int64 `json:"depositsTotalCents"`
	SavingsDeposits    []struct {
		ID          int64   `json:"id"`
		Kind        string  `json:"kind"`
		PotID       *int64  `json:"potId"`
		KidID       *int64  `json:"kidId"`
		Owner       *string `json:"owner"`
		AmountCents int64   `json:"amountCents"`
		EntryDate   string  `json:"entryDate"`
		Status      string  `json:"status"`
		Repeats     bool    `json:"repeats"`
	} `json:"savingsDeposits"`
	BudgetLines []struct {
		CategoryID         *int64 `json:"categoryId"`
		TracksTransactions bool   `json:"tracksTransactions"`
		EffectiveCents     int64  `json:"effectiveCents"`
	} `json:"budgetLines"`
}

func sdPost(c *apiClient, periodID int64, body map[string]any) *http.Response {
	return c.do(http.MethodPost, "/api/periods/"+strconv.FormatInt(periodID, 10)+"/savings-deposits", body)
}

func sdOverviewOf(t *testing.T, c *apiClient, periodID int64) sdOverview {
	t.Helper()
	resp := c.do(http.MethodGet, "/api/periods/"+strconv.FormatInt(periodID, 10)+"/overview", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("overview: want 200, got %d", resp.StatusCode)
	}
	var out sdOverview
	c.decode(resp, &out)
	return out
}

func sdScalar(t *testing.T, pool *pgxpool.Pool, q string, args ...any) int64 {
	t.Helper()
	var n int64
	if err := pool.QueryRow(context.Background(), q, args...).Scan(&n); err != nil {
		t.Fatalf("query %s: %v", q, err)
	}
	return n
}

// sdKeepSavingsCategory restores which category carries is_savings_deposit
// after the test, and removes a savings category the test made the server create.
func sdKeepSavingsCategory(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	ctx := context.Background()
	var before *int64
	_ = pool.QueryRow(ctx, `SELECT id FROM categories WHERE is_savings_deposit`).Scan(&before)
	t.Cleanup(func() {
		var now *int64
		_ = pool.QueryRow(ctx, `SELECT id FROM categories WHERE is_savings_deposit`).Scan(&now)
		pool.Exec(ctx, `UPDATE categories SET is_savings_deposit=false WHERE is_savings_deposit`)
		if now != nil && (before == nil || *now != *before) {
			// Created or marked by the test: drop it if nothing refers to it any more.
			pool.Exec(ctx, `DELETE FROM categories c WHERE c.id=$1 AND c.name='Sparen'
				AND NOT EXISTS (SELECT 1 FROM transactions t WHERE t.category_id=c.id)
				AND NOT EXISTS (SELECT 1 FROM budget_lines b WHERE b.category_id=c.id)`, *now)
		}
		if before != nil {
			pool.Exec(ctx, `UPDATE categories SET is_savings_deposit=true WHERE id=$1`, *before)
		}
	})
}

// sdSettings saves Settings › Savings: the savings and external category.
func sdSettings(c *apiClient, savings, external *int64) *http.Response {
	return c.do(http.MethodPut, "/api/savings-settings", map[string]any{
		"savingsCategoryId": savings, "externalSavingsCategoryId": external,
	})
}

func TestSavingsDepositBooksPotAndKid(t *testing.T) {
	srv, pool := newIntegrationServer(t)
	c := newAPIClient(t, srv)
	sdKeepSavingsCategory(t, pool)
	potID := createTestPot(t, pool, "ZTest Deposit Pot 2052", "normal", 9052)
	kidID := tkInsertKid(t, pool, "ZTest Deposit Kid 2052", false)
	// Registered after the pot and kid, so it runs first: the periods (and their
	// transactions and linked ledger rows) go before the pot and kid do.
	wipeTestYear(t, pool, 2052)

	p := createTestPeriod(t, c, 2052, 4)
	addIncome(t, c, p, "ZTest salary", 200000)

	resp := sdPost(c, p, map[string]any{"potId": potID, "amountCents": 100000, "description": "Tuin", "entryDate": "2052-04-10"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("pot deposit: want 201, got %d", resp.StatusCode)
	}
	var created struct {
		ID         int64 `json:"id"`
		CategoryID int64 `json:"categoryId"`
	}
	c.decode(resp, &created)

	resp = sdPost(c, p, map[string]any{"kidId": kidID, "owner": "ours", "amountCents": 2500, "description": "Kid", "entryDate": "2052-04-11", "repeats": true})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("kid deposit: want 201, got %d", resp.StatusCode)
	}
	resp.Body.Close()

	// One flagged category, one budget line in the month, both deposits on it.
	if n := sdScalar(t, pool, `SELECT count(*) FROM categories WHERE is_savings_deposit`); n != 1 {
		t.Fatalf("savings categories = %d, want 1", n)
	}
	if n := sdScalar(t, pool, `SELECT count(*) FROM budget_lines WHERE period_id=$1 AND category_id=$2`, p, created.CategoryID); n != 1 {
		t.Fatalf("savings budget lines = %d, want 1", n)
	}

	ov := sdOverviewOf(t, c, p)
	if ov.DepositsTotalCents != 102500 || len(ov.SavingsDeposits) != 2 {
		t.Fatalf("deposits = %d / %+v, want 102500 over 2 rows", ov.DepositsTotalCents, ov.SavingsDeposits)
	}
	if d := ov.SavingsDeposits[0]; d.Kind != "pot" || d.PotID == nil || *d.PotID != potID || d.EntryDate != "2052-04-10" {
		t.Fatalf("first deposit = %+v, want pot %d on 2052-04-10", d, potID)
	}
	if d := ov.SavingsDeposits[1]; d.Kind != "kid" || d.KidID == nil || *d.KidID != kidID || d.Owner == nil || *d.Owner != "ours" || d.Status != "paid" || !d.Repeats {
		t.Fatalf("second deposit = %+v, want paid repeating kid %d (ours)", d, kidID)
	}
	// Deposits are expenses of the month.
	if ov.ExpenseTotalCents != 102500 || ov.SurplusCents != 97500 {
		t.Fatalf("expense/surplus = %d/%d, want 102500/97500", ov.ExpenseTotalCents, ov.SurplusCents)
	}

	// The pot and the kid account received the money.
	if n := sdScalar(t, pool, `SELECT COALESCE(SUM(amount_cents),0) FROM pot_ledger WHERE pot_id=$1 AND entry_type='deposit'`, potID); n != 100000 {
		t.Fatalf("pot deposits = %d, want 100000", n)
	}
	if n := sdScalar(t, pool, `SELECT COALESCE(SUM(amount_cents),0) FROM kid_savings_ledger WHERE kid_id=$1 AND entry_type='deposit'`, kidID); n != 2500 {
		t.Fatalf("kid deposits = %d, want 2500", n)
	}

	// Copy-forward brings back only the repeating deposit, as expected.
	resp = c.do(http.MethodPost, "/api/periods", map[string]any{"year": 2052, "month": 5, "copyFromPeriodId": p})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create May with copy: got %d", resp.StatusCode)
	}
	var may struct {
		ID int64 `json:"id"`
	}
	c.decode(resp, &may)
	mov := sdOverviewOf(t, c, may.ID)
	if len(mov.SavingsDeposits) != 1 || mov.SavingsDeposits[0].Kind != "kid" || mov.SavingsDeposits[0].Status != "expected" || mov.SavingsDeposits[0].AmountCents != 2500 {
		t.Fatalf("May deposits = %+v, want only the kid deposit, expected", mov.SavingsDeposits)
	}

	// Deleting the transaction takes the pot deposit with it.
	resp = c.do(http.MethodDelete, "/api/transactions/"+strconv.FormatInt(created.ID, 10), nil)
	if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK {
		t.Fatalf("delete deposit: got %d", resp.StatusCode)
	}
	resp.Body.Close()
	if n := sdScalar(t, pool, `SELECT count(*) FROM pot_ledger WHERE pot_id=$1`, potID); n != 0 {
		t.Fatalf("pot ledger rows after delete = %d, want 0", n)
	}
	if ov := sdOverviewOf(t, c, p); ov.DepositsTotalCents != 2500 || ov.ExpenseTotalCents != 2500 {
		t.Fatalf("after delete deposits/expense = %d/%d, want 2500/2500", ov.DepositsTotalCents, ov.ExpenseTotalCents)
	}
}

func TestSavingsDepositRefusals(t *testing.T) {
	srv, pool := newIntegrationServer(t)
	c := newAPIClient(t, srv)
	potID := createTestPot(t, pool, "ZTest Deposit Pot 2059", "normal", 9059)
	wipeTestYear(t, pool, 2059)

	p := createTestPeriod(t, c, 2059, 1)

	cases := []struct {
		name string
		body map[string]any
		want int
	}{
		{"no target", map[string]any{"amountCents": 100, "entryDate": "2059-01-05"}, http.StatusBadRequest},
		{"both targets", map[string]any{"potId": potID, "kidId": 1, "owner": "ours", "amountCents": 100, "entryDate": "2059-01-05"}, http.StatusBadRequest},
		{"zero amount", map[string]any{"potId": potID, "amountCents": 0, "entryDate": "2059-01-05"}, http.StatusBadRequest},
		{"no date", map[string]any{"potId": potID, "amountCents": 100}, http.StatusBadRequest},
		{"bad owner", map[string]any{"kidId": 1, "owner": "x", "amountCents": 100, "entryDate": "2059-01-05"}, http.StatusBadRequest},
	}
	for _, tc := range cases {
		resp := sdPost(c, p, tc.body)
		if resp.StatusCode != tc.want {
			t.Errorf("%s: want %d, got %d", tc.name, tc.want, resp.StatusCode)
		}
		resp.Body.Close()
	}

	// A locked year refuses the deposit and writes nothing.
	if _, err := pool.Exec(context.Background(), `INSERT INTO locked_years (year) VALUES (2059) ON CONFLICT DO NOTHING`); err != nil {
		t.Fatalf("lock year: %v", err)
	}
	resp := sdPost(c, p, map[string]any{"potId": potID, "amountCents": 100, "entryDate": "2059-01-05"})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("locked year: want 409, got %d", resp.StatusCode)
	}
	resp.Body.Close()
	if n := sdScalar(t, pool, `SELECT count(*) FROM transactions WHERE period_id=$1`, p); n != 0 {
		t.Fatalf("transactions after refusal = %d, want 0", n)
	}
	if n := sdScalar(t, pool, `SELECT count(*) FROM budget_lines bl JOIN categories c ON c.id=bl.category_id WHERE bl.period_id=$1 AND c.is_savings_deposit`, p); n != 0 {
		t.Fatalf("savings budget line after refusal = %d, want 0", n)
	}
}

func TestSavingsDepositUsesMarkedCategory(t *testing.T) {
	srv, pool := newIntegrationServer(t)
	c := newAPIClient(t, srv)
	sdKeepSavingsCategory(t, pool)
	potID := createTestPot(t, pool, "ZTest Deposit Pot 2052b", "normal", 9053)
	ctx := context.Background()
	var catID int64
	if err := pool.QueryRow(ctx, `INSERT INTO categories (name, is_itemized) VALUES ('ZTest Savings 2052', true) RETURNING id`).Scan(&catID); err != nil {
		t.Fatalf("create category: %v", err)
	}
	wipeTestYear(t, pool, 2052)
	t.Cleanup(func() { pool.Exec(ctx, `DELETE FROM categories WHERE id=$1`, catID) })

	var external *int64
	_ = pool.QueryRow(ctx, `SELECT id FROM categories WHERE is_external_savings`).Scan(&external)

	// A non-itemized category cannot be chosen.
	pool.Exec(ctx, `UPDATE categories SET is_itemized=false WHERE id=$1`, catID)
	resp := sdSettings(c, &catID, external)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("mark non-itemized: want 400, got %d", resp.StatusCode)
	}
	resp.Body.Close()
	pool.Exec(ctx, `UPDATE categories SET is_itemized=true WHERE id=$1`, catID)
	// The same category cannot be both.
	resp = sdSettings(c, &catID, &catID)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("same category twice: want 400, got %d", resp.StatusCode)
	}
	resp.Body.Close()
	resp = sdSettings(c, &catID, external)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("mark category: want 204, got %d", resp.StatusCode)
	}
	resp.Body.Close()
	if n := sdScalar(t, pool, `SELECT count(*) FROM categories WHERE is_savings_deposit`); n != 1 {
		t.Fatalf("marked categories = %d, want 1", n)
	}
	// A category edit leaves the mark alone.
	resp = c.do(http.MethodPut, "/api/categories/"+strconv.FormatInt(catID, 10), map[string]any{
		"name": "ZTest Savings 2052", "isItemized": true,
	})
	resp.Body.Close()
	if n := sdScalar(t, pool, `SELECT count(*) FROM categories WHERE is_savings_deposit AND id=$1`, catID); n != 1 {
		t.Fatalf("mark lost on category update")
	}

	p := createTestPeriod(t, c, 2052, 9)
	resp = sdPost(c, p, map[string]any{"potId": potID, "amountCents": 700, "entryDate": "2052-09-02", "status": "expected"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("deposit: want 201, got %d", resp.StatusCode)
	}
	var created struct {
		CategoryID int64  `json:"categoryId"`
		Status     string `json:"status"`
	}
	c.decode(resp, &created)
	if created.CategoryID != catID || created.Status != "expected" {
		t.Fatalf("created = %+v, want category %d expected", created, catID)
	}
	// An expected deposit has no ledger row yet.
	if n := sdScalar(t, pool, `SELECT count(*) FROM pot_ledger WHERE pot_id=$1`, potID); n != 0 {
		t.Fatalf("ledger rows for expected deposit = %d, want 0", n)
	}
}

func TestSavingsDepositExternal(t *testing.T) {
	srv, pool := newIntegrationServer(t)
	c := newAPIClient(t, srv)
	ctx := context.Background()
	var before *int64
	_ = pool.QueryRow(ctx, `SELECT id FROM categories WHERE is_external_savings`).Scan(&before)
	var catID int64
	if err := pool.QueryRow(ctx, `INSERT INTO categories (name, is_itemized) VALUES ('ZTest External 2052', true) RETURNING id`).Scan(&catID); err != nil {
		t.Fatalf("create category: %v", err)
	}
	t.Cleanup(func() {
		pool.Exec(ctx, `DELETE FROM categories WHERE id=$1`, catID)
		if before != nil {
			pool.Exec(ctx, `UPDATE categories SET is_external_savings=true WHERE id=$1`, *before)
		}
	})
	wipeTestYear(t, pool, 2052)
	p := createTestPeriod(t, c, 2052, 11)

	// Without a marked category the deposit is refused.
	pool.Exec(ctx, `UPDATE categories SET is_external_savings=false WHERE is_external_savings`)
	resp := sdPost(c, p, map[string]any{"external": "Broker", "amountCents": 5000, "entryDate": "2052-11-03"})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("no external category: want 409, got %d", resp.StatusCode)
	}
	resp.Body.Close()

	var savings *int64
	_ = pool.QueryRow(ctx, `SELECT id FROM categories WHERE is_savings_deposit`).Scan(&savings)
	if savings != nil && *savings == catID {
		savings = nil
	}
	resp = sdSettings(c, savings, &catID)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("mark external: want 204, got %d", resp.StatusCode)
	}
	resp.Body.Close()
	if savings != nil && sdScalar(t, pool, `SELECT count(*) FROM categories WHERE is_savings_deposit AND id=$1`, *savings) != 1 {
		t.Fatalf("savings mark lost when setting external")
	}

	resp = sdPost(c, p, map[string]any{"external": "  Broker ", "amountCents": 5000, "entryDate": "2052-11-03"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("external deposit: want 201, got %d", resp.StatusCode)
	}
	resp.Body.Close()
	resp = sdPost(c, p, map[string]any{"external": "Broker", "potId": 1, "amountCents": 5000, "entryDate": "2052-11-03"})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("external plus pot: want 400, got %d", resp.StatusCode)
	}
	resp.Body.Close()

	var ov struct {
		ExpenseTotalCents  int64 `json:"expenseTotalCents"`
		DepositsTotalCents int64 `json:"depositsTotalCents"`
		SavingsDeposits    []struct {
			Kind        string `json:"kind"`
			Description string `json:"description"`
			AmountCents int64  `json:"amountCents"`
		} `json:"savingsDeposits"`
	}
	resp = c.do(http.MethodGet, "/api/periods/"+strconv.FormatInt(p, 10)+"/overview", nil)
	c.decode(resp, &ov)
	if len(ov.SavingsDeposits) != 1 || ov.SavingsDeposits[0].Kind != "external" || ov.SavingsDeposits[0].Description != "Broker" {
		t.Fatalf("deposits = %+v, want one external Broker row", ov.SavingsDeposits)
	}
	if ov.ExpenseTotalCents != 5000 || ov.DepositsTotalCents != 5000 {
		t.Fatalf("expense/deposits = %d/%d, want 5000/5000", ov.ExpenseTotalCents, ov.DepositsTotalCents)
	}
}

// The savings categories are hidden system categories, so the savings section
// must list every row in them, also one without a destination (booked before
// the section existed), and trends must report them as one savings bucket.
func TestSavingsDepositListsLegacyRowsAndTrendsBucket(t *testing.T) {
	srv, pool := newIntegrationServer(t)
	c := newAPIClient(t, srv)
	sdKeepSavingsCategory(t, pool)
	potID := createTestPot(t, pool, "ZTest Legacy Pot 2052", "normal", 9053)
	wipeTestYear(t, pool, 2052)

	p := createTestPeriod(t, c, 2052, 11)
	resp := sdPost(c, p, map[string]any{"potId": potID, "amountCents": 4000, "description": "Pot", "entryDate": "2052-11-03"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("pot deposit: want 201, got %d", resp.StatusCode)
	}
	var created struct {
		CategoryID int64 `json:"categoryId"`
	}
	c.decode(resp, &created)
	if _, err := pool.Exec(context.Background(),
		`INSERT INTO transactions (period_id, category_id, amount_cents, description, tx_date, status) VALUES ($1,$2,1500,'Old style','2052-11-04','paid')`,
		p, created.CategoryID); err != nil {
		t.Fatalf("insert legacy row: %v", err)
	}

	ov := sdOverviewOf(t, c, p)
	if ov.DepositsTotalCents != 5500 || len(ov.SavingsDeposits) != 2 {
		t.Fatalf("deposits = %d / %+v, want 5500 over 2 rows", ov.DepositsTotalCents, ov.SavingsDeposits)
	}
	if d := ov.SavingsDeposits[1]; d.Kind != "other" || d.PotID != nil || d.KidID != nil {
		t.Fatalf("legacy row = %+v, want kind other without destination", d)
	}

	resp = c.do(http.MethodGet, "/api/trends/category-totals", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("trends/category-totals: want 200, got %d", resp.StatusCode)
	}
	var totals struct {
		Categories []struct {
			ID int64 `json:"id"`
		} `json:"categories"`
		Entries []struct {
			Year   int              `json:"year"`
			Month  int              `json:"month"`
			Values map[string]int64 `json:"values"`
		} `json:"entries"`
	}
	c.decode(resp, &totals)
	for _, cat := range totals.Categories {
		if cat.ID == created.CategoryID {
			t.Fatalf("savings category %d reported on its own; want it under the savings bucket", cat.ID)
		}
	}
	found := false
	for _, e := range totals.Entries {
		if e.Year == 2052 && e.Month == 11 {
			found = true
			if got := e.Values["-1"]; got != 5500 {
				t.Fatalf("savings bucket for 2052-11 = %d, want 5500", got)
			}
		}
	}
	if !found {
		t.Fatalf("category-totals missing 2052-11")
	}
}

// Expected rows are shown but not counted: an expected deposit stays out of the
// expense, deposits and surplus totals until it is marked paid.
func TestExpectedDepositCountsOnlyOncePaid(t *testing.T) {
	srv, pool := newIntegrationServer(t)
	c := newAPIClient(t, srv)
	sdKeepSavingsCategory(t, pool)
	potID := createTestPot(t, pool, "ZTest Expected Pot 2052", "normal", 9054)
	wipeTestYear(t, pool, 2052)

	p := createTestPeriod(t, c, 2052, 7)
	addIncome(t, c, p, "ZTest salary", 100000)
	resp := sdPost(c, p, map[string]any{"potId": potID, "amountCents": 30000, "description": "Planned", "entryDate": "2052-07-01", "status": "expected"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("expected deposit: want 201, got %d", resp.StatusCode)
	}
	var created struct {
		ID int64 `json:"id"`
	}
	c.decode(resp, &created)

	var ov struct {
		sdOverview
		ExpenseExpectedCents  int64 `json:"expenseExpectedCents"`
		DepositsExpectedCents int64 `json:"depositsExpectedCents"`
	}
	read := func() {
		t.Helper()
		resp := c.do(http.MethodGet, "/api/periods/"+strconv.FormatInt(p, 10)+"/overview", nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("overview: want 200, got %d", resp.StatusCode)
		}
		c.decode(resp, &ov)
	}

	read()
	if ov.ExpenseTotalCents != 0 || ov.DepositsTotalCents != 0 || ov.SurplusCents != 100000 {
		t.Fatalf("expected deposit counted: expense/deposits/surplus = %d/%d/%d, want 0/0/100000", ov.ExpenseTotalCents, ov.DepositsTotalCents, ov.SurplusCents)
	}
	if ov.ExpenseExpectedCents != 30000 || ov.DepositsExpectedCents != 30000 || len(ov.SavingsDeposits) != 1 {
		t.Fatalf("expected amounts = %d/%d over %d rows, want 30000/30000 over 1", ov.ExpenseExpectedCents, ov.DepositsExpectedCents, len(ov.SavingsDeposits))
	}

	resp = c.do(http.MethodPost, "/api/transactions/"+strconv.FormatInt(created.ID, 10)+"/mark-paid", map[string]any{"txDate": "2052-07-05"})
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNoContent {
		t.Fatalf("mark paid: got %d", resp.StatusCode)
	}
	resp.Body.Close()

	read()
	if ov.ExpenseTotalCents != 30000 || ov.DepositsTotalCents != 30000 || ov.SurplusCents != 70000 || ov.ExpenseExpectedCents != 0 || ov.DepositsExpectedCents != 0 {
		t.Fatalf("after paid: expense/deposits/surplus/expected = %d/%d/%d/%d/%d, want 30000/30000/70000/0/0",
			ov.ExpenseTotalCents, ov.DepositsTotalCents, ov.SurplusCents, ov.ExpenseExpectedCents, ov.DepositsExpectedCents)
	}
}

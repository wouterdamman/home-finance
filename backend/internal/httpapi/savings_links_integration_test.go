//go:build integration

package httpapi_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Years 2045, 2046, 2047 and 2051 belong to these tests (see AGENTS.md on
// integration-test year ownership). Every pot and kid they create is removed
// in cleanup, after the transactions that reference it.

// slPot creates a pot for a test. Cleanup first removes the transactions and
// ledger rows that point at it, so it works whatever order cleanups run in.
func slPot(t *testing.T, pool *pgxpool.Pool, name, kind string) int64 {
	t.Helper()
	ctx := context.Background()
	var id int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO pots (name, kind, sort_order) VALUES ($1, $2, 990) RETURNING id`, name, kind).Scan(&id); err != nil {
		t.Fatalf("create pot %s: %v", name, err)
	}
	t.Cleanup(func() {
		pool.Exec(ctx, `DELETE FROM transactions WHERE dest_pot_id=$1`, id)
		pool.Exec(ctx, `DELETE FROM pot_ledger WHERE pot_id=$1`, id)
		pool.Exec(ctx, `DELETE FROM pot_splits WHERE pot_id=$1`, id)
		if _, err := pool.Exec(ctx, `DELETE FROM pots WHERE id=$1`, id); err != nil {
			t.Errorf("cleanup pot %d: %v", id, err)
		}
	})
	return id
}

// slKid creates a kid for a test. Kids are never deleted by the app, so
// cleanup removes the transactions and ledger rows that reference the kid first.
func slKid(t *testing.T, pool *pgxpool.Pool, name string) int64 {
	t.Helper()
	ctx := context.Background()
	var id int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO kids (name, sort_order) VALUES ($1, 990) RETURNING id`, name).Scan(&id); err != nil {
		t.Fatalf("create kid %s: %v", name, err)
	}
	t.Cleanup(func() {
		pool.Exec(ctx, `DELETE FROM transactions WHERE dest_kid_id=$1`, id)
		pool.Exec(ctx, `DELETE FROM kid_savings_ledger WHERE kid_id=$1`, id)
		if _, err := pool.Exec(ctx, `DELETE FROM kids WHERE id=$1`, id); err != nil {
			t.Errorf("cleanup kid %d: %v", id, err)
		}
	})
	return id
}

func slCount(t *testing.T, pool *pgxpool.Pool, query string, args ...any) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatalf("count (%s): %v", query, err)
	}
	return n
}

// slCreateTx posts a transaction and returns the decoded response body.
func slCreateTx(t *testing.T, c *apiClient, periodID int64, body map[string]any, wantHTTP int) map[string]any {
	t.Helper()
	resp := c.do(http.MethodPost, "/api/periods/"+itoa(periodID)+"/transactions", body)
	if resp.StatusCode != wantHTTP {
		t.Fatalf("create transaction: want %d, got %d", wantHTTP, resp.StatusCode)
	}
	var out map[string]any
	c.decode(resp, &out)
	return out
}

func slID(t *testing.T, out map[string]any) int64 {
	t.Helper()
	f, ok := out["id"].(float64)
	if !ok {
		t.Fatalf("response has no id: %v", out)
	}
	return int64(f)
}

// slTrackingLine gives the period a budget line for an itemized category. A
// linked transaction only books its deposit when such a line counts it as an
// expense of the month.
func slTrackingLine(t *testing.T, c *apiClient, periodID, categoryID int64) {
	t.Helper()
	resp := c.do(http.MethodPost, "/api/periods/"+itoa(periodID)+"/budget-lines", map[string]any{
		"categoryId": categoryID, "amountCents": 0, "sortOrder": 0,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create tracking line: want 201, got %d", resp.StatusCode)
	}
	var line struct {
		TracksTransactions bool `json:"tracksTransactions"`
	}
	c.decode(resp, &line)
	if !line.TracksTransactions {
		t.Fatalf("budget line for category %d does not track transactions", categoryID)
	}
}

func slPost(c *apiClient, path string, body any) *http.Response {
	return c.do(http.MethodPost, path, body)
}

// TestSavingsLinkPaidPotDeposit: a paid transaction with a pot destination books
// exactly one deposit, shown in the pot ledger with a link back to its month.
func TestSavingsLinkPaidPotDeposit(t *testing.T) {
	srv, pool := newIntegrationServer(t)
	c := newAPIClient(t, srv)
	ctx := context.Background()

	pot := slPot(t, pool, "ZTest Link Pot 2045", "normal")
	cat := txStatusCategory(t, c, pool, "ZTest Link Cat 2045", true, false, false)
	wipeTestYear(t, pool, 2045)
	periodID := createTestPeriod(t, c, 2045, 3)
	slTrackingLine(t, c, periodID, cat)

	out := slCreateTx(t, c, periodID, map[string]any{
		"categoryId": cat, "amountCents": 4200, "description": "ZTest Groceries 2045",
		"txDate": "2045-03-12", "status": "paid", "destination": map[string]any{"potId": pot},
	}, http.StatusCreated)
	txID := slID(t, out)
	dest, _ := out["destination"].(map[string]any)
	if dest["potName"] != "ZTest Link Pot 2045" {
		t.Errorf("create response destination: want potName, got %v", out["destination"])
	}

	var amount int64
	var entryDate, description string
	var periodNull, sourceNull bool
	var entryType string
	if err := pool.QueryRow(ctx, `
		SELECT entry_type, amount_cents, description, entry_date::text, period_id IS NULL, source_period_id IS NULL
		FROM pot_ledger WHERE transaction_id=$1`, txID).
		Scan(&entryType, &amount, &description, &entryDate, &periodNull, &sourceNull); err != nil {
		t.Fatalf("linked pot_ledger row: %v", err)
	}
	if entryType != "deposit" || amount != 4200 || description != "ZTest Groceries 2045" || entryDate != "2045-03-12" || !periodNull || !sourceNull {
		t.Errorf("linked row: type=%s amount=%d desc=%q date=%s periodNull=%v sourceNull=%v",
			entryType, amount, description, entryDate, periodNull, sourceNull)
	}

	resp := c.do(http.MethodGet, "/api/pots/"+itoa(pot)+"/ledger", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("pot ledger: want 200, got %d", resp.StatusCode)
	}
	var entries []map[string]any
	c.decode(resp, &entries)
	if len(entries) != 1 {
		t.Fatalf("pot ledger: want 1 entry, got %d", len(entries))
	}
	if got := entries[0]["transactionId"]; got != float64(txID) {
		t.Errorf("ledger transactionId: want %d, got %v", txID, got)
	}
	link, _ := entries[0]["link"].(map[string]any)
	if link == nil || link["year"] != float64(2045) || link["month"] != float64(3) || link["categoryId"] != float64(cat) {
		t.Errorf("ledger link: want {2045,3,%d}, got %v", cat, entries[0]["link"])
	}

	// The transaction list carries the destination and the linked entry id.
	resp = c.do(http.MethodGet, "/api/periods/"+itoa(periodID)+"/transactions", nil)
	var txs []map[string]any
	c.decode(resp, &txs)
	if len(txs) != 1 || txs[0]["linkedEntryId"] == nil {
		t.Fatalf("transaction list: want linkedEntryId set, got %v", txs)
	}
}

// TestSavingsLinkKidOwners: kid destinations book deposits under the chosen owner.
func TestSavingsLinkKidOwners(t *testing.T) {
	srv, pool := newIntegrationServer(t)
	c := newAPIClient(t, srv)
	ctx := context.Background()

	kid := slKid(t, pool, "ZTest Kid Owners 2045")
	cat := txStatusCategory(t, c, pool, "ZTest Kid Cat 2045", true, false, false)
	wipeTestYear(t, pool, 2045)
	periodID := createTestPeriod(t, c, 2045, 4)
	slTrackingLine(t, c, periodID, cat)

	ours := slCreateTx(t, c, periodID, map[string]any{
		"categoryId": cat, "amountCents": 1000, "description": "ZTest Kid Ours 2045",
		"txDate": "2045-04-02", "status": "paid", "destination": map[string]any{"kidId": kid, "owner": "ours"},
	}, http.StatusCreated)
	theirs := slCreateTx(t, c, periodID, map[string]any{
		"categoryId": cat, "amountCents": 2000, "description": "ZTest Kid Theirs 2045",
		"txDate": "2045-04-03", "status": "paid", "destination": map[string]any{"kidId": kid, "owner": "theirs"},
	}, http.StatusCreated)

	for _, tc := range []struct {
		txID   int64
		owner  string
		amount int64
	}{{slID(t, ours), "ours", 1000}, {slID(t, theirs), "theirs", 2000}} {
		var gotOwner, gotType string
		var gotAmount int64
		if err := pool.QueryRow(ctx,
			`SELECT owner, entry_type, amount_cents FROM kid_savings_ledger WHERE transaction_id=$1`, tc.txID).
			Scan(&gotOwner, &gotType, &gotAmount); err != nil {
			t.Fatalf("linked kid row for tx %d: %v", tc.txID, err)
		}
		if gotOwner != tc.owner || gotType != "deposit" || gotAmount != tc.amount {
			t.Errorf("kid row: want %s deposit %d, got %s %s %d", tc.owner, tc.amount, gotOwner, gotType, gotAmount)
		}
	}

	resp := c.do(http.MethodGet, "/api/kids/"+itoa(kid)+"/ledger", nil)
	var rows []map[string]any
	c.decode(resp, &rows)
	if len(rows) != 2 {
		t.Fatalf("kid ledger: want 2 rows, got %d", len(rows))
	}
	for _, row := range rows {
		link, _ := row["link"].(map[string]any)
		if row["transactionId"] == nil || link == nil || link["month"] != float64(4) {
			t.Errorf("kid ledger row lacks transactionId/link: %v", row)
		}
	}
}

// TestSavingsLinkStatusTransitions: expected rows carry no ledger row; mark-paid
// creates it, mark-expected removes it, and deleting the transaction removes it too.
func TestSavingsLinkStatusTransitions(t *testing.T) {
	srv, pool := newIntegrationServer(t)
	c := newAPIClient(t, srv)

	pot := slPot(t, pool, "ZTest Status Pot 2045", "normal")
	cat := txStatusCategory(t, c, pool, "ZTest Status Cat 2045", true, false, false)
	wipeTestYear(t, pool, 2045)
	periodID := createTestPeriod(t, c, 2045, 5)
	slTrackingLine(t, c, periodID, cat)

	out := slCreateTx(t, c, periodID, map[string]any{
		"categoryId": cat, "amountCents": 777, "description": "ZTest Status 2045",
		"status": "expected", "destination": map[string]any{"potId": pot},
	}, http.StatusCreated)
	txID := slID(t, out)
	if n := slCount(t, pool, `SELECT count(*) FROM pot_ledger WHERE transaction_id=$1`, txID); n != 0 {
		t.Fatalf("expected transaction: want 0 linked rows, got %d", n)
	}

	resp := slPost(c, "/api/transactions/"+itoa(txID)+"/mark-paid", map[string]any{"txDate": "2045-05-20"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("mark-paid: want 200, got %d", resp.StatusCode)
	}
	resp.Body.Close()
	if n := slCount(t, pool, `SELECT count(*) FROM pot_ledger WHERE transaction_id=$1`, txID); n != 1 {
		t.Fatalf("after mark-paid: want 1 linked row, got %d", n)
	}

	resp = slPost(c, "/api/transactions/"+itoa(txID)+"/mark-expected", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("mark-expected: want 200, got %d", resp.StatusCode)
	}
	resp.Body.Close()
	if n := slCount(t, pool, `SELECT count(*) FROM pot_ledger WHERE transaction_id=$1`, txID); n != 0 {
		t.Fatalf("after mark-expected: want 0 linked rows, got %d", n)
	}

	resp = slPost(c, "/api/transactions/"+itoa(txID)+"/mark-paid", map[string]any{"txDate": "2045-05-21"})
	resp.Body.Close()
	if n := slCount(t, pool, `SELECT count(*) FROM pot_ledger WHERE transaction_id=$1`, txID); n != 1 {
		t.Fatalf("second mark-paid: want 1 linked row, got %d", n)
	}

	resp = c.do(http.MethodDelete, "/api/transactions/"+itoa(txID), nil)
	expectNoContentResp(t, resp)
	if n := slCount(t, pool, `SELECT count(*) FROM pot_ledger WHERE transaction_id=$1`, txID); n != 0 {
		t.Fatalf("after delete: want 0 linked rows, got %d", n)
	}
}

// TestSavingsLinkedRowsAreReadOnly: a deposit that comes from a transaction
// cannot be edited or deleted from the pot or kid ledger.
func TestSavingsLinkedRowsAreReadOnly(t *testing.T) {
	srv, pool := newIntegrationServer(t)
	c := newAPIClient(t, srv)
	ctx := context.Background()

	pot := slPot(t, pool, "ZTest ReadOnly Pot 2045", "normal")
	kid := slKid(t, pool, "ZTest Kid ReadOnly 2045")
	cat := txStatusCategory(t, c, pool, "ZTest ReadOnly Cat 2045", true, false, false)
	wipeTestYear(t, pool, 2045)
	periodID := createTestPeriod(t, c, 2045, 6)
	slTrackingLine(t, c, periodID, cat)

	potTx := slID(t, slCreateTx(t, c, periodID, map[string]any{
		"categoryId": cat, "amountCents": 500, "description": "ZTest Pot Link 2045",
		"txDate": "2045-06-01", "status": "paid", "destination": map[string]any{"potId": pot},
	}, http.StatusCreated))
	kidTx := slID(t, slCreateTx(t, c, periodID, map[string]any{
		"categoryId": cat, "amountCents": 600, "description": "ZTest Kid Link 2045",
		"txDate": "2045-06-02", "status": "paid", "destination": map[string]any{"kidId": kid, "owner": "ours"},
	}, http.StatusCreated))

	var potEntry, kidEntry int64
	if err := pool.QueryRow(ctx, `SELECT id FROM pot_ledger WHERE transaction_id=$1`, potTx).Scan(&potEntry); err != nil {
		t.Fatalf("pot entry: %v", err)
	}
	if err := pool.QueryRow(ctx, `SELECT id FROM kid_savings_ledger WHERE transaction_id=$1`, kidTx).Scan(&kidEntry); err != nil {
		t.Fatalf("kid entry: %v", err)
	}

	expectErrorResp(t, c, c.do(http.MethodPatch, "/api/pot-entries/"+itoa(potEntry), map[string]any{"amountCents": 1}), http.StatusConflict, "linked_to_transaction")
	expectErrorResp(t, c, c.do(http.MethodDelete, "/api/pot-entries/"+itoa(potEntry), nil), http.StatusConflict, "linked_to_transaction")
	expectErrorResp(t, c, c.do(http.MethodPatch, "/api/kid-entries/"+itoa(kidEntry), map[string]any{"owner": "theirs", "amountCents": 1}), http.StatusConflict, "linked_to_transaction")
	expectErrorResp(t, c, c.do(http.MethodDelete, "/api/kid-entries/"+itoa(kidEntry), nil), http.StatusConflict, "linked_to_transaction")
}

// TestSavingsLinkInvalidDestinations: carryover, archived pot and archived kid
// are refused as destinations.
func TestSavingsLinkInvalidDestinations(t *testing.T) {
	srv, pool := newIntegrationServer(t)
	c := newAPIClient(t, srv)

	carry := carryoverPotID(t, pool)
	archivedPot := slPot(t, pool, "ZTest Archived Pot 2045", "normal")
	if _, err := pool.Exec(context.Background(), `UPDATE pots SET archived_at=now() WHERE id=$1`, archivedPot); err != nil {
		t.Fatalf("archive pot: %v", err)
	}
	archivedKid := slKid(t, pool, "ZTest Kid Archived 2045")
	if _, err := pool.Exec(context.Background(), `UPDATE kids SET archived_at=now() WHERE id=$1`, archivedKid); err != nil {
		t.Fatalf("archive kid: %v", err)
	}
	cat := txStatusCategory(t, c, pool, "ZTest Invalid Dest Cat 2045", true, false, false)
	wipeTestYear(t, pool, 2045)
	periodID := createTestPeriod(t, c, 2045, 7)

	for name, dest := range map[string]map[string]any{
		"carryover pot": {"potId": carry},
		"archived pot":  {"potId": archivedPot},
		"archived kid":  {"kidId": archivedKid, "owner": "ours"},
		"both":          {"potId": archivedPot, "kidId": archivedKid, "owner": "ours"},
	} {
		resp := c.do(http.MethodPost, "/api/periods/"+itoa(periodID)+"/transactions", map[string]any{
			"categoryId": cat, "amountCents": 100, "description": "ZTest Invalid " + name,
			"txDate": "2045-07-01", "status": "paid", "destination": dest,
		})
		expectErrorResp(t, c, resp, http.StatusBadRequest, "invalid_destination")
	}

	// A paid transaction with a destination needs a date to book the deposit on.
	pot := slPot(t, pool, "ZTest NoDate Pot 2045", "normal")
	expectErrorResp(t, c, c.do(http.MethodPost, "/api/periods/"+itoa(periodID)+"/transactions", map[string]any{
		"categoryId": cat, "amountCents": 100, "description": "ZTest No Date",
		"status": "paid", "destination": map[string]any{"potId": pot},
	}), http.StatusBadRequest, "bad_request")
}

// TestSavingsLinkCategorySavingsPot: a category's savings pot needs an itemized
// category and a usable pot; the value round-trips through the category list.
func TestSavingsLinkCategorySavingsPot(t *testing.T) {
	srv, pool := newIntegrationServer(t)
	c := newAPIClient(t, srv)

	pot := slPot(t, pool, "ZTest Category Pot 2045", "normal")
	carry := carryoverPotID(t, pool)
	wipeTestYear(t, pool, 2045)

	// Non-itemized: refused on create.
	resp := c.do(http.MethodPost, "/api/categories", map[string]any{
		"name": "ZTest Pot Plain 2045", "isItemized": false, "savingsPotId": pot, "sortOrder": 990,
	})
	expectErrorResp(t, c, resp, http.StatusBadRequest, "bad_request")

	// Carryover pot: refused.
	resp = c.do(http.MethodPost, "/api/categories", map[string]any{
		"name": "ZTest Pot Carry 2045", "isItemized": true, "savingsPotId": carry, "sortOrder": 990,
	})
	expectErrorResp(t, c, resp, http.StatusBadRequest, "invalid_savings_pot")

	// Itemized with a normal pot: accepted, and listed.
	resp = c.do(http.MethodPost, "/api/categories", map[string]any{
		"name": "ZTest Pot Itemized 2045", "isItemized": true, "includeInTemplate": true, "sortOrder": 990,
		"savingsPotId": pot,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create itemized category with pot: want 201, got %d", resp.StatusCode)
	}
	var created struct {
		ID int64 `json:"id"`
	}
	c.decode(resp, &created)
	t.Cleanup(func() {
		pool.Exec(context.Background(), `DELETE FROM categories WHERE id=$1`, created.ID)
	})

	listed := c.do(http.MethodGet, "/api/categories", nil)
	var cats []map[string]any
	c.decode(listed, &cats)
	found := false
	for _, cat := range cats {
		if cat["id"] == float64(created.ID) {
			found = cat["savingsPotId"] == float64(pot)
		}
	}
	if !found {
		t.Errorf("category list: want savingsPotId %d on the new category", pot)
	}

	// Turning off itemized while the pot is still sent is refused.
	resp = c.do(http.MethodPut, "/api/categories/"+itoa(created.ID), map[string]any{
		"name": "ZTest Pot Itemized 2045", "isItemized": false, "includeInTemplate": true, "savingsPotId": pot,
	})
	expectErrorResp(t, c, resp, http.StatusBadRequest, "bad_request")
}

// TestSavingsLinkLockedYearRefusesPaid: a paid transaction whose deposit would
// land in a locked year is refused; expected rows are fine, and marking them
// paid is refused while that year is locked.
func TestSavingsLinkLockedYearRefusesPaid(t *testing.T) {
	srv, pool := newIntegrationServer(t)
	c := newAPIClient(t, srv)
	ctx := context.Background()

	pot := slPot(t, pool, "ZTest Locked Pot 2047", "normal")
	cat := txStatusCategory(t, c, pool, "ZTest Locked Cat 2047", true, false, false)
	wipeTestYear(t, pool, 2046, 2047)
	periodID := createTestPeriod(t, c, 2047, 1)

	if _, err := pool.Exec(ctx, `INSERT INTO locked_years (year) VALUES (2046) ON CONFLICT DO NOTHING`); err != nil {
		t.Fatalf("lock 2046: %v", err)
	}

	expectErrorResp(t, c, c.do(http.MethodPost, "/api/periods/"+itoa(periodID)+"/transactions", map[string]any{
		"categoryId": cat, "amountCents": 900, "description": "ZTest Locked Paid",
		"txDate": "2046-12-29", "status": "paid", "destination": map[string]any{"potId": pot},
	}), http.StatusConflict, "year_locked")

	out := slCreateTx(t, c, periodID, map[string]any{
		"categoryId": cat, "amountCents": 900, "description": "ZTest Locked Expected",
		"txDate": "2046-12-29", "status": "expected", "destination": map[string]any{"potId": pot},
	}, http.StatusCreated)
	txID := slID(t, out)

	expectErrorResp(t, c, slPost(c, "/api/transactions/"+itoa(txID)+"/mark-paid", map[string]any{"txDate": "2046-12-29"}),
		http.StatusConflict, "year_locked")
	if n := slCount(t, pool, `SELECT count(*) FROM pot_ledger WHERE transaction_id=$1`, txID); n != 0 {
		t.Fatalf("refused mark-paid left %d linked rows", n)
	}
}

// TestSavingsLinkPresetTargetsAndTemplateCopy: presets carry targets (CRUD incl.
// PUT), and a template copy keeps a valid destination, or falls back to the
// preset's, and books no deposits.
func TestSavingsLinkPresetTargetsAndTemplateCopy(t *testing.T) {
	srv, pool := newIntegrationServer(t)
	c := newAPIClient(t, srv)

	pot := slPot(t, pool, "ZTest Template Pot 2051", "normal")
	kid := slKid(t, pool, "ZTest Kid Template 2051")
	cat := txStatusCategory(t, c, pool, "ZTest Template Cat 2051", true, true, true)
	wipeTestYear(t, pool, 2051)

	presetsPath := "/api/categories/" + itoa(cat) + "/description-presets"
	resp := slPost(c, presetsPath, map[string]any{"description": "ZTest Market", "sortOrder": 1,
		"target": map[string]any{"kidId": kid, "owner": "theirs"}})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create preset: want 201, got %d", resp.StatusCode)
	}
	var preset struct {
		ID     int64          `json:"id"`
		Target map[string]any `json:"target"`
	}
	c.decode(resp, &preset)
	if preset.Target["kidId"] != float64(kid) || preset.Target["owner"] != "theirs" {
		t.Fatalf("preset target: want kid %d theirs, got %v", kid, preset.Target)
	}

	expectErrorResp(t, c, slPost(c, presetsPath, map[string]any{"description": "ZTest Market", "sortOrder": 2}),
		http.StatusConflict, "conflict")
	expectErrorResp(t, c, slPost(c, presetsPath, map[string]any{"description": "ZTest Carry", "target": map[string]any{"potId": carryoverPotID(t, pool)}}),
		http.StatusBadRequest, "invalid_destination")

	resp = c.do(http.MethodPut, "/api/category-description-presets/"+itoa(preset.ID), map[string]any{
		"description": "ZTest Market Shop", "sortOrder": 3, "target": map[string]any{"potId": pot}})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT preset: want 200, got %d", resp.StatusCode)
	}
	resp.Body.Close()
	expectErrorResp(t, c, c.do(http.MethodPut, "/api/category-description-presets/999999999", map[string]any{"description": "ZTest Nope"}),
		http.StatusNotFound, "not_found")

	var listed []map[string]any
	c.decode(c.do(http.MethodGet, presetsPath, nil), &listed)
	if len(listed) != 1 || listed[0]["description"] != "ZTest Market Shop" {
		t.Fatalf("preset list after PUT: %v", listed)
	}
	if tg, _ := listed[0]["target"].(map[string]any); tg["potId"] != float64(pot) {
		t.Errorf("preset target after PUT: want potId %d, got %v", pot, listed[0]["target"])
	}

	// Template copy: month 1 has a paid transaction with a destination and one
	// without, whose description matches the kid preset (different case/space).
	m1 := createTestPeriod(t, c, 2051, 1)
	slTrackingLine(t, c, m1, cat)
	slCreateTx(t, c, m1, map[string]any{
		"categoryId": cat, "amountCents": 500, "description": "ZTest Shop A",
		"txDate": "2051-01-05", "status": "paid", "destination": map[string]any{"potId": pot},
	}, http.StatusCreated)
	slCreateTx(t, c, m1, map[string]any{
		"categoryId": cat, "amountCents": 700, "description": "  zTEST market ",
		"txDate": "2051-01-06", "status": "paid",
	}, http.StatusCreated)

	// Give the preset its kid target back so the second copy has one to take.
	resp = c.do(http.MethodPut, "/api/category-description-presets/"+itoa(preset.ID), map[string]any{
		"description": "ZTest Market", "sortOrder": 0, "target": map[string]any{"kidId": kid, "owner": "theirs"}})
	resp.Body.Close()

	resp = c.do(http.MethodPost, "/api/periods", map[string]any{"year": 2051, "month": 2, "copyFromPeriodId": m1})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create month 2 from template: want 201, got %d", resp.StatusCode)
	}
	var m2 struct {
		ID int64 `json:"id"`
	}
	c.decode(resp, &m2)

	var copied []map[string]any
	c.decode(c.do(http.MethodGet, "/api/periods/"+itoa(m2.ID)+"/transactions", nil), &copied)
	if len(copied) != 2 {
		t.Fatalf("copied transactions: want 2, got %d", len(copied))
	}
	seenPot, seenKid := false, false
	for _, tx := range copied {
		if tx["status"] != "expected" {
			t.Errorf("copied transaction status: want expected, got %v", tx["status"])
		}
		dest, _ := tx["destination"].(map[string]any)
		switch tx["description"] {
		case "ZTest Shop A":
			seenPot = dest["potId"] == float64(pot)
		case "  zTEST market ":
			seenKid = dest["kidId"] == float64(kid) && dest["owner"] == "theirs"
		}
	}
	if !seenPot || !seenKid {
		t.Errorf("copied destinations: pot kept=%v, preset kid applied=%v; list=%v", seenPot, seenKid, copied)
	}
	if n := slCount(t, pool, `SELECT count(*) FROM pot_ledger WHERE transaction_id IN (SELECT id FROM transactions WHERE period_id=$1)`, m2.ID); n != 0 {
		t.Errorf("template copy booked %d pot deposits, want 0", n)
	}
	if n := slCount(t, pool, `SELECT count(*) FROM kid_savings_ledger WHERE transaction_id IN (SELECT id FROM transactions WHERE period_id=$1)`, m2.ID); n != 0 {
		t.Errorf("template copy booked %d kid deposits, want 0", n)
	}
}

// TestSavingsLinkBudgetLineTrackingGuard: a budget line whose category has
// transactions linked to savings cannot stop tracking, because the expense that
// explains the deposit would disappear from view.
func TestSavingsLinkBudgetLineTrackingGuard(t *testing.T) {
	srv, pool := newIntegrationServer(t)
	c := newAPIClient(t, srv)

	pot := slPot(t, pool, "ZTest Budget Guard Pot 2045", "normal")
	cat := txStatusCategory(t, c, pool, "ZTest Budget Guard Cat 2045", true, false, false)
	wipeTestYear(t, pool, 2045)
	periodID := createTestPeriod(t, c, 2045, 8)

	resp := c.do(http.MethodPost, "/api/periods/"+itoa(periodID)+"/budget-lines", map[string]any{
		"categoryId": cat, "amountCents": 0, "sortOrder": 0,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create budget line: want 201, got %d", resp.StatusCode)
	}
	var line struct {
		ID int64 `json:"id"`
	}
	c.decode(resp, &line)

	resp = c.do(http.MethodPut, "/api/budget-lines/"+itoa(line.ID), map[string]any{
		"amountCents": 0, "tracksTransactions": true, "sortOrder": 0,
	})
	resp.Body.Close()

	slCreateTx(t, c, periodID, map[string]any{
		"categoryId": cat, "amountCents": 300, "description": "ZTest Budget Guard 2045",
		"txDate": "2045-08-03", "status": "paid", "destination": map[string]any{"potId": pot},
	}, http.StatusCreated)

	expectErrorResp(t, c, c.do(http.MethodPut, "/api/budget-lines/"+itoa(line.ID), map[string]any{
		"amountCents": 0, "tracksTransactions": false, "sortOrder": 0,
	}), http.StatusConflict, "linked_transactions_present")
}

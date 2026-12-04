//go:build integration

package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Booked savings withdrawals: a pot_ledger withdrawal with period_id set counts
// toward that month's surplus. This file owns the years 2048 and 2049.

type bwOverview struct {
	IncomeTotalCents   int64 `json:"incomeTotalCents"`
	ExpenseTotalCents  int64 `json:"expenseTotalCents"`
	WithdrawalsTotal   int64 `json:"withdrawalsTotalCents"`
	SurplusCents       int64 `json:"surplusCents"`
	SavingsWithdrawals []struct {
		ID          int64  `json:"id"`
		PotID       int64  `json:"potId"`
		PotName     string `json:"potName"`
		AmountCents int64  `json:"amountCents"`
		Description string `json:"description"`
		EntryDate   string `json:"entryDate"`
	} `json:"savingsWithdrawals"`
}

func bwCleanup(t *testing.T, pool *pgxpool.Pool, years ...int) {
	t.Helper()
	wipeTestYear(t, pool, years...)
}

// bwPostWithdrawal books a withdrawal into a period and returns the response.
func bwPostWithdrawal(c *apiClient, periodID, potID, cents int64, entryDate string) *http.Response {
	return c.do(http.MethodPost, "/api/periods/"+strconv.FormatInt(periodID, 10)+"/savings-withdrawals", map[string]any{
		"potId": potID, "amountCents": cents, "description": "ZTest booked", "entryDate": entryDate,
	})
}

func bwOverviewOf(t *testing.T, c *apiClient, periodID int64) bwOverview {
	t.Helper()
	resp := c.do(http.MethodGet, "/api/periods/"+strconv.FormatInt(periodID, 10)+"/overview", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("overview: want 200, got %d", resp.StatusCode)
	}
	var out bwOverview
	c.decode(resp, &out)
	return out
}

func bwCount(t *testing.T, pool *pgxpool.Pool, q string, args ...any) int64 {
	t.Helper()
	var n int64
	if err := pool.QueryRow(context.Background(), q, args...).Scan(&n); err != nil {
		t.Fatalf("count %s: %v", q, err)
	}
	return n
}

func TestBookedWithdrawalCountsTowardSurplus(t *testing.T) {
	srv, pool := newIntegrationServer(t)
	c := newAPIClient(t, srv)
	bwCleanup(t, pool, 2048, 2049)
	potID := createTestPot(t, pool, "ZTest Booked Savings", "normal", 900)

	p := createTestPeriod(t, c, 2048, 3)
	addIncome(t, c, p, "ZTest salary", 100000)
	resp := c.do(http.MethodPost, "/api/periods/"+strconv.FormatInt(p, 10)+"/budget-lines", map[string]any{
		"label": "ZTest fixed", "amountCents": 120708, "sortOrder": 0,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create budget line: want 201, got %d", resp.StatusCode)
	}
	resp.Body.Close()

	// Before any withdrawal: surplus is plain income - expense.
	if ov := bwOverviewOf(t, c, p); ov.SurplusCents != -20708 {
		t.Fatalf("surplus before withdrawal = %d, want -20708", ov.SurplusCents)
	}

	resp = bwPostWithdrawal(c, p, potID, 70000, "2048-03-15")
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("book withdrawal: want 201, got %d", resp.StatusCode)
	}
	var created struct {
		ID          int64  `json:"id"`
		AmountCents int64  `json:"amountCents"`
		PeriodID    *int64 `json:"periodId"`
	}
	c.decode(resp, &created)
	if created.AmountCents != -70000 || created.PeriodID == nil || *created.PeriodID != p {
		t.Fatalf("created row = %+v, want amount -70000 booked into period %d", created, p)
	}
	wdID := created.ID

	ov := bwOverviewOf(t, c, p)
	if ov.SurplusCents != 49292 {
		t.Fatalf("overview surplus = %d, want 49292", ov.SurplusCents)
	}
	if ov.WithdrawalsTotal != 70000 {
		t.Fatalf("withdrawalsTotalCents = %d, want 70000", ov.WithdrawalsTotal)
	}
	if len(ov.SavingsWithdrawals) != 1 || ov.SavingsWithdrawals[0].AmountCents != 70000 ||
		ov.SavingsWithdrawals[0].PotID != potID || ov.SavingsWithdrawals[0].EntryDate != "2048-03-15" {
		t.Fatalf("savingsWithdrawals = %+v, want one positive 70000 row for pot %d", ov.SavingsWithdrawals, potID)
	}

	// Every aggregate endpoint agrees on the same month.
	resp = c.do(http.MethodGet, "/api/periods?year=2048", nil)
	var list []struct {
		Month            int   `json:"month"`
		WithdrawalsCents int64 `json:"withdrawalsCents"`
		SurplusCents     int64 `json:"surplusCents"`
	}
	c.decode(resp, &list)
	if len(list) != 1 || list[0].Month != 3 || list[0].SurplusCents != 49292 || list[0].WithdrawalsCents != 70000 {
		t.Fatalf("list periods = %+v, want month 3 surplus 49292 withdrawals 70000", list)
	}

	resp = c.do(http.MethodGet, "/api/years/2048/summary", nil)
	var ys struct {
		Months []struct {
			Month            int   `json:"month"`
			WithdrawalsCents int64 `json:"withdrawalsCents"`
			SurplusCents     int64 `json:"surplusCents"`
		} `json:"months"`
		YearWithdrawalsTotalCents int64 `json:"yearWithdrawalsTotalCents"`
		YearSurplusCents          int64 `json:"yearSurplusCents"`
	}
	c.decode(resp, &ys)
	if ys.Months[2].SurplusCents != 49292 || ys.Months[2].WithdrawalsCents != 70000 ||
		ys.YearWithdrawalsTotalCents != 70000 || ys.YearSurplusCents != 49292 {
		t.Fatalf("year summary = %+v, want month 3 surplus 49292 withdrawals 70000", ys)
	}

	resp = c.do(http.MethodGet, "/api/trends/monthly-totals", nil)
	var monthly []struct {
		Year             int   `json:"year"`
		Month            int   `json:"month"`
		WithdrawalsCents int64 `json:"withdrawalsCents"`
		SurplusCents     int64 `json:"surplusCents"`
	}
	c.decode(resp, &monthly)
	found := false
	for _, m := range monthly {
		if m.Year == 2048 && m.Month == 3 {
			found = true
			if m.SurplusCents != 49292 || m.WithdrawalsCents != 70000 {
				t.Fatalf("trends monthly 2048-03 = %+v, want surplus 49292 withdrawals 70000", m)
			}
		}
	}
	if !found {
		t.Fatalf("trends monthly-totals has no 2048-03 row")
	}

	resp = c.do(http.MethodGet, "/api/trends/years", nil)
	var years []struct {
		Year             int   `json:"year"`
		WithdrawalsCents int64 `json:"withdrawalsCents"`
		SurplusCents     int64 `json:"surplusCents"`
	}
	c.decode(resp, &years)
	found = false
	for _, y := range years {
		if y.Year == 2048 {
			found = true
			if y.SurplusCents != 49292 || y.WithdrawalsCents != 70000 {
				t.Fatalf("trends years 2048 = %+v, want surplus 49292 withdrawals 70000", y)
			}
		}
	}
	if !found {
		t.Fatalf("trends years has no 2048 row")
	}

	// Integration API (HA) reads the same numbers.
	tok := createTestToken(t, c, pool, "ZTest booked withdrawals", []string{"periods:read", "years:read"})
	var ip struct {
		SurplusCents     int64 `json:"surplusCents"`
		WithdrawalsCents int64 `json:"withdrawalsCents"`
	}
	if err := json.Unmarshal(tkGet(t, srv.URL, "/api/integrations/v1/periods/2048-03", tok.Token, http.StatusOK), &ip); err != nil {
		t.Fatalf("decode integration period: %v", err)
	}
	if ip.SurplusCents != 49292 || ip.WithdrawalsCents != 70000 {
		t.Fatalf("integration period = %+v, want surplus 49292 withdrawals 70000", ip)
	}
	var iy struct {
		SurplusCents     int64 `json:"surplusCents"`
		WithdrawalsCents int64 `json:"withdrawalsCents"`
	}
	if err := json.Unmarshal(tkGet(t, srv.URL, "/api/integrations/v1/years/2048", tok.Token, http.StatusOK), &iy); err != nil {
		t.Fatalf("decode integration year: %v", err)
	}
	if iy.SurplusCents != 49292 || iy.WithdrawalsCents != 70000 {
		t.Fatalf("integration year = %+v, want surplus 49292 withdrawals 70000", iy)
	}

	// An unbooked withdrawal from the same pot does not change the surplus.
	resp = c.do(http.MethodPost, "/api/pots/"+strconv.FormatInt(potID, 10)+"/entries", map[string]any{
		"entryType": "withdrawal", "amountCents": 5000, "description": "ZTest unbooked", "entryDate": "2048-03-20",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("unbooked withdrawal: want 201, got %d", resp.StatusCode)
	}
	resp.Body.Close()
	if ov := bwOverviewOf(t, c, p); ov.SurplusCents != 49292 || len(ov.SavingsWithdrawals) != 1 {
		t.Fatalf("after unbooked withdrawal: surplus %d, %d booked rows; want 49292 and 1", ov.SurplusCents, len(ov.SavingsWithdrawals))
	}

	// Closing allocates the booked surplus to the pot.
	insertSplit(t, pool, p, potID, "100")
	resp = closePeriod(t, c, p)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("close: want 200, got %d (%s)", resp.StatusCode, errorCode(t, c, resp))
	}
	resp.Body.Close()
	if got := allocatedCents(t, pool, p, potID); got != 49292 {
		t.Fatalf("allocation = %d, want 49292", got)
	}

	// Reopen removes the allocation but the booked withdrawal survives.
	resp = c.do(http.MethodPost, "/api/periods/"+strconv.FormatInt(p, 10)+"/reopen", nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("reopen: want 200, got %d", resp.StatusCode)
	}
	resp.Body.Close()
	if n := bwCount(t, pool, `SELECT count(*) FROM pot_ledger WHERE id=$1 AND entry_type='withdrawal' AND period_id=$2`, wdID, p); n != 1 {
		t.Fatalf("booked withdrawal rows after reopen = %d, want 1", n)
	}
	if got := allocatedCents(t, pool, p, potID); got != 0 {
		t.Fatalf("allocation after reopen = %d, want 0", got)
	}

	resp = closePeriod(t, c, p)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("reclose: want 200, got %d (%s)", resp.StatusCode, errorCode(t, c, resp))
	}
	resp.Body.Close()
	if got := allocatedCents(t, pool, p, potID); got != 49292 {
		t.Fatalf("allocation after reclose = %d, want 49292", got)
	}
	if ov := bwOverviewOf(t, c, p); ov.SurplusCents != 49292 {
		t.Fatalf("closed period surplus = %d, want 49292", ov.SurplusCents)
	}

	// The pot ledger shows where the withdrawal is booked.
	resp = c.do(http.MethodGet, "/api/pots/"+strconv.FormatInt(potID, 10)+"/ledger", nil)
	var ledger []struct {
		ID           int64  `json:"id"`
		EntryType    string `json:"entryType"`
		BookedPeriod *struct {
			ID     int64  `json:"id"`
			Year   int    `json:"year"`
			Month  int    `json:"month"`
			Status string `json:"status"`
		} `json:"bookedPeriod"`
	}
	c.decode(resp, &ledger)
	gotBooked := false
	for _, e := range ledger {
		if e.ID == wdID {
			gotBooked = true
			if e.BookedPeriod == nil || e.BookedPeriod.ID != p || e.BookedPeriod.Year != 2048 ||
				e.BookedPeriod.Month != 3 || e.BookedPeriod.Status != "closed" {
				t.Fatalf("bookedPeriod = %+v, want period %d 2048-03 closed", e.BookedPeriod, p)
			}
		} else if e.BookedPeriod != nil {
			t.Fatalf("entry %d (%s) has bookedPeriod %+v, want null", e.ID, e.EntryType, e.BookedPeriod)
		}
	}
	if !gotBooked {
		t.Fatalf("pot ledger has no row for withdrawal %d", wdID)
	}

	// A closed month rejects changes to its booked withdrawal, and new bookings.
	resp = c.do(http.MethodPatch, "/api/pot-entries/"+strconv.FormatInt(wdID, 10), map[string]any{"amountCents": 1000})
	if resp.StatusCode != http.StatusConflict || errorCode(t, c, resp) != "period_closed" {
		t.Fatalf("patch booked withdrawal in closed period: want 409 period_closed")
	}
	resp = c.do(http.MethodDelete, "/api/pot-entries/"+strconv.FormatInt(wdID, 10), nil)
	if resp.StatusCode != http.StatusConflict || errorCode(t, c, resp) != "period_closed" {
		t.Fatalf("delete booked withdrawal in closed period: want 409 period_closed")
	}
	resp = bwPostWithdrawal(c, p, potID, 1000, "2048-03-25")
	if resp.StatusCode != http.StatusConflict || errorCode(t, c, resp) != "period_closed" {
		t.Fatalf("book into closed period: want 409 period_closed")
	}
}

func TestBookedWithdrawalGuards(t *testing.T) {
	srv, pool := newIntegrationServer(t)
	c := newAPIClient(t, srv)
	bwCleanup(t, pool, 2048, 2049)
	potID := createTestPot(t, pool, "ZTest BW guards", "normal", 901)

	p03 := createTestPeriod(t, c, 2049, 3)
	p04 := createTestPeriod(t, c, 2049, 4)

	// periodId is only allowed with entryType withdrawal.
	resp := c.do(http.MethodPost, "/api/pots/"+strconv.FormatInt(potID, 10)+"/entries", map[string]any{
		"entryType": "deposit", "amountCents": 100, "description": "ZTest", "entryDate": "2049-03-10", "periodId": p03,
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("deposit with periodId: want 400, got %d", resp.StatusCode)
	}
	resp.Body.Close()

	// The booking endpoint needs a date and a positive amount.
	resp = c.do(http.MethodPost, "/api/periods/"+strconv.FormatInt(p03, 10)+"/savings-withdrawals", map[string]any{
		"potId": potID, "amountCents": 100, "description": "ZTest",
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("missing entryDate: want 400, got %d", resp.StatusCode)
	}
	resp.Body.Close()
	resp = bwPostWithdrawal(c, p03, potID, -100, "2049-03-10")
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("negative amount: want 400, got %d", resp.StatusCode)
	}
	resp.Body.Close()

	// Carryover pot.
	carry := carryoverPotID(t, pool)
	resp = bwPostWithdrawal(c, p03, carry, 100, "2049-03-10")
	if resp.StatusCode != http.StatusConflict || errorCode(t, c, resp) != "invalid_pot" {
		t.Fatalf("carryover pot: want 409 invalid_pot")
	}
	resp.Body.Close()

	// Archived pot.
	archived := createTestPot(t, pool, "ZTest BW archived", "normal", 902)
	if _, err := pool.Exec(context.Background(), `UPDATE pots SET archived_at=now() WHERE id=$1`, archived); err != nil {
		t.Fatalf("archive pot: %v", err)
	}
	resp = bwPostWithdrawal(c, p03, archived, 100, "2049-03-10")
	if resp.StatusCode != http.StatusConflict || errorCode(t, c, resp) != "invalid_pot" {
		t.Fatalf("archived pot: want 409 invalid_pot")
	}
	resp.Body.Close()

	// Close 2049-03 first: closing it needs 2049-04 still open.
	insertSplit(t, pool, p03, potID, "100")
	resp = closePeriod(t, c, p03)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("close 2049-03: want 204, got %d (%s)", resp.StatusCode, errorCode(t, c, resp))
	}
	resp.Body.Close()

	// Closed period: close 2049-04 with a 100% split (zero surplus).
	insertSplit(t, pool, p04, potID, "100")
	resp = closePeriod(t, c, p04)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("close 2049-04: want 200, got %d (%s)", resp.StatusCode, errorCode(t, c, resp))
	}
	resp.Body.Close()
	resp = bwPostWithdrawal(c, p04, potID, 100, "2049-04-10")
	if resp.StatusCode != http.StatusConflict || errorCode(t, c, resp) != "period_closed" {
		t.Fatalf("closed period: want 409 period_closed")
	}
	resp.Body.Close()

	// Locked year: locking 2049 needs every 2049 period closed, so close 2049-03
	// too. A booking into an open 2048 period dated in the locked year is then
	// refused by the entry-date guard.
	resp = c.do(http.MethodPost, "/api/years/2049/lock", nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("lock 2049: got %d (%s)", resp.StatusCode, errorCode(t, c, resp))
	}
	resp.Body.Close()
	p48 := createTestPeriod(t, c, 2048, 5)
	resp = bwPostWithdrawal(c, p48, potID, 100, "2049-03-10")
	if resp.StatusCode != http.StatusConflict || errorCode(t, c, resp) != "year_locked" {
		t.Fatalf("locked year: want 409 year_locked")
	}
	resp.Body.Close()
}

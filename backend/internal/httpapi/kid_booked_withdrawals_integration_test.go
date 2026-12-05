//go:build integration

package httpapi_test

import (
	"context"
	"net/http"
	"strconv"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Kid savings withdrawals booked into a month (migration 0025). A kid withdrawal
// counts toward that month's surplus exactly like a pot withdrawal, and kid
// deposits are only accepted through a month's transactions. This file owns 2056.

type kwSavingsRow struct {
	ID          int64   `json:"id"`
	Kind        string  `json:"kind"`
	PotID       *int64  `json:"potId"`
	PotName     *string `json:"potName"`
	KidID       *int64  `json:"kidId"`
	KidName     *string `json:"kidName"`
	Owner       *string `json:"owner"`
	AmountCents int64   `json:"amountCents"`
	EntryDate   string  `json:"entryDate"`
}

type kwOverview struct {
	IncomeTotalCents   int64          `json:"incomeTotalCents"`
	ExpenseTotalCents  int64          `json:"expenseTotalCents"`
	WithdrawalsTotal   int64          `json:"withdrawalsTotalCents"`
	SurplusCents       int64          `json:"surplusCents"`
	SavingsWithdrawals []kwSavingsRow `json:"savingsWithdrawals"`
}

func kwOverviewOf(t *testing.T, c *apiClient, periodID int64) kwOverview {
	t.Helper()
	resp := c.do(http.MethodGet, "/api/periods/"+strconv.FormatInt(periodID, 10)+"/overview", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("overview: want 200, got %d", resp.StatusCode)
	}
	var out kwOverview
	c.decode(resp, &out)
	return out
}

// kwBookKid books a kid withdrawal into a month through the savings-withdrawals endpoint.
func kwBookKid(c *apiClient, periodID, kidID int64, owner string, cents int64, date string) *http.Response {
	return c.do(http.MethodPost, "/api/periods/"+strconv.FormatInt(periodID, 10)+"/savings-withdrawals", map[string]any{
		"kidId": kidID, "owner": owner, "amountCents": cents, "description": "ZTest kid booked", "entryDate": date,
	})
}

// kwKidEntry posts a kid ledger entry.
func kwKidEntry(c *apiClient, kidID int64, body map[string]any) *http.Response {
	return c.do(http.MethodPost, "/api/kids/"+strconv.FormatInt(kidID, 10)+"/entries", body)
}

func kwEntryID(t *testing.T, pool *pgxpool.Pool, kidID, periodID int64) int64 {
	t.Helper()
	var id int64
	if err := pool.QueryRow(context.Background(),
		`SELECT id FROM kid_savings_ledger WHERE kid_id=$1 AND period_id=$2 AND entry_type='withdrawal'`,
		kidID, periodID).Scan(&id); err != nil {
		t.Fatalf("find booked kid withdrawal: %v", err)
	}
	return id
}

func TestKidBookedWithdrawalCountsTowardSurplus(t *testing.T) {
	srv, pool := newIntegrationServer(t)
	c := newAPIClient(t, srv)
	bwCleanup(t, pool, 2056)
	potID := createTestPot(t, pool, "ZTest Kid BW Pot 2056", "normal", 9056)
	kidID := tkInsertKid(t, pool, "ZTest Kid BW 2056", false)

	// Income 1000, expense 1200, pot withdrawal 100, kid withdrawal 150 -> surplus 50.
	p := createTestPeriod(t, c, 2056, 5)
	addIncome(t, c, p, "ZTest salary 2056", 100000)
	resp := c.do(http.MethodPost, "/api/periods/"+strconv.FormatInt(p, 10)+"/budget-lines", map[string]any{
		"label": "ZTest fixed 2056", "amountCents": 120000, "sortOrder": 0,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create budget line: want 201, got %d", resp.StatusCode)
	}
	resp.Body.Close()

	resp = bwPostWithdrawal(c, p, potID, 10000, "2056-05-10")
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("book pot withdrawal: want 201, got %d", resp.StatusCode)
	}
	resp.Body.Close()
	resp = kwBookKid(c, p, kidID, "ours", 15000, "2056-05-12")
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("book kid withdrawal: want 201, got %d (%s)", resp.StatusCode, errorCode(t, c, resp))
	}
	var created struct {
		AmountCents int64  `json:"amountCents"`
		PeriodID    *int64 `json:"periodId"`
	}
	c.decode(resp, &created)
	if created.AmountCents != -15000 || created.PeriodID == nil || *created.PeriodID != p {
		t.Fatalf("created kid row = %+v, want amount -15000 in period %d", created, p)
	}

	ov := kwOverviewOf(t, c, p)
	if ov.SurplusCents != 5000 || ov.WithdrawalsTotal != 25000 {
		t.Fatalf("overview surplus %d withdrawals %d, want 5000 and 25000", ov.SurplusCents, ov.WithdrawalsTotal)
	}
	if len(ov.SavingsWithdrawals) != 2 {
		t.Fatalf("savingsWithdrawals = %+v, want two rows", ov.SavingsWithdrawals)
	}
	var sawPot, sawKid bool
	for _, row := range ov.SavingsWithdrawals {
		switch row.Kind {
		case "pot":
			sawPot = row.PotID != nil && *row.PotID == potID && row.PotName != nil && row.KidID == nil && row.KidName == nil && row.Owner == nil && row.AmountCents == 10000
		case "kid":
			sawKid = row.KidID != nil && *row.KidID == kidID && row.KidName != nil && *row.KidName == "ZTest Kid BW 2056" &&
				row.Owner != nil && *row.Owner == "ours" && row.PotID == nil && row.PotName == nil && row.AmountCents == 15000 && row.EntryDate == "2056-05-12"
		}
	}
	if !sawPot || !sawKid {
		t.Fatalf("savingsWithdrawals = %+v, want one pot row (10000) and one kid row (15000, ours)", ov.SavingsWithdrawals)
	}

	// Every aggregate endpoint agrees on the same month.
	resp = c.do(http.MethodGet, "/api/periods?year=2056", nil)
	var list []struct {
		Month            int   `json:"month"`
		WithdrawalsCents int64 `json:"withdrawalsCents"`
		SurplusCents     int64 `json:"surplusCents"`
	}
	c.decode(resp, &list)
	if len(list) != 1 || list[0].SurplusCents != 5000 || list[0].WithdrawalsCents != 25000 {
		t.Fatalf("list periods = %+v, want month 5 surplus 5000 withdrawals 25000", list)
	}

	resp = c.do(http.MethodGet, "/api/years/2056/summary", nil)
	var ys struct {
		Months []struct {
			Month            int   `json:"month"`
			WithdrawalsCents int64 `json:"withdrawalsCents"`
			SurplusCents     int64 `json:"surplusCents"`
		} `json:"months"`
	}
	c.decode(resp, &ys)
	if len(ys.Months) != 12 || ys.Months[4].SurplusCents != 5000 || ys.Months[4].WithdrawalsCents != 25000 {
		t.Fatalf("year summary month 5 = %+v, want surplus 5000 withdrawals 25000", ys.Months)
	}

	resp = c.do(http.MethodGet, "/api/trends/monthly-totals", nil)
	var monthly []struct {
		Year             int   `json:"year"`
		Month            int   `json:"month"`
		WithdrawalsCents int64 `json:"withdrawalsCents"`
		SurplusCents     int64 `json:"surplusCents"`
	}
	c.decode(resp, &monthly)
	var monthlyFound bool
	for _, m := range monthly {
		if m.Year == 2056 && m.Month == 5 {
			monthlyFound = true
			if m.SurplusCents != 5000 || m.WithdrawalsCents != 25000 {
				t.Fatalf("trends monthly 2056-05 = %+v, want surplus 5000 withdrawals 25000", m)
			}
		}
	}
	if !monthlyFound {
		t.Fatalf("trends monthly-totals has no 2056-05 row")
	}

	resp = c.do(http.MethodGet, "/api/trends/years", nil)
	var years []struct {
		Year             int   `json:"year"`
		WithdrawalsCents int64 `json:"withdrawalsCents"`
		SurplusCents     int64 `json:"surplusCents"`
	}
	c.decode(resp, &years)
	var yearFound bool
	for _, y := range years {
		if y.Year == 2056 {
			yearFound = true
			if y.SurplusCents != 5000 || y.WithdrawalsCents != 25000 {
				t.Fatalf("trends years 2056 = %+v, want surplus 5000 withdrawals 25000", y)
			}
		}
	}
	if !yearFound {
		t.Fatalf("trends years has no 2056 row")
	}

	// Closing allocates the booked surplus (5000) to the pot.
	insertSplit(t, pool, p, potID, "100")
	resp = closePeriod(t, c, p)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("close: want 204, got %d (%s)", resp.StatusCode, errorCode(t, c, resp))
	}
	resp.Body.Close()
	if got := allocatedCents(t, pool, p, potID); got != 5000 {
		t.Fatalf("allocation = %d, want 5000", got)
	}

	// A closed month locks the kid withdrawal: no edit, no delete, no new booking.
	entryID := kwEntryID(t, pool, kidID, p)
	resp = c.do(http.MethodPatch, "/api/kid-entries/"+strconv.FormatInt(entryID, 10), map[string]any{
		"owner": "ours", "amountCents": 1,
	})
	expectErrorResp(t, c, resp, http.StatusConflict, "period_closed")
	resp = c.do(http.MethodDelete, "/api/kid-entries/"+strconv.FormatInt(entryID, 10), nil)
	expectErrorResp(t, c, resp, http.StatusConflict, "period_closed")
	resp = kwKidEntry(c, kidID, map[string]any{
		"owner": "ours", "entryType": "withdrawal", "amountCents": 100, "description": "ZTest closed", "entryDate": "2056-05-20", "periodId": p,
	})
	expectErrorResp(t, c, resp, http.StatusConflict, "period_closed")

	// Reopen keeps the booked withdrawal.
	resp = c.do(http.MethodPost, "/api/periods/"+strconv.FormatInt(p, 10)+"/reopen", nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("reopen: want 204, got %d", resp.StatusCode)
	}
	resp.Body.Close()
	if n := bwCount(t, pool, `SELECT count(*) FROM kid_savings_ledger WHERE id=$1 AND period_id=$2 AND entry_type='withdrawal'`, entryID, p); n != 1 {
		t.Fatalf("kid withdrawal rows after reopen = %d, want 1", n)
	}
	if ov := kwOverviewOf(t, c, p); ov.SurplusCents != 5000 {
		t.Fatalf("surplus after reopen = %d, want 5000", ov.SurplusCents)
	}

	// Kid withdrawal entered through the kid ledger with periodId, into an open month.
	// Income 1000, expense 1200, kid withdrawal 150 -> surplus -50.
	p6 := createTestPeriod(t, c, 2056, 6)
	addIncome(t, c, p6, "ZTest salary June 2056", 100000)
	resp = c.do(http.MethodPost, "/api/periods/"+strconv.FormatInt(p6, 10)+"/budget-lines", map[string]any{
		"label": "ZTest fixed June 2056", "amountCents": 120000, "sortOrder": 0,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create budget line june: want 201, got %d", resp.StatusCode)
	}
	resp.Body.Close()
	resp = kwKidEntry(c, kidID, map[string]any{
		"owner": "theirs", "entryType": "withdrawal", "amountCents": 15000, "description": "ZTest via ledger", "entryDate": "2056-06-03", "periodId": p6,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("kid withdrawal with periodId: want 201, got %d (%s)", resp.StatusCode, errorCode(t, c, resp))
	}
	resp.Body.Close()
	if ov := kwOverviewOf(t, c, p6); ov.SurplusCents != -5000 || ov.WithdrawalsTotal != 15000 {
		t.Fatalf("june overview surplus %d withdrawals %d, want -5000 and 15000", ov.SurplusCents, ov.WithdrawalsTotal)
	}

	// The kid ledger shows which month the withdrawal is booked into.
	resp = c.do(http.MethodGet, "/api/kids/"+strconv.FormatInt(kidID, 10)+"/ledger", nil)
	var ledger []struct {
		EntryType    string `json:"entryType"`
		AmountCents  int64  `json:"amountCents"`
		BookedPeriod *struct {
			ID     int64  `json:"id"`
			Year   int    `json:"year"`
			Month  int    `json:"month"`
			Status string `json:"status"`
		} `json:"bookedPeriod"`
	}
	c.decode(resp, &ledger)
	var juneSeen, nullsOk = false, true
	for _, e := range ledger {
		if e.BookedPeriod != nil {
			if e.BookedPeriod.ID == p6 && e.BookedPeriod.Year == 2056 && e.BookedPeriod.Month == 6 && e.BookedPeriod.Status == "open" &&
				e.EntryType == "withdrawal" && e.AmountCents == -15000 {
				juneSeen = true
			}
		} else if e.EntryType == "withdrawal" {
			nullsOk = false
		}
	}
	if !juneSeen || !nullsOk {
		t.Fatalf("kid ledger bookedPeriod: june row seen=%v, unbooked withdrawal present=%v; ledger = %+v", juneSeen, !nullsOk, ledger)
	}
}

func TestKidDepositsOnlyViaMonth(t *testing.T) {
	srv, pool := newIntegrationServer(t)
	c := newAPIClient(t, srv)
	bwCleanup(t, pool, 2056)
	kidID := tkInsertKid(t, pool, "ZTest Kid Guards 2056", false)
	archivedID := tkInsertKid(t, pool, "ZTest Kid Archived 2056", true)
	p := createTestPeriod(t, c, 2056, 8)

	// A manual deposit is refused, and nothing is written.
	resp := kwKidEntry(c, kidID, map[string]any{
		"owner": "ours", "entryType": "deposit", "amountCents": 500, "description": "ZTest deposit", "entryDate": "2056-08-02",
	})
	expectErrorResp(t, c, resp, http.StatusBadRequest, "deposit_via_month")
	if n := bwCount(t, pool, `SELECT count(*) FROM kid_savings_ledger WHERE kid_id=$1 AND entry_type='deposit'`, kidID); n != 0 {
		t.Fatalf("deposit rows after refused deposit = %d, want 0", n)
	}

	// periodId is only allowed on a withdrawal.
	resp = kwKidEntry(c, kidID, map[string]any{
		"owner": "ours", "entryType": "adjustment", "amountCents": 500, "description": "ZTest adj", "entryDate": "2056-08-02", "periodId": p,
	})
	expectErrorResp(t, c, resp, http.StatusBadRequest, "bad_request")

	// Booking endpoint: unknown kid is 404, archived kid is 409.
	resp = kwBookKid(c, p, 999999999, "ours", 100, "2056-08-03")
	expectErrorResp(t, c, resp, http.StatusNotFound, "not_found")
	resp = kwBookKid(c, p, archivedID, "ours", 100, "2056-08-03")
	expectErrorResp(t, c, resp, http.StatusConflict, "invalid_kid")

	// Owner is required and must be ours or theirs.
	resp = kwBookKid(c, p, kidID, "", 100, "2056-08-03")
	expectErrorResp(t, c, resp, http.StatusBadRequest, "bad_request")

	// A pot and a kid in one request is refused.
	potID := createTestPot(t, pool, "ZTest Kid Guards Pot 2056", "normal", 9057)
	resp = c.do(http.MethodPost, "/api/periods/"+strconv.FormatInt(p, 10)+"/savings-withdrawals", map[string]any{
		"potId": potID, "kidId": kidID, "owner": "ours", "amountCents": 100, "entryDate": "2056-08-03",
	})
	expectErrorResp(t, c, resp, http.StatusBadRequest, "bad_request")
}

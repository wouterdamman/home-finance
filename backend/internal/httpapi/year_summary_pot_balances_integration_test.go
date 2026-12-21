//go:build integration

package httpapi_test

import (
	"context"
	"net/http"
	"strconv"
	"testing"
)

// The year dashboard showed today's pot balances for every year. A past year
// has to show what the pots held at its end. Owns 2039 and 2040.
func TestYearSummaryPotBalancesAreAsOfYearEnd(t *testing.T) {
	srv, pool := newIntegrationServer(t)
	c := newAPIClient(t, srv)
	ctx := context.Background()
	wipeTestYear(t, pool, 2039, 2040)

	potID := createTestPot(t, pool, "ZTest YearEnd Pot 2039", "normal", 900)
	decID := createTestPeriod(t, c, 2039, 12)
	insert := func(entryType string, cents int64, date string, periodID *int64) {
		t.Helper()
		if _, err := pool.Exec(ctx,
			`INSERT INTO pot_ledger (pot_id,period_id,source_period_id,entry_type,amount_cents,description,entry_date) VALUES ($1,$2,$2,$3,$4,'ZTest',$5)`,
			potID, periodID, entryType, cents, date); err != nil {
			t.Fatalf("insert %s: %v", entryType, err)
		}
	}
	insert("adjustment", 1000, "2039-06-01", nil)
	// Booked by closing December 2039, clicked in January 2040: still 2039's money.
	insert("allocation", 200, "2040-01-03", &decID)
	insert("adjustment", 500, "2040-02-01", nil)

	balance := func(year int) int64 {
		t.Helper()
		resp := c.do(http.MethodGet, "/api/years/"+strconv.Itoa(year)+"/summary", nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("summary %d: want 200, got %d", year, resp.StatusCode)
		}
		var out struct {
			PotBalances []struct {
				PotID        int64 `json:"potId"`
				BalanceCents int64 `json:"balanceCents"`
			} `json:"potBalances"`
		}
		c.decode(resp, &out)
		for _, b := range out.PotBalances {
			if b.PotID == potID {
				return b.BalanceCents
			}
		}
		t.Fatalf("summary %d: pot %d missing", year, potID)
		return 0
	}
	if got := balance(2039); got != 1200 {
		t.Errorf("balance at the end of 2039: want 1200, got %d", got)
	}
	if got := balance(2040); got != 1700 {
		t.Errorf("balance at the end of 2040: want 1700, got %d", got)
	}
}

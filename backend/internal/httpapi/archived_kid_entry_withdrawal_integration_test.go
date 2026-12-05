//go:build integration

package httpapi_test

import (
	"net/http"
	"testing"
)

// POST /api/kids/{id}/entries with a periodId books a withdrawal into a month,
// so it must refuse an archived kid the same way the month route does. Owns 2078.
func TestArchivedKidRefusesPeriodWithdrawalOnEntryRoute(t *testing.T) {
	srv, pool := newIntegrationServer(t)
	c := newAPIClient(t, srv)
	const year = 2078
	wipeTestYear(t, pool, year)

	periodID := createTestPeriod(t, c, year, 1)
	archivedKid := tkInsertKid(t, pool, "ZTest Archived Entry Kid 2078", true)
	activeKid := tkInsertKid(t, pool, "ZTest Active Entry Kid 2078", false)
	withdrawal := func(periodID int64) map[string]any {
		return map[string]any{"owner": "ours", "entryType": "withdrawal", "amountCents": 1000, "entryDate": "2078-01-10", "periodId": periodID}
	}

	expectErrorResp(t, c, c.do(http.MethodPost, "/api/kids/"+itoa(archivedKid)+"/entries", withdrawal(periodID)),
		http.StatusConflict, "invalid_kid")

	var booked int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM kid_savings_ledger WHERE kid_id=$1`, archivedKid).Scan(&booked); err != nil {
		t.Fatalf("count archived kid rows: %v", err)
	}
	if booked != 0 {
		t.Fatalf("archived kid rows after refused withdrawal: want 0, got %d", booked)
	}

	// The same request for an active kid is accepted, so the refusal is about the kid.
	resp := ieCreateEntry(c, "/api/kids/"+itoa(activeKid)+"/entries", withdrawal(periodID))
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("withdrawal for active kid: want 201, got %d", resp.StatusCode)
	}
	resp.Body.Close()
}

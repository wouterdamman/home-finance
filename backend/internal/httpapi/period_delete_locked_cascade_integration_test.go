//go:build integration

package httpapi_test

import (
	"context"
	"net/http"
	"testing"
)

// Deleting a period cascades to the savings deposit its transactions own. When
// that deposit is dated in a locked year the delete is refused with 409
// year_locked and the deposit survives. Owns 2070 (the period) and 2092 (the
// locked year the deposit is dated in). The importer's lock-guard test runs in
// parallel against the same database and owns 2080 and 2082, so these must differ.
func TestDeletePeriodRefusesCascadeIntoLockedYear(t *testing.T) {
	srv, pool := newIntegrationServer(t)
	c := newAPIClient(t, srv)
	ctx := context.Background()

	pot := slPot(t, pool, "ZTest Cascade Pot 2070", "normal")
	cat := txStatusCategory(t, c, pool, "ZTest Cascade Cat 2070", true, false, false)
	wipeTestYear(t, pool, 2070, 2092)
	periodID := createTestPeriod(t, c, 2070, 6)
	slTrackingLine(t, c, periodID, cat)

	out := slCreateTx(t, c, periodID, map[string]any{
		"categoryId": cat, "amountCents": 900, "description": "ZTest Cascade Paid",
		"txDate": "2092-06-10", "status": "paid", "destination": map[string]any{"potId": pot},
	}, http.StatusCreated)
	txID := slID(t, out)
	if n := slCount(t, pool, `SELECT count(*) FROM pot_ledger WHERE transaction_id=$1`, txID); n != 1 {
		t.Fatalf("paid transaction left %d linked deposits, want 1", n)
	}

	if _, err := pool.Exec(ctx, `INSERT INTO locked_years (year) VALUES (2092) ON CONFLICT DO NOTHING`); err != nil {
		t.Fatalf("lock 2092: %v", err)
	}
	expectErrorResp(t, c, c.do(http.MethodDelete, "/api/periods/"+itoa(periodID), nil),
		http.StatusConflict, "year_locked")
	if n := slCount(t, pool, `SELECT count(*) FROM pot_ledger WHERE transaction_id=$1`, txID); n != 1 {
		t.Fatalf("refused period delete left %d linked deposits, want 1", n)
	}

	// Control: with the year unlocked the same delete goes through and takes the deposit with it.
	if _, err := pool.Exec(ctx, `DELETE FROM locked_years WHERE year=2092`); err != nil {
		t.Fatalf("unlock 2092: %v", err)
	}
	deleteTestPeriod(t, c, periodID)
	if n := slCount(t, pool, `SELECT count(*) FROM pot_ledger WHERE transaction_id=$1`, txID); n != 0 {
		t.Fatalf("unlocked period delete left %d linked deposits, want 0", n)
	}
}

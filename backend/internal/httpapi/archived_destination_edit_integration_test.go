//go:build integration

package httpapi_test

import (
	"net/http"
	"testing"
)

// A destination pot that is archived after it was chosen must not block edits
// that keep it: renaming its category and changing only the amount of its
// expected transaction both succeed. Switching to an archived pot still fails.
// Owns 2069.
func TestArchivedPotDestinationKeptOnEdits(t *testing.T) {
	srv, pool := newIntegrationServer(t)
	c := newAPIClient(t, srv)
	const year = 2069
	wipeTestYear(t, pool, year)

	potA := createTestPot(t, pool, "ZTest Kept Pot A 2069", "normal", 9069)
	potB := createTestPot(t, pool, "ZTest Kept Pot B 2069", "normal", 9070)
	catID := txStatusCategory(t, c, pool, "ZTest Kept Cat 2069", true, false, false)

	categoryPath := "/api/categories/" + itoa(catID)
	categoryBody := func(name string, potID int64) map[string]any {
		return map[string]any{
			"name": name, "defaultAmountCents": 0, "isItemized": true,
			"includeInTemplate": false, "autofillActual": false, "savingsPotId": potID,
		}
	}
	expectNoContentResp(t, c.do(http.MethodPut, categoryPath, categoryBody("ZTest Kept Cat 2069", potA)))

	periodID := createTestPeriod(t, c, year, 1)
	txBase := "/api/periods/" + itoa(periodID) + "/transactions"
	expected := decodeTxRow(t, c, c.do(http.MethodPost, txBase, map[string]any{
		"categoryId": catID, "amountCents": 1000, "description": "ZTest kept", "txDate": "2069-01-05",
		"status": "expected", "destination": map[string]any{"potId": potA},
	}), http.StatusCreated)

	// Archive both pots: potA is kept by the category and the transaction, potB is the switch target.
	for _, potID := range []int64{potA, potB} {
		if resp := c.do(http.MethodPost, "/api/pots/"+itoa(potID)+"/archive", nil); resp.StatusCode < 200 || resp.StatusCode > 299 {
			t.Fatalf("archive pot %d: want 2xx, got %d", potID, resp.StatusCode)
		} else {
			resp.Body.Close()
		}
	}

	// Rename the category with its archived pot kept: succeeds.
	expectNoContentResp(t, c.do(http.MethodPut, categoryPath, categoryBody("ZTest Kept Cat 2069 renamed", potA)))
	// Switching the category to the archived pot B is still refused.
	expectErrorResp(t, c, c.do(http.MethodPut, categoryPath, categoryBody("ZTest Kept Cat 2069 renamed", potB)),
		http.StatusBadRequest, "invalid_savings_pot")

	txPath := "/api/transactions/" + itoa(expected.ID)
	// Amount-only edit, with and without the stored destination sent back: both succeed.
	expectNoContentResp(t, c.do(http.MethodPut, txPath, map[string]any{
		"amountCents": 2000, "description": "ZTest kept", "txDate": "2069-01-05",
	}))
	expectNoContentResp(t, c.do(http.MethodPut, txPath, map[string]any{
		"amountCents": 2500, "description": "ZTest kept", "txDate": "2069-01-05",
		"destination": map[string]any{"potId": potA},
	}))
	// Switching the transaction to the archived pot B is still refused.
	expectErrorResp(t, c, c.do(http.MethodPut, txPath, map[string]any{
		"amountCents": 2500, "description": "ZTest kept", "txDate": "2069-01-05",
		"destination": map[string]any{"potId": potB},
	}), http.StatusBadRequest, "invalid_destination")
}

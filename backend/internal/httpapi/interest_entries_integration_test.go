//go:build integration

package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"testing"
	"time"
)

// Bank interest ("Rente") ledger entries for pots and kid savings, and the
// opening-balance rule: an opening balance can only be created while the pot
// or kid has no ledger rows at all. This file owns 2058.

// ieCreateEntry posts a manual pot or kid ledger entry.
func ieCreateEntry(c *apiClient, path string, body map[string]any) *http.Response {
	return c.do(http.MethodPost, path, body)
}

func TestInterestEntriesOnPot(t *testing.T) {
	srv, pool := newIntegrationServer(t)
	c := newAPIClient(t, srv)
	sfx := strconv.FormatInt(time.Now().UnixNano(), 36)

	potID := createTestPot(t, pool, "ZTest Interest Pot "+sfx, "normal", 9058)
	periodID := createTestPeriod(t, c, 2058, 3)
	t.Cleanup(func() { pool.Exec(context.Background(), `DELETE FROM periods WHERE year=2058`) })
	entriesPath := "/api/pots/" + strconv.FormatInt(potID, 10) + "/entries"

	// Interest must be positive and is never booked into a period.
	for _, amount := range []int64{0, -100} {
		resp := ieCreateEntry(c, entriesPath, map[string]any{"entryType": "interest", "amountCents": amount, "entryDate": "2058-12-31"})
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("interest %d: want 400, got %d", amount, resp.StatusCode)
		}
		resp.Body.Close()
	}
	resp := ieCreateEntry(c, entriesPath, map[string]any{"entryType": "interest", "amountCents": 100, "entryDate": "2058-03-31", "periodId": periodID})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("interest with periodId: want 400, got %d", resp.StatusCode)
	}
	resp.Body.Close()

	resp = ieCreateEntry(c, entriesPath, map[string]any{"entryType": "opening_balance", "amountCents": 50000, "description": "ZTest opening", "entryDate": "2058-01-01"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("opening balance on empty pot: want 201, got %d", resp.StatusCode)
	}
	resp.Body.Close()

	resp = ieCreateEntry(c, entriesPath, map[string]any{"entryType": "opening_balance", "amountCents": 999, "entryDate": "2058-01-02"})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("second opening balance: want 409, got %d", resp.StatusCode)
	}
	if code := errorCode(t, c, resp); code != "opening_balance_exists" {
		t.Fatalf("second opening balance: code %q, want opening_balance_exists", code)
	}

	resp = ieCreateEntry(c, entriesPath, map[string]any{"entryType": "interest", "amountCents": 1500, "description": "ZTest rente", "entryDate": "2058-12-31"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("interest: want 201, got %d", resp.StatusCode)
	}
	resp.Body.Close()

	// The balance rises by the interest; the HA pot detail reports it as interestCents.
	tok := createTestToken(t, c, pool, "itest interest", []string{"pots:read", "kids:read"})
	b := tkGet(t, srv.URL, "/api/integrations/v1/pots/ztest-interest-pot-"+sfx, tok.Token, http.StatusOK)
	var det struct {
		BalanceCents int64 `json:"balanceCents"`
		Flows        struct {
			OpeningBalanceCents int64 `json:"openingBalanceCents"`
			InterestCents       int64 `json:"interestCents"`
		} `json:"flows"`
	}
	if err := json.Unmarshal(b, &det); err != nil {
		t.Fatal(err)
	}
	if det.BalanceCents != 51500 || det.Flows.InterestCents != 1500 || det.Flows.OpeningBalanceCents != 50000 {
		t.Fatalf("HA pot detail: balance %d, flows %+v; want 51500, interest 1500, opening 50000", det.BalanceCents, det.Flows)
	}

	// Trends: interest is inflow for this pot in 2058-12, and the balance carries forward.
	resp = c.do(http.MethodGet, "/api/trends/pot-balances", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("trends/pot-balances: want 200, got %d", resp.StatusCode)
	}
	var trends trendsPotBalancesResponse
	c.decode(resp, &trends)
	potKey := strconv.FormatInt(potID, 10)
	var sawDec bool
	for _, e := range trends.Entries {
		if e.Year != 2058 || e.Month != 12 {
			continue
		}
		sawDec = true
		if got := e.Inflow[potKey]; got != 1500 {
			t.Errorf("2058-12 inflow for pot = %d, want 1500 (interest is inflow)", got)
		}
		if got := e.Interest[potKey]; got != 1500 {
			t.Errorf("2058-12 interest for pot = %d, want 1500 (reported separately too)", got)
		}
		if got := e.Outflow[potKey]; got != 0 {
			t.Errorf("2058-12 outflow for pot = %d, want 0", got)
		}
		if got := e.Balances[potKey]; got != 51500 {
			t.Errorf("2058-12 balance for pot = %d, want 51500", got)
		}
	}
	if !sawDec {
		t.Fatal("no trends entry for 2058-12")
	}

	// Interest stays editable like an adjustment, but a non-positive amount is still refused.
	var entryID int64
	if err := pool.QueryRow(context.Background(),
		`SELECT id FROM pot_ledger WHERE pot_id=$1 AND entry_type='interest'`, potID).Scan(&entryID); err != nil {
		t.Fatal(err)
	}
	entryPath := "/api/pot-entries/" + strconv.FormatInt(entryID, 10)
	resp = c.do(http.MethodPatch, entryPath, map[string]any{"amountCents": 0})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("patch interest to 0: want 400, got %d", resp.StatusCode)
	}
	resp.Body.Close()
	resp = c.do(http.MethodPatch, entryPath, map[string]any{"amountCents": 1500})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("patch interest: want 200, got %d", resp.StatusCode)
	}
	resp.Body.Close()
}

func TestInterestEntriesOnKidAndOpeningBalanceRule(t *testing.T) {
	srv, pool := newIntegrationServer(t)
	c := newAPIClient(t, srv)
	sfx := strconv.FormatInt(time.Now().UnixNano(), 36)
	ctx := context.Background()
	t.Cleanup(func() { pool.Exec(ctx, `DELETE FROM periods WHERE year=2058`) })

	kidID := tkInsertKid(t, pool, "ZTest Interest Kid "+sfx, false)
	periodID := createTestPeriod(t, c, 2058, 3)
	kidPath := "/api/kids/" + strconv.FormatInt(kidID, 10) + "/entries"

	// Non-positive interest and interest with a period are refused.
	for _, body := range []map[string]any{
		{"owner": "ours", "entryType": "interest", "amountCents": 0, "entryDate": "2058-12-31"},
		{"owner": "ours", "entryType": "interest", "amountCents": -5, "entryDate": "2058-12-31"},
		{"owner": "ours", "entryType": "interest", "amountCents": 100, "entryDate": "2058-03-31", "periodId": periodID},
	} {
		resp := ieCreateEntry(c, kidPath, body)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("kid interest %v: want 400, got %d", body, resp.StatusCode)
		}
		resp.Body.Close()
	}

	// Opening balance on an empty kid, then interest for both owners.
	resp := ieCreateEntry(c, kidPath, map[string]any{"owner": "theirs", "entryType": "opening_balance", "amountCents": 20000, "description": "ZTest opening", "entryDate": "2058-01-01"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("kid opening balance on empty kid: want 201, got %d", resp.StatusCode)
	}
	resp.Body.Close()
	resp = ieCreateEntry(c, kidPath, map[string]any{"owner": "ours", "entryType": "interest", "amountCents": 300, "entryDate": "2058-12-31"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("kid interest ours: want 201, got %d", resp.StatusCode)
	}
	resp.Body.Close()
	resp = ieCreateEntry(c, kidPath, map[string]any{"owner": "theirs", "entryType": "interest", "amountCents": 200, "entryDate": "2058-12-31"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("kid interest theirs: want 201, got %d", resp.StatusCode)
	}
	resp.Body.Close()

	// Ours already has interest, so an opening balance for ours is refused (theirs has its own rule).
	resp = ieCreateEntry(c, kidPath, map[string]any{"owner": "ours", "entryType": "opening_balance", "amountCents": 1000, "entryDate": "2058-01-02"})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("kid second opening balance: want 409, got %d", resp.StatusCode)
	}
	if code := errorCode(t, c, resp); code != "opening_balance_exists" {
		t.Fatalf("kid second opening balance: code %q, want opening_balance_exists", code)
	}

	// Session balances: ours 300, theirs 20000 + 200.
	resp = c.do(http.MethodGet, "/api/kids/balances", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("kids/balances: want 200, got %d", resp.StatusCode)
	}
	var balances []struct {
		KidID       int64 `json:"kidId"`
		OursCents   int64 `json:"oursCents"`
		TheirsCents int64 `json:"theirsCents"`
	}
	c.decode(resp, &balances)
	var found bool
	for _, k := range balances {
		if k.KidID != kidID {
			continue
		}
		found = true
		if k.OursCents != 300 || k.TheirsCents != 20200 {
			t.Fatalf("kid balances: ours %d theirs %d, want 300 and 20200", k.OursCents, k.TheirsCents)
		}
	}
	if !found {
		t.Fatal("test kid missing from kids/balances")
	}

	// HA sub-pot flows report interestCents per owner.
	tok := createTestToken(t, c, pool, "itest kid interest", []string{"kids:read"})
	for owner, want := range map[string]int64{"ours": 300, "theirs": 200} {
		b := tkGet(t, srv.URL, "/api/integrations/v1/kids/ztest-interest-kid-"+sfx+"/"+owner, tok.Token, http.StatusOK)
		var sub struct {
			InterestCents int64 `json:"interestCents"`
		}
		if err := json.Unmarshal(b, &sub); err != nil {
			t.Fatal(err)
		}
		if sub.InterestCents != want {
			t.Errorf("HA kid %s interestCents = %d, want %d", owner, sub.InterestCents, want)
		}
	}
}

func TestOpeningBalanceRefusedAfterInterestOnKid(t *testing.T) {
	srv, pool := newIntegrationServer(t)
	c := newAPIClient(t, srv)
	sfx := strconv.FormatInt(time.Now().UnixNano(), 36)

	// Interest arriving first (no opening balance) makes the ledger non-empty.
	kidID := tkInsertKid(t, pool, "ZTest Interest Kid2 "+sfx, false)
	kidPath := "/api/kids/" + strconv.FormatInt(kidID, 10) + "/entries"
	resp := ieCreateEntry(c, kidPath, map[string]any{"owner": "ours", "entryType": "interest", "amountCents": 100, "entryDate": "2058-12-31"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("interest on empty kid: want 201, got %d", resp.StatusCode)
	}
	resp.Body.Close()
	resp = ieCreateEntry(c, kidPath, map[string]any{"owner": "ours", "entryType": "opening_balance", "amountCents": 5000, "entryDate": "2058-01-01"})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("opening balance after interest: want 409, got %d", resp.StatusCode)
	}
	resp.Body.Close()

	potID := createTestPot(t, pool, "ZTest Interest Pot2 "+sfx, "normal", 9059)
	potPath := "/api/pots/" + strconv.FormatInt(potID, 10) + "/entries"
	resp = ieCreateEntry(c, potPath, map[string]any{"entryType": "adjustment", "amountCents": 700, "entryDate": "2058-06-01"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("adjustment on empty pot: want 201, got %d", resp.StatusCode)
	}
	resp.Body.Close()
	resp = ieCreateEntry(c, potPath, map[string]any{"entryType": "opening_balance", "amountCents": 5000, "entryDate": "2058-01-01"})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("opening balance after adjustment: want 409, got %d", resp.StatusCode)
	}
	resp.Body.Close()
}

// A kid has two sub-accounts, ours and theirs, and each takes its own opening
// balance: a second one for the same owner is refused, not one per kid.
func TestKidOpeningBalancePerOwner(t *testing.T) {
	srv, pool := newIntegrationServer(t)
	c := newAPIClient(t, srv)
	sfx := strconv.FormatInt(time.Now().UnixNano(), 36)

	kidID := tkInsertKid(t, pool, "ZTest Owner Opening Kid "+sfx, false)
	kidPath := "/api/kids/" + strconv.FormatInt(kidID, 10) + "/entries"

	resp := ieCreateEntry(c, kidPath, map[string]any{"owner": "ours", "entryType": "opening_balance", "amountCents": 50000, "entryDate": "2067-01-01"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("ours opening balance: want 201, got %d", resp.StatusCode)
	}
	resp.Body.Close()

	resp = ieCreateEntry(c, kidPath, map[string]any{"owner": "ours", "entryType": "opening_balance", "amountCents": 1000, "entryDate": "2067-01-02"})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("second ours opening balance: want 409, got %d", resp.StatusCode)
	}
	if code := errorCode(t, c, resp); code != "opening_balance_exists" {
		t.Fatalf("second ours opening balance: code %q, want opening_balance_exists", code)
	}

	resp = ieCreateEntry(c, kidPath, map[string]any{"owner": "theirs", "entryType": "opening_balance", "amountCents": 30000, "entryDate": "2067-01-01"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("theirs opening balance after ours: want 201, got %d", resp.StatusCode)
	}
	resp.Body.Close()

	resp = c.do(http.MethodGet, "/api/kids/balances", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("kids/balances: want 200, got %d", resp.StatusCode)
	}
	var balances []struct {
		KidID       int64 `json:"kidId"`
		OursCents   int64 `json:"oursCents"`
		TheirsCents int64 `json:"theirsCents"`
	}
	c.decode(resp, &balances)
	var found bool
	for _, k := range balances {
		if k.KidID != kidID {
			continue
		}
		found = true
		if k.OursCents != 50000 || k.TheirsCents != 30000 {
			t.Fatalf("kid balances: ours %d theirs %d, want 50000 and 30000", k.OursCents, k.TheirsCents)
		}
	}
	if !found {
		t.Fatal("test kid missing from kids/balances")
	}
}

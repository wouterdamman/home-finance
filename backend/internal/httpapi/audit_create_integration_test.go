//go:build integration

package httpapi_test

import (
	"context"
	"net/http"
	"testing"
)

// Updates and deletes were audited, creates were not, so the log could not
// answer "who added this line". Owns 2100.
func TestCreatesAreAudited(t *testing.T) {
	srv, pool := newIntegrationServer(t)
	c := newAPIClient(t, srv)
	ctx := context.Background()
	wipeTestYear(t, pool, 2100)

	audited := func(action, entityType string, id int64) {
		t.Helper()
		t.Cleanup(func() {
			pool.Exec(ctx, `DELETE FROM audit_log WHERE entity_type=$1 AND entity_id=$2`, entityType, id)
		})
		if n := countRows(t, pool, `SELECT count(*) FROM audit_log WHERE action=$1 AND entity_type=$2 AND entity_id=$3`, action, entityType, id); n != 1 {
			t.Errorf("%s for %s %d: want 1 audit row, got %d", action, entityType, id, n)
		}
	}

	categoryID := createTestCategory(t, c, pool, "ZTest Audit Category 2100", false)
	audited("category.create", "category", categoryID)

	sourceID := createTestIncomeSource(t, c, pool, "ZTest Audit Source 2100")
	audited("income_source.create", "income_source", sourceID)

	resp := c.do(http.MethodPost, "/api/pots", map[string]any{"name": "ZTest Audit Pot 2100", "kind": "normal", "sortOrder": 900})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create pot: want 201, got %d", resp.StatusCode)
	}
	var pot struct {
		ID int64 `json:"id"`
	}
	c.decode(resp, &pot)
	t.Cleanup(func() { pool.Exec(ctx, `DELETE FROM pots WHERE id=$1`, pot.ID) })
	audited("pot.create", "pot", pot.ID)

	periodID := createTestPeriod(t, c, 2100, 1)

	resp = createBudgetLine(c, periodID, categoryID)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create budget line: want 201, got %d", resp.StatusCode)
	}
	var line struct {
		ID int64 `json:"id"`
	}
	c.decode(resp, &line)
	audited("budget_line.create", "budget_line", line.ID)

	resp = c.do(http.MethodPost, periodPath(periodID, "/incomes"), map[string]any{
		"sourceId": sourceID, "label": "ZTest audit income", "amountCents": 100, "sortOrder": 0,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create income entry: want 201, got %d", resp.StatusCode)
	}
	var entry struct {
		ID int64 `json:"id"`
	}
	c.decode(resp, &entry)
	audited("income_entry.create", "income_entry", entry.ID)
}

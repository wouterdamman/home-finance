//go:build integration

package httpapi_test

import (
	"context"
	"net/http"
	"strconv"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// These tests pin the guards that keep a month's totals honest: no expense
// counted twice, no archived masterdata coming back, no money appearing in a
// pot without an expense behind it. Each test owns one year (2028-2033).

func periodPath(periodID int64, suffix string) string {
	return "/api/periods/" + strconv.FormatInt(periodID, 10) + suffix
}

// createTestCategory creates a top-level category over HTTP and removes it,
// with anything still hanging off it, when the test ends.
func createTestCategory(t *testing.T, c *apiClient, pool *pgxpool.Pool, name string, itemized bool) int64 {
	t.Helper()
	resp := c.do(http.MethodPost, "/api/categories", map[string]any{
		"name": name, "defaultAmountCents": 0, "isItemized": itemized, "includeInTemplate": true, "sortOrder": 900,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create category %s: want 201, got %d", name, resp.StatusCode)
	}
	var out struct {
		ID int64 `json:"id"`
	}
	c.decode(resp, &out)
	t.Cleanup(func() {
		ctx := context.Background()
		pool.Exec(ctx, `UPDATE categories SET parent_id=NULL WHERE parent_id=$1`, out.ID)
		pool.Exec(ctx, `DELETE FROM transactions WHERE category_id=$1`, out.ID)
		pool.Exec(ctx, `DELETE FROM budget_lines WHERE category_id=$1`, out.ID)
		if _, err := pool.Exec(ctx, `DELETE FROM categories WHERE id=$1`, out.ID); err != nil {
			t.Errorf("cleanup category %d: %v", out.ID, err)
		}
	})
	return out.ID
}

func createTestIncomeSource(t *testing.T, c *apiClient, pool *pgxpool.Pool, name string) int64 {
	t.Helper()
	resp := c.do(http.MethodPost, "/api/income-sources", map[string]any{
		"name": name, "defaultAmountCents": 0, "includeInTemplate": true, "sortOrder": 900,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create income source %s: want 201, got %d", name, resp.StatusCode)
	}
	var out struct {
		ID int64 `json:"id"`
	}
	c.decode(resp, &out)
	t.Cleanup(func() {
		ctx := context.Background()
		pool.Exec(ctx, `DELETE FROM income_transactions WHERE source_id=$1`, out.ID)
		pool.Exec(ctx, `DELETE FROM income_entries WHERE source_id=$1`, out.ID)
		if _, err := pool.Exec(ctx, `DELETE FROM income_sources WHERE id=$1`, out.ID); err != nil {
			t.Errorf("cleanup income source %d: %v", out.ID, err)
		}
	})
	return out.ID
}

func createBudgetLine(c *apiClient, periodID, categoryID int64) *http.Response {
	return c.do(http.MethodPost, periodPath(periodID, "/budget-lines"), map[string]any{
		"categoryId": categoryID, "amountCents": 0, "sortOrder": 0,
	})
}

func wantStatus(t *testing.T, c *apiClient, resp *http.Response, what string, status int, code string) {
	t.Helper()
	if resp.StatusCode != status {
		t.Errorf("%s: want %d, got %d", what, status, resp.StatusCode)
		resp.Body.Close()
		return
	}
	if code == "" {
		resp.Body.Close()
		return
	}
	if got := errorCode(t, c, resp); got != code {
		t.Errorf("%s: want error code %q, got %q", what, code, got)
	}
}

func countRows(t *testing.T, pool *pgxpool.Pool, query string, args ...any) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatalf("count: %v", err)
	}
	return n
}

// month counts every child transaction twice.
func TestParentLineRefusedWhileChildHasLine(t *testing.T) {
	srv, pool := newIntegrationServer(t)
	c := newAPIClient(t, srv)
	ctx := context.Background()
	const year = 2028
	wipeTestYear(t, pool, year)

	parentID := createTestCategory(t, c, pool, "ZTest Guard Parent 2028", true)
	childID := createTestCategory(t, c, pool, "ZTest Guard Child 2028", true)
	marchID := createTestPeriod(t, c, year, 3)

	wantStatus(t, c, createBudgetLine(c, marchID, childID), "child line while top-level", http.StatusCreated, "")
	// Nesting is allowed here: only the child has a line in March.
	if _, err := pool.Exec(ctx, `UPDATE categories SET parent_id=$2 WHERE id=$1`, childID, parentID); err != nil {
		t.Fatalf("nest child: %v", err)
	}
	wantStatus(t, c, createBudgetLine(c, marchID, parentID), "parent line next to child line", http.StatusConflict, "in_use")

	// A month that already holds both lines must not hand both to the next one.
	if _, err := pool.Exec(ctx,
		`INSERT INTO budget_lines (period_id,category_id,amount_cents,tracks_transactions,sort_order) VALUES ($1,$2,0,true,1)`,
		marchID, parentID); err != nil {
		t.Fatalf("insert parent line: %v", err)
	}
	resp := c.do(http.MethodPost, "/api/periods", map[string]any{"year": year, "month": 4, "copyFromPeriodId": marchID})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create April: want 201, got %d", resp.StatusCode)
	}
	var april struct {
		ID int64 `json:"id"`
	}
	c.decode(resp, &april)
	if n := countRows(t, pool, `SELECT count(*) FROM budget_lines WHERE period_id=$1 AND category_id=$2`, april.ID, parentID); n != 1 {
		t.Errorf("April parent lines: want 1, got %d", n)
	}
	if n := countRows(t, pool, `SELECT count(*) FROM budget_lines WHERE period_id=$1 AND category_id=$2`, april.ID, childID); n != 0 {
		t.Errorf("April child lines: want 0 (rolls up into the parent), got %d", n)
	}
}

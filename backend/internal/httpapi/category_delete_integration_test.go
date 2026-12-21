//go:build integration

package httpapi_test

import (
	"context"
	"net/http"
	"strconv"
	"testing"
)

// A category that was never used can be deleted; one with history, children
// or a savings role cannot.
func TestDeleteCategory(t *testing.T) {
	srv, pool := newIntegrationServer(t)
	c := newAPIClient(t, srv)
	ctx := context.Background()
	wipeTestYear(t, pool, 2021)

	del := func(id int64) *http.Response {
		return c.do(http.MethodDelete, "/api/categories/"+strconv.FormatInt(id, 10), nil)
	}
	exists := func(id int64) bool {
		return countRows(t, pool, `SELECT count(*) FROM categories WHERE id=$1`, id) == 1
	}

	// Unused, with a description preset: goes, and takes the preset along.
	unused := createTestCategory(t, c, pool, "ZTest Delete Unused 2021", true)
	if _, err := pool.Exec(ctx, `INSERT INTO category_description_presets (category_id, description, sort_order) VALUES ($1, 'ZTest preset', 0)`, unused); err != nil {
		t.Fatalf("insert preset: %v", err)
	}
	wantStatus(t, c, del(unused), "delete unused", http.StatusNoContent, "")
	if exists(unused) {
		t.Errorf("unused category is still there")
	}
	if n := countRows(t, pool, `SELECT count(*) FROM audit_log WHERE action='category.delete' AND entity_id=$1`, unused); n != 1 {
		t.Errorf("category.delete audit rows: want 1, got %d", n)
	}
	t.Cleanup(func() { pool.Exec(ctx, `DELETE FROM audit_log WHERE entity_type='category' AND entity_id=$1`, unused) })
	wantStatus(t, c, del(unused), "delete again", http.StatusNotFound, "not_found")

	// With a budget line in a month.
	used := createTestCategory(t, c, pool, "ZTest Delete Used 2021", false)
	periodID := createTestPeriod(t, c, 2021, 1)
	if resp := createBudgetLine(c, periodID, used); resp.StatusCode != http.StatusCreated {
		t.Fatalf("create budget line: want 201, got %d", resp.StatusCode)
	} else {
		resp.Body.Close()
	}
	wantStatus(t, c, del(used), "delete with a budget line", http.StatusConflict, "in_use")

	// With a subcategory.
	parent := createTestCategory(t, c, pool, "ZTest Delete Parent 2021", false)
	var child int64
	if err := pool.QueryRow(ctx, `INSERT INTO categories (name, sort_order, parent_id) VALUES ('ZTest Delete Child 2021', 901, $1) RETURNING id`, parent).Scan(&child); err != nil {
		t.Fatalf("insert child: %v", err)
	}
	t.Cleanup(func() { pool.Exec(ctx, `DELETE FROM categories WHERE id=$1`, child) })
	wantStatus(t, c, del(parent), "delete with a subcategory", http.StatusConflict, "in_use")
	wantStatus(t, c, del(child), "delete the subcategory", http.StatusNoContent, "")
	wantStatus(t, c, del(parent), "delete the parent afterwards", http.StatusNoContent, "")

	// With a savings role, which no foreign key would catch.
	savings := createTestCategory(t, c, pool, "ZTest Delete Savings 2021", true)
	potID := createTestPot(t, pool, "ZTest Delete Category Pot 2021", "normal", 940)
	if _, err := pool.Exec(ctx, `UPDATE categories SET savings_pot_id=$2 WHERE id=$1`, savings, potID); err != nil {
		t.Fatalf("set savings role: %v", err)
	}
	wantStatus(t, c, del(savings), "delete with a savings role", http.StatusConflict, "in_use")

	for _, id := range []int64{used, savings} {
		if !exists(id) {
			t.Errorf("category %d was deleted although the delete was refused", id)
		}
	}
}

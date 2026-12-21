//go:build integration

package httpapi_test

import (
	"context"
	"net/http"
	"strconv"
	"testing"
)

// Kids used to exist only as rows seeded by a migration. They are master data
// like pots: created, renamed and archived through the API.
func TestKidManagement(t *testing.T) {
	srv, pool := newIntegrationServer(t)
	c := newAPIClient(t, srv)
	ctx := context.Background()

	const first, second, renamed = "ZTest Kid Mgmt A", "ZTest Kid Mgmt B", "ZTest Kid Mgmt C"
	cleanup := func() {
		pool.Exec(ctx, `DELETE FROM audit_log WHERE entity_type='kid' AND entity_id IN (SELECT id FROM kids WHERE name LIKE 'ZTest Kid Mgmt %')`)
		pool.Exec(ctx, `DELETE FROM kid_savings_ledger WHERE kid_id IN (SELECT id FROM kids WHERE name LIKE 'ZTest Kid Mgmt %')`)
		pool.Exec(ctx, `DELETE FROM kids WHERE name LIKE 'ZTest Kid Mgmt %'`)
	}
	cleanup()
	t.Cleanup(cleanup)

	create := func(name string) *http.Response {
		return c.do(http.MethodPost, "/api/kids", map[string]any{"name": name, "sortOrder": 990})
	}
	kidPath := func(id int64, suffix string) string { return "/api/kids/" + strconv.FormatInt(id, 10) + suffix }
	listed := func(query string) map[int64]bool {
		t.Helper()
		resp := c.do(http.MethodGet, "/api/kids"+query, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("list kids%s: want 200, got %d", query, resp.StatusCode)
		}
		var rows []struct {
			ID int64 `json:"id"`
		}
		c.decode(resp, &rows)
		out := map[int64]bool{}
		for _, r := range rows {
			out[r.ID] = true
		}
		return out
	}

	resp := create("  " + first + "  ")
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create kid: want 201, got %d", resp.StatusCode)
	}
	var kid struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	}
	c.decode(resp, &kid)
	if kid.Name != first {
		t.Errorf("created name: want %q (trimmed), got %q", first, kid.Name)
	}
	if n := countRows(t, pool, `SELECT count(*) FROM audit_log WHERE action='kid.create' AND entity_type='kid' AND entity_id=$1`, kid.ID); n != 1 {
		t.Errorf("kid.create audit rows: want 1, got %d", n)
	}

	wantStatus(t, c, create(""), "create without a name", http.StatusBadRequest, "bad_request")
	// Case-insensitive: the importer and the integrations API find a kid by name.
	wantStatus(t, c, create("ztest kid mgmt a"), "create with a taken name", http.StatusConflict, "name_taken")

	resp = create(second)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create second kid: want 201, got %d", resp.StatusCode)
	}
	var other struct {
		ID int64 `json:"id"`
	}
	c.decode(resp, &other)

	wantStatus(t, c, c.do(http.MethodPut, kidPath(other.ID, ""), map[string]any{"name": first, "sortOrder": 991}),
		"rename to a taken name", http.StatusConflict, "name_taken")
	wantStatus(t, c, c.do(http.MethodPut, kidPath(other.ID, ""), map[string]any{"name": renamed, "sortOrder": 991}),
		"rename", http.StatusNoContent, "")
	// Saving a kid under its own name is not a clash with itself.
	wantStatus(t, c, c.do(http.MethodPut, kidPath(other.ID, ""), map[string]any{"name": renamed, "sortOrder": 992}),
		"save unchanged name", http.StatusNoContent, "")
	wantStatus(t, c, c.do(http.MethodPut, kidPath(999999999, ""), map[string]any{"name": "ZTest Kid Mgmt Z", "sortOrder": 0}),
		"rename unknown kid", http.StatusNotFound, "not_found")

	// Money on one sub-account blocks the archive, even when the two net to zero.
	for _, row := range []struct {
		owner string
		cents int64
	}{{"ours", 500}, {"theirs", -500}} {
		if _, err := pool.Exec(ctx,
			`INSERT INTO kid_savings_ledger (kid_id,owner,entry_type,amount_cents,description,entry_date) VALUES ($1,$2,'adjustment',$3,'ZTest','2101-03-01')`,
			kid.ID, row.owner, row.cents); err != nil {
			t.Fatalf("insert ledger row: %v", err)
		}
	}
	wantStatus(t, c, c.do(http.MethodPost, kidPath(kid.ID, "/archive"), nil), "archive with a balance", http.StatusConflict, "kid_not_empty")
	if n := countRows(t, pool, `SELECT count(*) FROM kids WHERE id=$1 AND archived_at IS NULL`, kid.ID); n != 1 {
		t.Errorf("a refused archive must leave the kid active")
	}

	if _, err := pool.Exec(ctx, `DELETE FROM kid_savings_ledger WHERE kid_id=$1`, kid.ID); err != nil {
		t.Fatalf("clear ledger: %v", err)
	}
	wantStatus(t, c, c.do(http.MethodPost, kidPath(kid.ID, "/archive"), nil), "archive", http.StatusNoContent, "")
	if listed("")[kid.ID] {
		t.Errorf("an archived kid must not be in the default list")
	}
	if !listed("?includeArchived=true")[kid.ID] {
		t.Errorf("an archived kid must be in the includeArchived list")
	}

	// The archived kid's name is free again; bringing the kid back would then
	// make two active kids with one name.
	wantStatus(t, c, c.do(http.MethodPut, kidPath(other.ID, ""), map[string]any{"name": first, "sortOrder": 992}),
		"reuse an archived kid's name", http.StatusNoContent, "")
	wantStatus(t, c, c.do(http.MethodPost, kidPath(kid.ID, "/archive"), nil), "unarchive into a taken name", http.StatusConflict, "name_taken")
	wantStatus(t, c, c.do(http.MethodPut, kidPath(other.ID, ""), map[string]any{"name": renamed, "sortOrder": 992}),
		"rename back", http.StatusNoContent, "")
	wantStatus(t, c, c.do(http.MethodPost, kidPath(kid.ID, "/archive"), nil), "unarchive", http.StatusNoContent, "")
	if !listed("")[kid.ID] {
		t.Errorf("an unarchived kid must be back in the default list")
	}
}

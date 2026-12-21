package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/wouterdamman/home-finance/internal/ledger"
)

const (
	pgCheckViolation    = "23514"
	pgNumericOutOfRange = "22003"
)

// maxReorderIDs bounds a drag-and-drop reorder payload. The UI can only ever
// send as many ids as there are categories; anything beyond this is a client
// bug or an attempt to make the server chew through an arbitrarily long array.
const maxReorderIDs = 1000

// maxNameLen caps a masterdata name. The columns are unbounded TEXT and the
// names are rendered in every list, table and select on the site.
const maxNameLen = 200

// mapDBError translates a Postgres error into the closest matching HTTP
// response. Handlers used to map *any* query failure to 409 with the raw
// driver text, which turned a CHECK violation into a "conflict", a pool
// outage into a "conflict", and leaked table, constraint and column names
// plus the conflicting value to the caller.
func mapDBError(w http.ResponseWriter, op string, err error) {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case pgUniqueViolation:
			Error(w, http.StatusConflict, "conflict", "a record with these values already exists")
			return
		case pgForeignKeyViolation:
			Error(w, http.StatusNotFound, "not_found", "referenced record not found")
			return
		case pgCheckViolation, pgNumericOutOfRange:
			Error(w, http.StatusBadRequest, "bad_request", "one of the submitted values is not allowed")
			return
		}
	}
	dbError(w, op, err)
}

// requireName trims a submitted name and rejects it when nothing is left —
// the columns are TEXT NOT NULL, which accepts an empty string just fine,
// and the inline-edit UI can submit one.
func requireName(w http.ResponseWriter, name string) (string, bool) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		Error(w, http.StatusBadRequest, "bad_request", "name is required")
		return "", false
	}
	if len(trimmed) > maxNameLen {
		Error(w, http.StatusBadRequest, "bad_request", fmt.Sprintf("name must be at most %d characters", maxNameLen))
		return "", false
	}
	return trimmed, true
}

// entryYear resolves the calendar year a ledger entry falls in. A missing
// date means the database defaults the column to CURRENT_DATE, so today's
// year is what the locked-year check has to be applied to.
func entryYear(date *string) (int, bool) {
	if date == nil || *date == "" {
		return time.Now().Year(), true
	}
	t, err := time.Parse("2006-01-02", *date)
	if err != nil {
		return 0, false
	}
	return t.Year(), true
}

// ── Categories ───────────────────────────────────────────────────

func (s *Server) handleListCategories(w http.ResponseWriter, r *http.Request) {
	type row struct {
		ID                 int64   `json:"id"`
		Name               string  `json:"name"`
		DefaultAmountCents int64   `json:"defaultAmountCents"`
		IsItemized         bool    `json:"isItemized"`
		IncludeInTemplate  bool    `json:"includeInTemplate"`
		SortOrder          int     `json:"sortOrder"`
		ArchivedAt         *string `json:"archivedAt,omitempty"`
		ParentID           *int64  `json:"parentId,omitempty"`
		AutofillActual     bool    `json:"autofillActual"`
		SavingsPotID       *int64  `json:"savingsPotId"`
		IsSavingsDeposit   bool    `json:"isSavingsDeposit"`
		IsExternalSavings  bool    `json:"isExternalSavings"`
	}
	rows, err := s.pool.Query(r.Context(), `SELECT id,name,default_amount_cents,is_itemized,include_in_template,sort_order,archived_at,parent_id,autofill_actual,savings_pot_id,is_savings_deposit,is_external_savings FROM categories ORDER BY sort_order,id`)
	if err != nil {
		dbError(w, "listCategories", err)
		return
	}
	defer rows.Close()
	out := make([]row, 0)
	for rows.Next() {
		var ro row
		var aa *time.Time
		if err := rows.Scan(&ro.ID, &ro.Name, &ro.DefaultAmountCents, &ro.IsItemized, &ro.IncludeInTemplate, &ro.SortOrder, &aa, &ro.ParentID, &ro.AutofillActual, &ro.SavingsPotID, &ro.IsSavingsDeposit, &ro.IsExternalSavings); err != nil {
			dbError(w, "listCategories.scan", err)
			return
		}
		if aa != nil {
			ts := aa.Format(time.RFC3339)
			ro.ArchivedAt = &ts
		}
		out = append(out, ro)
	}
	if err := rows.Err(); err != nil {
		dbError(w, "listCategories", err)
		return
	}
	JSON(w, http.StatusOK, out)
}

// validateCategoryParent enforces a 2-level-max category hierarchy at the
// Go level (matching this repo's convention of no DB triggers/CHECKs for
// cross-row invariants): a category can't be its own parent, can't be
// parented under a category that is itself a child, and a category that
// already has children can't be turned into a child. selfID is nil when
// validating a brand-new category (which by construction has no children
// and no budget lines yet, so only the self-parent and parent-has-parent
// checks apply). It writes its own error response and reports whether the
// caller may proceed.
func (s *Server) validateCategoryParent(ctx context.Context, w http.ResponseWriter, selfID *int64, parentID *int64) bool {
	if parentID == nil {
		return true
	}
	if selfID != nil && *parentID == *selfID {
		Error(w, http.StatusBadRequest, "bad_request", "a category cannot be its own parent")
		return false
	}
	var parentHasParent bool
	if err := s.pool.QueryRow(ctx, `SELECT parent_id IS NOT NULL FROM categories WHERE id=$1`, *parentID).Scan(&parentHasParent); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			Error(w, http.StatusBadRequest, "bad_request", "parent category not found")
			return false
		}
		dbError(w, "validateCategoryParent.parent", err)
		return false
	}
	if parentHasParent {
		Error(w, http.StatusBadRequest, "bad_request", "parent category is itself a child; only 2 levels are supported")
		return false
	}
	if selfID == nil {
		return true
	}

	var currentParent *int64
	var hasChildren bool
	if err := s.pool.QueryRow(ctx,
		`SELECT parent_id, EXISTS(SELECT 1 FROM categories c WHERE c.parent_id=$1) FROM categories WHERE id=$1`,
		*selfID).Scan(&currentParent, &hasChildren); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			Error(w, http.StatusNotFound, "not_found", "category not found")
			return false
		}
		dbError(w, "validateCategoryParent.self", err)
		return false
	}
	if hasChildren {
		Error(w, http.StatusBadRequest, "bad_request", "category already has children and cannot become a child itself")
		return false
	}
	if currentParent != nil && *currentParent == *parentID {
		// Unchanged parent: an ordinary rename must not be blocked by a
		// coexistence problem that already exists in the stored data.
		return true
	}
	return s.checkNoCoexistingBudgetLines(ctx, w, *selfID, *parentID)
}

// checkNoCoexistingBudgetLines rejects a re-parent that would double-count
// spending. A parent's budget line sums its children's transactions through
// category_rollup, so if the category being demoted to a child already owns
// a budget line in a period where the new parent also has one, that period's
// expenses would be counted twice — inflating the total, deflating the
// surplus and corrupting the pot allocation at close.
func (s *Server) checkNoCoexistingBudgetLines(ctx context.Context, w http.ResponseWriter, selfID, parentID int64) bool {
	rows, err := s.pool.Query(ctx, `
		SELECT p.year, p.month
		FROM budget_lines child
		JOIN budget_lines parent ON parent.period_id = child.period_id AND parent.category_id = $2
		JOIN periods p ON p.id = child.period_id
		WHERE child.category_id = $1
		ORDER BY p.year, p.month`, selfID, parentID)
	if err != nil {
		dbError(w, "checkNoCoexistingBudgetLines", err)
		return false
	}
	defer rows.Close()
	var periods []string
	for rows.Next() {
		var year, month int
		if err := rows.Scan(&year, &month); err != nil {
			dbError(w, "checkNoCoexistingBudgetLines.scan", err)
			return false
		}
		periods = append(periods, fmt.Sprintf("%04d-%02d", year, month))
	}
	if err := rows.Err(); err != nil {
		dbError(w, "checkNoCoexistingBudgetLines", err)
		return false
	}
	if len(periods) > 0 {
		Error(w, http.StatusConflict, "in_use",
			"this category and its new parent both have a budget line in "+strings.Join(periods, ", ")+
				"; remove one of the two lines in those months before nesting it")
		return false
	}
	return true
}

// validateSavingsPot checks a category's savings pot: only itemized categories
// can route their transactions into a pot, and the pot must take deposits.
// It writes its own error response and reports whether the caller may proceed.
func (s *Server) validateSavingsPot(ctx context.Context, w http.ResponseWriter, isItemized bool, potID *int64, unchanged bool) bool {
	if potID == nil {
		return true
	}
	if !isItemized {
		Error(w, http.StatusBadRequest, "bad_request", "a savings pot can only be set on an itemized category")
		return false
	}
	// A pot the category already points at is kept as stored. It may have been
	// archived since, which must not block an unrelated edit such as a rename.
	if unchanged {
		return true
	}
	if err := ledger.ValidateDestination(ctx, s.pool, &ledger.Destination{PotID: potID}); err != nil {
		if ledger.IsDestinationError(err) {
			Error(w, http.StatusBadRequest, "invalid_savings_pot", err.Error())
			return false
		}
		dbError(w, "validateSavingsPot", err)
		return false
	}
	return true
}

// samePtr reports whether two optional values are both unset or both set to the same value.
func samePtr[T comparable](a, b *T) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func (s *Server) handleCreateCategory(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name               string `json:"name"`
		DefaultAmountCents int64  `json:"defaultAmountCents"`
		IsItemized         bool   `json:"isItemized"`
		IncludeInTemplate  bool   `json:"includeInTemplate"`
		SortOrder          int    `json:"sortOrder"`
		ParentID           *int64 `json:"parentId"`
		AutofillActual     bool   `json:"autofillActual"`
		SavingsPotID       *int64 `json:"savingsPotId"`
	}
	body.IncludeInTemplate = true
	if err := DecodeJSON(r, &body); err != nil {
		badRequest(w, err)
		return
	}
	name, ok := requireName(w, body.Name)
	if !ok {
		return
	}
	if !s.validateSavingsPot(r.Context(), w, body.IsItemized, body.SavingsPotID, false) {
		return
	}
	// default_amount_cents is copied verbatim into budget_lines.amount_cents
	// by copyPeriodTemplate, so a negative value here silently inflates the
	// surplus of every period templated afterwards.
	if err := validateAmountCents(body.DefaultAmountCents); err != nil {
		Error(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if !s.validateCategoryParent(r.Context(), w, nil, body.ParentID) {
		return
	}
	var id int64
	if err := s.pool.QueryRow(r.Context(),
		`INSERT INTO categories (name,default_amount_cents,is_itemized,include_in_template,sort_order,parent_id,autofill_actual,savings_pot_id) VALUES ($1,$2,$3,$4,$5,$6,$7,$8) RETURNING id`,
		name, body.DefaultAmountCents, body.IsItemized, body.IncludeInTemplate, body.SortOrder, body.ParentID, body.AutofillActual, body.SavingsPotID).Scan(&id); err != nil {
		mapDBError(w, "createCategory", err)
		return
	}
	s.auditLog(r.Context(), "category.create", "category", id, map[string]any{"name": name, "defaultAmountCents": body.DefaultAmountCents, "isItemized": body.IsItemized, "includeInTemplate": body.IncludeInTemplate, "parentId": body.ParentID})
	JSON(w, http.StatusCreated, map[string]any{"id": id, "name": name, "defaultAmountCents": body.DefaultAmountCents, "isItemized": body.IsItemized, "includeInTemplate": body.IncludeInTemplate, "sortOrder": body.SortOrder, "parentId": body.ParentID, "autofillActual": body.AutofillActual, "savingsPotId": body.SavingsPotID})
}

func (s *Server) handleUpdateCategory(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt64(r, "id")
	if !ok {
		Error(w, http.StatusBadRequest, "bad_request", "invalid id")
		return
	}
	var body struct {
		Name               string `json:"name"`
		DefaultAmountCents int64  `json:"defaultAmountCents"`
		IsItemized         bool   `json:"isItemized"`
		IncludeInTemplate  bool   `json:"includeInTemplate"`
		ParentID           *int64 `json:"parentId"`
		AutofillActual     bool   `json:"autofillActual"`
		SavingsPotID       *int64 `json:"savingsPotId"`
	}
	body.IncludeInTemplate = true
	if err := DecodeJSON(r, &body); err != nil {
		badRequest(w, err)
		return
	}
	name, ok := requireName(w, body.Name)
	if !ok {
		return
	}
	if err := validateAmountCents(body.DefaultAmountCents); err != nil {
		Error(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if !s.validateCategoryParent(r.Context(), w, &id, body.ParentID) {
		return
	}
	var storedPotID *int64
	if err := s.pool.QueryRow(r.Context(), `SELECT savings_pot_id FROM categories WHERE id=$1`, id).Scan(&storedPotID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			Error(w, http.StatusNotFound, "not_found", "category not found")
			return
		}
		dbError(w, "updateCategory lookup", err)
		return
	}
	if !s.validateSavingsPot(r.Context(), w, body.IsItemized, body.SavingsPotID, samePtr(storedPotID, body.SavingsPotID)) {
		return
	}
	tag, err := s.pool.Exec(r.Context(), `UPDATE categories SET name=$2,default_amount_cents=$3,is_itemized=$4,include_in_template=$5,parent_id=$6,autofill_actual=$7,savings_pot_id=$8 WHERE id=$1`, id, name, body.DefaultAmountCents, body.IsItemized, body.IncludeInTemplate, body.ParentID, body.AutofillActual, body.SavingsPotID)
	if err != nil {
		mapDBError(w, "updateCategory", err)
		return
	}
	if tag.RowsAffected() == 0 {
		Error(w, http.StatusNotFound, "not_found", "category not found")
		return
	}
	s.auditLog(r.Context(), "category.update", "category", id, map[string]any{"name": name, "defaultAmountCents": body.DefaultAmountCents, "isItemized": body.IsItemized, "parentId": body.ParentID, "savingsPotId": body.SavingsPotID})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleReorderCategories(w http.ResponseWriter, r *http.Request) {
	var body struct {
		IDs []int64 `json:"ids"`
	}
	if err := DecodeJSON(r, &body); err != nil {
		badRequest(w, err)
		return
	}
	if len(body.IDs) > maxReorderIDs {
		Error(w, http.StatusBadRequest, "bad_request", fmt.Sprintf("at most %d ids may be reordered at once", maxReorderIDs))
		return
	}
	// One statement instead of a round trip per category: WITH ORDINALITY
	// turns the submitted array into (id, position) pairs the UPDATE joins on.
	if _, err := s.pool.Exec(r.Context(), `
		UPDATE categories c SET sort_order = o.ord - 1
		FROM unnest($1::bigint[]) WITH ORDINALITY AS o(id, ord)
		WHERE c.id = o.id`, body.IDs); err != nil {
		dbError(w, "reorderCategories", err)
		return
	}
	s.auditLog(r.Context(), "category.reorder", "category", 0, map[string]any{"ids": body.IDs})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleArchiveCategory(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt64(r, "id")
	if !ok {
		Error(w, http.StatusBadRequest, "bad_request", "invalid id")
		return
	}
	var archivedAt *time.Time
	if err := s.pool.QueryRow(r.Context(), `UPDATE categories SET archived_at=CASE WHEN archived_at IS NULL THEN now() ELSE NULL END WHERE id=$1 RETURNING archived_at`, id).Scan(&archivedAt); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			Error(w, http.StatusNotFound, "not_found", "category not found")
			return
		}
		dbError(w, "archiveCategory", err)
		return
	}
	s.auditLog(r.Context(), archiveAction("category", archivedAt), "category", id, nil)
	w.WriteHeader(http.StatusNoContent)
}

// archiveAction names the audit action for a toggle-style archive endpoint —
// these routes archive or unarchive depending on the row's current state, and
// the trail has to say which one actually happened.
func archiveAction(entity string, archivedAt *time.Time) string {
	if archivedAt == nil {
		return entity + ".unarchive"
	}
	return entity + ".archive"
}

// ── Income sources ────────────────────────────────────────────────

func (s *Server) handleListIncomeSources(w http.ResponseWriter, r *http.Request) {
	type row struct {
		ID                 int64   `json:"id"`
		Name               string  `json:"name"`
		DefaultAmountCents int64   `json:"defaultAmountCents"`
		IsItemized         bool    `json:"isItemized"`
		IncludeInTemplate  bool    `json:"includeInTemplate"`
		SortOrder          int     `json:"sortOrder"`
		ArchivedAt         *string `json:"archivedAt,omitempty"`
		AutofillActual     bool    `json:"autofillActual"`
	}
	rows, err := s.pool.Query(r.Context(), `SELECT id,name,default_amount_cents,is_itemized,include_in_template,sort_order,archived_at,autofill_actual FROM income_sources ORDER BY sort_order,id`)
	if err != nil {
		dbError(w, "listIncomeSources", err)
		return
	}
	defer rows.Close()
	out := make([]row, 0)
	for rows.Next() {
		var ro row
		var aa *time.Time
		if err := rows.Scan(&ro.ID, &ro.Name, &ro.DefaultAmountCents, &ro.IsItemized, &ro.IncludeInTemplate, &ro.SortOrder, &aa, &ro.AutofillActual); err != nil {
			dbError(w, "listIncomeSources.scan", err)
			return
		}
		if aa != nil {
			ts := aa.Format(time.RFC3339)
			ro.ArchivedAt = &ts
		}
		out = append(out, ro)
	}
	if err := rows.Err(); err != nil {
		dbError(w, "listIncomeSources", err)
		return
	}
	JSON(w, http.StatusOK, out)
}

func (s *Server) handleCreateIncomeSource(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name               string `json:"name"`
		DefaultAmountCents int64  `json:"defaultAmountCents"`
		IsItemized         bool   `json:"isItemized"`
		IncludeInTemplate  bool   `json:"includeInTemplate"`
		SortOrder          int    `json:"sortOrder"`
		AutofillActual     bool   `json:"autofillActual"`
	}
	body.IncludeInTemplate = true
	if err := DecodeJSON(r, &body); err != nil {
		badRequest(w, err)
		return
	}
	name, ok := requireName(w, body.Name)
	if !ok {
		return
	}
	if err := validateAmountCents(body.DefaultAmountCents); err != nil {
		Error(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	var id int64
	if err := s.pool.QueryRow(r.Context(),
		`INSERT INTO income_sources (name,default_amount_cents,is_itemized,include_in_template,sort_order,autofill_actual) VALUES ($1,$2,$3,$4,$5,$6) RETURNING id`,
		name, body.DefaultAmountCents, body.IsItemized, body.IncludeInTemplate, body.SortOrder, body.AutofillActual).Scan(&id); err != nil {
		mapDBError(w, "createIncomeSource", err)
		return
	}
	s.auditLog(r.Context(), "income_source.create", "income_source", id, map[string]any{"name": name, "defaultAmountCents": body.DefaultAmountCents, "isItemized": body.IsItemized, "includeInTemplate": body.IncludeInTemplate})
	JSON(w, http.StatusCreated, map[string]any{"id": id, "name": name, "defaultAmountCents": body.DefaultAmountCents, "isItemized": body.IsItemized, "includeInTemplate": body.IncludeInTemplate, "sortOrder": body.SortOrder, "autofillActual": body.AutofillActual})
}

func (s *Server) handleUpdateIncomeSource(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt64(r, "id")
	if !ok {
		Error(w, http.StatusBadRequest, "bad_request", "invalid id")
		return
	}
	var body struct {
		Name               string `json:"name"`
		DefaultAmountCents int64  `json:"defaultAmountCents"`
		IsItemized         bool   `json:"isItemized"`
		IncludeInTemplate  bool   `json:"includeInTemplate"`
		SortOrder          int    `json:"sortOrder"`
		AutofillActual     bool   `json:"autofillActual"`
	}
	body.IncludeInTemplate = true
	if err := DecodeJSON(r, &body); err != nil {
		badRequest(w, err)
		return
	}
	name, ok := requireName(w, body.Name)
	if !ok {
		return
	}
	if err := validateAmountCents(body.DefaultAmountCents); err != nil {
		Error(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	tag, err := s.pool.Exec(r.Context(), `UPDATE income_sources SET name=$2,default_amount_cents=$3,is_itemized=$4,include_in_template=$5,sort_order=$6,autofill_actual=$7 WHERE id=$1`, id, name, body.DefaultAmountCents, body.IsItemized, body.IncludeInTemplate, body.SortOrder, body.AutofillActual)
	if err != nil {
		mapDBError(w, "updateIncomeSource", err)
		return
	}
	if tag.RowsAffected() == 0 {
		Error(w, http.StatusNotFound, "not_found", "income source not found")
		return
	}
	s.auditLog(r.Context(), "income_source.update", "income_source", id, map[string]any{"name": name, "defaultAmountCents": body.DefaultAmountCents, "isItemized": body.IsItemized})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleArchiveIncomeSource(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt64(r, "id")
	if !ok {
		Error(w, http.StatusBadRequest, "bad_request", "invalid id")
		return
	}
	var archivedAt *time.Time
	if err := s.pool.QueryRow(r.Context(), `UPDATE income_sources SET archived_at=CASE WHEN archived_at IS NULL THEN now() ELSE NULL END WHERE id=$1 RETURNING archived_at`, id).Scan(&archivedAt); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			Error(w, http.StatusNotFound, "not_found", "income source not found")
			return
		}
		dbError(w, "archiveIncomeSource", err)
		return
	}
	s.auditLog(r.Context(), archiveAction("income_source", archivedAt), "income_source", id, nil)
	w.WriteHeader(http.StatusNoContent)
}

// handleDeleteCategory removes a category that was never used: a typo, or one
// made by mistake. Anything with history is archived instead, so its lines
// and transactions keep a name.
func (s *Server) handleDeleteCategory(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt64(r, "id")
	if !ok {
		Error(w, http.StatusBadRequest, "bad_request", "invalid id")
		return
	}
	ctx := r.Context()
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		dbError(w, "deleteCategory.begin", err)
		return
	}
	defer tx.Rollback(ctx)

	// The savings role is configuration (Settings › Savings), not use that a
	// foreign key would catch: deleting the category that savings deposits
	// are booked under would quietly switch that feature off.
	var name string
	var savingsRole bool
	err = tx.QueryRow(ctx,
		`SELECT name, is_savings_deposit OR is_external_savings OR savings_pot_id IS NOT NULL FROM categories WHERE id=$1 FOR UPDATE`,
		id).Scan(&name, &savingsRole)
	if errors.Is(err, pgx.ErrNoRows) {
		Error(w, http.StatusNotFound, "not_found", "category not found")
		return
	}
	if err != nil {
		dbError(w, "deleteCategory.lookup", err)
		return
	}
	if savingsRole {
		Error(w, http.StatusConflict, "in_use", "this category has a savings role under Settings › Savings; remove that first, or archive it instead")
		return
	}
	// Budget lines, transactions and subcategories refer to it by foreign
	// key; its description presets go with it.
	if _, err := tx.Exec(ctx, `DELETE FROM categories WHERE id=$1`, id); err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == pgForeignKeyViolation {
			Error(w, http.StatusConflict, "in_use", "this category has budget lines, transactions or subcategories and cannot be deleted; archive it instead")
			return
		}
		dbError(w, "deleteCategory", err)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		dbError(w, "deleteCategory.commit", err)
		return
	}
	s.auditLog(ctx, "category.delete", "category", id, map[string]any{"name": name})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleDeleteIncomeSource(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt64(r, "id")
	if !ok {
		Error(w, http.StatusBadRequest, "bad_request", "invalid id")
		return
	}
	tag, err := s.pool.Exec(r.Context(), `DELETE FROM income_sources WHERE id=$1`, id)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == pgForeignKeyViolation {
			Error(w, http.StatusConflict, "in_use", "income source has entries or transactions and cannot be deleted; archive it instead")
			return
		}
		dbError(w, "deleteIncomeSource", err)
		return
	}
	if tag.RowsAffected() == 0 {
		Error(w, http.StatusNotFound, "not_found", "income source not found")
		return
	}
	s.auditLog(r.Context(), "income_source.delete", "income_source", id, nil)
	w.WriteHeader(http.StatusNoContent)
}

// ── Pots ─────────────────────────────────────────────────────────

func (s *Server) handleListPots(w http.ResponseWriter, r *http.Request) {
	type row struct {
		ID          int64   `json:"id"`
		Name        string  `json:"name"`
		Kind        string  `json:"kind"`
		SortOrder   int     `json:"sortOrder"`
		TargetCents *int64  `json:"targetCents,omitempty"`
		TargetDate  *string `json:"targetDate,omitempty"`
		ArchivedAt  *string `json:"archivedAt,omitempty"`
	}
	rows, err := s.pool.Query(r.Context(), `SELECT id,name,kind,sort_order,target_cents,target_date,archived_at FROM pots ORDER BY sort_order,id`)
	if err != nil {
		dbError(w, "listPots", err)
		return
	}
	defer rows.Close()
	out := make([]row, 0)
	for rows.Next() {
		var ro row
		var aa, td *time.Time
		if err := rows.Scan(&ro.ID, &ro.Name, &ro.Kind, &ro.SortOrder, &ro.TargetCents, &td, &aa); err != nil {
			dbError(w, "listPots.scan", err)
			return
		}
		if aa != nil {
			ts := aa.Format(time.RFC3339)
			ro.ArchivedAt = &ts
		}
		if td != nil {
			ds := td.Format("2006-01-02")
			ro.TargetDate = &ds
		}
		out = append(out, ro)
	}
	if err := rows.Err(); err != nil {
		dbError(w, "listPots", err)
		return
	}
	JSON(w, http.StatusOK, out)
}

func (s *Server) handleGetPotBalances(w http.ResponseWriter, r *http.Request) {
	type row struct {
		PotID        int64   `json:"potId"`
		Name         string  `json:"name"`
		Kind         string  `json:"kind"`
		BalanceCents int64   `json:"balanceCents"`
		TargetCents  *int64  `json:"targetCents,omitempty"`
		TargetDate   *string `json:"targetDate,omitempty"`
	}
	rows, err := s.pool.Query(r.Context(), `
		SELECT p.id, p.name, p.kind, COALESCE(SUM(pl.amount_cents),0), p.target_cents, p.target_date
		FROM pots p LEFT JOIN pot_ledger pl ON pl.pot_id=p.id
		WHERE p.archived_at IS NULL
		GROUP BY p.id,p.name,p.kind,p.sort_order,p.target_cents,p.target_date
		ORDER BY p.sort_order,p.id`)
	if err != nil {
		dbError(w, "getPotBalances", err)
		return
	}
	defer rows.Close()
	out := make([]row, 0)
	for rows.Next() {
		var ro row
		var td *time.Time
		if err := rows.Scan(&ro.PotID, &ro.Name, &ro.Kind, &ro.BalanceCents, &ro.TargetCents, &td); err != nil {
			dbError(w, "getPotBalances.scan", err)
			return
		}
		if td != nil {
			ds := td.Format("2006-01-02")
			ro.TargetDate = &ds
		}
		out = append(out, ro)
	}
	if err := rows.Err(); err != nil {
		dbError(w, "getPotBalances", err)
		return
	}
	JSON(w, http.StatusOK, out)
}

func (s *Server) handleCreatePot(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name        string  `json:"name"`
		Kind        string  `json:"kind"`
		SortOrder   int     `json:"sortOrder"`
		TargetCents *int64  `json:"targetCents"`
		TargetDate  *string `json:"targetDate"`
	}
	if err := DecodeJSON(r, &body); err != nil {
		badRequest(w, err)
		return
	}
	name, ok := requireName(w, body.Name)
	if !ok {
		return
	}
	if body.Kind == "" {
		body.Kind = "normal"
	}
	if body.TargetCents != nil {
		if err := validateAmountCents(*body.TargetCents); err != nil {
			Error(w, http.StatusBadRequest, "bad_request", err.Error())
			return
		}
	}
	var id int64
	if err := s.pool.QueryRow(r.Context(),
		`INSERT INTO pots (name,kind,sort_order,target_cents,target_date) VALUES ($1,$2,$3,$4,$5) RETURNING id`,
		name, body.Kind, body.SortOrder, body.TargetCents, body.TargetDate).Scan(&id); err != nil {
		mapDBError(w, "createPot", err)
		return
	}
	s.auditLog(r.Context(), "pot.create", "pot", id, map[string]any{"name": name, "kind": body.Kind, "targetCents": body.TargetCents, "targetDate": body.TargetDate})
	JSON(w, http.StatusCreated, map[string]any{"id": id, "name": name, "kind": body.Kind, "sortOrder": body.SortOrder, "targetCents": body.TargetCents, "targetDate": body.TargetDate})
}

func (s *Server) handleUpdatePot(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt64(r, "id")
	if !ok {
		Error(w, http.StatusBadRequest, "bad_request", "invalid id")
		return
	}
	var body struct {
		Name        string  `json:"name"`
		Kind        string  `json:"kind"`
		SortOrder   int     `json:"sortOrder"`
		TargetCents *int64  `json:"targetCents"`
		TargetDate  *string `json:"targetDate"`
	}
	if err := DecodeJSON(r, &body); err != nil {
		badRequest(w, err)
		return
	}
	name, ok := requireName(w, body.Name)
	if !ok {
		return
	}
	if body.Kind == "" {
		body.Kind = "normal"
	}
	if body.TargetCents != nil {
		if err := validateAmountCents(*body.TargetCents); err != nil {
			Error(w, http.StatusBadRequest, "bad_request", err.Error())
			return
		}
	}
	// The kind decides what the pot's rows mean: a carryover pot is the buffer
	// a close pays into and takes back out of, a normal pot is savings. Once
	// the pot has history or is a destination, switching would reinterpret it.
	var kindChangeInUse bool
	if err := s.pool.QueryRow(r.Context(), `
		SELECT p.kind <> $2 AND (
			EXISTS(SELECT 1 FROM pot_ledger WHERE pot_id = p.id)
			OR EXISTS(SELECT 1 FROM pot_splits WHERE pot_id = p.id)
			OR EXISTS(SELECT 1 FROM transactions WHERE dest_pot_id = p.id)
			OR EXISTS(SELECT 1 FROM categories WHERE savings_pot_id = p.id)
			OR EXISTS(SELECT 1 FROM category_description_presets WHERE target_pot_id = p.id))
		FROM pots p WHERE p.id=$1`, id, body.Kind).Scan(&kindChangeInUse); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			Error(w, http.StatusNotFound, "not_found", "pot not found")
			return
		}
		dbError(w, "updatePot.kind", err)
		return
	}
	if kindChangeInUse {
		Error(w, http.StatusConflict, "in_use", "the kind of a pot that is already in use cannot be changed")
		return
	}
	tag, err := s.pool.Exec(r.Context(), `UPDATE pots SET name=$2,kind=$3,sort_order=$4,target_cents=$5,target_date=$6 WHERE id=$1`, id, name, body.Kind, body.SortOrder, body.TargetCents, body.TargetDate)
	if err != nil {
		mapDBError(w, "updatePot", err)
		return
	}
	if tag.RowsAffected() == 0 {
		Error(w, http.StatusNotFound, "not_found", "pot not found")
		return
	}
	s.auditLog(r.Context(), "pot.update", "pot", id, map[string]any{"name": name, "kind": body.Kind, "targetCents": body.TargetCents, "targetDate": body.TargetDate})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleArchivePot(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt64(r, "id")
	if !ok {
		Error(w, http.StatusBadRequest, "bad_request", "invalid id")
		return
	}
	ctx := r.Context()
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		dbError(w, "archivePot.begin", err)
		return
	}
	defer tx.Rollback(ctx)

	var archivedAt *time.Time
	if err := tx.QueryRow(ctx, `UPDATE pots SET archived_at=CASE WHEN archived_at IS NULL THEN now() ELSE NULL END WHERE id=$1 RETURNING archived_at`, id).Scan(&archivedAt); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			Error(w, http.StatusNotFound, "not_found", "pot not found")
			return
		}
		dbError(w, "archivePot", err)
		return
	}
	if archivedAt != nil {
		// Every balance screen leaves archived pots out, so money still in the
		// pot would drop out of sight. It has to be withdrawn or moved first.
		var balance int64
		if err := tx.QueryRow(ctx, `SELECT COALESCE(SUM(amount_cents),0) FROM pot_ledger WHERE pot_id=$1`, id).Scan(&balance); err != nil {
			dbError(w, "archivePot.balance", err)
			return
		}
		if balance != 0 {
			Error(w, http.StatusConflict, "pot_not_empty", "this pot still has a balance; bring it to zero before archiving it")
			return
		}
		if !detachPotSplits(ctx, tx, w, id) {
			return
		}
	}
	if err := tx.Commit(ctx); err != nil {
		dbError(w, "archivePot.commit", err)
		return
	}
	s.auditLog(ctx, archiveAction("pot", archivedAt), "pot", id, nil)
	w.WriteHeader(http.StatusNoContent)
}

// detachPotSplits removes an archived pot from every not-yet-closed period's
// split table. Every balance view filters archived pots out but
// handleClosePeriod does not, so leaving the rows in place allocates a share
// of the surplus into a pot no screen ever sums — the money simply vanishes
// from the pots page. The freed percentage goes to the carryover pot, which
// is always 100 − sum(other pots) (same contract as handleReplaceSplits).
// Without a carryover pot there is nowhere to put it, so the archive is
// rejected and the caller has to reassign the percentage first.
func detachPotSplits(ctx context.Context, tx pgx.Tx, w http.ResponseWriter, potID int64) bool {
	type affected struct {
		periodID int64
		label    string
	}
	rows, err := tx.Query(ctx, `
		SELECT ps.period_id, p.year, p.month
		FROM pot_splits ps JOIN periods p ON p.id = ps.period_id
		WHERE ps.pot_id = $1 AND p.status <> 'closed'
		ORDER BY p.year, p.month`, potID)
	if err != nil {
		dbError(w, "detachPotSplits.periods", err)
		return false
	}
	var periods []affected
	for rows.Next() {
		var a affected
		var year, month int
		if err := rows.Scan(&a.periodID, &year, &month); err != nil {
			rows.Close()
			dbError(w, "detachPotSplits.scan", err)
			return false
		}
		a.label = fmt.Sprintf("%04d-%02d", year, month)
		periods = append(periods, a)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		dbError(w, "detachPotSplits.periods", err)
		return false
	}
	if len(periods) == 0 {
		return true
	}

	// Looked up after the archive UPDATE, so archiving the carryover pot
	// itself correctly reports "no carryover pot" here.
	var carryoverPotID int64
	if err := tx.QueryRow(ctx, `SELECT id FROM pots WHERE kind='carryover' AND archived_at IS NULL`).Scan(&carryoverPotID); err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			dbError(w, "detachPotSplits.carryover", err)
			return false
		}
		carryoverPotID = 0
	}

	var blocked []string
	for _, a := range periods {
		if _, err := tx.Exec(ctx, `DELETE FROM pot_splits WHERE pot_id=$1 AND period_id=$2`, potID, a.periodID); err != nil {
			dbError(w, "detachPotSplits.delete", err)
			return false
		}
		var otherTotal float64
		if err := tx.QueryRow(ctx,
			`SELECT COALESCE(SUM(percentage),0)::float8 FROM pot_splits WHERE period_id=$1 AND pot_id <> $2`,
			a.periodID, carryoverPotID).Scan(&otherTotal); err != nil {
			dbError(w, "detachPotSplits.total", err)
			return false
		}
		if carryoverPotID == 0 {
			if otherTotal < 100-0.005 {
				blocked = append(blocked, a.label)
			}
			continue
		}
		remainder := 100 - otherTotal
		if remainder < 0 {
			remainder = 0
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO pot_splits (period_id, pot_id, percentage) VALUES ($1,$2,$3)
			ON CONFLICT (period_id, pot_id) DO UPDATE SET percentage = EXCLUDED.percentage`,
			a.periodID, carryoverPotID, remainder); err != nil {
			dbError(w, "detachPotSplits.carryoverSplit", err)
			return false
		}
	}
	if len(blocked) > 0 {
		Error(w, http.StatusConflict, "in_use",
			"this pot still receives a share of the surplus in "+strings.Join(blocked, ", ")+
				" and there is no carryover pot to absorb it; reassign its percentage to another pot first")
		return false
	}
	return true
}

func (s *Server) handleGetPotLedger(w http.ResponseWriter, r *http.Request) {
	potID, ok := pathInt64(r, "id")
	if !ok {
		Error(w, http.StatusBadRequest, "bad_request", "invalid id")
		return
	}
	type row struct {
		ID             int64   `json:"id"`
		PeriodID       *int64  `json:"periodId,omitempty"`
		SourcePeriodID *int64  `json:"sourcePeriodId,omitempty"`
		EntryType      string  `json:"entryType"`
		AmountCents    int64   `json:"amountCents"`
		RunningBalance int64   `json:"runningBalance"`
		Description    string  `json:"description"`
		EntryDate      *string `json:"entryDate,omitempty"`
		// BookedPeriod is the month a savings withdrawal is booked into; null for
		// every other entry, including allocation and carryover_out rows, which
		// also carry a period_id.
		BookedPeriod *bookedPeriodRef `json:"bookedPeriod"`
		// TransactionID is set on a deposit booked from a paid transaction; such
		// rows cannot be edited here, and Link points at that transaction's month and tab.
		TransactionID *int64      `json:"transactionId"`
		Link          *ledgerLink `json:"link"`
	}
	rows, err := s.pool.Query(r.Context(), `
		SELECT pl.id, pl.period_id, pl.source_period_id, pl.entry_type, pl.amount_cents,
		  SUM(pl.amount_cents) OVER (ORDER BY pl.entry_date,pl.id ROWS UNBOUNDED PRECEDING) AS running_balance,
		  pl.description, pl.entry_date,
		  bp.id, bp.year, bp.month, bp.status,
		  pl.transaction_id, lp.year, lp.month, COALESCE(lc.parent_id, lc.id)
		FROM pot_ledger pl
		LEFT JOIN periods bp ON bp.id = pl.period_id AND pl.entry_type = 'withdrawal'
		LEFT JOIN transactions lt ON lt.id = pl.transaction_id
		LEFT JOIN periods lp ON lp.id = lt.period_id
		LEFT JOIN categories lc ON lc.id = lt.category_id
		WHERE pl.pot_id=$1 ORDER BY pl.entry_date,pl.id`, potID)
	if err != nil {
		dbError(w, "getPotLedger", err)
		return
	}
	defer rows.Close()
	out := make([]row, 0)
	for rows.Next() {
		var ro row
		var ed *time.Time
		var bpID *int64
		var bpYear, bpMonth *int
		var bpStatus *string
		var linkYear, linkMonth *int
		var linkCategory *int64
		if err := rows.Scan(&ro.ID, &ro.PeriodID, &ro.SourcePeriodID, &ro.EntryType, &ro.AmountCents, &ro.RunningBalance, &ro.Description, &ed,
			&bpID, &bpYear, &bpMonth, &bpStatus, &ro.TransactionID, &linkYear, &linkMonth, &linkCategory); err != nil {
			dbError(w, "getPotLedger.scan", err)
			return
		}
		ro.Link = newLedgerLink(linkYear, linkMonth, linkCategory)
		if ed != nil {
			ds := ed.Format("2006-01-02")
			ro.EntryDate = &ds
		}
		if bpID != nil {
			ro.BookedPeriod = &bookedPeriodRef{ID: *bpID, Year: *bpYear, Month: *bpMonth, Status: *bpStatus}
		}
		out = append(out, ro)
	}
	if err := rows.Err(); err != nil {
		dbError(w, "getPotLedger", err)
		return
	}
	JSON(w, http.StatusOK, out)
}

// ledgerLink says where a linked ledger row's transaction lives: the month and
// the category tab (the parent category for a child) that shows it.
type ledgerLink struct {
	Year       int   `json:"year"`
	Month      int   `json:"month"`
	CategoryID int64 `json:"categoryId"`
}

func newLedgerLink(year, month *int, categoryID *int64) *ledgerLink {
	if year == nil || month == nil || categoryID == nil {
		return nil
	}
	return &ledgerLink{Year: *year, Month: *month, CategoryID: *categoryID}
}

// bookedPeriodRef identifies the period a savings withdrawal is booked into.
type bookedPeriodRef struct {
	ID     int64  `json:"id"`
	Year   int    `json:"year"`
	Month  int    `json:"month"`
	Status string `json:"status"`
}

func (s *Server) handleCreatePotEntry(w http.ResponseWriter, r *http.Request) {
	potID, ok := pathInt64(r, "id")
	if !ok {
		Error(w, http.StatusBadRequest, "bad_request", "invalid id")
		return
	}
	var body struct {
		EntryType   string  `json:"entryType"`
		AmountCents int64   `json:"amountCents"`
		Description string  `json:"description"`
		EntryDate   *string `json:"entryDate"`
		PeriodID    *int64  `json:"periodId"`
	}
	if err := DecodeJSON(r, &body); err != nil {
		badRequest(w, err)
		return
	}
	switch body.EntryType {
	case "deposit":
		// Deposits reach a pot only through a month: a paid transaction with a
		// pot destination owns its deposit row (see ledger.SyncTransactionLedger).
		Error(w, http.StatusBadRequest, "deposit_via_month", "Pot deposits are entered as transactions in the month")
		return
	case "withdrawal", "interest", "adjustment", "opening_balance":
	default:
		Error(w, http.StatusBadRequest, "bad_request", "invalid entry_type")
		return
	}
	s.insertPotEntry(w, r, potID, body.EntryType, body.AmountCents, body.Description, body.EntryDate, body.PeriodID)
}

// handleCreateSavingsWithdrawal books a savings withdrawal into a period. The
// body names either a pot (potId) or a kid account (kidId + owner). Its amount
// counts toward that month's surplus (see domain.BookedWithdrawalsForPeriodSQL).
func (s *Server) handleCreateSavingsWithdrawal(w http.ResponseWriter, r *http.Request) {
	periodID, ok := pathInt64(r, "id")
	if !ok {
		Error(w, http.StatusBadRequest, "bad_request", "invalid id")
		return
	}
	var body struct {
		PotID       *int64  `json:"potId"`
		KidID       *int64  `json:"kidId"`
		Owner       string  `json:"owner"`
		AmountCents int64   `json:"amountCents"`
		Description string  `json:"description"`
		EntryDate   *string `json:"entryDate"`
	}
	if err := DecodeJSON(r, &body); err != nil {
		badRequest(w, err)
		return
	}
	if (body.PotID == nil) == (body.KidID == nil) {
		Error(w, http.StatusBadRequest, "bad_request", "exactly one of potId or kidId is required")
		return
	}
	if body.KidID != nil && body.Owner != "ours" && body.Owner != "theirs" {
		Error(w, http.StatusBadRequest, "bad_request", "owner must be ours or theirs")
		return
	}
	if body.PotID != nil && *body.PotID <= 0 {
		Error(w, http.StatusBadRequest, "bad_request", "potId is required")
		return
	}
	if body.AmountCents <= 0 {
		Error(w, http.StatusBadRequest, "bad_request", "amountCents must be positive")
		return
	}
	if body.EntryDate == nil || *body.EntryDate == "" {
		Error(w, http.StatusBadRequest, "bad_request", "entryDate is required")
		return
	}
	if body.KidID != nil {
		s.insertKidWithdrawal(w, r, *body.KidID, body.Owner, body.AmountCents, body.Description, *body.EntryDate, periodID)
		return
	}
	s.insertPotEntry(w, r, *body.PotID, "withdrawal", -body.AmountCents, body.Description, body.EntryDate, &periodID)
}

// beginLockedWrite opens the transaction for a savings write that must not race
// with closing a month. When periodID is set it takes the period's shared lock
// (lockPeriodForStatusChange), which also refuses a locked year for dateYear.
// On refusal or failure it writes the error response and returns ok=false; on
// success the caller defers Rollback and commits when the write is done.
func (s *Server) beginLockedWrite(w http.ResponseWriter, r *http.Request, op string, periodID *int64, dateYear int) (tx pgx.Tx, ok bool) {
	ctx := r.Context()
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		dbError(w, op+" begin", err)
		return nil, false
	}
	if periodID != nil {
		refusal, err := lockPeriodForStatusChange(ctx, tx, *periodID, dateYear)
		if err != nil {
			tx.Rollback(ctx)
			dbError(w, op+" period lock", err)
			return nil, false
		}
		if refusal != nil {
			tx.Rollback(ctx)
			Error(w, refusal.status, refusal.code, refusal.msg)
			return nil, false
		}
	}
	return tx, true
}

// insertPotEntry writes one pot_ledger row and answers 201, or writes the error
// response and returns. amountCents is signed as stored (withdrawals negative).
// periodID books the row into a period; that is only allowed for withdrawals,
// into a writable period and year, and never into the carryover or an archived pot.
func (s *Server) insertPotEntry(w http.ResponseWriter, r *http.Request, potID int64, entryType string, amountCents int64, description string, entryDate *string, periodID *int64) {
	ctx := r.Context()
	if entryType == "withdrawal" && amountCents > 0 {
		amountCents = -amountCents
	}
	if entryType == "interest" && amountCents <= 0 {
		Error(w, http.StatusBadRequest, "bad_request", "interest must be a positive amount")
		return
	}
	if err := validateSignedAmountCents(amountCents); err != nil {
		Error(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	// Pot entries carry their own entry_date and have no period linkage, so
	// the locked-year guard has to be applied against that date directly.
	year, ok := entryYear(entryDate)
	if !ok {
		Error(w, http.StatusBadRequest, "bad_request", "entryDate must be YYYY-MM-DD")
		return
	}
	if periodID != nil && entryType != "withdrawal" {
		Error(w, http.StatusBadRequest, "bad_request", "periodId is only allowed for withdrawals")
		return
	}
	if periodID == nil && !isYearWritable(ctx, s.pool, w, year) {
		return
	}
	var tx pgx.Tx
	if periodID != nil || entryType == "opening_balance" {
		if tx, ok = s.beginLockedWrite(w, r, "createPotEntry", periodID, year); !ok {
			return
		}
		defer tx.Rollback(ctx)
	}
	var q querier = s.pool
	if tx != nil {
		q = tx
	}
	if periodID != nil {
		var kind string
		var archived bool
		if err := q.QueryRow(ctx, `SELECT kind, archived_at IS NOT NULL FROM pots WHERE id=$1`, potID).Scan(&kind, &archived); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				Error(w, http.StatusNotFound, "not_found", "pot not found")
				return
			}
			dbError(w, "createPotEntry pot", err)
			return
		}
		if kind == "carryover" || archived {
			Error(w, http.StatusConflict, "invalid_pot", "savings withdrawals need an active, non-carryover pot")
			return
		}
	}
	if entryType == "opening_balance" {
		// Locking the pot row serializes concurrent openings, so both cannot see an empty ledger.
		if err := q.QueryRow(ctx, `SELECT 1 FROM pots WHERE id=$1 FOR UPDATE`, potID).Scan(new(int)); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				Error(w, http.StatusNotFound, "not_found", "pot not found")
				return
			}
			dbError(w, "createPotEntry lock", err)
			return
		}
		var hasRows bool
		if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pot_ledger WHERE pot_id=$1)`, potID).Scan(&hasRows); err != nil {
			dbError(w, "createPotEntry openingBalance", err)
			return
		}
		if hasRows {
			Error(w, http.StatusConflict, "opening_balance_exists", "an opening balance can only be entered while the pot has no ledger entries")
			return
		}
	}
	var id int64
	var storedDate time.Time
	if err := q.QueryRow(ctx,
		`INSERT INTO pot_ledger (pot_id,entry_type,amount_cents,description,entry_date,period_id) VALUES ($1,$2,$3,$4,COALESCE($5,CURRENT_DATE),$6) RETURNING id, entry_date`,
		potID, entryType, amountCents, description, entryDate, periodID).Scan(&id, &storedDate); err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == pgForeignKeyViolation {
			Error(w, http.StatusNotFound, "not_found", "pot not found")
			return
		}
		mapDBError(w, "createPotEntry", err)
		return
	}
	if tx != nil {
		if err := tx.Commit(ctx); err != nil {
			dbError(w, "createPotEntry commit", err)
			return
		}
	}
	s.auditLog(ctx, "pot.entry", "pot", potID, map[string]any{"entryType": entryType, "amountCents": amountCents, "description": description, "periodId": periodID})
	JSON(w, http.StatusCreated, map[string]any{"id": id, "potId": potID, "entryType": entryType, "amountCents": amountCents, "description": description, "entryDate": storedDate.Format("2006-01-02"), "periodId": periodID})
}

func (s *Server) handleUpdatePotEntry(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt64(r, "id")
	if !ok {
		Error(w, http.StatusBadRequest, "bad_request", "invalid id")
		return
	}
	var body struct {
		AmountCents int64 `json:"amountCents"`
	}
	if err := DecodeJSON(r, &body); err != nil {
		badRequest(w, err)
		return
	}
	var potID int64
	var entryType string
	var entryDate time.Time
	var periodID, transactionID *int64
	if err := s.pool.QueryRow(r.Context(), `SELECT pot_id, entry_type, entry_date, period_id, transaction_id FROM pot_ledger WHERE id=$1`, id).Scan(&potID, &entryType, &entryDate, &periodID, &transactionID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			Error(w, http.StatusNotFound, "not_found", "entry not found")
			return
		}
		dbError(w, "updatePotEntry.lookup", err)
		return
	}
	if transactionID != nil {
		Error(w, http.StatusConflict, "linked_to_transaction", "this deposit comes from a transaction; edit the transaction instead")
		return
	}
	switch entryType {
	case "allocation", "carryover_out":
		Error(w, http.StatusBadRequest, "bad_request", "cannot edit an automatically generated entry")
		return
	}
	// The period's shared lock is held until commit, so this write cannot
	// slip in while the month is being closed.
	tx, ok := s.beginLockedWrite(w, r, "updatePotEntry", periodID, 0)
	if !ok {
		return
	}
	defer tx.Rollback(r.Context())
	if !isYearWritable(r.Context(), tx, w, entryDate.Year()) {
		return
	}
	amount := body.AmountCents
	if entryType == "withdrawal" && amount > 0 {
		amount = -amount
	}
	if entryType == "interest" && amount <= 0 {
		Error(w, http.StatusBadRequest, "bad_request", "interest must be a positive amount")
		return
	}
	if err := validateSignedAmountCents(amount); err != nil {
		Error(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	tag, err := tx.Exec(r.Context(), `UPDATE pot_ledger SET amount_cents=$2 WHERE id=$1`, id, amount)
	if err != nil {
		mapDBError(w, "updatePotEntry", err)
		return
	}
	if tag.RowsAffected() == 0 {
		Error(w, http.StatusNotFound, "not_found", "entry not found")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		dbError(w, "updatePotEntry commit", err)
		return
	}
	s.auditLog(r.Context(), "pot.entry.update", "pot", potID, map[string]any{"entryId": id, "entryType": entryType, "amountCents": amount})
	JSON(w, http.StatusOK, map[string]any{"id": id, "potId": potID, "entryType": entryType, "amountCents": amount})
}

func (s *Server) handleDeletePotEntry(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt64(r, "id")
	if !ok {
		Error(w, http.StatusBadRequest, "bad_request", "invalid id")
		return
	}
	var potID int64
	var entryType string
	var entryDate time.Time
	var periodID, transactionID *int64
	if err := s.pool.QueryRow(r.Context(), `SELECT pot_id, entry_type, entry_date, period_id, transaction_id FROM pot_ledger WHERE id=$1`, id).Scan(&potID, &entryType, &entryDate, &periodID, &transactionID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			Error(w, http.StatusNotFound, "not_found", "entry not found")
			return
		}
		dbError(w, "deletePotEntry.lookup", err)
		return
	}
	if transactionID != nil {
		Error(w, http.StatusConflict, "linked_to_transaction", "this deposit comes from a transaction; delete the transaction or mark it expected instead")
		return
	}
	switch entryType {
	case "allocation", "carryover_out":
		Error(w, http.StatusBadRequest, "bad_request", "cannot delete an automatically generated entry")
		return
	}
	var tx pgx.Tx
	if periodID != nil {
		if tx, ok = s.beginLockedWrite(w, r, "deletePotEntry", periodID, entryDate.Year()); !ok {
			return
		}
		defer tx.Rollback(r.Context())
	} else if !isYearWritable(r.Context(), s.pool, w, entryDate.Year()) {
		return
	}
	var q querier = s.pool
	if tx != nil {
		q = tx
	}
	tag, err := q.Exec(r.Context(), `DELETE FROM pot_ledger WHERE id=$1`, id)
	if err != nil {
		dbError(w, "deletePotEntry", err)
		return
	}
	if tag.RowsAffected() == 0 {
		Error(w, http.StatusNotFound, "not_found", "entry not found")
		return
	}
	if tx != nil {
		if err := tx.Commit(r.Context()); err != nil {
			dbError(w, "deletePotEntry commit", err)
			return
		}
	}
	s.auditLog(r.Context(), "pot.entry.delete", "pot", potID, map[string]any{"entryId": id, "entryType": entryType})
	w.WriteHeader(http.StatusNoContent)
}

// ── Description presets ─────────────────────────────────────────
//
// Curated description suggestions per category/income source (e.g.
// "Jumbo"/"Bakker Joost" for Boodschappen), managed in Settings — distinct
// from the auto-derived transaction-description suggestions above, which
// come from typed history and can accumulate typos/one-offs over time.

type descriptionPresetRow struct {
	ID          int64  `json:"id"`
	Description string `json:"description"`
	SortOrder   int    `json:"sortOrder"`
}

// categoryDescriptionPresetRow is a category preset: its text plus the optional
// destination a transaction with this description is linked to.
type categoryDescriptionPresetRow struct {
	descriptionPresetRow
	Target *ledger.Destination `json:"target"`
}

func (s *Server) handleListCategoryDescriptionPresets(w http.ResponseWriter, r *http.Request) {
	categoryID, ok := pathInt64(r, "id")
	if !ok {
		Error(w, http.StatusBadRequest, "bad_request", "invalid id")
		return
	}
	rows, err := s.pool.Query(r.Context(), `SELECT id,description,sort_order,target_pot_id,target_kid_id,target_owner FROM category_description_presets WHERE category_id=$1 ORDER BY sort_order,id`, categoryID)
	if err != nil {
		dbError(w, "listCategoryDescriptionPresets", err)
		return
	}
	defer rows.Close()
	out := make([]categoryDescriptionPresetRow, 0)
	for rows.Next() {
		var ro categoryDescriptionPresetRow
		var potID, kidID *int64
		var owner *string
		if err := rows.Scan(&ro.ID, &ro.Description, &ro.SortOrder, &potID, &kidID, &owner); err != nil {
			dbError(w, "listCategoryDescriptionPresets.scan", err)
			return
		}
		ro.Target = ledger.DestinationFromColumns(potID, kidID, owner)
		out = append(out, ro)
	}
	if err := rows.Err(); err != nil {
		dbError(w, "listCategoryDescriptionPresets", err)
		return
	}
	JSON(w, http.StatusOK, out)
}

func (s *Server) handleCreateCategoryDescriptionPreset(w http.ResponseWriter, r *http.Request) {
	categoryID, ok := pathInt64(r, "id")
	if !ok {
		Error(w, http.StatusBadRequest, "bad_request", "invalid id")
		return
	}
	var body struct {
		Description string              `json:"description"`
		SortOrder   int                 `json:"sortOrder"`
		Target      *ledger.Destination `json:"target"`
	}
	if err := DecodeJSON(r, &body); err != nil {
		badRequest(w, err)
		return
	}
	body.Description = strings.TrimSpace(body.Description)
	if body.Description == "" {
		Error(w, http.StatusBadRequest, "bad_request", "description is required")
		return
	}
	if err := ledger.ValidateDestination(r.Context(), s.pool, body.Target); err != nil {
		if destinationRefusal(w, err) {
			return
		}
		dbError(w, "createCategoryDescriptionPreset target", err)
		return
	}
	potID, kidID, owner := presetTargetColumns(body.Target)
	var id int64
	if err := s.pool.QueryRow(r.Context(),
		`INSERT INTO category_description_presets (category_id,description,sort_order,target_pot_id,target_kid_id,target_owner) VALUES ($1,$2,$3,$4,$5,$6) RETURNING id`,
		categoryID, body.Description, body.SortOrder, potID, kidID, owner).Scan(&id); err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) {
			switch pgErr.Code {
			case pgUniqueViolation:
				Error(w, http.StatusConflict, "conflict", "this description already has a preset for this category")
				return
			case pgForeignKeyViolation:
				Error(w, http.StatusNotFound, "not_found", "category not found")
				return
			}
		}
		mapDBError(w, "createCategoryDescriptionPreset", err)
		return
	}
	s.auditLog(r.Context(), "category_description_preset.create", "category", categoryID, map[string]any{"presetId": id, "description": body.Description, "target": body.Target})
	JSON(w, http.StatusCreated, categoryDescriptionPresetRow{descriptionPresetRow: descriptionPresetRow{ID: id, Description: body.Description, SortOrder: body.SortOrder}, Target: body.Target})
}

// presetTargetColumns splits a preset target into its nullable columns.
func presetTargetColumns(d *ledger.Destination) (potID, kidID *int64, owner *string) {
	if d == nil {
		return nil, nil, nil
	}
	return d.PotID, d.KidID, d.Owner
}

// handleUpdateCategoryDescriptionPreset replaces a preset's text, order and target.
func (s *Server) handleUpdateCategoryDescriptionPreset(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt64(r, "id")
	if !ok {
		Error(w, http.StatusBadRequest, "bad_request", "invalid id")
		return
	}
	var body struct {
		Description string              `json:"description"`
		SortOrder   int                 `json:"sortOrder"`
		Target      *ledger.Destination `json:"target"`
	}
	if err := DecodeJSON(r, &body); err != nil {
		badRequest(w, err)
		return
	}
	body.Description = strings.TrimSpace(body.Description)
	if body.Description == "" {
		Error(w, http.StatusBadRequest, "bad_request", "description is required")
		return
	}
	if err := ledger.ValidateDestination(r.Context(), s.pool, body.Target); err != nil {
		if destinationRefusal(w, err) {
			return
		}
		dbError(w, "updateCategoryDescriptionPreset target", err)
		return
	}
	potID, kidID, owner := presetTargetColumns(body.Target)
	var categoryID int64
	if err := s.pool.QueryRow(r.Context(),
		`UPDATE category_description_presets SET description=$2, sort_order=$3, target_pot_id=$4, target_kid_id=$5, target_owner=$6
		 WHERE id=$1 RETURNING category_id`,
		id, body.Description, body.SortOrder, potID, kidID, owner).Scan(&categoryID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			Error(w, http.StatusNotFound, "not_found", "preset not found")
			return
		}
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == pgUniqueViolation {
			Error(w, http.StatusConflict, "conflict", "this description already has a preset for this category")
			return
		}
		mapDBError(w, "updateCategoryDescriptionPreset", err)
		return
	}
	s.auditLog(r.Context(), "category_description_preset.update", "category", categoryID, map[string]any{"presetId": id, "description": body.Description, "target": body.Target})
	JSON(w, http.StatusOK, categoryDescriptionPresetRow{descriptionPresetRow: descriptionPresetRow{ID: id, Description: body.Description, SortOrder: body.SortOrder}, Target: body.Target})
}

func (s *Server) handleDeleteCategoryDescriptionPreset(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt64(r, "id")
	if !ok {
		Error(w, http.StatusBadRequest, "bad_request", "invalid id")
		return
	}
	tag, err := s.pool.Exec(r.Context(), `DELETE FROM category_description_presets WHERE id=$1`, id)
	if err != nil {
		dbError(w, "deleteCategoryDescriptionPreset", err)
		return
	}
	if tag.RowsAffected() == 0 {
		Error(w, http.StatusNotFound, "not_found", "preset not found")
		return
	}
	s.auditLog(r.Context(), "category_description_preset.delete", "category_description_preset", id, nil)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleListIncomeSourceDescriptionPresets(w http.ResponseWriter, r *http.Request) {
	sourceID, ok := pathInt64(r, "id")
	if !ok {
		Error(w, http.StatusBadRequest, "bad_request", "invalid id")
		return
	}
	rows, err := s.pool.Query(r.Context(), `SELECT id,description,sort_order FROM income_source_description_presets WHERE income_source_id=$1 ORDER BY sort_order,id`, sourceID)
	if err != nil {
		dbError(w, "listIncomeSourceDescriptionPresets", err)
		return
	}
	defer rows.Close()
	out := make([]descriptionPresetRow, 0)
	for rows.Next() {
		var ro descriptionPresetRow
		if err := rows.Scan(&ro.ID, &ro.Description, &ro.SortOrder); err != nil {
			dbError(w, "listIncomeSourceDescriptionPresets.scan", err)
			return
		}
		out = append(out, ro)
	}
	if err := rows.Err(); err != nil {
		dbError(w, "listIncomeSourceDescriptionPresets", err)
		return
	}
	JSON(w, http.StatusOK, out)
}

func (s *Server) handleCreateIncomeSourceDescriptionPreset(w http.ResponseWriter, r *http.Request) {
	sourceID, ok := pathInt64(r, "id")
	if !ok {
		Error(w, http.StatusBadRequest, "bad_request", "invalid id")
		return
	}
	var body struct {
		Description string `json:"description"`
		SortOrder   int    `json:"sortOrder"`
	}
	if err := DecodeJSON(r, &body); err != nil {
		badRequest(w, err)
		return
	}
	body.Description = strings.TrimSpace(body.Description)
	if body.Description == "" {
		Error(w, http.StatusBadRequest, "bad_request", "description is required")
		return
	}
	var id int64
	if err := s.pool.QueryRow(r.Context(),
		`INSERT INTO income_source_description_presets (income_source_id,description,sort_order) VALUES ($1,$2,$3) RETURNING id`,
		sourceID, body.Description, body.SortOrder).Scan(&id); err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) {
			switch pgErr.Code {
			case pgUniqueViolation:
				Error(w, http.StatusConflict, "conflict", "this description already has a preset for this income source")
				return
			case pgForeignKeyViolation:
				Error(w, http.StatusNotFound, "not_found", "income source not found")
				return
			}
		}
		mapDBError(w, "createIncomeSourceDescriptionPreset", err)
		return
	}
	s.auditLog(r.Context(), "income_source_description_preset.create", "income_source", sourceID, map[string]any{"presetId": id, "description": body.Description})
	JSON(w, http.StatusCreated, descriptionPresetRow{ID: id, Description: body.Description, SortOrder: body.SortOrder})
}

func (s *Server) handleDeleteIncomeSourceDescriptionPreset(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt64(r, "id")
	if !ok {
		Error(w, http.StatusBadRequest, "bad_request", "invalid id")
		return
	}
	tag, err := s.pool.Exec(r.Context(), `DELETE FROM income_source_description_presets WHERE id=$1`, id)
	if err != nil {
		dbError(w, "deleteIncomeSourceDescriptionPreset", err)
		return
	}
	if tag.RowsAffected() == 0 {
		Error(w, http.StatusNotFound, "not_found", "preset not found")
		return
	}
	s.auditLog(r.Context(), "income_source_description_preset.delete", "income_source_description_preset", id, nil)
	w.WriteHeader(http.StatusNoContent)
}

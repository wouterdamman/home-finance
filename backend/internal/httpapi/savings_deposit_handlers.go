package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/wouterdamman/home-finance/internal/ledger"
)

// savingsDepositCategoryName is the name the savings-deposit category gets when
// the first deposit creates it. It can be renamed in Settings afterwards; the
// category is found by its is_savings_deposit flag, never by name.
const savingsDepositCategoryName = "Sparen"

// errSavingsCategoryNested means the savings-deposit category was made a child
// of another category. A child category cannot carry its own budget line, so
// deposits would not count toward the month.
var errSavingsCategoryNested = errors.New("savings category is nested")

// errSavingsLineNotTracked means the month already has a budget line for the
// savings-deposit category that does not sum its transactions.
var errSavingsLineNotTracked = errors.New("savings budget line does not track transactions")

// handleCreateSavingsDeposit books a savings deposit into a period: a
// transaction in the savings-deposit category, with the pot (potId) or kid
// account (kidId + owner) as its destination. A paid one owns its ledger deposit
// (ledger.SyncTransactionLedger); either way it counts as an expense of the
// month, like any other transaction. repeats=true makes copy-forward bring it
// back next month (as expected); a one-off deposit leaves it false.
func (s *Server) handleCreateSavingsDeposit(w http.ResponseWriter, r *http.Request) {
	periodID, ok := pathInt64(r, "id")
	if !ok {
		Error(w, http.StatusBadRequest, "bad_request", "invalid id")
		return
	}
	var body struct {
		PotID *int64 `json:"potId"`
		KidID *int64 `json:"kidId"`
		Owner string `json:"owner"`
		// External names an institution outside the household's pots (a
		// broker, another bank). It books into the external-savings category
		// with that name as description and no destination.
		External    *string `json:"external"`
		AmountCents int64   `json:"amountCents"`
		Description string  `json:"description"`
		EntryDate   *string `json:"entryDate"`
		Status      *string `json:"status"`
		Repeats     bool    `json:"repeats"`
	}
	if err := DecodeJSON(r, &body); err != nil {
		badRequest(w, err)
		return
	}
	status, ok := lineItemStatus(body.Status, "paid")
	if !ok {
		Error(w, http.StatusBadRequest, "invalid_status", "status must be expected or paid")
		return
	}
	targets := 0
	for _, set := range []bool{body.PotID != nil, body.KidID != nil, body.External != nil} {
		if set {
			targets++
		}
	}
	if targets != 1 {
		Error(w, http.StatusBadRequest, "bad_request", "exactly one of potId, kidId or external is required")
		return
	}
	var dest *ledger.Destination
	description := body.Description
	if body.External != nil {
		description = strings.TrimSpace(*body.External)
		if description == "" {
			Error(w, http.StatusBadRequest, "bad_request", "external must name an institution")
			return
		}
	} else {
		dest = &ledger.Destination{PotID: body.PotID, KidID: body.KidID}
	}
	if body.KidID != nil {
		if body.Owner != "ours" && body.Owner != "theirs" {
			Error(w, http.StatusBadRequest, "bad_request", "owner must be ours or theirs")
			return
		}
		owner := body.Owner
		dest.Owner = &owner
	}
	if body.AmountCents <= 0 {
		Error(w, http.StatusBadRequest, "bad_request", "amountCents must be positive")
		return
	}
	if err := validateAmountCents(body.AmountCents); err != nil {
		Error(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if body.EntryDate == nil || *body.EntryDate == "" {
		Error(w, http.StatusBadRequest, "bad_request", "entryDate is required")
		return
	}
	d, err := time.Parse("2006-01-02", *body.EntryDate)
	if err != nil {
		Error(w, http.StatusBadRequest, "bad_request", "entryDate must be YYYY-MM-DD")
		return
	}

	ctx := r.Context()
	dbTx, err := s.pool.Begin(ctx)
	if err != nil {
		dbError(w, "handleCreateSavingsDeposit begin", err)
		return
	}
	defer dbTx.Rollback(ctx)

	refusal, err := lockPeriodForStatusChange(ctx, dbTx, periodID, d.Year())
	if err != nil {
		dbError(w, "handleCreateSavingsDeposit lock", err)
		return
	}
	if refusal != nil {
		Error(w, refusal.status, refusal.code, refusal.msg)
		return
	}
	var categoryID int64
	if body.External != nil {
		categoryID, err = ensureExternalSavingsLine(ctx, dbTx, periodID)
	} else {
		categoryID, err = ensureSavingsDepositLine(ctx, dbTx, periodID)
	}
	switch {
	case errors.Is(err, errNoExternalCategory):
		Error(w, http.StatusConflict, "no_external_savings_category", "no category is marked for external savings")
		return
	case errors.Is(err, errSavingsCategoryNested):
		Error(w, http.StatusConflict, "savings_category_nested", "the savings category must not be a subcategory")
		return
	case errors.Is(err, errSavingsLineNotTracked):
		Error(w, http.StatusConflict, "savings_line_not_itemized", "this month's savings budget line does not track transactions")
		return
	case err != nil:
		dbError(w, "handleCreateSavingsDeposit category", err)
		return
	}
	id, view, err := insertTransaction(ctx, dbTx, periodID, categoryID, body.AmountCents, description, body.EntryDate, status, body.Repeats, dest)
	if err != nil {
		if destinationRefusal(w, err) {
			return
		}
		dbError(w, "handleCreateSavingsDeposit", err)
		return
	}
	if err := dbTx.Commit(ctx); err != nil {
		dbError(w, "handleCreateSavingsDeposit commit", err)
		return
	}
	s.auditLog(ctx, "savings_deposit.create", "transaction", id, map[string]any{"periodId": periodID, "categoryId": categoryID, "amountCents": body.AmountCents, "description": description, "txDate": body.EntryDate, "status": status, "repeats": body.Repeats, "destination": dest})
	JSON(w, http.StatusCreated, map[string]any{"id": id, "periodId": periodID, "categoryId": categoryID, "amountCents": body.AmountCents, "description": description, "txDate": body.EntryDate, "status": status, "repeats": body.Repeats, "destination": view})
}

// ensureSavingsDepositLine returns the savings-deposit category's id, creating
// the category on first use when Settings marked none (itemized, in the template
// and with autofill, so repeating deposits copy forward), and makes sure the period has a budget line for it
// that sums its transactions. Without that line the transactions would not count
// toward the month's expenses (domain.EffectiveExpenseCentsSQL).
func ensureSavingsDepositLine(ctx context.Context, dbTx pgx.Tx, periodID int64) (int64, error) {
	if _, err := dbTx.Exec(ctx,
		`INSERT INTO categories (name, is_itemized, include_in_template, autofill_actual, is_savings_deposit, sort_order)
		 VALUES ($1, true, true, true, true, COALESCE((SELECT MAX(sort_order)+1 FROM categories),0))
		 ON CONFLICT (is_savings_deposit) WHERE is_savings_deposit DO NOTHING`,
		savingsDepositCategoryName); err != nil {
		return 0, err
	}
	var categoryID int64
	var nested bool
	if err := dbTx.QueryRow(ctx, `SELECT id, parent_id IS NOT NULL FROM categories WHERE is_savings_deposit`).Scan(&categoryID, &nested); err != nil {
		return 0, err
	}
	return categoryID, ensureTrackingLine(ctx, dbTx, periodID, categoryID, nested)
}

// errNoExternalCategory means Settings marked no category for external savings.
var errNoExternalCategory = errors.New("no external savings category")

// ensureExternalSavingsLine returns the external-savings category's id and makes
// sure the period has a tracking budget line for it. Unlike the pots' savings
// category it is never created here: its institutions are its description
// presets, which only exist once someone set the category up in Settings.
func ensureExternalSavingsLine(ctx context.Context, dbTx pgx.Tx, periodID int64) (int64, error) {
	var categoryID int64
	var nested bool
	err := dbTx.QueryRow(ctx, `SELECT id, parent_id IS NOT NULL FROM categories WHERE is_external_savings`).Scan(&categoryID, &nested)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, errNoExternalCategory
	}
	if err != nil {
		return 0, err
	}
	return categoryID, ensureTrackingLine(ctx, dbTx, periodID, categoryID, nested)
}

// ensureTrackingLine adds the period's budget line for categoryID when it has
// none, and refuses a category whose transactions would not count: a
// subcategory, or a line that does not sum its transactions.
func ensureTrackingLine(ctx context.Context, dbTx pgx.Tx, periodID, categoryID int64, nested bool) error {
	if nested {
		return errSavingsCategoryNested
	}
	if _, err := dbTx.Exec(ctx,
		`INSERT INTO budget_lines (period_id, category_id, amount_cents, tracks_transactions, sort_order)
		 VALUES ($1, $2, 0, true, COALESCE((SELECT MAX(sort_order)+1 FROM budget_lines WHERE period_id=$1),0))
		 ON CONFLICT (period_id, category_id) DO NOTHING`,
		periodID, categoryID); err != nil {
		return err
	}
	var tracks bool
	if err := dbTx.QueryRow(ctx, `SELECT tracks_transactions FROM budget_lines WHERE period_id=$1 AND category_id=$2`, periodID, categoryID).Scan(&tracks); err != nil {
		return err
	}
	if !tracks {
		return errSavingsLineNotTracked
	}
	return nil
}

// savingsDeposit is a deposit row in the savings section: a transaction in the
// savings-deposit category with a pot (Kind "pot") or kid (Kind "kid")
// destination, one in the external-savings category (Kind "external", the
// institution is its description), or one in the savings-deposit category
// without a destination (Kind "other", from before the section existed). ID is the transaction id; Status is
// expected or paid.
type savingsDeposit struct {
	ID          int64   `json:"id"`
	Kind        string  `json:"kind"`
	PotID       *int64  `json:"potId"`
	PotName     *string `json:"potName"`
	KidID       *int64  `json:"kidId"`
	KidName     *string `json:"kidName"`
	Owner       *string `json:"owner"`
	AmountCents int64   `json:"amountCents"`
	Description string  `json:"description"`
	EntryDate   string  `json:"entryDate"`
	Status      string  `json:"status"`
	Repeats     bool    `json:"repeats"`
}

// bookedDeposits lists a period's savings-section deposits, expected and paid,
// oldest first: every transaction in the savings-deposit and external-savings
// categories. Those categories are hidden everywhere else, so a row without a
// destination (booked before the section existed) is listed too, as "other".
func bookedDeposits(ctx context.Context, q interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}, periodID int64) ([]savingsDeposit, error) {
	rows, err := q.Query(ctx, `
		SELECT t.id,
		  CASE WHEN c.is_external_savings THEN 'external' WHEN t.dest_pot_id IS NOT NULL THEN 'pot'
		       WHEN t.dest_kid_id IS NOT NULL THEN 'kid' ELSE 'other' END,
		  t.dest_pot_id, pt.name, t.dest_kid_id, k.name, t.dest_kid_owner,
		  t.amount_cents, t.description, t.tx_date, t.status, t.repeats
		FROM transactions t
		JOIN categories c ON c.id=t.category_id
		LEFT JOIN pots pt ON pt.id=t.dest_pot_id
		LEFT JOIN kids k ON k.id=t.dest_kid_id
		WHERE t.period_id=$1
		  AND (c.is_savings_deposit OR c.is_external_savings)
		ORDER BY t.tx_date, t.id`, periodID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]savingsDeposit, 0)
	for rows.Next() {
		var sd savingsDeposit
		var d *time.Time
		if err := rows.Scan(&sd.ID, &sd.Kind, &sd.PotID, &sd.PotName, &sd.KidID, &sd.KidName, &sd.Owner, &sd.AmountCents, &sd.Description, &d, &sd.Status, &sd.Repeats); err != nil {
			return nil, err
		}
		if d != nil {
			sd.EntryDate = d.Format("2006-01-02")
		}
		out = append(out, sd)
	}
	return out, rows.Err()
}

// handleUpdateSavingsSettings sets which category is the savings category
// (pots and kids) and which is the external-savings category, from Settings ›
// Savings. A null id means none. Both must be itemized top-level categories
// that are not archived, and they must differ.
func (s *Server) handleUpdateSavingsSettings(w http.ResponseWriter, r *http.Request) {
	var body struct {
		SavingsCategoryID         *int64 `json:"savingsCategoryId"`
		ExternalSavingsCategoryID *int64 `json:"externalSavingsCategoryId"`
	}
	if err := DecodeJSON(r, &body); err != nil {
		badRequest(w, err)
		return
	}
	if body.SavingsCategoryID != nil && body.ExternalSavingsCategoryID != nil && *body.SavingsCategoryID == *body.ExternalSavingsCategoryID {
		Error(w, http.StatusBadRequest, "bad_request", "the savings and external savings categories must differ")
		return
	}
	ctx := r.Context()
	dbTx, err := s.pool.Begin(ctx)
	if err != nil {
		dbError(w, "updateSavingsSettings begin", err)
		return
	}
	defer dbTx.Rollback(ctx)
	for _, id := range []*int64{body.SavingsCategoryID, body.ExternalSavingsCategoryID} {
		if id == nil {
			continue
		}
		var ok bool
		err := dbTx.QueryRow(ctx, `SELECT is_itemized AND parent_id IS NULL AND archived_at IS NULL FROM categories WHERE id=$1`, *id).Scan(&ok)
		if errors.Is(err, pgx.ErrNoRows) {
			Error(w, http.StatusBadRequest, "bad_request", "category not found")
			return
		}
		if err != nil {
			dbError(w, "updateSavingsSettings lookup", err)
			return
		}
		if !ok {
			Error(w, http.StatusBadRequest, "bad_request", "a savings category must be itemized, top-level and not archived")
			return
		}
	}
	// Clear first, then set: the one-per-flag unique indexes are checked row
	// by row, so moving a flag inside one UPDATE could trip them.
	if _, err := dbTx.Exec(ctx, `UPDATE categories SET is_savings_deposit=false, is_external_savings=false WHERE is_savings_deposit OR is_external_savings`); err != nil {
		dbError(w, "updateSavingsSettings clear", err)
		return
	}
	if body.SavingsCategoryID != nil {
		if _, err := dbTx.Exec(ctx, `UPDATE categories SET is_savings_deposit=true WHERE id=$1`, *body.SavingsCategoryID); err != nil {
			dbError(w, "updateSavingsSettings savings", err)
			return
		}
	}
	if body.ExternalSavingsCategoryID != nil {
		if _, err := dbTx.Exec(ctx, `UPDATE categories SET is_external_savings=true WHERE id=$1`, *body.ExternalSavingsCategoryID); err != nil {
			dbError(w, "updateSavingsSettings external", err)
			return
		}
	}
	if err := dbTx.Commit(ctx); err != nil {
		dbError(w, "updateSavingsSettings commit", err)
		return
	}
	s.auditLog(ctx, "savings_settings.update", "category", 0, map[string]any{"savingsCategoryId": body.SavingsCategoryID, "externalSavingsCategoryId": body.ExternalSavingsCategoryID})
	w.WriteHeader(http.StatusNoContent)
}

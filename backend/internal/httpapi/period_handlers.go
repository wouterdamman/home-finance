package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/wouterdamman/home-finance/internal/domain"
	"github.com/wouterdamman/home-finance/internal/ledger"
)

const pgUniqueViolation = "23505"
const pgForeignKeyViolation = "23503"

// ── Periods ──────────────────────────────────────────────────────

// querier is a common interface for both *pgxpool.Pool and pgx.Tx
type querier interface {
	QueryRow(ctx context.Context, sql string, args ...interface{}) pgx.Row
	Query(ctx context.Context, sql string, args ...interface{}) (pgx.Rows, error)
	Exec(ctx context.Context, sql string, arguments ...interface{}) (pgconn.CommandTag, error)
}

// nextPeriodOf returns the calendar month following (year, month).
func previousPeriodOf(year, month int) (int, int) {
	if month == 1 {
		return year - 1, 12
	}
	return year, month - 1
}

func nextPeriodOf(year, month int) (int, int) {
	if month >= 12 {
		return year + 1, 1
	}
	return year, month + 1
}

// findTemplateSourcePeriod finds the most recent period with data that can be used as a template.
// It excludes the destination period (excludeID) to avoid selecting a pre-created empty next period as its own source.
func findTemplateSourcePeriod(ctx context.Context, q querier, year, month, excludeID int64) (int64, bool) {
	var srcID int64
	err := q.QueryRow(ctx, `
		SELECT id FROM periods
		WHERE id != $1
		AND (year < $2 OR (year = $2 AND month < $3))
		AND (
			EXISTS (SELECT 1 FROM income_entries WHERE period_id=periods.id AND entry_type='normal')
			OR EXISTS (SELECT 1 FROM budget_lines WHERE period_id=periods.id)
		)
		ORDER BY year DESC, month DESC LIMIT 1`,
		excludeID, year, month).Scan(&srcID)
	if err == nil {
		return srcID, true
	}
	return 0, false
}

// copyPeriodTemplate copies budget lines, pot splits, income entries, and income transactions
// from a source period to a destination period, respecting template-only flags.
func (s *Server) copyPeriodTemplate(ctx context.Context, q querier, destPeriodID, srcPeriodID int64, destYear, destMonth int) error {
	// Copy budget lines (respecting include_in_template flag on categories).
	// Archived categories stay behind. So does a child category's line when its
	// parent's line is copied too: the parent line already sums the child's
	// transactions (category_rollup), so both together count them twice.
	if _, err := q.Exec(ctx, `
		INSERT INTO budget_lines (period_id,category_id,label,amount_cents,tracks_transactions,sort_order)
		SELECT $1,bl.category_id,bl.label,CASE WHEN COALESCE(c.autofill_actual,false) THEN COALESCE(c.default_amount_cents,0) ELSE 0 END,COALESCE(c.is_itemized,false),bl.sort_order
		FROM budget_lines bl
		LEFT JOIN categories c ON c.id = bl.category_id
		WHERE bl.period_id=$2
		AND (bl.category_id IS NULL OR bl.category_id IN (SELECT id FROM categories WHERE include_in_template=true AND archived_at IS NULL))
		AND NOT EXISTS (
			SELECT 1 FROM budget_lines pl JOIN categories pc ON pc.id = pl.category_id
			WHERE pl.period_id = bl.period_id AND pl.category_id = c.parent_id
			AND pc.include_in_template AND pc.archived_at IS NULL)`,
		destPeriodID, srcPeriodID); err != nil {
		return err
	}

	// Copy pot splits, minus any archived pot. detachPotSplits only rewrites
	// periods that are still open, so a closed source period can still carry
	// an archived pot's split row — and the close pays real money into it,
	// landing it in a pot no balance screen sums. Dropping the row alone
	// would leave the destination under 100%, so the freed percentage goes to
	// the carryover pot, exactly as detachPotSplits and handleReplaceSplits do.
	if _, err := q.Exec(ctx, `
		INSERT INTO pot_splits (period_id,pot_id,percentage)
		SELECT $1,ps.pot_id,ps.percentage
		FROM pot_splits ps JOIN pots po ON po.id = ps.pot_id
		WHERE ps.period_id=$2 AND po.archived_at IS NULL`, destPeriodID, srcPeriodID); err != nil {
		return err
	}
	var droppedArchivedSplit bool
	if err := q.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM pot_splits ps JOIN pots po ON po.id = ps.pot_id
			WHERE ps.period_id=$1 AND po.archived_at IS NOT NULL)`, srcPeriodID).Scan(&droppedArchivedSplit); err != nil {
		return err
	}
	if droppedArchivedSplit {
		// Without a carryover pot there is nowhere to put the freed
		// percentage; the copy then stays under 100% and the close refuses it
		// rather than losing the difference.
		if _, err := q.Exec(ctx, `
			UPDATE pot_splits ps
			SET percentage = GREATEST(0, 100 - COALESCE((
				SELECT SUM(other.percentage) FROM pot_splits other
				WHERE other.period_id = ps.period_id AND other.pot_id <> ps.pot_id), 0))
			WHERE ps.period_id = $1
			AND ps.pot_id = (SELECT id FROM pots WHERE kind='carryover' AND archived_at IS NULL ORDER BY id LIMIT 1)`,
			destPeriodID); err != nil {
			return err
		}
	}

	// Copy itemized expense transactions (for categories marked itemized, autofill_actual, and include_in_template).
	// Only rows with repeats=true copy: a one-off savings deposit is booked with
	// repeats=false so it does not come back every month.
	// Copies start expected, so they get no ledger rows. A copy keeps its source
	// destination while that is still valid; otherwise it takes the category's
	// default destination for its description.
	type srcTx struct {
		categoryID  int64
		amountCents int64
		description string
		dest        *ledger.Destination
	}
	srcRows, err := q.Query(ctx, `
		SELECT t.category_id, t.amount_cents, t.description, t.dest_pot_id, t.dest_kid_id, t.dest_kid_owner
		FROM transactions t
		WHERE t.period_id=$1 AND t.repeats
		AND t.category_id IN (SELECT id FROM categories WHERE include_in_template=true AND is_itemized=true AND autofill_actual=true AND archived_at IS NULL)
		ORDER BY t.id`, srcPeriodID)
	if err != nil {
		return err
	}
	var srcTxs []srcTx
	for srcRows.Next() {
		var st srcTx
		var potID, kidID *int64
		var owner *string
		if err := srcRows.Scan(&st.categoryID, &st.amountCents, &st.description, &potID, &kidID, &owner); err != nil {
			srcRows.Close()
			return err
		}
		st.dest = ledger.DestinationFromColumns(potID, kidID, owner)
		srcTxs = append(srcTxs, st)
	}
	srcRows.Close()
	if err := srcRows.Err(); err != nil {
		return err
	}
	for _, st := range srcTxs {
		dest := st.dest
		if dest != nil {
			if err := ledger.ValidateDestination(ctx, q, dest); err != nil {
				if !ledger.IsDestinationError(err) {
					return err
				}
				dest = nil
			}
		}
		if dest == nil {
			if dest, err = ledger.ResolveDefaultDestination(ctx, q, st.categoryID, st.description); err != nil {
				return err
			}
		}
		var potID, kidID *int64
		var owner *string
		if dest != nil {
			potID, kidID, owner = dest.PotID, dest.KidID, dest.Owner
		}
		if _, err := q.Exec(ctx, `
			INSERT INTO transactions (period_id,category_id,amount_cents,description,tx_date,status,dest_pot_id,dest_kid_id,dest_kid_owner)
			VALUES ($1,$2,$3,$4,make_date($5,$6,1),'expected',$7,$8,$9)`,
			destPeriodID, st.categoryID, st.amountCents, st.description, destYear, destMonth, potID, kidID, owner); err != nil {
			return err
		}
	}

	// Copy normal income entries (respecting include_in_template flag on income sources).
	// The amount follows the source's autofill_actual switch exactly as the
	// budget-line copy above follows the category's: without it a variable
	// income source carried its previous month's actual forward even with the
	// switch off, which is the opposite of what the Settings tooltip promises.
	// Itemized sources are unaffected in practice — EffectiveIncomeCentsSQL
	// sums their income_transactions rows and ignores amount_cents — and
	// carryover entries never reach this query at all (entry_type='normal').
	if _, err := q.Exec(ctx, `
		INSERT INTO income_entries (period_id,source_id,label,amount_cents,entry_type,notes,sort_order)
		SELECT $1,ie.source_id,ie.label,CASE WHEN COALESCE(isrc.autofill_actual,false) THEN COALESCE(isrc.default_amount_cents,0) ELSE 0 END,'normal',ie.notes,ie.sort_order
		FROM income_entries ie
		LEFT JOIN income_sources isrc ON isrc.id = ie.source_id
		WHERE ie.period_id=$2 AND ie.entry_type='normal'
		AND (ie.source_id IS NULL OR ie.source_id IN (SELECT id FROM income_sources WHERE include_in_template=true AND archived_at IS NULL))`,
		destPeriodID, srcPeriodID); err != nil {
		return err
	}

	// Copy itemized income transactions (for sources marked as itemized, autofill_actual, and include_in_template)
	if _, err := q.Exec(ctx, `
		INSERT INTO income_transactions (period_id,source_id,amount_cents,description,tx_date,status)
		SELECT $1,it.source_id,it.amount_cents,it.description,make_date($3,$4,1),'expected'
		FROM income_transactions it
		WHERE it.period_id=$2
		AND it.source_id IN (SELECT id FROM income_sources WHERE include_in_template=true AND is_itemized=true AND autofill_actual=true AND archived_at IS NULL)`,
		destPeriodID, srcPeriodID, destYear, destMonth); err != nil {
		return err
	}

	return nil
}

func (s *Server) handleListPeriods(w http.ResponseWriter, r *http.Request) {
	year, err := strconv.Atoi(r.URL.Query().Get("year"))
	if err != nil {
		Error(w, http.StatusBadRequest, "bad_request", "invalid year")
		return
	}
	type row struct {
		ID                int64   `json:"id"`
		Year              int     `json:"year"`
		Month             int     `json:"month"`
		Status            string  `json:"status"`
		ClosedAt          *string `json:"closedAt,omitempty"`
		IncomeTotalCents  int64   `json:"incomeTotalCents"`
		ExpenseTotalCents int64   `json:"expenseTotalCents"`
		WithdrawalsCents  int64   `json:"withdrawalsCents"`
		SurplusCents      int64   `json:"surplusCents"`
	}
	rows, err := s.pool.Query(r.Context(), `
		SELECT p.id, p.year, p.month, p.status, p.closed_at,
		  (SELECT `+domain.EffectiveIncomeCentsSQL+` FROM income_entries ie LEFT JOIN income_sources isrc ON isrc.id = ie.source_id WHERE ie.period_id = p.id),
		  (SELECT `+domain.EffectiveExpenseCentsSQL+` FROM budget_lines bl WHERE bl.period_id = p.id),
		  `+domain.BookedWithdrawalsForPeriodSQL("p.id")+`
		FROM periods p WHERE p.year = $1 ORDER BY p.month`, year)
	if err != nil {
		dbError(w, "handleListPeriods", err)
		return
	}
	defer rows.Close()
	out := make([]row, 0)
	for rows.Next() {
		var ro row
		var ca *time.Time
		if err := rows.Scan(&ro.ID, &ro.Year, &ro.Month, &ro.Status, &ca, &ro.IncomeTotalCents, &ro.ExpenseTotalCents, &ro.WithdrawalsCents); err != nil {
			dbError(w, "handleListPeriods scan", err)
			return
		}
		if ca != nil {
			s := ca.Format(time.RFC3339)
			ro.ClosedAt = &s
		}
		ro.SurplusCents = domain.ComputeSurplus(ro.IncomeTotalCents, ro.ExpenseTotalCents, ro.WithdrawalsCents)
		out = append(out, ro)
	}
	if err := rows.Err(); err != nil {
		dbError(w, "handleListPeriods", err)
		return
	}
	JSON(w, http.StatusOK, out)
}

func (s *Server) handleCreatePeriod(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Year             int    `json:"year"`
		Month            int    `json:"month"`
		CopyFromPeriodID *int64 `json:"copyFromPeriodId"`
	}
	if err := DecodeJSON(r, &body); err != nil {
		badRequest(w, err)
		return
	}
	ctx := r.Context()
	// Creating a period is open to any signed-in user while the years registry
	// itself is admin-gated, so validate before touching either — an unbounded
	// year here was a way around that gate.
	if body.Year < 2000 || body.Year > 2100 {
		Error(w, http.StatusBadRequest, "bad_request", "year out of range")
		return
	}
	if body.Month < 1 || body.Month > 12 {
		Error(w, http.StatusBadRequest, "bad_request", "month out of range")
		return
	}

	if locked, err := isYearLocked(ctx, s.pool, body.Year); err != nil {
		dbError(w, "handleCreatePeriod year lock", err)
		return
	} else if locked {
		Error(w, http.StatusConflict, "year_locked", "year is locked")
		return
	}

	if body.CopyFromPeriodID == nil {
		if srcID, found := findTemplateSourcePeriod(ctx, s.pool, int64(body.Year), int64(body.Month), 0); found {
			body.CopyFromPeriodID = &srcID
		}
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		Error(w, http.StatusInternalServerError, "db_error", "could not start transaction")
		return
	}
	defer tx.Rollback(ctx)

	if _, err := tx.Exec(ctx, `INSERT INTO years (year) VALUES ($1) ON CONFLICT DO NOTHING`, body.Year); err != nil {
		dbError(w, "handleCreatePeriod years", err)
		return
	}

	var id int64
	if err := tx.QueryRow(ctx, `INSERT INTO periods (year, month) VALUES ($1, $2) RETURNING id`, body.Year, body.Month).Scan(&id); err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == pgUniqueViolation {
			Error(w, http.StatusConflict, "already_exists", "period already exists for that month")
			return
		}
		dbError(w, "handleCreatePeriod", err)
		return
	}
	if body.CopyFromPeriodID != nil {
		src := *body.CopyFromPeriodID
		if err := s.copyPeriodTemplate(ctx, tx, id, src, body.Year, body.Month); err != nil {
			dbError(w, "handleCreatePeriod", err)
			return
		}
	}
	if err := tx.Commit(ctx); err != nil {
		Error(w, http.StatusInternalServerError, "db_error", "commit failed")
		return
	}
	type out struct {
		ID     int64  `json:"id"`
		Year   int    `json:"year"`
		Month  int    `json:"month"`
		Status string `json:"status"`
	}
	var o out
	if err := s.pool.QueryRow(ctx, `SELECT id,year,month,status FROM periods WHERE id=$1`, id).Scan(&o.ID, &o.Year, &o.Month, &o.Status); err != nil {
		dbError(w, "handleCreatePeriod", err)
		return
	}
	JSON(w, http.StatusCreated, o)
}

func (s *Server) handleGetPeriodOverview(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt64(r, "id")
	if !ok {
		Error(w, http.StatusBadRequest, "bad_request", "invalid id")
		return
	}
	ctx := r.Context()

	type period struct {
		ID       int64   `json:"id"`
		Year     int     `json:"year"`
		Month    int     `json:"month"`
		Status   string  `json:"status"`
		ClosedAt *string `json:"closedAt,omitempty"`
	}
	var p period
	var ca *time.Time
	if err := s.pool.QueryRow(ctx, `SELECT id,year,month,status,closed_at FROM periods WHERE id=$1`, id).
		Scan(&p.ID, &p.Year, &p.Month, &p.Status, &ca); err != nil {
		Error(w, http.StatusNotFound, "not_found", "period not found")
		return
	}
	if ca != nil {
		ts := ca.Format(time.RFC3339)
		p.ClosedAt = &ts
	}

	type income struct {
		ID                     int64   `json:"id"`
		SourceID               *int64  `json:"sourceId,omitempty"`
		Label                  *string `json:"label,omitempty"`
		AmountCents            int64   `json:"amountCents"`
		EntryType              string  `json:"entryType"`
		Notes                  string  `json:"notes"`
		SortOrder              int     `json:"sortOrder"`
		IsItemized             bool    `json:"isItemized"`
		TransactionsTotalCents int64   `json:"transactionsTotalCents"`
		EffectiveCents         int64   `json:"effectiveCents"`
	}
	incRows, err := s.pool.Query(ctx, `
		SELECT ie.id, ie.source_id, ie.label, ie.amount_cents, ie.entry_type, ie.notes, ie.sort_order,
		  COALESCE(isrc.is_itemized,false),
		  COALESCE((SELECT SUM(it.amount_cents) FROM income_transactions it WHERE it.period_id=ie.period_id AND it.source_id=ie.source_id),0)
		FROM income_entries ie
		LEFT JOIN income_sources isrc ON isrc.id = ie.source_id
		WHERE ie.period_id=$1 ORDER BY ie.sort_order,ie.id`, id)
	if err != nil {
		dbError(w, "handleGetPeriodOverview", err)
		return
	}
	incomes := make([]income, 0)
	var incomeTotal int64
	for incRows.Next() {
		var e income
		if err := incRows.Scan(&e.ID, &e.SourceID, &e.Label, &e.AmountCents, &e.EntryType, &e.Notes, &e.SortOrder, &e.IsItemized, &e.TransactionsTotalCents); err != nil {
			incRows.Close()
			dbError(w, "handleGetPeriodOverview scan", err)
			return
		}
		if e.IsItemized {
			e.EffectiveCents = e.TransactionsTotalCents
		} else {
			e.EffectiveCents = e.AmountCents
		}
		incomeTotal += e.EffectiveCents
		incomes = append(incomes, e)
	}
	incRows.Close()
	// The totals are accumulated in-loop: a mid-stream failure would otherwise
	// be served as a smaller-but-plausible income total under a 200.
	if err := incRows.Err(); err != nil {
		dbError(w, "handleGetPeriodOverview incomes", err)
		return
	}

	type budgetLine struct {
		ID                     int64   `json:"id"`
		CategoryID             *int64  `json:"categoryId,omitempty"`
		Label                  *string `json:"label,omitempty"`
		AmountCents            int64   `json:"amountCents"`
		TracksTransactions     bool    `json:"tracksTransactions"`
		TransactionsTotalCents int64   `json:"transactionsTotalCents"`
		EffectiveCents         int64   `json:"effectiveCents"`
		SortOrder              int     `json:"sortOrder"`
		TargetCents            int64   `json:"targetCents"`
	}
	blRows, err := s.pool.Query(ctx, `
		SELECT bl.id, bl.category_id, bl.label, bl.amount_cents, bl.tracks_transactions, bl.sort_order,
		  COALESCE((SELECT SUM(t.amount_cents) FROM transactions t JOIN category_rollup cr ON cr.member_id=t.category_id WHERE t.period_id=bl.period_id AND cr.category_id=bl.category_id),0),
		  COALESCE(c.default_amount_cents,0), bl.target_cents_at_close
		FROM budget_lines bl LEFT JOIN categories c ON c.id = bl.category_id WHERE bl.period_id=$1 ORDER BY bl.sort_order,bl.id`, id)
	if err != nil {
		dbError(w, "handleGetPeriodOverview", err)
		return
	}
	lines := make([]budgetLine, 0)
	var expenseTotal int64
	for blRows.Next() {
		var bl budgetLine
		var defaultAmountCents int64
		var targetCentsAtClose *int64
		if err := blRows.Scan(&bl.ID, &bl.CategoryID, &bl.Label, &bl.AmountCents, &bl.TracksTransactions, &bl.SortOrder, &bl.TransactionsTotalCents, &defaultAmountCents, &targetCentsAtClose); err != nil {
			blRows.Close()
			dbError(w, "handleGetPeriodOverview scan", err)
			return
		}
		if p.Status == "closed" && targetCentsAtClose != nil {
			bl.TargetCents = *targetCentsAtClose
		} else {
			bl.TargetCents = defaultAmountCents
		}
		if bl.TracksTransactions {
			bl.EffectiveCents = bl.TransactionsTotalCents
		} else {
			bl.EffectiveCents = bl.AmountCents
		}
		expenseTotal += bl.EffectiveCents
		lines = append(lines, bl)
	}
	blRows.Close()
	if err := blRows.Err(); err != nil {
		dbError(w, "handleGetPeriodOverview budget lines", err)
		return
	}

	var withdrawalsTotal int64
	if err := s.pool.QueryRow(ctx, `SELECT `+domain.BookedWithdrawalsForPeriodSQL("$1"), id).Scan(&withdrawalsTotal); err != nil {
		dbError(w, "handleGetPeriodOverview withdrawals", err)
		return
	}
	savingsWithdrawals, err := bookedWithdrawals(ctx, s.pool, id)
	if err != nil {
		dbError(w, "handleGetPeriodOverview withdrawal list", err)
		return
	}
	savingsDeposits, err := bookedDeposits(ctx, s.pool, id)
	if err != nil {
		dbError(w, "handleGetPeriodOverview deposit list", err)
		return
	}
	var depositsTotal int64
	for _, sd := range savingsDeposits {
		depositsTotal += sd.AmountCents
	}
	surplus := domain.ComputeSurplus(incomeTotal, expenseTotal, withdrawalsTotal)

	type split struct {
		PotID          int64  `json:"potId"`
		PotName        string `json:"potName"`
		PotKind        string `json:"potKind"`
		Percentage     string `json:"percentage"`
		ProjectedCents int64  `json:"projectedCents"`
	}
	spRows, err := s.pool.Query(ctx, `
		SELECT ps.pot_id, p.name, p.kind, ps.percentage
		FROM pot_splits ps JOIN pots p ON p.id=ps.pot_id
		WHERE ps.period_id=$1 ORDER BY p.sort_order,p.id`, id)
	if err != nil {
		dbError(w, "handleGetPeriodOverview", err)
		return
	}
	splits := make([]split, 0)
	var splitPctTotal float64
	var splitInputs []domain.PotSplitInput
	for spRows.Next() {
		var sp split
		var pct float64
		if err := spRows.Scan(&sp.PotID, &sp.PotName, &sp.PotKind, &pct); err != nil {
			spRows.Close()
			dbError(w, "handleGetPeriodOverview scan", err)
			return
		}
		sp.Percentage = strconv.FormatFloat(pct, 'f', 2, 64)
		splitPctTotal += pct
		splitInputs = append(splitInputs, domain.PotSplitInput{PotID: sp.PotID, Percentage: pct})
		splits = append(splits, sp)
	}
	spRows.Close()
	if err := spRows.Err(); err != nil {
		dbError(w, "handleGetPeriodOverview splits", err)
		return
	}
	allocs := domain.LargestRemainderSplit(surplus, splitInputs)
	for i := range splits {
		if i < len(allocs) {
			splits[i].ProjectedCents = allocs[i].AmountCents
		}
	}

	JSON(w, http.StatusOK, map[string]any{
		"period":                p,
		"incomes":               incomes,
		"incomeTotalCents":      incomeTotal,
		"budgetLines":           lines,
		"expenseTotalCents":     expenseTotal,
		"withdrawalsTotalCents": withdrawalsTotal,
		"savingsWithdrawals":    savingsWithdrawals,
		"depositsTotalCents":    depositsTotal,
		"savingsDeposits":       savingsDeposits,
		"surplusCents":          surplus,
		"splits":                splits,
		"splitPercentageTotal":  strconv.FormatFloat(splitPctTotal, 'f', 2, 64),
	})
}

// savingsWithdrawal is a savings withdrawal booked into a period: a pot withdrawal
// (Kind "pot") or a kid withdrawal (Kind "kid", with the kid's owner). The
// fields of the other kind are null. AmountCents is positive here; the ledgers
// store it negative.
type savingsWithdrawal struct {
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
}

// bookedWithdrawals lists the savings withdrawals booked into a period, pot and
// kid rows together, oldest first.
func bookedWithdrawals(ctx context.Context, q interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}, periodID int64) ([]savingsWithdrawal, error) {
	rows, err := q.Query(ctx, `
		SELECT u.id, u.kind, u.pot_id, u.pot_name, u.kid_id, u.kid_name, u.owner, u.amount_cents, u.description, u.entry_date
		FROM (
		  SELECT pl.id, 'pot' AS kind, pl.pot_id, pt.name AS pot_name, NULL::bigint AS kid_id, NULL::text AS kid_name, NULL::text AS owner,
		    -pl.amount_cents AS amount_cents, pl.description, pl.entry_date
		  FROM pot_ledger pl JOIN pots pt ON pt.id=pl.pot_id
		  WHERE pl.period_id=$1 AND pl.entry_type='withdrawal'
		  UNION ALL
		  SELECT kl.id, 'kid', NULL::bigint, NULL::text, kl.kid_id, k.name, kl.owner,
		    -kl.amount_cents, kl.description, kl.entry_date
		  FROM kid_savings_ledger kl JOIN kids k ON k.id=kl.kid_id
		  WHERE kl.period_id=$1 AND kl.entry_type='withdrawal'
		) u
		ORDER BY u.entry_date, u.kind, u.id`, periodID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]savingsWithdrawal, 0)
	for rows.Next() {
		var sw savingsWithdrawal
		var d time.Time
		if err := rows.Scan(&sw.ID, &sw.Kind, &sw.PotID, &sw.PotName, &sw.KidID, &sw.KidName, &sw.Owner, &sw.AmountCents, &sw.Description, &d); err != nil {
			return nil, err
		}
		sw.EntryDate = d.Format("2006-01-02")
		out = append(out, sw)
	}
	return out, rows.Err()
}

func (s *Server) handleClosePeriod(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt64(r, "id")
	if !ok {
		Error(w, http.StatusBadRequest, "bad_request", "invalid id")
		return
	}
	ctx := r.Context()

	var preYear, preMonth int
	var preStatus string
	if err := s.pool.QueryRow(ctx, `SELECT year, month, status FROM periods WHERE id=$1`, id).
		Scan(&preYear, &preMonth, &preStatus); err != nil {
		Error(w, http.StatusNotFound, "not_found", "period not found")
		return
	}
	if locked, err := isYearLocked(ctx, s.pool, preYear); err != nil {
		dbError(w, "handleClosePeriod", err)
		return
	} else if locked {
		Error(w, http.StatusConflict, "year_locked", "year is locked")
		return
	}
	nextYear, nextMonth := nextPeriodOf(preYear, preMonth)
	var nextStatus string
	if err := s.pool.QueryRow(ctx, `SELECT status FROM periods WHERE year=$1 AND month=$2`, nextYear, nextMonth).
		Scan(&nextStatus); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		dbError(w, "handleClosePeriod", err)
		return
	}
	if nextStatus == "closed" {
		Error(w, http.StatusConflict, "next_period_closed", "cannot close: next period is already closed")
		return
	}
	// Months close in order. Closing this one first would leave the month
	// before it stuck open: its own close has to write a carryover into this
	// month, which by then is closed.
	prevYear, prevMonth := previousPeriodOf(preYear, preMonth)
	var prevStatus string
	if err := s.pool.QueryRow(ctx, `SELECT status FROM periods WHERE year=$1 AND month=$2`, prevYear, prevMonth).
		Scan(&prevStatus); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		dbError(w, "handleClosePeriod", err)
		return
	}
	if prevStatus == "open" {
		Error(w, http.StatusConflict, "previous_period_open",
			fmt.Sprintf("cannot close: %04d-%02d is still open; close that month first", prevYear, prevMonth))
		return
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		Error(w, http.StatusInternalServerError, "db_error", "could not start transaction")
		return
	}
	defer tx.Rollback(ctx)

	var status string
	var periodYear, periodMonth int
	if err := tx.QueryRow(ctx, `SELECT status, year, month FROM periods WHERE id=$1 FOR UPDATE`, id).
		Scan(&status, &periodYear, &periodMonth); err != nil {
		Error(w, http.StatusNotFound, "not_found", "period not found")
		return
	}
	if status == "closed" {
		Error(w, http.StatusConflict, "period_already_closed", "already closed")
		return
	}
	expected, err := ledger.ExpectedItems(ctx, tx, id)
	if err != nil {
		dbError(w, "handleClosePeriod expected items", err)
		return
	}
	if len(expected) > 0 {
		ErrorWithDetails(w, http.StatusConflict, "expected_transactions",
			fmt.Sprintf("cannot close: %d expected transactions must be marked paid or deleted first", len(expected)),
			map[string]any{"items": expected})
		return
	}
	carryYear, carryMonth := nextPeriodOf(periodYear, periodMonth)

	incomeTotal, expenseTotal, withdrawalsTotal, err := ledger.PeriodTotals(ctx, tx, id)
	if err != nil {
		dbError(w, "handleClosePeriod", err)
		return
	}
	surplus := domain.ComputeSurplus(incomeTotal, expenseTotal, withdrawalsTotal)

	type splitRow struct {
		PotID int64
		Pct   float64
		Kind  string
	}
	// archived_at IS NULL is the same filter handleGetPotBalances and the year
	// summary use: allocating into an archived pot puts money somewhere no
	// screen ever sums it. If that drops the total below 100% the close is
	// refused by the split validation below instead of quietly paying out less.
	spRows, err := tx.Query(ctx, `SELECT ps.pot_id, ps.percentage, p.kind FROM pot_splits ps JOIN pots p ON p.id=ps.pot_id WHERE ps.period_id=$1 AND p.archived_at IS NULL ORDER BY p.sort_order,p.id`, id)
	if err != nil {
		dbError(w, "handleClosePeriod", err)
		return
	}
	var rawSplits []splitRow
	for spRows.Next() {
		var sr splitRow
		if err := spRows.Scan(&sr.PotID, &sr.Pct, &sr.Kind); err != nil {
			spRows.Close()
			dbError(w, "handleClosePeriod", err)
			return
		}
		rawSplits = append(rawSplits, sr)
	}
	spRows.Close()
	if err := spRows.Err(); err != nil {
		dbError(w, "handleClosePeriod", err)
		return
	}

	inputs := make([]domain.PotSplitInput, len(rawSplits))
	hasCarryoverSplit := false
	for i, sr := range rawSplits {
		inputs[i] = domain.PotSplitInput{PotID: sr.PotID, Percentage: sr.Pct}
		if sr.Kind == "carryover" {
			hasCarryoverSplit = true
		}
	}

	// domain.LargestRemainderSplit returns nothing for an empty or
	// under-/over-100% split set, so without these guards the allocation loop
	// below simply never runs: the period closes with 204 while the whole
	// surplus disappears — no pot_ledger rows, no carryover income entry in
	// the next month. The importer's close has always refused both (see
	// importer.closePeriod); the HTTP close has to as well.
	if len(rawSplits) == 0 {
		if surplus != 0 {
			Error(w, http.StatusConflict, "no_pot_splits",
				"cannot close: this period has a surplus but no pot splits to allocate it to")
			return
		}
	} else if err := domain.ValidateSplits(inputs); err != nil {
		Error(w, http.StatusConflict, "split_percentage_not_100",
			"cannot close: pot splits must total 100%")
		return
	}

	// A December close writes its carryover into January of the *next* year,
	// which locks independently of this one — a year can be locked while it
	// still has no periods at all, and the check above only covered this
	// period's own year.
	if hasCarryoverSplit && carryYear != periodYear {
		var nextYearLocked bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM locked_years WHERE year=$1)`, carryYear).Scan(&nextYearLocked); err != nil {
			dbError(w, "handleClosePeriod next year lock", err)
			return
		}
		if nextYearLocked {
			Error(w, http.StatusConflict, "year_locked", "cannot close: the next year is locked")
			return
		}
	}

	allocs := domain.LargestRemainderSplit(surplus, inputs)

	today := time.Now().Format("2006-01-02")

	for i, a := range allocs {
		_, err = tx.Exec(ctx,
			`INSERT INTO pot_ledger (pot_id,period_id,source_period_id,entry_type,amount_cents,description,entry_date)
			 VALUES ($1,$2,$2,'allocation',$3,'Monthly allocation',$4)`,
			a.PotID, id, a.AmountCents, today)
		if err != nil {
			dbError(w, "handleClosePeriod", err)
			return
		}
		if rawSplits[i].Kind == "carryover" {
			// The sidebar's year list reads the years registry, not the
			// periods table — without this a December close creates a January
			// period nobody can navigate to.
			if carryYear != periodYear {
				if _, err := tx.Exec(ctx, `INSERT INTO years (year) VALUES ($1) ON CONFLICT DO NOTHING`, carryYear); err != nil {
					dbError(w, "handleClosePeriod years", err)
					return
				}
			}
			var nextPeriodID int64
			if err := tx.QueryRow(ctx, `INSERT INTO periods (year,month) VALUES ($1,$2) ON CONFLICT (year,month) DO UPDATE SET year=EXCLUDED.year RETURNING id`, carryYear, carryMonth).Scan(&nextPeriodID); err != nil {
				dbError(w, "handleClosePeriod", err)
				return
			}

			// Template copy: only if next period has no budget_lines yet (idempotency)
			var hasBudgetLines bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM budget_lines WHERE period_id=$1)`, nextPeriodID).Scan(&hasBudgetLines); err != nil {
				dbError(w, "handleClosePeriod", err)
				return
			}
			if !hasBudgetLines {
				if srcID, found := findTemplateSourcePeriod(ctx, tx, int64(carryYear), int64(carryMonth), nextPeriodID); found {
					if err := s.copyPeriodTemplate(ctx, tx, nextPeriodID, srcID, carryYear, carryMonth); err != nil {
						dbError(w, "handleClosePeriod", err)
						return
					}
				}
			}

			if _, err := tx.Exec(ctx, `INSERT INTO pot_ledger (pot_id,period_id,source_period_id,entry_type,amount_cents,description,entry_date) VALUES ($1,$2,$3,'carryover_out',$4,'Carryover out',$5)`,
				a.PotID, nextPeriodID, id, -a.AmountCents, today); err != nil {
				dbError(w, "handleClosePeriod", err)
				return
			}
			months := []string{"", "Januari", "Februari", "Maart", "April", "Mei", "Juni", "Juli", "Augustus", "September", "Oktober", "November", "December"}
			monthName := ""
			if periodMonth >= 1 && periodMonth <= 12 {
				monthName = months[periodMonth]
			}
			if _, err := tx.Exec(ctx, `INSERT INTO income_entries (period_id,source_id,label,amount_cents,entry_type,source_period_id,notes,sort_order) VALUES ($1,NULL,$2,$3,'carryover',$4,'',0)`,
				nextPeriodID, "Doorlopen maand "+monthName, a.AmountCents, id); err != nil {
				dbError(w, "handleClosePeriod", err)
				return
			}
		}
	}

	if _, err := tx.Exec(ctx, `UPDATE budget_lines SET target_cents_at_close = COALESCE((SELECT default_amount_cents FROM categories WHERE id = budget_lines.category_id), 0) WHERE period_id = $1`, id); err != nil {
		dbError(w, "handleClosePeriod", err)
		return
	}
	if _, err := tx.Exec(ctx, `UPDATE periods SET status='closed', closed_at=now() WHERE id=$1`, id); err != nil {
		dbError(w, "handleClosePeriod", err)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		dbError(w, "handleClosePeriod", err)
		return
	}
	s.auditLog(ctx, "period.close", "period", id, map[string]any{"year": periodYear, "month": periodMonth, "surplusCents": surplus})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleReopenPeriod(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt64(r, "id")
	if !ok {
		Error(w, http.StatusBadRequest, "bad_request", "invalid id")
		return
	}
	ctx := r.Context()

	var year, month int
	var currentStatus string
	if err := s.pool.QueryRow(ctx, `SELECT year,month,status FROM periods WHERE id=$1`, id).Scan(&year, &month, &currentStatus); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			Error(w, http.StatusNotFound, "not_found", "period not found")
			return
		}
		dbError(w, "handleReopenPeriod", err)
		return
	}
	if currentStatus == "open" {
		Error(w, http.StatusConflict, "period_already_open", "period is already open")
		return
	}
	if locked, err := isYearLocked(ctx, s.pool, year); err != nil {
		dbError(w, "handleReopenPeriod year lock", err)
		return
	} else if locked {
		Error(w, http.StatusConflict, "year_locked", "year is locked")
		return
	}
	nextYear, nextMonth := nextPeriodOf(year, month)
	var nextStatus string
	// A swallowed error here reads as an empty status, which passes the guard
	// below and goes on to delete the next period's carryover rows.
	if err := s.pool.QueryRow(ctx, `SELECT status FROM periods WHERE year=$1 AND month=$2`, nextYear, nextMonth).
		Scan(&nextStatus); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		dbError(w, "handleReopenPeriod next period", err)
		return
	}
	if nextStatus == "closed" {
		Error(w, http.StatusConflict, "next_period_closed", "cannot reopen: next period is closed")
		return
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		Error(w, http.StatusInternalServerError, "db_error", "could not start transaction")
		return
	}
	defer tx.Rollback(ctx)
	// Re-read the status under a row lock: the check above ran on the pool,
	// so a close that committed in between would otherwise have its freshly
	// written allocation rows deleted while the period stays marked closed —
	// or, the other way round, leave this period open with them still in place.
	if err := tx.QueryRow(ctx, `SELECT status FROM periods WHERE id=$1 FOR UPDATE`, id).Scan(&currentStatus); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			Error(w, http.StatusNotFound, "not_found", "period not found")
			return
		}
		dbError(w, "handleReopenPeriod lock", err)
		return
	}
	if currentStatus == "open" {
		Error(w, http.StatusConflict, "period_already_open", "period is already open")
		return
	}
	// A December close writes its carryover into January of the *next* year,
	// and the deletes below reach into it. That year locks independently of
	// this one, so the check above on this period's own year does not cover
	// it — handleClosePeriod guards the same destination explicitly.
	if nextYear != year {
		var carryRowsInNextYear bool
		if err := tx.QueryRow(ctx, `
			SELECT EXISTS(
				SELECT 1 FROM income_entries ie JOIN periods p ON p.id = ie.period_id
				WHERE ie.entry_type='carryover' AND ie.source_period_id=$1 AND p.year=$2
				UNION ALL
				SELECT 1 FROM pot_ledger pl JOIN periods p ON p.id = pl.period_id
				WHERE pl.source_period_id=$1 AND p.year=$2)`, id, nextYear).Scan(&carryRowsInNextYear); err != nil {
			dbError(w, "handleReopenPeriod next year carryover", err)
			return
		}
		if carryRowsInNextYear {
			var nextYearLocked bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM locked_years WHERE year=$1)`, nextYear).Scan(&nextYearLocked); err != nil {
				dbError(w, "handleReopenPeriod next year lock", err)
				return
			}
			if nextYearLocked {
				Error(w, http.StatusConflict, "year_locked", "cannot reopen: the next year is locked")
				return
			}
		}
	}
	if _, err := tx.Exec(ctx, `DELETE FROM pot_ledger WHERE source_period_id=$1`, id); err != nil {
		dbError(w, "handleReopenPeriod", err)
		return
	}
	if _, err := tx.Exec(ctx, `DELETE FROM income_entries WHERE entry_type='carryover' AND source_period_id=$1`, id); err != nil {
		dbError(w, "handleReopenPeriod", err)
		return
	}
	if _, err := tx.Exec(ctx, `UPDATE budget_lines SET target_cents_at_close = NULL WHERE period_id = $1`, id); err != nil {
		dbError(w, "handleReopenPeriod", err)
		return
	}
	if _, err := tx.Exec(ctx, `UPDATE periods SET status='open', closed_at=NULL WHERE id=$1`, id); err != nil {
		dbError(w, "handleReopenPeriod", err)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		dbError(w, "handleReopenPeriod", err)
		return
	}
	s.auditLog(ctx, "period.reopen", "period", id, map[string]any{"year": year, "month": month})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleDeletePeriod(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt64(r, "id")
	if !ok {
		Error(w, http.StatusBadRequest, "bad_request", "invalid id")
		return
	}
	if !s.requireFreshReauth(w, r) {
		return
	}

	ctx := r.Context()
	var year, month int
	var status string
	if err := s.pool.QueryRow(ctx, `SELECT year,month,status FROM periods WHERE id=$1`, id).Scan(&year, &month, &status); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			Error(w, http.StatusNotFound, "not_found", "period not found")
			return
		}
		dbError(w, "handleDeletePeriod", err)
		return
	}
	if status == "closed" {
		Error(w, http.StatusConflict, "period_closed", "cannot delete a closed period; reopen it first")
		return
	}
	if locked, err := isYearLocked(ctx, s.pool, year); err != nil {
		dbError(w, "handleDeletePeriod year lock", err)
		return
	} else if locked {
		Error(w, http.StatusConflict, "year_locked", "year is locked")
		return
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		Error(w, http.StatusInternalServerError, "db_error", "could not start transaction")
		return
	}
	defer tx.Rollback(ctx)
	// Re-read under a row lock — the status check above ran on the pool and a
	// close committing in between would otherwise have its period deleted out
	// from under it.
	if err := tx.QueryRow(ctx, `SELECT status FROM periods WHERE id=$1 FOR UPDATE`, id).Scan(&status); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			Error(w, http.StatusNotFound, "not_found", "period not found")
			return
		}
		dbError(w, "handleDeletePeriod lock", err)
		return
	}
	if status == "closed" {
		Error(w, http.StatusConflict, "period_closed", "cannot delete a closed period; reopen it first")
		return
	}

	// A closed predecessor writes its carryover into this period as an income
	// entry plus a carryover_out ledger row. Both are scoped to this period and
	// cascade away with it, but the matching allocation row is scoped to the
	// predecessor and survives — leaving the carryover pot holding money that
	// no longer exists as income anywhere. Reopening the predecessor first
	// unwinds all three rows together.
	var hasCarryoverIn bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM income_entries WHERE period_id=$1 AND entry_type='carryover')`, id).Scan(&hasCarryoverIn); err != nil {
		dbError(w, "handleDeletePeriod carryover", err)
		return
	}
	if hasCarryoverIn {
		Error(w, http.StatusConflict, "carryover_present", "cannot delete: the previous period's carryover lands here; reopen the previous period first")
		return
	}

	// The cascade also removes savings rows dated by this period's transactions
	// and booked withdrawals; one dated in another year that is locked must hold.
	cascadeYears, err := ledger.PeriodCascadeEntryYears(ctx, tx, []int64{id})
	if err != nil {
		dbError(w, "handleDeletePeriod cascade", err)
		return
	}
	if lockedYear, err := ledger.FirstLockedYear(ctx, tx, cascadeYears); err != nil {
		dbError(w, "handleDeletePeriod cascade lock", err)
		return
	} else if lockedYear != 0 {
		Error(w, http.StatusConflict, "year_locked", "cannot delete: a savings row it would remove is dated in a locked year")
		return
	}

	if _, err := tx.Exec(ctx, `DELETE FROM periods WHERE id=$1`, id); err != nil {
		dbError(w, "handleDeletePeriod", err)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		dbError(w, "handleDeletePeriod commit", err)
		return
	}
	s.auditLog(ctx, "period.delete", "period", id, map[string]any{"year": year, "month": month})
	w.WriteHeader(http.StatusNoContent)
}

// handleListAuditLog supports keyset pagination (before=<id>, walking
// backwards through id DESC — id order tracks created_at order since both
// are monotonic on insert, and it sidesteps created_at tie-breaking) plus
// optional filters. All filters are exact match except the date range,
// which are applied server-side so the audit-log UI never has to page
// through everything client-side to find a narrow slice.
func (s *Server) handleListAuditLog(w http.ResponseWriter, r *http.Request) {
	type row struct {
		ID         int64   `json:"id"`
		CreatedAt  string  `json:"createdAt"`
		UserEmail  *string `json:"userEmail,omitempty"`
		Action     string  `json:"action"`
		EntityType *string `json:"entityType,omitempty"`
		EntityID   *int64  `json:"entityId,omitempty"`
		Details    *string `json:"details,omitempty"`
	}

	q := r.URL.Query()
	limit := 50
	if v, err := strconv.Atoi(q.Get("limit")); err == nil && v > 0 && v <= 200 {
		limit = v
	}

	conds := []string{}
	args := []any{}
	arg := func(v any) string {
		args = append(args, v)
		return "$" + strconv.Itoa(len(args))
	}

	if v := q.Get("before"); v != "" {
		if beforeID, err := strconv.ParseInt(v, 10, 64); err == nil {
			conds = append(conds, "id < "+arg(beforeID))
		}
	}
	if v := q.Get("action"); v != "" {
		conds = append(conds, "action = "+arg(v))
	}
	if v := q.Get("entityType"); v != "" {
		conds = append(conds, "entity_type = "+arg(v))
	}
	if v := q.Get("userEmail"); v != "" {
		conds = append(conds, "user_email = "+arg(v))
	}
	// Validate the date bounds in Go: passed straight through they reach
	// Postgres as an untyped string and anything unparseable comes back as a
	// raw cast error under a 500 instead of a 400.
	if v := q.Get("from"); v != "" {
		if _, err := time.Parse("2006-01-02", v); err != nil {
			Error(w, http.StatusBadRequest, "bad_request", "invalid from date, expected YYYY-MM-DD")
			return
		}
		conds = append(conds, "created_at >= "+arg(v)+"::date")
	}
	if v := q.Get("to"); v != "" {
		if _, err := time.Parse("2006-01-02", v); err != nil {
			Error(w, http.StatusBadRequest, "bad_request", "invalid to date, expected YYYY-MM-DD")
			return
		}
		conds = append(conds, "created_at < ("+arg(v)+"::date + interval '1 day')")
	}

	where := ""
	if len(conds) > 0 {
		where = "WHERE " + strings.Join(conds, " AND ")
	}
	args = append(args, limit)
	query := fmt.Sprintf(`
		SELECT id, created_at, user_email, action, entity_type, entity_id, details::text
		FROM audit_log %s ORDER BY id DESC LIMIT $%d`, where, len(args))

	rows, err := s.pool.Query(r.Context(), query, args...)
	if err != nil {
		dbError(w, "handleListAuditLog", err)
		return
	}
	defer rows.Close()
	out := make([]row, 0)
	for rows.Next() {
		var ro row
		var ts time.Time
		if err := rows.Scan(&ro.ID, &ts, &ro.UserEmail, &ro.Action, &ro.EntityType, &ro.EntityID, &ro.Details); err != nil {
			dbError(w, "handleListAuditLog scan", err)
			return
		}
		ro.CreatedAt = ts.Format(time.RFC3339)
		out = append(out, ro)
	}
	if err := rows.Err(); err != nil {
		dbError(w, "handleListAuditLog", err)
		return
	}
	JSON(w, http.StatusOK, out)
}

// ── Income entries ───────────────────────────────────────────────

func (s *Server) handleCreateIncomeEntry(w http.ResponseWriter, r *http.Request) {
	periodID, ok := pathInt64(r, "id")
	if !ok {
		Error(w, http.StatusBadRequest, "bad_request", "invalid id")
		return
	}
	if !isPeriodWritable(r.Context(), s.pool, w, periodID) {
		return
	}
	var body struct {
		SourceID    *int64  `json:"sourceId"`
		Label       *string `json:"label"`
		AmountCents int64   `json:"amountCents"`
		Notes       string  `json:"notes"`
		SortOrder   int     `json:"sortOrder"`
	}
	if err := DecodeJSON(r, &body); err != nil {
		badRequest(w, err)
		return
	}
	if err := validateAmountCents(body.AmountCents); err != nil {
		Error(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	var id int64
	if err := s.pool.QueryRow(r.Context(),
		`INSERT INTO income_entries (period_id,source_id,label,amount_cents,entry_type,notes,sort_order) VALUES ($1,$2,$3,$4,'normal',$5,$6) RETURNING id`,
		periodID, body.SourceID, body.Label, body.AmountCents, body.Notes, body.SortOrder).Scan(&id); err != nil {
		mapDBError(w, "handleCreateIncomeEntry", err)
		return
	}
	JSON(w, http.StatusCreated, map[string]any{"id": id, "periodId": periodID, "sourceId": body.SourceID, "label": body.Label, "amountCents": body.AmountCents, "entryType": "normal", "notes": body.Notes, "sortOrder": body.SortOrder})
}

// carryoverEntryRefused answers 409 for the income entry a close writes into
// the next month. It mirrors that close's carryover_out ledger row, so it only
// changes by reopening the month it came from.
func carryoverEntryRefused(w http.ResponseWriter, entryType string) bool {
	if entryType != "carryover" {
		return false
	}
	Error(w, http.StatusConflict, "carryover_entry",
		"the carryover entry comes from closing the previous month; reopen that month to change it")
	return true
}

func (s *Server) handleUpdateIncomeEntry(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt64(r, "id")
	if !ok {
		Error(w, http.StatusBadRequest, "bad_request", "invalid id")
		return
	}
	var body struct {
		Label       *string `json:"label"`
		AmountCents int64   `json:"amountCents"`
		Notes       string  `json:"notes"`
		SortOrder   int     `json:"sortOrder"`
	}
	if err := DecodeJSON(r, &body); err != nil {
		badRequest(w, err)
		return
	}
	if err := validateAmountCents(body.AmountCents); err != nil {
		Error(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	var periodID int64
	var entryType string
	if err := s.pool.QueryRow(r.Context(), `SELECT period_id, entry_type FROM income_entries WHERE id=$1`, id).Scan(&periodID, &entryType); err != nil {
		Error(w, http.StatusNotFound, "not_found", "income entry not found")
		return
	}
	if !isPeriodWritable(r.Context(), s.pool, w, periodID) {
		return
	}
	if carryoverEntryRefused(w, entryType) {
		return
	}
	if _, err := s.pool.Exec(r.Context(), `UPDATE income_entries SET label=$2,amount_cents=$3,notes=$4,sort_order=$5 WHERE id=$1`, id, body.Label, body.AmountCents, body.Notes, body.SortOrder); err != nil {
		dbError(w, "handleUpdateIncomeEntry", err)
		return
	}
	s.auditLog(r.Context(), "income_entry.update", "income_entry", id, map[string]any{"periodId": periodID, "label": body.Label, "amountCents": body.AmountCents})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleDeleteIncomeEntry(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt64(r, "id")
	if !ok {
		Error(w, http.StatusBadRequest, "bad_request", "invalid id")
		return
	}
	var periodID, amountCents int64
	var sourceID *int64
	var label *string
	var entryType string
	if err := s.pool.QueryRow(r.Context(), `SELECT period_id, source_id, amount_cents, label, entry_type FROM income_entries WHERE id=$1`, id).Scan(&periodID, &sourceID, &amountCents, &label, &entryType); err != nil {
		Error(w, http.StatusNotFound, "not_found", "income entry not found")
		return
	}
	if !isPeriodWritable(r.Context(), s.pool, w, periodID) {
		return
	}
	if carryoverEntryRefused(w, entryType) {
		return
	}
	if amountCents != 0 {
		Error(w, http.StatusConflict, "conflict", "income entry has a non-zero amount")
		return
	}
	if sourceID != nil {
		var txCount int64
		if err := s.pool.QueryRow(r.Context(), `SELECT count(*) FROM income_transactions WHERE period_id=$1 AND source_id=$2`, periodID, *sourceID).Scan(&txCount); err != nil {
			dbError(w, "handleDeleteIncomeEntry", err)
			return
		}
		if txCount > 0 {
			Error(w, http.StatusConflict, "conflict", "income entry has transactions")
			return
		}
	}
	if _, err := s.pool.Exec(r.Context(), `DELETE FROM income_entries WHERE id=$1`, id); err != nil {
		dbError(w, "handleDeleteIncomeEntry", err)
		return
	}
	s.auditLog(r.Context(), "income_entry.delete", "income_entry", id, map[string]any{"periodId": periodID, "sourceId": sourceID, "label": label, "amountCents": amountCents})
	w.WriteHeader(http.StatusNoContent)
}

// ── Budget lines ─────────────────────────────────────────────────

func (s *Server) handleCreateBudgetLine(w http.ResponseWriter, r *http.Request) {
	periodID, ok := pathInt64(r, "id")
	if !ok {
		Error(w, http.StatusBadRequest, "bad_request", "invalid id")
		return
	}
	if !isPeriodWritable(r.Context(), s.pool, w, periodID) {
		return
	}
	var body struct {
		CategoryID  *int64  `json:"categoryId"`
		Label       *string `json:"label"`
		AmountCents int64   `json:"amountCents"`
		SortOrder   int     `json:"sortOrder"`
	}
	if err := DecodeJSON(r, &body); err != nil {
		badRequest(w, err)
		return
	}
	if err := validateAmountCents(body.AmountCents); err != nil {
		Error(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if body.CategoryID != nil {
		var hasParent bool
		if err := s.pool.QueryRow(r.Context(), `SELECT parent_id IS NOT NULL FROM categories WHERE id=$1`, *body.CategoryID).Scan(&hasParent); err != nil {
			Error(w, http.StatusBadRequest, "bad_request", "invalid category")
			return
		}
		if hasParent {
			Error(w, http.StatusBadRequest, "bad_request", "cannot create a budget line for a child category; use its parent")
			return
		}
		// A child can still own a line from before it was nested. The parent's
		// line sums the child's transactions too, so both in one month would
		// count them twice.
		var childHasLine bool
		if err := s.pool.QueryRow(r.Context(), `
			SELECT EXISTS(
				SELECT 1 FROM budget_lines bl JOIN categories c ON c.id = bl.category_id
				WHERE bl.period_id=$1 AND c.parent_id=$2)`, periodID, *body.CategoryID).Scan(&childHasLine); err != nil {
			dbError(w, "handleCreateBudgetLine child lines", err)
			return
		}
		if childHasLine {
			Error(w, http.StatusConflict, "in_use",
				"a subcategory of this category already has a budget line in this month; remove that line first")
			return
		}
	}
	// tracksTransactions is never client-supplied — it always mirrors the
	// category's is_itemized flag at creation time, so a month can never
	// drift out of sync with its category's Settings-defined itemized state.
	var id int64
	var tracksTransactions bool
	if err := s.pool.QueryRow(r.Context(),
		`INSERT INTO budget_lines (period_id,category_id,label,amount_cents,tracks_transactions,sort_order)
		 VALUES ($1,$2,$3,$4,COALESCE((SELECT is_itemized FROM categories WHERE id=$2),false),$5)
		 RETURNING id, tracks_transactions`,
		periodID, body.CategoryID, body.Label, body.AmountCents, body.SortOrder).Scan(&id, &tracksTransactions); err != nil {
		mapDBError(w, "handleCreateBudgetLine", err)
		return
	}
	JSON(w, http.StatusCreated, map[string]any{"id": id, "periodId": periodID, "categoryId": body.CategoryID, "label": body.Label, "amountCents": body.AmountCents, "tracksTransactions": tracksTransactions, "sortOrder": body.SortOrder})
}

func (s *Server) handleUpdateBudgetLine(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt64(r, "id")
	if !ok {
		Error(w, http.StatusBadRequest, "bad_request", "invalid id")
		return
	}
	var body struct {
		Label              *string `json:"label"`
		AmountCents        int64   `json:"amountCents"`
		TracksTransactions bool    `json:"tracksTransactions"`
		SortOrder          int     `json:"sortOrder"`
	}
	if err := DecodeJSON(r, &body); err != nil {
		badRequest(w, err)
		return
	}
	if err := validateAmountCents(body.AmountCents); err != nil {
		Error(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	var periodID int64
	var categoryID *int64
	var wasTracking bool
	if err := s.pool.QueryRow(r.Context(), `SELECT period_id, category_id, tracks_transactions FROM budget_lines WHERE id=$1`, id).
		Scan(&periodID, &categoryID, &wasTracking); err != nil {
		Error(w, http.StatusNotFound, "not_found", "budget line not found")
		return
	}
	if !isPeriodWritable(r.Context(), s.pool, w, periodID) {
		return
	}
	// Turning tracking off would hide expected line items that still have to
	// be paid, so refuse while any exist for this line or its child categories.
	if wasTracking && !body.TracksTransactions && categoryID != nil {
		var hasExpected bool
		if err := s.pool.QueryRow(r.Context(), `
			SELECT EXISTS(
				SELECT 1 FROM transactions t
				JOIN category_rollup cr ON cr.member_id=t.category_id
				WHERE t.period_id=$1 AND cr.category_id=$2 AND t.status='expected')`,
			periodID, *categoryID).Scan(&hasExpected); err != nil {
			dbError(w, "handleUpdateBudgetLine expected check", err)
			return
		}
		if hasExpected {
			Error(w, http.StatusConflict, "expected_transactions_present",
				"cannot stop tracking transactions: this budget line has expected transactions")
			return
		}
		// Linked transactions book deposits into pots or kid savings; hiding the
		// line would leave those deposits without the expense that explains them.
		var hasLinked bool
		if err := s.pool.QueryRow(r.Context(), `
			SELECT EXISTS(
				SELECT 1 FROM transactions t
				JOIN category_rollup cr ON cr.member_id=t.category_id
				WHERE t.period_id=$1 AND cr.category_id=$2
				  AND (t.dest_pot_id IS NOT NULL OR t.dest_kid_id IS NOT NULL))`,
			periodID, *categoryID).Scan(&hasLinked); err != nil {
			dbError(w, "handleUpdateBudgetLine linked check", err)
			return
		}
		if hasLinked {
			Error(w, http.StatusConflict, "linked_transactions_present",
				"cannot stop tracking transactions: this budget line has transactions linked to savings")
			return
		}
	}
	if _, err := s.pool.Exec(r.Context(), `UPDATE budget_lines SET label=$2,amount_cents=$3,tracks_transactions=$4,sort_order=$5 WHERE id=$1`, id, body.Label, body.AmountCents, body.TracksTransactions, body.SortOrder); err != nil {
		dbError(w, "handleUpdateBudgetLine", err)
		return
	}
	s.auditLog(r.Context(), "budget_line.update", "budget_line", id, map[string]any{"periodId": periodID, "label": body.Label, "amountCents": body.AmountCents, "tracksTransactions": body.TracksTransactions})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleDeleteBudgetLine(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt64(r, "id")
	if !ok {
		Error(w, http.StatusBadRequest, "bad_request", "invalid id")
		return
	}
	// category_id is nullable (label-only lines); scanning it into a plain
	// int64 made pgx error on those rows, which surfaced as a 404 and left
	// them undeletable.
	var periodID, amountCents int64
	var categoryID *int64
	var label *string
	if err := s.pool.QueryRow(r.Context(), `SELECT period_id, category_id, amount_cents, label FROM budget_lines WHERE id=$1`, id).Scan(&periodID, &categoryID, &amountCents, &label); err != nil {
		Error(w, http.StatusNotFound, "not_found", "budget line not found")
		return
	}
	if !isPeriodWritable(r.Context(), s.pool, w, periodID) {
		return
	}
	if amountCents != 0 {
		Error(w, http.StatusConflict, "conflict", "budget line has a non-zero amount")
		return
	}
	if categoryID != nil {
		// Same category_rollup join the expense total uses: a child category's
		// transactions roll into its parent's line, so counting only exact
		// category_id matches let a parent line be deleted while the spend it
		// represented was booked on its children.
		var txCount int64
		if err := s.pool.QueryRow(r.Context(), `SELECT count(*) FROM transactions t JOIN category_rollup cr ON cr.member_id = t.category_id WHERE t.period_id=$1 AND cr.category_id=$2`, periodID, *categoryID).Scan(&txCount); err != nil {
			dbError(w, "handleDeleteBudgetLine", err)
			return
		}
		if txCount > 0 {
			Error(w, http.StatusConflict, "conflict", "budget line has transactions")
			return
		}
	}
	if _, err := s.pool.Exec(r.Context(), `DELETE FROM budget_lines WHERE id=$1`, id); err != nil {
		dbError(w, "handleDeleteBudgetLine", err)
		return
	}
	s.auditLog(r.Context(), "budget_line.delete", "budget_line", id, map[string]any{"periodId": periodID, "categoryId": categoryID, "label": label, "amountCents": amountCents})
	w.WriteHeader(http.StatusNoContent)
}

// ── Transactions ─────────────────────────────────────────────────

func (s *Server) handleListTransactions(w http.ResponseWriter, r *http.Request) {
	periodID, ok := pathInt64(r, "id")
	if !ok {
		Error(w, http.StatusBadRequest, "bad_request", "invalid id")
		return
	}
	var catID *int64
	if c := r.URL.Query().Get("categoryId"); c != "" {
		if v, err := strconv.ParseInt(c, 10, 64); err == nil {
			catID = &v
		}
	}
	type txRow struct {
		ID            int64                   `json:"id"`
		PeriodID      int64                   `json:"periodId"`
		CategoryID    int64                   `json:"categoryId"`
		AmountCents   int64                   `json:"amountCents"`
		Description   string                  `json:"description"`
		TxDate        *string                 `json:"txDate,omitempty"`
		Status        string                  `json:"status"`
		Destination   *ledger.DestinationView `json:"destination"`
		LinkedEntryID *int64                  `json:"linkedEntryId"`
	}
	const selectCols = `SELECT t.id,t.period_id,t.category_id,t.amount_cents,t.description,t.tx_date,t.status,
		t.dest_pot_id,dp.name,t.dest_kid_id,dk.name,t.dest_kid_owner,COALESCE(pl.id,kl.id)
		FROM transactions t
		LEFT JOIN pots dp ON dp.id=t.dest_pot_id
		LEFT JOIN kids dk ON dk.id=t.dest_kid_id
		LEFT JOIN pot_ledger pl ON pl.transaction_id=t.id
		LEFT JOIN kid_savings_ledger kl ON kl.transaction_id=t.id`
	var rows pgx.Rows
	var err error
	if catID != nil {
		// category_rollup so filtering by a parent category's id also returns
		// its children's transactions — a budget line's "view transactions"
		// drill-down should show everything that rolled into its total.
		rows, err = s.pool.Query(r.Context(), selectCols+` JOIN category_rollup cr ON cr.member_id=t.category_id WHERE t.period_id=$1 AND cr.category_id=$2 ORDER BY t.tx_date DESC NULLS LAST,t.id DESC`, periodID, *catID)
	} else {
		rows, err = s.pool.Query(r.Context(), selectCols+` WHERE t.period_id=$1 ORDER BY t.tx_date DESC NULLS LAST,t.id DESC`, periodID)
	}
	if err != nil {
		dbError(w, "handleListTransactions", err)
		return
	}
	defer rows.Close()
	out := make([]txRow, 0)
	for rows.Next() {
		var tx txRow
		var d *time.Time
		var potID, kidID *int64
		var potName, kidName, owner *string
		if err := rows.Scan(&tx.ID, &tx.PeriodID, &tx.CategoryID, &tx.AmountCents, &tx.Description, &d, &tx.Status,
			&potID, &potName, &kidID, &kidName, &owner, &tx.LinkedEntryID); err != nil {
			dbError(w, "handleListTransactions scan", err)
			return
		}
		if d != nil {
			ds := d.Format("2006-01-02")
			tx.TxDate = &ds
		}
		switch {
		case potID != nil:
			tx.Destination = &ledger.DestinationView{PotID: potID, PotName: potName}
		case kidID != nil && owner != nil:
			tx.Destination = &ledger.DestinationView{KidID: kidID, KidName: kidName, Owner: owner}
		}
		out = append(out, tx)
	}
	if err := rows.Err(); err != nil {
		dbError(w, "handleListTransactions", err)
		return
	}
	JSON(w, http.StatusOK, out)
}

// *ledger.Destination is the optional "destination" of a transaction request.
// Absent (or null) in create means no destination.
// destinationRefusal maps a ledger destination error to its HTTP response.
// It returns false when err is not a destination refusal (the caller handles it).
func destinationRefusal(w http.ResponseWriter, err error) bool {
	var de *ledger.DestinationError
	if errors.As(err, &de) {
		Error(w, http.StatusBadRequest, "invalid_destination", de.Message)
		return true
	}
	if errors.Is(err, ledger.ErrLineNotTracked) {
		Error(w, http.StatusConflict, "line_not_tracked", err.Error())
		return true
	}
	return false
}

// validTxDate answers 400 for a date that is not YYYY-MM-DD. Postgres would
// otherwise read it by its DateStyle and store 10-06 as October 6th.
func validTxDate(w http.ResponseWriter, txDate *string) bool {
	if txDate == nil {
		return true
	}
	if _, err := time.Parse("2006-01-02", *txDate); err != nil {
		Error(w, http.StatusBadRequest, "bad_request", "txDate must be YYYY-MM-DD")
		return false
	}
	return true
}

// yearLockedForLinkedEntries answers 409 year_locked when a transaction's linked
// ledger row sits in a locked year. It reports whether the caller may proceed.
func yearLockedForLinkedEntries(ctx context.Context, dbTx pgx.Tx, w http.ResponseWriter, txID int64) (bool, error) {
	years, err := ledger.LinkedEntryYears(ctx, dbTx, txID)
	if err != nil {
		return false, err
	}
	for _, y := range years {
		var locked bool
		if err := dbTx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM locked_years WHERE year=$1)`, y).Scan(&locked); err != nil {
			return false, err
		}
		if locked {
			Error(w, http.StatusConflict, "year_locked", "year is locked")
			return false, nil
		}
	}
	return true, nil
}

func (s *Server) handleCreateTransaction(w http.ResponseWriter, r *http.Request) {
	periodID, ok := pathInt64(r, "id")
	if !ok {
		Error(w, http.StatusBadRequest, "bad_request", "invalid id")
		return
	}
	var body struct {
		CategoryID  int64               `json:"categoryId"`
		AmountCents int64               `json:"amountCents"`
		Description string              `json:"description"`
		TxDate      *string             `json:"txDate"`
		Status      *string             `json:"status"`
		Destination *ledger.Destination `json:"destination"`
	}
	if err := DecodeJSON(r, &body); err != nil {
		badRequest(w, err)
		return
	}
	if err := validateAmountCents(body.AmountCents); err != nil {
		Error(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	status, ok := lineItemStatus(body.Status, "paid")
	if !ok {
		Error(w, http.StatusBadRequest, "invalid_status", "status must be expected or paid")
		return
	}
	if !validTxDate(w, body.TxDate) {
		return
	}
	// A paid transaction with a destination books a ledger row dated tx_date,
	// so it needs a date, and that date's year has to be writable.
	var dateYear int
	if status == "paid" && body.Destination != nil {
		if body.TxDate == nil {
			Error(w, http.StatusBadRequest, "bad_request", "txDate is required for a paid transaction with a destination")
			return
		}
		d, err := time.Parse("2006-01-02", *body.TxDate)
		if err != nil {
			Error(w, http.StatusBadRequest, "bad_request", "txDate must be YYYY-MM-DD")
			return
		}
		dateYear = d.Year()
	}
	ctx := r.Context()
	dbTx, err := s.pool.Begin(ctx)
	if err != nil {
		Error(w, http.StatusInternalServerError, "db_error", "could not start transaction")
		return
	}
	defer dbTx.Rollback(ctx)

	refusal, err := lockPeriodForStatusChange(ctx, dbTx, periodID, dateYear)
	if err != nil {
		dbError(w, "handleCreateTransaction lock", err)
		return
	}
	if refusal != nil {
		Error(w, refusal.status, refusal.code, refusal.msg)
		return
	}
	id, view, err := insertTransaction(ctx, dbTx, periodID, body.CategoryID, body.AmountCents, body.Description, body.TxDate, status, true, body.Destination)
	if err != nil {
		if destinationRefusal(w, err) {
			return
		}
		mapDBError(w, "handleCreateTransaction", err)
		return
	}
	if err := dbTx.Commit(ctx); err != nil {
		dbError(w, "handleCreateTransaction commit", err)
		return
	}
	s.auditLog(ctx, "transaction.create", "transaction", id, map[string]any{"periodId": periodID, "categoryId": body.CategoryID, "amountCents": body.AmountCents, "description": body.Description, "txDate": body.TxDate, "status": status, "destination": body.Destination})
	JSON(w, http.StatusCreated, map[string]any{"id": id, "periodId": periodID, "categoryId": body.CategoryID, "amountCents": body.AmountCents, "description": body.Description, "txDate": body.TxDate, "status": status, "destination": view})
}

// insertTransaction validates dest, inserts one expense transaction and books
// its linked ledger row (ledger.SyncTransactionLedger), inside the caller's
// transaction. A refused destination comes back as a *ledger.DestinationError.
func insertTransaction(ctx context.Context, dbTx pgx.Tx, periodID, categoryID, amountCents int64, description string, txDate *string, status string, repeats bool, dest *ledger.Destination) (int64, *ledger.DestinationView, error) {
	if err := ledger.ValidateDestination(ctx, dbTx, dest); err != nil {
		return 0, nil, err
	}
	var potID, kidID *int64
	var owner *string
	if dest != nil {
		potID, kidID, owner = dest.PotID, dest.KidID, dest.Owner
	}
	var id int64
	if err := dbTx.QueryRow(ctx,
		`INSERT INTO transactions (period_id,category_id,amount_cents,description,tx_date,status,dest_pot_id,dest_kid_id,dest_kid_owner,repeats) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10) RETURNING id`,
		periodID, categoryID, amountCents, description, txDate, status, potID, kidID, owner, repeats).Scan(&id); err != nil {
		return 0, nil, fmt.Errorf("insert: %w", err)
	}
	if _, err := ledger.SyncTransactionLedger(ctx, dbTx, id); err != nil {
		return 0, nil, fmt.Errorf("sync: %w", err)
	}
	view, err := ledger.LoadDestinationView(ctx, dbTx, dest)
	if err != nil {
		return 0, nil, fmt.Errorf("view: %w", err)
	}
	return id, view, nil
}

// sameDestinationColumns reports whether dest names the same pot, kid and owner
// as the stored destination columns.
func sameDestinationColumns(potID, kidID *int64, owner *string, dest *ledger.Destination) bool {
	var dPot, dKid *int64
	var dOwner *string
	if dest != nil {
		dPot, dKid, dOwner = dest.PotID, dest.KidID, dest.Owner
	}
	return samePtr(potID, dPot) && samePtr(kidID, dKid) && samePtr(owner, dOwner)
}

func (s *Server) handleUpdateTransaction(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt64(r, "id")
	if !ok {
		Error(w, http.StatusBadRequest, "bad_request", "invalid id")
		return
	}
	var body struct {
		AmountCents int64           `json:"amountCents"`
		Description string          `json:"description"`
		TxDate      *string         `json:"txDate"`
		Destination json.RawMessage `json:"destination"`
	}
	if err := DecodeJSON(r, &body); err != nil {
		badRequest(w, err)
		return
	}
	if err := validateAmountCents(body.AmountCents); err != nil {
		Error(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	ctx := r.Context()
	dbTx, err := s.pool.Begin(ctx)
	if err != nil {
		Error(w, http.StatusInternalServerError, "db_error", "could not start transaction")
		return
	}
	defer dbTx.Rollback(ctx)

	var periodID int64
	var status string
	var potID, kidID *int64
	var owner *string
	if err := dbTx.QueryRow(ctx, `SELECT period_id, status, dest_pot_id, dest_kid_id, dest_kid_owner FROM transactions WHERE id=$1 FOR UPDATE`, id).
		Scan(&periodID, &status, &potID, &kidID, &owner); err != nil {
		Error(w, http.StatusNotFound, "not_found", "transaction not found")
		return
	}
	if status != "expected" {
		Error(w, http.StatusConflict, "transaction_paid", "paid transactions cannot be edited; mark it expected first")
		return
	}
	if refusal, err := lockPeriodForStatusChange(ctx, dbTx, periodID, 0); err != nil {
		dbError(w, "handleUpdateTransaction lock", err)
		return
	} else if refusal != nil {
		Error(w, refusal.status, refusal.code, refusal.msg)
		return
	}
	// An omitted destination keeps the current one; null clears it.
	dest := ledger.DestinationFromColumns(potID, kidID, owner)
	if len(body.Destination) > 0 {
		var parsed *ledger.Destination
		if string(body.Destination) != "null" {
			parsed = &ledger.Destination{}
			if err := json.Unmarshal(body.Destination, parsed); err != nil {
				badRequest(w, err)
				return
			}
		}
		dest = parsed
	}
	// Only a destination that differs from the stored one is validated; a kept
	// one may have gone stale (pot archived) and must not block an amount edit.
	if len(body.Destination) > 0 && !sameDestinationColumns(potID, kidID, owner, dest) {
		if err := ledger.ValidateDestination(ctx, dbTx, dest); err != nil {
			if destinationRefusal(w, err) {
				return
			}
			dbError(w, "handleUpdateTransaction destination", err)
			return
		}
	}
	potID, kidID, owner = nil, nil, nil
	if dest != nil {
		potID, kidID, owner = dest.PotID, dest.KidID, dest.Owner
	}
	if _, err := dbTx.Exec(ctx, `UPDATE transactions SET amount_cents=$2,description=$3,tx_date=$4,dest_pot_id=$5,dest_kid_id=$6,dest_kid_owner=$7 WHERE id=$1`,
		id, body.AmountCents, body.Description, body.TxDate, potID, kidID, owner); err != nil {
		dbError(w, "handleUpdateTransaction", err)
		return
	}
	if _, err := ledger.SyncTransactionLedger(ctx, dbTx, id); err != nil {
		dbError(w, "handleUpdateTransaction sync", err)
		return
	}
	if err := dbTx.Commit(ctx); err != nil {
		dbError(w, "handleUpdateTransaction commit", err)
		return
	}
	s.auditLog(ctx, "transaction.update", "transaction", id, map[string]any{"periodId": periodID, "amountCents": body.AmountCents, "description": body.Description, "txDate": body.TxDate, "destination": dest})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleDeleteTransaction(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt64(r, "id")
	if !ok {
		Error(w, http.StatusBadRequest, "bad_request", "invalid id")
		return
	}
	var periodID, categoryID, amountCents int64
	var description string
	var potID, kidID *int64
	var owner *string
	if err := s.pool.QueryRow(r.Context(), `SELECT period_id, category_id, amount_cents, description, dest_pot_id, dest_kid_id, dest_kid_owner FROM transactions WHERE id=$1`, id).
		Scan(&periodID, &categoryID, &amountCents, &description, &potID, &kidID, &owner); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			Error(w, http.StatusNotFound, "not_found", "transaction not found")
			return
		}
		dbError(w, "handleDeleteTransaction", err)
		return
	}
	if !isPeriodWritable(r.Context(), s.pool, w, periodID) {
		return
	}
	// The linked deposit is removed by the cascade, so its year has to be writable.
	years, err := ledger.LinkedEntryYears(r.Context(), s.pool, id)
	if err != nil {
		dbError(w, "handleDeleteTransaction links", err)
		return
	}
	for _, y := range years {
		if !isYearWritable(r.Context(), s.pool, w, y) {
			return
		}
	}
	if _, err := s.pool.Exec(r.Context(), `DELETE FROM transactions WHERE id=$1`, id); err != nil {
		dbError(w, "handleDeleteTransaction", err)
		return
	}
	s.auditLog(r.Context(), "transaction.delete", "transaction", id, map[string]any{"periodId": periodID, "categoryId": categoryID, "amountCents": amountCents, "description": description, "destination": ledger.DestinationFromColumns(potID, kidID, owner), "linkedEntryYears": years})
	w.WriteHeader(http.StatusNoContent)
}

// ── Income transactions ─────────────────────────────────────────

func (s *Server) handleListIncomeTransactions(w http.ResponseWriter, r *http.Request) {
	periodID, ok := pathInt64(r, "id")
	if !ok {
		Error(w, http.StatusBadRequest, "bad_request", "invalid id")
		return
	}
	var sourceID *int64
	if c := r.URL.Query().Get("sourceId"); c != "" {
		if v, err := strconv.ParseInt(c, 10, 64); err == nil {
			sourceID = &v
		}
	}
	type txRow struct {
		ID          int64   `json:"id"`
		PeriodID    int64   `json:"periodId"`
		SourceID    int64   `json:"sourceId"`
		AmountCents int64   `json:"amountCents"`
		Description string  `json:"description"`
		TxDate      *string `json:"txDate,omitempty"`
		Status      string  `json:"status"`
	}
	var rows pgx.Rows
	var err error
	if sourceID != nil {
		rows, err = s.pool.Query(r.Context(), `SELECT id,period_id,source_id,amount_cents,description,tx_date,status FROM income_transactions WHERE period_id=$1 AND source_id=$2 ORDER BY tx_date DESC NULLS LAST,id DESC`, periodID, *sourceID)
	} else {
		rows, err = s.pool.Query(r.Context(), `SELECT id,period_id,source_id,amount_cents,description,tx_date,status FROM income_transactions WHERE period_id=$1 ORDER BY tx_date DESC NULLS LAST,id DESC`, periodID)
	}
	if err != nil {
		dbError(w, "handleListIncomeTransactions", err)
		return
	}
	defer rows.Close()
	out := make([]txRow, 0)
	for rows.Next() {
		var tx txRow
		var d *time.Time
		if err := rows.Scan(&tx.ID, &tx.PeriodID, &tx.SourceID, &tx.AmountCents, &tx.Description, &d, &tx.Status); err != nil {
			dbError(w, "handleListIncomeTransactions scan", err)
			return
		}
		if d != nil {
			ds := d.Format("2006-01-02")
			tx.TxDate = &ds
		}
		out = append(out, tx)
	}
	if err := rows.Err(); err != nil {
		dbError(w, "handleListIncomeTransactions", err)
		return
	}
	JSON(w, http.StatusOK, out)
}

func (s *Server) handleCreateIncomeTransaction(w http.ResponseWriter, r *http.Request) {
	periodID, ok := pathInt64(r, "id")
	if !ok {
		Error(w, http.StatusBadRequest, "bad_request", "invalid id")
		return
	}
	if !isPeriodWritable(r.Context(), s.pool, w, periodID) {
		return
	}
	var body struct {
		SourceID    int64   `json:"sourceId"`
		AmountCents int64   `json:"amountCents"`
		Description string  `json:"description"`
		TxDate      *string `json:"txDate"`
		Status      *string `json:"status"`
	}
	if err := DecodeJSON(r, &body); err != nil {
		badRequest(w, err)
		return
	}
	if err := validateAmountCents(body.AmountCents); err != nil {
		Error(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	status, ok := lineItemStatus(body.Status, "received")
	if !ok {
		Error(w, http.StatusBadRequest, "invalid_status", "status must be expected or received")
		return
	}
	if !validTxDate(w, body.TxDate) {
		return
	}
	var id int64
	if err := s.pool.QueryRow(r.Context(),
		`INSERT INTO income_transactions (period_id,source_id,amount_cents,description,tx_date,status) VALUES ($1,$2,$3,$4,$5,$6) RETURNING id`,
		periodID, body.SourceID, body.AmountCents, body.Description, body.TxDate, status).Scan(&id); err != nil {
		mapDBError(w, "handleCreateIncomeTransaction", err)
		return
	}
	s.auditLog(r.Context(), "income_transaction.create", "income_transaction", id, map[string]any{"periodId": periodID, "sourceId": body.SourceID, "amountCents": body.AmountCents, "description": body.Description, "txDate": body.TxDate, "status": status})
	JSON(w, http.StatusCreated, map[string]any{"id": id, "periodId": periodID, "sourceId": body.SourceID, "amountCents": body.AmountCents, "description": body.Description, "txDate": body.TxDate, "status": status})
}

func (s *Server) handleUpdateIncomeTransaction(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt64(r, "id")
	if !ok {
		Error(w, http.StatusBadRequest, "bad_request", "invalid id")
		return
	}
	var body struct {
		AmountCents int64   `json:"amountCents"`
		Description string  `json:"description"`
		TxDate      *string `json:"txDate"`
	}
	if err := DecodeJSON(r, &body); err != nil {
		badRequest(w, err)
		return
	}
	if err := validateAmountCents(body.AmountCents); err != nil {
		Error(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	var periodID int64
	var status string
	if err := s.pool.QueryRow(r.Context(), `SELECT period_id, status FROM income_transactions WHERE id=$1`, id).Scan(&periodID, &status); err != nil {
		Error(w, http.StatusNotFound, "not_found", "transaction not found")
		return
	}
	if status != "expected" {
		Error(w, http.StatusConflict, "transaction_paid", "received transactions cannot be edited; mark it expected first")
		return
	}
	if !isPeriodWritable(r.Context(), s.pool, w, periodID) {
		return
	}
	if _, err := s.pool.Exec(r.Context(), `UPDATE income_transactions SET amount_cents=$2,description=$3,tx_date=$4 WHERE id=$1`, id, body.AmountCents, body.Description, body.TxDate); err != nil {
		dbError(w, "handleUpdateIncomeTransaction", err)
		return
	}
	s.auditLog(r.Context(), "income_transaction.update", "income_transaction", id, map[string]any{"periodId": periodID, "amountCents": body.AmountCents, "description": body.Description, "txDate": body.TxDate})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleDeleteIncomeTransaction(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt64(r, "id")
	if !ok {
		Error(w, http.StatusBadRequest, "bad_request", "invalid id")
		return
	}
	var periodID, sourceID, amountCents int64
	var description string
	if err := s.pool.QueryRow(r.Context(), `SELECT period_id, source_id, amount_cents, description FROM income_transactions WHERE id=$1`, id).
		Scan(&periodID, &sourceID, &amountCents, &description); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			Error(w, http.StatusNotFound, "not_found", "transaction not found")
			return
		}
		dbError(w, "handleDeleteIncomeTransaction", err)
		return
	}
	if !isPeriodWritable(r.Context(), s.pool, w, periodID) {
		return
	}
	if _, err := s.pool.Exec(r.Context(), `DELETE FROM income_transactions WHERE id=$1`, id); err != nil {
		dbError(w, "handleDeleteIncomeTransaction", err)
		return
	}
	s.auditLog(r.Context(), "income_transaction.delete", "income_transaction", id, map[string]any{"periodId": periodID, "sourceId": sourceID, "amountCents": amountCents, "description": description})
	w.WriteHeader(http.StatusNoContent)
}

// lineItemStatus resolves the optional status on create. Omitted means the
// settled state (paid/received); only "expected" or that state are accepted.
func lineItemStatus(raw *string, settled string) (string, bool) {
	if raw == nil {
		return settled, true
	}
	if *raw == "expected" || *raw == settled {
		return *raw, true
	}
	return "", false
}

// lineItemSpec describes one of the two itemized line-item tables so the
// expected/settled transitions share one implementation.
type lineItemSpec struct {
	table          string // transactions | income_transactions
	refCol         string // category_id | source_id
	refKey         string // JSON key for refCol
	entity         string // audit entity type
	settled        string // paid | received
	settledAction  string // audit action suffix for the settle transition
	expectedAction string // audit action suffix for the expected transition
	// destinations marks a table whose rows can link to a savings ledger (transactions only).
	destinations bool
}

var expenseLineItem = lineItemSpec{
	table: "transactions", refCol: "category_id", refKey: "categoryId", entity: "transaction",
	settled: "paid", settledAction: "transaction.mark_paid", expectedAction: "transaction.mark_expected",
	destinations: true,
}

var incomeLineItem = lineItemSpec{
	table: "income_transactions", refCol: "source_id", refKey: "sourceId", entity: "income_transaction",
	settled: "received", settledAction: "income_transaction.mark_received", expectedAction: "income_transaction.mark_expected",
}

// statusChangeError is a refusal (not a database failure) from a status transition.
type statusChangeError struct {
	status int
	code   string
	msg    string
}

// lockPeriodForStatusChange takes a shared lock on the period row, which
// serializes with handleClosePeriod's FOR UPDATE, and refuses a closed period
// or a locked year. dateYear is the calendar year of a date being written (0 to skip).
func lockPeriodForStatusChange(ctx context.Context, dbTx pgx.Tx, periodID int64, dateYear int) (*statusChangeError, error) {
	var year int
	var status string
	err := dbTx.QueryRow(ctx, `SELECT year, status FROM periods WHERE id=$1 FOR SHARE`, periodID).Scan(&year, &status)
	if errors.Is(err, pgx.ErrNoRows) {
		return &statusChangeError{http.StatusNotFound, "not_found", "period not found"}, nil
	}
	if err != nil {
		return nil, err
	}
	if status == "closed" {
		return &statusChangeError{http.StatusConflict, "period_closed", "period is closed"}, nil
	}
	years := []int{year}
	if dateYear != 0 && dateYear != year {
		years = append(years, dateYear)
	}
	for _, y := range years {
		var locked bool
		if err := dbTx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM locked_years WHERE year=$1)`, y).Scan(&locked); err != nil {
			return nil, err
		}
		if locked {
			return &statusChangeError{http.StatusConflict, "year_locked", "year is locked"}, nil
		}
	}
	return nil, nil
}

// lockLineItemPeriod resolves the period of a line item and runs the period gate on it.
func lockLineItemPeriod(ctx context.Context, dbTx pgx.Tx, spec lineItemSpec, id int64, dateYear int) (*statusChangeError, error) {
	var periodID int64
	err := dbTx.QueryRow(ctx, fmt.Sprintf(`SELECT period_id FROM %s WHERE id=$1`, spec.table), id).Scan(&periodID)
	if errors.Is(err, pgx.ErrNoRows) {
		return &statusChangeError{http.StatusNotFound, "not_found", "transaction not found"}, nil
	}
	if err != nil {
		return nil, err
	}
	return lockPeriodForStatusChange(ctx, dbTx, periodID, dateYear)
}

func lineItemResponse(spec lineItemSpec, id, periodID, ref, amountCents int64, description string, txDate *time.Time, status string) map[string]any {
	out := map[string]any{"id": id, "periodId": periodID, spec.refKey: ref, "amountCents": amountCents, "description": description, "txDate": nil, "status": status}
	if txDate != nil {
		out["txDate"] = txDate.Format("2006-01-02")
	}
	return out
}

// settleDestination re-checks a transaction's destination as it becomes paid and
// rewrites its ledger row inside dbTx. A destination that is no longer usable
// (pot archived or made carryover, kid archived) refuses the transition with 409
// destination_invalid. Returns the destination for the audit trail.
func settleDestination(ctx context.Context, dbTx pgx.Tx, txID int64) (*ledger.Destination, *statusChangeError, error) {
	var potID, kidID *int64
	var owner *string
	if err := dbTx.QueryRow(ctx, `SELECT dest_pot_id, dest_kid_id, dest_kid_owner FROM transactions WHERE id=$1`, txID).
		Scan(&potID, &kidID, &owner); err != nil {
		return nil, nil, err
	}
	dest := ledger.DestinationFromColumns(potID, kidID, owner)
	if err := ledger.ValidateDestination(ctx, dbTx, dest); err != nil {
		if ledger.IsDestinationError(err) {
			return nil, &statusChangeError{http.StatusConflict, "destination_invalid", err.Error()}, nil
		}
		return nil, nil, err
	}
	if _, err := ledger.SyncTransactionLedger(ctx, dbTx, txID); err != nil {
		if errors.Is(err, ledger.ErrLineNotTracked) {
			return nil, &statusChangeError{http.StatusConflict, "line_not_tracked", err.Error()}, nil
		}
		return nil, nil, err
	}
	return dest, nil, nil
}

// markLineItemSettled moves an expected line item to paid/received, setting its
// date and optionally its amount.
func (s *Server) markLineItemSettled(w http.ResponseWriter, r *http.Request, spec lineItemSpec) {
	id, ok := pathInt64(r, "id")
	if !ok {
		Error(w, http.StatusBadRequest, "bad_request", "invalid id")
		return
	}
	var body struct {
		TxDate      *string `json:"txDate"`
		AmountCents *int64  `json:"amountCents"`
	}
	if err := DecodeJSON(r, &body); err != nil {
		badRequest(w, err)
		return
	}
	if body.TxDate == nil {
		Error(w, http.StatusBadRequest, "bad_request", "txDate is required")
		return
	}
	txDate, err := time.Parse("2006-01-02", *body.TxDate)
	if err != nil {
		Error(w, http.StatusBadRequest, "bad_request", "txDate must be YYYY-MM-DD")
		return
	}
	if body.AmountCents != nil {
		if err := validateAmountCents(*body.AmountCents); err != nil {
			Error(w, http.StatusBadRequest, "bad_request", err.Error())
			return
		}
	}
	ctx := r.Context()
	dbTx, err := s.pool.Begin(ctx)
	if err != nil {
		Error(w, http.StatusInternalServerError, "db_error", "could not start transaction")
		return
	}
	defer dbTx.Rollback(ctx)

	refusal, err := lockLineItemPeriod(ctx, dbTx, spec, id, txDate.Year())
	if err != nil {
		dbError(w, "markLineItemSettled", err)
		return
	}
	if refusal != nil {
		Error(w, refusal.status, refusal.code, refusal.msg)
		return
	}

	var periodID, ref, amountCents int64
	var description, status string
	var outDate *time.Time
	err = dbTx.QueryRow(ctx, fmt.Sprintf(
		`UPDATE %[1]s SET status=$2, tx_date=$3, amount_cents=COALESCE($4, amount_cents)
		 WHERE id=$1 AND status='expected'
		 RETURNING id, period_id, %[2]s, amount_cents, description, tx_date, status`, spec.table, spec.refCol),
		id, spec.settled, txDate, body.AmountCents).
		Scan(&id, &periodID, &ref, &amountCents, &description, &outDate, &status)
	if errors.Is(err, pgx.ErrNoRows) {
		Error(w, http.StatusConflict, "already_"+spec.settled, "already "+spec.settled)
		return
	}
	if err != nil {
		dbError(w, "markLineItemSettled", err)
		return
	}
	var dest *ledger.Destination
	if spec.destinations {
		var refusal *statusChangeError
		dest, refusal, err = settleDestination(ctx, dbTx, id)
		if err != nil {
			dbError(w, "markLineItemSettled destination", err)
			return
		}
		if refusal != nil {
			Error(w, refusal.status, refusal.code, refusal.msg)
			return
		}
	}
	if err := dbTx.Commit(ctx); err != nil {
		dbError(w, "markLineItemSettled commit", err)
		return
	}
	s.auditLog(ctx, spec.settledAction, spec.entity, id, map[string]any{"periodId": periodID, "txDate": *body.TxDate, "amountCents": amountCents, "destination": dest})
	JSON(w, http.StatusOK, lineItemResponse(spec, id, periodID, ref, amountCents, description, outDate, status))
}

// markLineItemExpected moves a settled line item back to expected. Only allowed
// while the period is open and the year unlocked.
func (s *Server) markLineItemExpected(w http.ResponseWriter, r *http.Request, spec lineItemSpec) {
	id, ok := pathInt64(r, "id")
	if !ok {
		Error(w, http.StatusBadRequest, "bad_request", "invalid id")
		return
	}
	ctx := r.Context()
	dbTx, err := s.pool.Begin(ctx)
	if err != nil {
		Error(w, http.StatusInternalServerError, "db_error", "could not start transaction")
		return
	}
	defer dbTx.Rollback(ctx)

	refusal, err := lockLineItemPeriod(ctx, dbTx, spec, id, 0)
	if err != nil {
		dbError(w, "markLineItemExpected", err)
		return
	}
	if refusal != nil {
		Error(w, refusal.status, refusal.code, refusal.msg)
		return
	}
	if spec.destinations {
		ok, err := yearLockedForLinkedEntries(ctx, dbTx, w, id)
		if err != nil {
			dbError(w, "markLineItemExpected links", err)
			return
		}
		if !ok {
			return
		}
	}

	var periodID, ref, amountCents int64
	var description, status string
	var outDate *time.Time
	err = dbTx.QueryRow(ctx, fmt.Sprintf(
		`UPDATE %[1]s SET status='expected'
		 WHERE id=$1 AND status=$2
		 RETURNING id, period_id, %[2]s, amount_cents, description, tx_date, status`, spec.table, spec.refCol),
		id, spec.settled).
		Scan(&id, &periodID, &ref, &amountCents, &description, &outDate, &status)
	if errors.Is(err, pgx.ErrNoRows) {
		Error(w, http.StatusConflict, "already_expected", "already expected")
		return
	}
	if err != nil {
		dbError(w, "markLineItemExpected", err)
		return
	}
	if spec.destinations {
		if _, err := ledger.SyncTransactionLedger(ctx, dbTx, id); err != nil {
			dbError(w, "markLineItemExpected sync", err)
			return
		}
	}
	if err := dbTx.Commit(ctx); err != nil {
		dbError(w, "markLineItemExpected commit", err)
		return
	}
	s.auditLog(ctx, spec.expectedAction, spec.entity, id, map[string]any{"periodId": periodID, "amountCents": amountCents})
	JSON(w, http.StatusOK, lineItemResponse(spec, id, periodID, ref, amountCents, description, outDate, status))
}

func (s *Server) handleMarkTransactionPaid(w http.ResponseWriter, r *http.Request) {
	s.markLineItemSettled(w, r, expenseLineItem)
}

func (s *Server) handleMarkTransactionExpected(w http.ResponseWriter, r *http.Request) {
	s.markLineItemExpected(w, r, expenseLineItem)
}

func (s *Server) handleMarkIncomeTransactionReceived(w http.ResponseWriter, r *http.Request) {
	s.markLineItemSettled(w, r, incomeLineItem)
}

func (s *Server) handleMarkIncomeTransactionExpected(w http.ResponseWriter, r *http.Request) {
	s.markLineItemExpected(w, r, incomeLineItem)
}

func (s *Server) handleListCategoryTransactionDescriptions(w http.ResponseWriter, r *http.Request) {
	categoryID, ok := pathInt64(r, "id")
	if !ok {
		Error(w, http.StatusBadRequest, "bad_request", "invalid id")
		return
	}
	limit := 15
	if l := r.URL.Query().Get("limit"); l != "" {
		if v, err := strconv.Atoi(l); err == nil && v > 0 && v <= 100 {
			limit = v
		}
	}
	type descRow struct {
		Description string `json:"description"`
		LastUsed    string `json:"lastUsed"`
		Count       int    `json:"count"`
	}
	rows, err := s.pool.Query(r.Context(), `
		SELECT description, MAX(tx_date) AS last_used, COUNT(*) AS cnt
		FROM transactions
		WHERE category_id=$1 AND description <> ''
		GROUP BY description
		ORDER BY last_used DESC NULLS LAST, cnt DESC
		LIMIT $2`, categoryID, limit)
	if err != nil {
		dbError(w, "handleListCategoryTransactionDescriptions", err)
		return
	}
	defer rows.Close()
	out := make([]descRow, 0)
	for rows.Next() {
		var dr descRow
		var lastUsed *time.Time
		if err := rows.Scan(&dr.Description, &lastUsed, &dr.Count); err != nil {
			dbError(w, "handleListCategoryTransactionDescriptions scan", err)
			return
		}
		if lastUsed != nil {
			dr.LastUsed = lastUsed.Format(time.RFC3339)
		}
		out = append(out, dr)
	}
	if err := rows.Err(); err != nil {
		dbError(w, "handleListCategoryTransactionDescriptions", err)
		return
	}
	JSON(w, http.StatusOK, out)
}

func (s *Server) handleListIncomeSourceTransactionDescriptions(w http.ResponseWriter, r *http.Request) {
	sourceID, ok := pathInt64(r, "id")
	if !ok {
		Error(w, http.StatusBadRequest, "bad_request", "invalid id")
		return
	}
	limit := 15
	if l := r.URL.Query().Get("limit"); l != "" {
		if v, err := strconv.Atoi(l); err == nil && v > 0 && v <= 100 {
			limit = v
		}
	}
	type descRow struct {
		Description string `json:"description"`
		LastUsed    string `json:"lastUsed"`
		Count       int    `json:"count"`
	}
	rows, err := s.pool.Query(r.Context(), `
		SELECT description, MAX(tx_date) AS last_used, COUNT(*) AS cnt
		FROM income_transactions
		WHERE source_id=$1 AND description <> ''
		GROUP BY description
		ORDER BY last_used DESC NULLS LAST, cnt DESC
		LIMIT $2`, sourceID, limit)
	if err != nil {
		dbError(w, "handleListIncomeSourceTransactionDescriptions", err)
		return
	}
	defer rows.Close()
	out := make([]descRow, 0)
	for rows.Next() {
		var dr descRow
		var lastUsed *time.Time
		if err := rows.Scan(&dr.Description, &lastUsed, &dr.Count); err != nil {
			dbError(w, "handleListIncomeSourceTransactionDescriptions scan", err)
			return
		}
		if lastUsed != nil {
			dr.LastUsed = lastUsed.Format(time.RFC3339)
		}
		out = append(out, dr)
	}
	if err := rows.Err(); err != nil {
		dbError(w, "handleListIncomeSourceTransactionDescriptions", err)
		return
	}
	JSON(w, http.StatusOK, out)
}

// ── Splits ───────────────────────────────────────────────────────

type splitInput struct {
	PotID      int64  `json:"potId"`
	Percentage string `json:"percentage"`
}

// parseSplitPercentage parses a client-supplied pot percentage, rejecting
// anything the allocation math can't reason about.
//
// strconv.ParseFloat accepts "NaN" and "Inf", and every guard downstream is a
// comparison — which is false for a NaN on both sides, so the "exceeds 100%"
// check, the "must total 100%" check and Postgres's own CHECK (NaN >= 0 is
// TRUE there) all wave it through. The value then reaches
// domain.LargestRemainderSplit, where int64(NaN) is the most negative int64
// and the leftover it computes wraps into a loop that does not terminate —
// inside the open transaction of a period close.
func parseSplitPercentage(raw string) (float64, error) {
	pct, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return 0, errors.New("percentage is not a number")
	}
	if math.IsNaN(pct) || math.IsInf(pct, 0) {
		return 0, errors.New("percentage must be a finite number")
	}
	if pct < 0 || pct > 100 {
		return 0, errors.New("percentage must be between 0 and 100")
	}
	return pct, nil
}

func (s *Server) handleReplaceSplits(w http.ResponseWriter, r *http.Request) {
	periodID, ok := pathInt64(r, "id")
	if !ok {
		Error(w, http.StatusBadRequest, "bad_request", "invalid id")
		return
	}
	if !isPeriodWritable(r.Context(), s.pool, w, periodID) {
		return
	}
	var body struct {
		Splits []splitInput `json:"splits"`
	}
	if err := DecodeJSON(r, &body); err != nil {
		badRequest(w, err)
		return
	}
	ctx := r.Context()

	// The carryover pot always absorbs whatever percentage isn't explicitly
	// allocated to another pot — its percentage is never stored as-submitted,
	// it's recomputed here so it always keeps the total at exactly 100%.
	var carryoverPotID int64
	hasCarryover := true
	if err := s.pool.QueryRow(ctx, `SELECT id FROM pots WHERE kind='carryover' AND archived_at IS NULL`).Scan(&carryoverPotID); err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			// Treating a query failure as "no carryover pot" would store the
			// client's own percentage for it verbatim, breaking the
			// always-100% invariant the close algorithm depends on.
			dbError(w, "handleReplaceSplits carryover pot", err)
			return
		}
		hasCarryover = false
	}

	var otherTotal float64
	carryoverIdx := -1
	seenPots := make(map[int64]bool, len(body.Splits))
	for i, sp := range body.Splits {
		if seenPots[sp.PotID] {
			Error(w, http.StatusBadRequest, "bad_request", "pot "+strconv.FormatInt(sp.PotID, 10)+" is listed more than once")
			return
		}
		seenPots[sp.PotID] = true
		pct, err := parseSplitPercentage(sp.Percentage)
		if err != nil {
			Error(w, http.StatusBadRequest, "bad_request", "invalid percentage for pot "+strconv.FormatInt(sp.PotID, 10)+": "+err.Error())
			return
		}
		if hasCarryover && sp.PotID == carryoverPotID {
			carryoverIdx = i
			continue
		}
		otherTotal += pct
	}

	if hasCarryover {
		remainder := 100 - otherTotal
		if remainder < -0.005 {
			Error(w, http.StatusBadRequest, "bad_request", "pot percentages exceed 100%")
			return
		}
		if remainder < 0 {
			remainder = 0
		}
		remainderStr := strconv.FormatFloat(remainder, 'f', 2, 64)
		if carryoverIdx >= 0 {
			body.Splits[carryoverIdx].Percentage = remainderStr
		} else {
			body.Splits = append(body.Splits, splitInput{PotID: carryoverPotID, Percentage: remainderStr})
		}
	} else if math.Abs(otherTotal-100) > 0.01 {
		Error(w, http.StatusBadRequest, "bad_request", "pot percentages must total 100%")
		return
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		Error(w, http.StatusInternalServerError, "db_error", "could not start transaction")
		return
	}
	defer tx.Rollback(ctx)

	// Read the splits being replaced so the audit record shows where this
	// period's surplus used to land, not just where it lands from now on.
	prevRows, err := tx.Query(ctx, `SELECT pot_id, percentage FROM pot_splits WHERE period_id=$1 ORDER BY pot_id`, periodID)
	if err != nil {
		dbError(w, "handleReplaceSplits previous", err)
		return
	}
	previous := make([]map[string]any, 0)
	for prevRows.Next() {
		var potID int64
		var pct float64
		if err := prevRows.Scan(&potID, &pct); err != nil {
			prevRows.Close()
			dbError(w, "handleReplaceSplits previous scan", err)
			return
		}
		previous = append(previous, map[string]any{"potId": potID, "percentage": pct})
	}
	prevRows.Close()
	if err := prevRows.Err(); err != nil {
		dbError(w, "handleReplaceSplits previous", err)
		return
	}

	if _, err := tx.Exec(ctx, `DELETE FROM pot_splits WHERE period_id=$1`, periodID); err != nil {
		dbError(w, "handleReplaceSplits", err)
		return
	}
	stored := make([]map[string]any, 0, len(body.Splits))
	for _, sp := range body.Splits {
		pct, err := parseSplitPercentage(sp.Percentage)
		if err != nil {
			Error(w, http.StatusBadRequest, "bad_request", "invalid percentage for pot "+strconv.FormatInt(sp.PotID, 10)+": "+err.Error())
			return
		}
		if _, err := tx.Exec(ctx, `INSERT INTO pot_splits (period_id,pot_id,percentage) VALUES ($1,$2,$3)`, periodID, sp.PotID, pct); err != nil {
			mapDBError(w, "handleReplaceSplits", err)
			return
		}
		stored = append(stored, map[string]any{"potId": sp.PotID, "percentage": pct})
	}
	if err := tx.Commit(ctx); err != nil {
		dbError(w, "handleReplaceSplits", err)
		return
	}
	s.auditLog(ctx, "period.splits.replace", "period", periodID, map[string]any{"previous": previous, "splits": stored})
	w.WriteHeader(http.StatusNoContent)
}

// ── Year summary ─────────────────────────────────────────────────

func (s *Server) handleYearSummary(w http.ResponseWriter, r *http.Request) {
	year, err := strconv.Atoi(chi.URLParam(r, "year"))
	if err != nil {
		Error(w, http.StatusBadRequest, "bad_request", "invalid year")
		return
	}
	ctx := r.Context()

	type monthRow struct {
		Month             int     `json:"month"`
		PeriodID          *int64  `json:"periodId,omitempty"`
		Status            *string `json:"status,omitempty"`
		IncomeTotalCents  int64   `json:"incomeTotalCents"`
		ExpenseTotalCents int64   `json:"expenseTotalCents"`
		WithdrawalsCents  int64   `json:"withdrawalsCents"`
		SurplusCents      int64   `json:"surplusCents"`
	}

	rows, err := s.pool.Query(ctx, `
		SELECT p.month, p.id, p.status,
		  (SELECT `+domain.EffectiveIncomeCentsSQL+` FROM income_entries ie LEFT JOIN income_sources isrc ON isrc.id=ie.source_id WHERE ie.period_id=p.id),
		  (SELECT `+domain.EffectiveExpenseCentsSQL+` FROM budget_lines bl WHERE bl.period_id=p.id),
		  `+domain.BookedWithdrawalsForPeriodSQL("p.id")+`
		FROM periods p WHERE p.year=$1 ORDER BY p.month`, year)
	if err != nil {
		dbError(w, "handleYearSummary months", err)
		return
	}
	defer rows.Close()

	monthMap := map[int]monthRow{}
	var yearIncome, yearExpense, yearWithdrawals int64
	for rows.Next() {
		var mr monthRow
		if err := rows.Scan(&mr.Month, &mr.PeriodID, &mr.Status, &mr.IncomeTotalCents, &mr.ExpenseTotalCents, &mr.WithdrawalsCents); err != nil {
			dbError(w, "handleYearSummary months scan", err)
			return
		}
		mr.SurplusCents = domain.ComputeSurplus(mr.IncomeTotalCents, mr.ExpenseTotalCents, mr.WithdrawalsCents)
		yearIncome += mr.IncomeTotalCents
		yearExpense += mr.ExpenseTotalCents
		yearWithdrawals += mr.WithdrawalsCents
		monthMap[mr.Month] = mr
	}
	rows.Close()
	// Without this a failed query renders as twelve zeroed months under a 200.
	if err := rows.Err(); err != nil {
		dbError(w, "handleYearSummary months", err)
		return
	}

	months := make([]monthRow, 12)
	for i := range months {
		if mr, ok := monthMap[i+1]; ok {
			months[i] = mr
		} else {
			months[i] = monthRow{Month: i + 1}
		}
	}

	type potBal struct {
		PotID        int64  `json:"potId"`
		Name         string `json:"name"`
		Kind         string `json:"kind"`
		BalanceCents int64  `json:"balanceCents"`
	}
	balRows, err := s.pool.Query(ctx, `
		SELECT p.id, p.name, p.kind, COALESCE(SUM(pl.amount_cents),0)
		FROM pots p LEFT JOIN pot_ledger pl ON pl.pot_id=p.id
		WHERE p.archived_at IS NULL GROUP BY p.id,p.name,p.kind,p.sort_order ORDER BY p.sort_order,p.id`)
	if err != nil {
		dbError(w, "handleYearSummary pot balances", err)
		return
	}
	defer balRows.Close()
	balances := make([]potBal, 0)
	for balRows.Next() {
		var b potBal
		if err := balRows.Scan(&b.PotID, &b.Name, &b.Kind, &b.BalanceCents); err != nil {
			dbError(w, "handleYearSummary pot balances scan", err)
			return
		}
		balances = append(balances, b)
	}
	if err := balRows.Err(); err != nil {
		dbError(w, "handleYearSummary pot balances", err)
		return
	}

	locked, err := isYearLocked(ctx, s.pool, year)
	if err != nil {
		dbError(w, "handleYearSummary year lock", err)
		return
	}
	JSON(w, http.StatusOK, map[string]any{
		"year":                      year,
		"locked":                    locked,
		"months":                    months,
		"yearIncomeTotalCents":      yearIncome,
		"yearExpenseTotalCents":     yearExpense,
		"yearWithdrawalsTotalCents": yearWithdrawals,
		"yearSurplusCents":          domain.ComputeSurplus(yearIncome, yearExpense, yearWithdrawals),
		"potBalances":               balances,
	})
}

// ── Trends (cross-year) ──────────────────────────────────────────

func (s *Server) handleTrendsYears(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	type yearRow struct {
		Year              int   `json:"year"`
		IncomeTotalCents  int64 `json:"incomeTotalCents"`
		ExpenseTotalCents int64 `json:"expenseTotalCents"`
		WithdrawalsCents  int64 `json:"withdrawalsCents"`
		SurplusCents      int64 `json:"surplusCents"`
	}

	rows, err := s.pool.Query(ctx, `
		SELECT y.year,
		  (SELECT `+domain.EffectiveIncomeCentsSQL+`
		  FROM income_entries ie
		  JOIN periods p ON p.id=ie.period_id
		  LEFT JOIN income_sources isrc ON isrc.id=ie.source_id
		  WHERE p.year=y.year),
		  (SELECT `+domain.EffectiveExpenseCentsSQL+`
		  FROM budget_lines bl
		  JOIN periods p ON p.id=bl.period_id
		  WHERE p.year=y.year),
		  `+domain.BookedWithdrawalsForYearSQL("y.year")+`
		FROM years y ORDER BY y.year`)
	if err != nil {
		dbError(w, "handleTrendsYears", err)
		return
	}
	defer rows.Close()
	out := make([]yearRow, 0)
	for rows.Next() {
		var yr yearRow
		if err := rows.Scan(&yr.Year, &yr.IncomeTotalCents, &yr.ExpenseTotalCents, &yr.WithdrawalsCents); err != nil {
			dbError(w, "handleTrendsYears scan", err)
			return
		}
		yr.SurplusCents = domain.ComputeSurplus(yr.IncomeTotalCents, yr.ExpenseTotalCents, yr.WithdrawalsCents)
		out = append(out, yr)
	}
	if err := rows.Err(); err != nil {
		dbError(w, "handleTrendsYears", err)
		return
	}
	JSON(w, http.StatusOK, out)
}

func (s *Server) handleTrendsMonthlyTotals(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	type monthlyTotal struct {
		Year              int   `json:"year"`
		Month             int   `json:"month"`
		IncomeTotalCents  int64 `json:"incomeTotalCents"`
		ExpenseTotalCents int64 `json:"expenseTotalCents"`
		WithdrawalsCents  int64 `json:"withdrawalsCents"`
		SurplusCents      int64 `json:"surplusCents"`
	}

	rows, err := s.pool.Query(ctx, `
		SELECT p.year, p.month,
		  (SELECT `+domain.EffectiveIncomeCentsSQL+` FROM income_entries ie LEFT JOIN income_sources isrc ON isrc.id=ie.source_id WHERE ie.period_id=p.id),
		  (SELECT `+domain.EffectiveExpenseCentsSQL+` FROM budget_lines bl WHERE bl.period_id=p.id),
		  `+domain.BookedWithdrawalsForPeriodSQL("p.id")+`
		FROM periods p ORDER BY p.year, p.month`)
	if err != nil {
		dbError(w, "handleTrendsMonthlyTotals", err)
		return
	}
	defer rows.Close()
	out := make([]monthlyTotal, 0)
	for rows.Next() {
		var mt monthlyTotal
		if err := rows.Scan(&mt.Year, &mt.Month, &mt.IncomeTotalCents, &mt.ExpenseTotalCents, &mt.WithdrawalsCents); err != nil {
			dbError(w, "handleTrendsMonthlyTotals scan", err)
			return
		}
		mt.SurplusCents = domain.ComputeSurplus(mt.IncomeTotalCents, mt.ExpenseTotalCents, mt.WithdrawalsCents)
		out = append(out, mt)
	}
	if err := rows.Err(); err != nil {
		dbError(w, "handleTrendsMonthlyTotals", err)
		return
	}
	JSON(w, http.StatusOK, out)
}

func (s *Server) handleTrendsCategoryTotals(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	// category_id is nullable (a label-only budget line) — LEFT JOIN so
	// those lines aren't silently dropped from the per-month totals, and
	// bucket them under a synthetic id 0, same convention as
	// handleTrendsIncomeSources' carryover bucket (source_id NULL -> id 0).
	rows, err := s.pool.Query(ctx, `
		SELECT p.year, p.month, bl.category_id, c.name,
		  CASE WHEN bl.tracks_transactions
		    THEN COALESCE((SELECT SUM(t.amount_cents) FROM transactions t JOIN category_rollup cr ON cr.member_id=t.category_id WHERE t.period_id=bl.period_id AND cr.category_id=bl.category_id),0)
		    ELSE bl.amount_cents END AS effective_cents
		FROM budget_lines bl
		JOIN periods p ON p.id = bl.period_id
		LEFT JOIN categories c ON c.id = bl.category_id
		ORDER BY p.year, p.month`)
	if err != nil {
		dbError(w, "handleTrendsCategoryTotals", err)
		return
	}
	defer rows.Close()

	type catInfo struct {
		ID    int64  `json:"id"`
		Name  string `json:"name"`
		total int64
	}
	catOrder := make([]int64, 0)
	cats := map[int64]*catInfo{}
	type periodKey struct{ year, month int }
	periodOrder := make([]periodKey, 0)
	periodSeen := map[periodKey]bool{}
	values := map[periodKey]map[int64]int64{}

	for rows.Next() {
		var year, month int
		var catID *int64
		var name *string
		var cents int64
		if err := rows.Scan(&year, &month, &catID, &name, &cents); err != nil {
			rows.Close()
			dbError(w, "handleTrendsCategoryTotals scan", err)
			return
		}
		// A label-only budget line (entry_type has no category) has
		// category_id IS NULL — bucket it under a synthetic id 0 so the
		// per-month sum here still equals monthly-totals' expenseTotalCents.
		bucketID := int64(0)
		bucketName := "Uncategorised"
		if catID != nil {
			bucketID = *catID
			bucketName = *name
		}
		if _, ok := cats[bucketID]; !ok {
			cats[bucketID] = &catInfo{ID: bucketID, Name: bucketName}
			catOrder = append(catOrder, bucketID)
		}
		cats[bucketID].total += cents
		pk := periodKey{year, month}
		if !periodSeen[pk] {
			periodSeen[pk] = true
			periodOrder = append(periodOrder, pk)
			values[pk] = map[int64]int64{}
		}
		values[pk][bucketID] += cents
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		dbError(w, "handleTrendsCategoryTotals", err)
		return
	}

	sort.Slice(catOrder, func(i, j int) bool {
		return cats[catOrder[i]].total > cats[catOrder[j]].total
	})
	categories := make([]catInfo, 0, len(catOrder))
	for _, id := range catOrder {
		categories = append(categories, *cats[id])
	}

	sort.Slice(periodOrder, func(i, j int) bool {
		if periodOrder[i].year != periodOrder[j].year {
			return periodOrder[i].year < periodOrder[j].year
		}
		return periodOrder[i].month < periodOrder[j].month
	})

	type entry struct {
		Year   int             `json:"year"`
		Month  int             `json:"month"`
		Values map[int64]int64 `json:"values"`
	}
	entries := make([]entry, 0, len(periodOrder))
	for _, pk := range periodOrder {
		entries = append(entries, entry{Year: pk.year, Month: pk.month, Values: values[pk]})
	}

	JSON(w, http.StatusOK, map[string]any{
		"categories": categories,
		"entries":    entries,
	})
}

func (s *Server) handleTrendsIncomeSources(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	// Mirrors domain.EffectiveIncomeCentsSQL's per-row CASE exactly (just
	// without the outer SUM), so summing this endpoint's values across all
	// sources for a given period reproduces the exact same incomeTotalCents
	// as /api/trends/monthly-totals row for row — including that formula's
	// double-counting behavior if a period ever has more than one
	// income_entries row for the same itemized source.
	rows, err := s.pool.Query(ctx, `
		SELECT p.year, p.month, ie.source_id, isrc.name,
		  CASE WHEN isrc.is_itemized
		    THEN COALESCE((SELECT SUM(it.amount_cents) FROM income_transactions it WHERE it.period_id=ie.period_id AND it.source_id=ie.source_id),0)
		    ELSE ie.amount_cents END AS effective_cents
		FROM income_entries ie
		JOIN periods p ON p.id = ie.period_id
		LEFT JOIN income_sources isrc ON isrc.id = ie.source_id
		ORDER BY p.year, p.month`)
	if err != nil {
		dbError(w, "handleTrendsIncomeSources", err)
		return
	}
	defer rows.Close()

	type sourceInfo struct {
		ID    int64  `json:"id"`
		Name  string `json:"name"`
		total int64
	}
	srcOrder := make([]int64, 0)
	srcs := map[int64]*sourceInfo{}
	type periodKey struct{ year, month int }
	periodOrder := make([]periodKey, 0)
	periodSeen := map[periodKey]bool{}
	values := map[periodKey]map[int64]int64{}

	for rows.Next() {
		var year, month int
		var sourceID *int64
		var name *string
		var cents int64
		if err := rows.Scan(&year, &month, &sourceID, &name, &cents); err != nil {
			rows.Close()
			dbError(w, "handleTrendsIncomeSources scan", err)
			return
		}
		// A carryover income_entries row (entry_type='carryover') has
		// source_id IS NULL — bucket it under a synthetic id 0 so the
		// per-month sum here still equals monthly-totals' incomeTotalCents.
		bucketID := int64(0)
		bucketName := "Carryover"
		if sourceID != nil {
			bucketID = *sourceID
			bucketName = *name
		}
		if _, ok := srcs[bucketID]; !ok {
			srcs[bucketID] = &sourceInfo{ID: bucketID, Name: bucketName}
			srcOrder = append(srcOrder, bucketID)
		}
		srcs[bucketID].total += cents
		pk := periodKey{year, month}
		if !periodSeen[pk] {
			periodSeen[pk] = true
			periodOrder = append(periodOrder, pk)
			values[pk] = map[int64]int64{}
		}
		values[pk][bucketID] += cents
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		dbError(w, "handleTrendsIncomeSources", err)
		return
	}

	sort.Slice(srcOrder, func(i, j int) bool {
		return srcs[srcOrder[i]].total > srcs[srcOrder[j]].total
	})
	sources := make([]sourceInfo, 0, len(srcOrder))
	for _, id := range srcOrder {
		sources = append(sources, *srcs[id])
	}

	sort.Slice(periodOrder, func(i, j int) bool {
		if periodOrder[i].year != periodOrder[j].year {
			return periodOrder[i].year < periodOrder[j].year
		}
		return periodOrder[i].month < periodOrder[j].month
	})

	type entry struct {
		Year   int             `json:"year"`
		Month  int             `json:"month"`
		Values map[int64]int64 `json:"values"`
	}
	entries := make([]entry, 0, len(periodOrder))
	for _, pk := range periodOrder {
		entries = append(entries, entry{Year: pk.year, Month: pk.month, Values: values[pk]})
	}

	JSON(w, http.StatusOK, map[string]any{
		"sources": sources,
		"entries": entries,
	})
}

func (s *Server) handleTrendsPotBalances(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	type potInfo struct {
		ID          int64   `json:"id"`
		Name        string  `json:"name"`
		Kind        string  `json:"kind"`
		TargetCents *int64  `json:"targetCents,omitempty"`
		TargetDate  *string `json:"targetDate,omitempty"`
		// Exposed so a consumer can tell a historical pot apart from a live
		// one: a balance chart wants the archived pot's history, while a
		// "savings goals" list or a pot picker must not offer it as if it
		// were still being funded.
		ArchivedAt *string `json:"archivedAt,omitempty"`
	}

	// Archived pots are included as long as they have ledger history — an
	// archived pot's past balance trend is still real data worth charting.
	// Only a pot that was archived with zero activity ever drops out.
	potRows, err := s.pool.Query(ctx, `
		SELECT p.id, p.name, p.kind, p.target_cents, p.target_date, p.archived_at
		FROM pots p
		WHERE p.archived_at IS NULL OR EXISTS (SELECT 1 FROM pot_ledger pl WHERE pl.pot_id=p.id)
		ORDER BY p.sort_order, p.id`)
	if err != nil {
		dbError(w, "handleTrendsPotBalances pots", err)
		return
	}
	potOrder := make([]int64, 0)
	pots := make([]potInfo, 0)
	for potRows.Next() {
		var pi potInfo
		var td *time.Time
		var archivedAt *time.Time
		if err := potRows.Scan(&pi.ID, &pi.Name, &pi.Kind, &pi.TargetCents, &td, &archivedAt); err != nil {
			potRows.Close()
			dbError(w, "handleTrendsPotBalances pots scan", err)
			return
		}
		if td != nil {
			ds := td.Format("2006-01-02")
			pi.TargetDate = &ds
		}
		if archivedAt != nil {
			as := archivedAt.UTC().Format(time.RFC3339)
			pi.ArchivedAt = &as
		}
		pots = append(pots, pi)
		potOrder = append(potOrder, pi.ID)
	}
	potRows.Close()
	if err := potRows.Err(); err != nil {
		dbError(w, "handleTrendsPotBalances pots", err)
		return
	}

	// CRITICAL: bucket each ledger row by the period it actually belongs
	// to (join periods on pot_ledger.period_id), not by entry_date. Every
	// allocation/carryover_out row written at period close carries
	// period_id, which is the real time axis — their entry_date is often a
	// meaningless import artifact (real data has every allocation row
	// sharing one date). Only manual entries with no period_id
	// (deposit/withdrawal/interest/adjustment/opening_balance entered outside the
	// close flow) fall back to their own entry_date.
	ledgerRows, err := s.pool.Query(ctx, `
		SELECT pl.pot_id,
		  COALESCE(p.year, EXTRACT(YEAR FROM pl.entry_date)::int) AS year,
		  COALESCE(p.month, EXTRACT(MONTH FROM pl.entry_date)::int) AS month,
		  pl.entry_type, pl.amount_cents
		FROM pot_ledger pl
		LEFT JOIN periods p ON p.id = pl.period_id
		ORDER BY pl.pot_id, year, month`)
	if err != nil {
		dbError(w, "handleTrendsPotBalances ledger", err)
		return
	}
	defer ledgerRows.Close()

	type periodKey struct{ year, month int }
	periodOrder := make([]periodKey, 0)
	periodSeen := map[periodKey]bool{}
	delta := map[periodKey]map[int64]int64{}
	inflow := map[periodKey]map[int64]int64{}
	outflow := map[periodKey]map[int64]int64{}
	interest := map[periodKey]map[int64]int64{}

	for ledgerRows.Next() {
		var potID int64
		var year, month int
		var entryType string
		var cents int64
		if err := ledgerRows.Scan(&potID, &year, &month, &entryType, &cents); err != nil {
			ledgerRows.Close()
			dbError(w, "handleTrendsPotBalances ledger scan", err)
			return
		}
		pk := periodKey{year, month}
		if !periodSeen[pk] {
			periodSeen[pk] = true
			periodOrder = append(periodOrder, pk)
			delta[pk] = map[int64]int64{}
			inflow[pk] = map[int64]int64{}
			outflow[pk] = map[int64]int64{}
			interest[pk] = map[int64]int64{}
		}
		delta[pk][potID] += cents
		switch entryType {
		case "allocation", "deposit":
			inflow[pk][potID] += cents
		case "interest":
			// Interest is inflow, and is also reported on its own so a
			// consumer projecting the monthly savings pace can leave a
			// once-a-year interest payment out of its average.
			inflow[pk][potID] += cents
			interest[pk][potID] += cents
		case "withdrawal", "carryover_out":
			outflow[pk][potID] += cents
		case "adjustment":
			// An adjustment can go either way, so it is classified by its
			// own sign rather than lumped into outflow: a positive
			// correction that RAISED the pot used to land in outflow, where
			// a chart drawing outflow below zero showed it as money leaving
			// — and then disagreed with the balance line, which went up.
			if cents >= 0 {
				inflow[pk][potID] += cents
			} else {
				outflow[pk][potID] += cents
			}
		}
		// entry_type "opening_balance" is folded into the running balance
		// via delta above but deliberately excluded from both inflow and
		// outflow — it's a one-time historical seed, not a monthly flow.
	}
	ledgerRows.Close()
	if err := ledgerRows.Err(); err != nil {
		dbError(w, "handleTrendsPotBalances ledger", err)
		return
	}

	sort.Slice(periodOrder, func(i, j int) bool {
		if periodOrder[i].year != periodOrder[j].year {
			return periodOrder[i].year < periodOrder[j].year
		}
		return periodOrder[i].month < periodOrder[j].month
	})

	type entry struct {
		Year     int             `json:"year"`
		Month    int             `json:"month"`
		Balances map[int64]int64 `json:"balances"`
		Inflow   map[int64]int64 `json:"inflow"`
		Outflow  map[int64]int64 `json:"outflow"`
		Interest map[int64]int64 `json:"interest"`
	}
	entries := make([]entry, 0, len(periodOrder))
	// Months with no ledger row for a given pot still carry its previous
	// balance forward — computed here in Go, not in SQL — starting only
	// once that pot has had its first ledger row ever (started[potID]).
	running := map[int64]int64{}
	started := map[int64]bool{}
	for _, pk := range periodOrder {
		balances := map[int64]int64{}
		for _, potID := range potOrder {
			d, hadActivity := delta[pk][potID]
			if hadActivity {
				started[potID] = true
			}
			if !started[potID] {
				continue
			}
			running[potID] += d
			balances[potID] = running[potID]
		}
		entries = append(entries, entry{
			Year: pk.year, Month: pk.month,
			Balances: balances, Inflow: inflow[pk], Outflow: outflow[pk],
			Interest: interest[pk],
		})
	}

	JSON(w, http.StatusOK, map[string]any{
		"pots":    pots,
		"entries": entries,
	})
}

func (s *Server) handleTrendsDescriptions(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := r.URL.Query()

	var categoryID, sourceID *int64
	if c := q.Get("categoryId"); c != "" {
		v, err := strconv.ParseInt(c, 10, 64)
		if err != nil {
			Error(w, http.StatusBadRequest, "bad_request", "invalid categoryId")
			return
		}
		categoryID = &v
	}
	if sv := q.Get("sourceId"); sv != "" {
		v, err := strconv.ParseInt(sv, 10, 64)
		if err != nil {
			Error(w, http.StatusBadRequest, "bad_request", "invalid sourceId")
			return
		}
		sourceID = &v
	}
	excludeIDs := []int64{}
	if ex := q.Get("excludeCategoryIds"); ex != "" {
		for _, part := range strings.Split(ex, ",") {
			v, err := strconv.ParseInt(strings.TrimSpace(part), 10, 64)
			if err != nil {
				Error(w, http.StatusBadRequest, "bad_request", "invalid excludeCategoryIds")
				return
			}
			excludeIDs = append(excludeIDs, v)
		}
	}
	limit := 20
	if l := q.Get("limit"); l != "" {
		v, err := strconv.Atoi(l)
		if err != nil || v <= 0 || v > 100 {
			Error(w, http.StatusBadRequest, "bad_request", "limit must be between 1 and 100")
			return
		}
		limit = v
	}

	var rows pgx.Rows
	var err error
	switch {
	case sourceID != nil:
		// sourceId switches the whole query to income transactions —
		// categoryId is ignored if both are supplied, since there is no
		// income-side analogue of the expense category hierarchy.
		rows, err = s.pool.Query(ctx, `
			SELECT it.description, p.year, p.month, it.amount_cents
			FROM income_transactions it
			JOIN periods p ON p.id = it.period_id
			WHERE it.source_id=$1 AND btrim(it.description) <> ''`, *sourceID)
	case categoryID != nil:
		// category_rollup so a parent category id also pulls in its
		// children's transactions, same as the transactions drill-down.
		rows, err = s.pool.Query(ctx, `
			SELECT t.description, p.year, p.month, t.amount_cents
			FROM transactions t
			JOIN periods p ON p.id = t.period_id
			JOIN category_rollup cr ON cr.member_id = t.category_id
			WHERE cr.category_id=$1 AND btrim(t.description) <> ''
			  AND NOT EXISTS (SELECT 1 FROM category_rollup ex
			                  WHERE ex.member_id = t.category_id AND ex.category_id = ANY($2))`, *categoryID, excludeIDs)
	default:
		rows, err = s.pool.Query(ctx, `
			SELECT t.description, p.year, p.month, t.amount_cents
			FROM transactions t
			JOIN periods p ON p.id = t.period_id
			WHERE btrim(t.description) <> ''
			  AND NOT EXISTS (SELECT 1 FROM category_rollup ex
			                  WHERE ex.member_id = t.category_id AND ex.category_id = ANY($1))`, excludeIDs)
	}
	if err != nil {
		dbError(w, "handleTrendsDescriptions", err)
		return
	}
	defer rows.Close()

	// Real data has the same description typed with different casing/
	// whitespace ("MTC", "MTC ", "Mtc") — group on the trimmed-lowercased
	// form but report back whichever original spelling occurred most
	// often (ties broken lexicographically for determinism).
	type agg struct {
		totalCents int64
		count      int
		firstKey   int // year*12+(month-1), so it's sortable/comparable as a plain int
		lastKey    int
		variants   map[string]int
	}
	groups := map[string]*agg{}
	groupOrder := make([]string, 0)

	for rows.Next() {
		var desc string
		var year, month int
		var cents int64
		if err := rows.Scan(&desc, &year, &month, &cents); err != nil {
			rows.Close()
			dbError(w, "handleTrendsDescriptions scan", err)
			return
		}
		key := strings.ToLower(strings.TrimSpace(desc))
		pk := year*12 + (month - 1)
		g, ok := groups[key]
		if !ok {
			g = &agg{firstKey: pk, lastKey: pk, variants: map[string]int{}}
			groups[key] = g
			groupOrder = append(groupOrder, key)
		}
		g.totalCents += cents
		g.count++
		g.variants[desc]++
		if pk < g.firstKey {
			g.firstKey = pk
		}
		if pk > g.lastKey {
			g.lastKey = pk
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		dbError(w, "handleTrendsDescriptions", err)
		return
	}

	type descRow struct {
		Description string `json:"description"`
		TotalCents  int64  `json:"totalCents"`
		Count       int    `json:"count"`
		FirstYear   int    `json:"firstYear"`
		FirstMonth  int    `json:"firstMonth"`
		LastYear    int    `json:"lastYear"`
		LastMonth   int    `json:"lastMonth"`
	}
	out := make([]descRow, 0, len(groupOrder))
	for _, key := range groupOrder {
		g := groups[key]
		variantOrder := make([]string, 0, len(g.variants))
		for v := range g.variants {
			variantOrder = append(variantOrder, v)
		}
		sort.Strings(variantOrder)
		bestVariant, bestCount := "", -1
		for _, v := range variantOrder {
			if g.variants[v] > bestCount {
				bestCount = g.variants[v]
				bestVariant = v
			}
		}
		out = append(out, descRow{
			Description: bestVariant,
			TotalCents:  g.totalCents,
			Count:       g.count,
			FirstYear:   g.firstKey / 12,
			FirstMonth:  g.firstKey%12 + 1,
			LastYear:    g.lastKey / 12,
			LastMonth:   g.lastKey%12 + 1,
		})
	}

	// Tie-broken on the description so the order is deterministic: the
	// underlying query has no ORDER BY and sort.Slice is not stable, so two
	// descriptions with the same total could otherwise swap places — or, with
	// the limit cut applied right below, swap in and out of the response —
	// between two identical requests.
	sort.Slice(out, func(i, j int) bool {
		if out[i].TotalCents != out[j].TotalCents {
			return out[i].TotalCents > out[j].TotalCents
		}
		return out[i].Description < out[j].Description
	})
	if len(out) > limit {
		out = out[:limit]
	}

	JSON(w, http.StatusOK, out)
}

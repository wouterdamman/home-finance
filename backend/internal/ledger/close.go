package ledger

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/wouterdamman/home-finance/internal/domain"
)

// carryoverMonthNames label the carryover income entry. They are stored in
// Dutch; the frontend translates the label for display.
var carryoverMonthNames = [...]string{"", "Januari", "Februari", "Maart", "April", "Mei", "Juni",
	"Juli", "Augustus", "September", "Oktober", "November", "December"}

// CloseRefusal is a close that was turned down for a reason the caller can
// act on. Code is the API error code; Expected is filled for
// "expected_transactions".
type CloseRefusal struct {
	Code     string
	Message  string
	Expected []ExpectedItem
}

func (e *CloseRefusal) Error() string { return e.Message }

// AsCloseRefusal returns err as a *CloseRefusal when it is one.
func AsCloseRefusal(err error) (*CloseRefusal, bool) {
	var cr *CloseRefusal
	ok := errors.As(err, &cr)
	return cr, ok
}

func refuseClose(code, msg string) error { return &CloseRefusal{Code: code, Message: msg} }

// CloseOptions are the only points on which the callers of ClosePeriod differ.
type CloseOptions struct {
	// EntryDate (YYYY-MM-DD) dates the allocation and carryover ledger rows.
	EntryDate string
	// LeaveOpenWithoutSplits makes a period without pot splits a no-op
	// (Closed=false) instead of a refusal. The importer uses it: a sheet
	// without a split table is imported but left open.
	LeaveOpenWithoutSplits bool
	// PrepareNextPeriod runs once the period receiving the carryover exists,
	// before the carryover rows are written. The HTTP close copies the month
	// template into it here.
	PrepareNextPeriod func(ctx context.Context, q Querier, nextPeriodID int64, nextYear, nextMonth int) error
}

// CloseResult describes a finished ClosePeriod call.
type CloseResult struct {
	Closed       bool
	Year, Month  int
	SurplusCents int64
}

// ClosePeriod closes one period inside the caller's transaction: it allocates
// the surplus over the period's pot splits, hands the carryover share to the
// next month as an income entry, freezes the budget targets and marks the
// period closed. Every guard lives here so the API and the importer cannot
// drift apart. A refusal comes back as a *CloseRefusal; nothing is written
// then, provided the caller rolls its transaction back.
func ClosePeriod(ctx context.Context, q Querier, periodID int64, opts CloseOptions) (CloseResult, error) {
	var res CloseResult
	var status string
	if err := q.QueryRow(ctx, `SELECT status, year, month FROM periods WHERE id=$1 FOR UPDATE`, periodID).
		Scan(&status, &res.Year, &res.Month); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return res, refuseClose("not_found", "period not found")
		}
		return res, err
	}
	if status == "closed" {
		return res, refuseClose("period_already_closed", "already closed")
	}
	if locked, err := yearLocked(ctx, q, res.Year); err != nil {
		return res, err
	} else if locked {
		return res, refuseClose("year_locked", "year is locked")
	}

	nextYear, nextMonth := res.Year, res.Month+1
	if nextMonth > 12 {
		nextYear, nextMonth = res.Year+1, 1
	}
	prevYear, prevMonth := res.Year, res.Month-1
	if prevMonth < 1 {
		prevYear, prevMonth = res.Year-1, 12
	}
	nextStatus, err := periodStatus(ctx, q, nextYear, nextMonth)
	if err != nil {
		return res, err
	}
	if nextStatus == "closed" {
		return res, refuseClose("next_period_closed", "cannot close: next period is already closed")
	}
	// Months close in order. Closing this one first would leave the month
	// before it stuck open: its own close has to write a carryover into this
	// month, which by then is closed.
	prevStatus, err := periodStatus(ctx, q, prevYear, prevMonth)
	if err != nil {
		return res, err
	}
	if prevStatus == "open" {
		return res, refuseClose("previous_period_open",
			fmt.Sprintf("cannot close: %04d-%02d is still open; close that month first", prevYear, prevMonth))
	}

	expected, err := ExpectedItems(ctx, q, periodID)
	if err != nil {
		return res, err
	}
	if len(expected) > 0 {
		return res, &CloseRefusal{
			Code:     "expected_transactions",
			Message:  fmt.Sprintf("cannot close: %d expected transactions must be marked paid or deleted first", len(expected)),
			Expected: expected,
		}
	}

	incomeTotal, expenseTotal, withdrawalsTotal, err := PeriodTotals(ctx, q, periodID)
	if err != nil {
		return res, err
	}
	res.SurplusCents = domain.ComputeSurplus(incomeTotal, expenseTotal, withdrawalsTotal)

	// archived_at IS NULL is the filter every balance screen uses: allocating
	// into an archived pot puts money where no screen sums it. If leaving the
	// pot out drops the total below 100% the validation below refuses the
	// close instead of quietly paying out less. The order decides which pot
	// receives the odd cent, so it has to match the projection on the month page.
	rows, err := q.Query(ctx, `
		SELECT ps.pot_id, ps.percentage, p.kind
		FROM pot_splits ps JOIN pots p ON p.id=ps.pot_id
		WHERE ps.period_id=$1 AND p.archived_at IS NULL
		ORDER BY p.sort_order, p.id`, periodID)
	if err != nil {
		return res, err
	}
	var inputs []domain.PotSplitInput
	var kinds []string
	for rows.Next() {
		var in domain.PotSplitInput
		var kind string
		if err := rows.Scan(&in.PotID, &in.Percentage, &kind); err != nil {
			rows.Close()
			return res, err
		}
		inputs = append(inputs, in)
		kinds = append(kinds, kind)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return res, err
	}

	// domain.LargestRemainderSplit returns nothing for an empty or
	// under-/over-100% split set. Without these guards the loop below never
	// runs and the period closes while its whole surplus disappears: no
	// pot_ledger rows, no carryover income entry in the next month.
	hasCarryoverSplit := false
	if len(inputs) == 0 {
		if opts.LeaveOpenWithoutSplits {
			return res, nil
		}
		if res.SurplusCents != 0 {
			return res, refuseClose("no_pot_splits",
				"cannot close: this period has a surplus but no pot splits to allocate it to")
		}
	} else {
		if err := domain.ValidateSplits(inputs); err != nil {
			return res, refuseClose("split_percentage_not_100", "cannot close: pot splits must total 100%")
		}
		for _, kind := range kinds {
			if kind == "carryover" {
				hasCarryoverSplit = true
			}
		}
	}

	// A December close writes its carryover into January of the next year,
	// which locks independently: a year can be locked while it has no periods.
	if hasCarryoverSplit && nextYear != res.Year {
		if locked, err := yearLocked(ctx, q, nextYear); err != nil {
			return res, err
		} else if locked {
			return res, refuseClose("year_locked", "cannot close: the next year is locked")
		}
	}

	for i, a := range domain.LargestRemainderSplit(res.SurplusCents, inputs) {
		if _, err := q.Exec(ctx, `
			INSERT INTO pot_ledger (pot_id,period_id,source_period_id,entry_type,amount_cents,description,entry_date)
			VALUES ($1,$2,$2,'allocation',$3,'Monthly allocation',$4)`,
			a.PotID, periodID, a.AmountCents, opts.EntryDate); err != nil {
			return res, err
		}
		if kinds[i] != "carryover" {
			continue
		}
		// The sidebar's year list reads the years registry, not the periods
		// table; without this a December close creates a January nobody can
		// navigate to.
		if _, err := q.Exec(ctx, `INSERT INTO years (year) VALUES ($1) ON CONFLICT DO NOTHING`, nextYear); err != nil {
			return res, err
		}
		var nextPeriodID int64
		if err := q.QueryRow(ctx, `
			INSERT INTO periods (year,month) VALUES ($1,$2)
			ON CONFLICT (year,month) DO UPDATE SET year=EXCLUDED.year RETURNING id`,
			nextYear, nextMonth).Scan(&nextPeriodID); err != nil {
			return res, err
		}
		if opts.PrepareNextPeriod != nil {
			if err := opts.PrepareNextPeriod(ctx, q, nextPeriodID, nextYear, nextMonth); err != nil {
				return res, err
			}
		}
		if _, err := q.Exec(ctx, `
			INSERT INTO pot_ledger (pot_id,period_id,source_period_id,entry_type,amount_cents,description,entry_date)
			VALUES ($1,$2,$3,'carryover_out',$4,'Carryover out',$5)`,
			a.PotID, nextPeriodID, periodID, -a.AmountCents, opts.EntryDate); err != nil {
			return res, err
		}
		if _, err := q.Exec(ctx, `
			INSERT INTO income_entries (period_id,source_id,label,amount_cents,entry_type,source_period_id,notes,sort_order)
			VALUES ($1,NULL,$2,$3,'carryover',$4,'',0)`,
			nextPeriodID, "Doorlopen maand "+carryoverMonthNames[res.Month], a.AmountCents, periodID); err != nil {
			return res, err
		}
	}

	// Freeze each line's target. Without the snapshot the overview falls back
	// to the category's live default, so a closed month's target would drift
	// every time that default is edited afterwards.
	if _, err := q.Exec(ctx, `
		UPDATE budget_lines
		SET target_cents_at_close = COALESCE((SELECT default_amount_cents FROM categories WHERE id = budget_lines.category_id), 0)
		WHERE period_id = $1`, periodID); err != nil {
		return res, err
	}
	if _, err := q.Exec(ctx, `UPDATE periods SET status='closed', closed_at=now() WHERE id=$1`, periodID); err != nil {
		return res, err
	}
	res.Closed = true
	return res, nil
}

func yearLocked(ctx context.Context, q Querier, year int) (bool, error) {
	var locked bool
	err := q.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM locked_years WHERE year=$1)`, year).Scan(&locked)
	return locked, err
}

// periodStatus returns the status of the period for a calendar month, or ""
// when that period does not exist.
func periodStatus(ctx context.Context, q Querier, year, month int) (string, error) {
	var status string
	err := q.QueryRow(ctx, `SELECT status FROM periods WHERE year=$1 AND month=$2`, year, month).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return status, err
}

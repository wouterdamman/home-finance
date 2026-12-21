package domain

import (
	"errors"
	"fmt"
)

var (
	ErrPeriodClosed          = errors.New("period_closed")
	ErrSplitPercentageNot100 = errors.New("split_percentage_not_100")
	ErrPeriodAlreadyClosed   = errors.New("period_already_closed")
	ErrNextPeriodClosed      = errors.New("next_period_closed")
)

// ComputeSurplus returns a period's surplus: income minus expenses plus the
// savings withdrawals booked into the period. Withdrawals are passed positive.
func ComputeSurplus(incomeCents, expenseCents, withdrawalCents int64) int64 {
	return incomeCents - expenseCents + withdrawalCents
}

// BookedWithdrawalsForPeriodSQL is the single definition of "savings withdrawals
// booked into a period": the positive sum of pot withdrawals and kid withdrawals
// whose period_id is the given period. Only entry_type='withdrawal' rows count:
// pot_ledger allocation/carryover_out rows also carry period_id and must not be
// summed here. Both ledgers store withdrawals negative, hence the negation.
//
// periodExpr is a SQL expression for the period id (e.g. "$1" or "p.id"); the
// result is a scalar expression, usable in a select list or a SELECT without FROM.
func BookedWithdrawalsForPeriodSQL(periodExpr string) string {
	return "((SELECT COALESCE(-SUM(pl.amount_cents),0) FROM pot_ledger pl WHERE pl.entry_type='withdrawal' AND pl.period_id=" + periodExpr + ")" +
		" + (SELECT COALESCE(-SUM(kl.amount_cents),0) FROM kid_savings_ledger kl WHERE kl.entry_type='withdrawal' AND kl.period_id=" + periodExpr + "))"
}

// BookedWithdrawalsForYearSQL is BookedWithdrawalsForPeriodSQL summed over every
// period of one year. yearExpr is a SQL expression for the year (e.g. "y.year").
func BookedWithdrawalsForYearSQL(yearExpr string) string {
	return "((SELECT COALESCE(-SUM(pl.amount_cents),0) FROM pot_ledger pl JOIN periods p ON p.id=pl.period_id WHERE pl.entry_type='withdrawal' AND p.year=" + yearExpr + ")" +
		" + (SELECT COALESCE(-SUM(kl.amount_cents),0) FROM kid_savings_ledger kl JOIN periods p ON p.id=kl.period_id WHERE kl.entry_type='withdrawal' AND p.year=" + yearExpr + "))"
}

// EffectiveIncomeCentsSQL and EffectiveExpenseCentsSQL are the correlated-subquery
// snippets for a period's effective income/expense total. Itemized income sources
// (migration 0010) sum their income_transactions rows instead of using
// income_entries.amount_cents directly, mirroring how tracked budget lines sum
// their transactions rows instead of using budget_lines.amount_cents. Every query
// that totals a period's income or expenses must use these exact snippets — a plain
// SUM(amount_cents) silently drops itemized/tracked amounts.
//
// Only settled rows count: an expected transaction (status 'expected', copied
// forward or planned) is shown in the month but does not move its totals until
// it is paid or received. Closing a month refuses while expected rows remain,
// so a closed month's totals are the same either way. A fixed (untracked)
// budget line carries the status itself.
//
// EffectiveIncomeCentsSQL expects the query to alias income_entries as "ie" and
// (left-)join income_sources as "isrc" on isrc.id = ie.source_id.
const EffectiveIncomeCentsSQL = `COALESCE(SUM(CASE WHEN isrc.is_itemized
	THEN COALESCE((SELECT SUM(it.amount_cents) FROM income_transactions it WHERE it.period_id=ie.period_id AND it.source_id=ie.source_id AND it.status='received'),0)
	ELSE ie.amount_cents END),0)`

// EffectiveExpenseCentsSQL expects the query to alias budget_lines as "bl".
// The category_rollup join folds a child category's transactions (see
// migration 0011) into its parent's budget line total — a category with no
// children degenerates to member_id = category_id, so this is a no-op for
// every budget line that isn't a parent.
const EffectiveExpenseCentsSQL = `COALESCE(SUM(CASE WHEN bl.tracks_transactions
	THEN COALESCE((SELECT SUM(t.amount_cents) FROM transactions t JOIN category_rollup cr ON cr.member_id=t.category_id WHERE t.period_id=bl.period_id AND cr.category_id=bl.category_id AND t.status='paid'),0)
	WHEN bl.status='paid' THEN bl.amount_cents ELSE 0 END),0)`

// ValidateSplits checks that percentages sum to 100.00 (±0.01 epsilon).
func ValidateSplits(splits []PotSplitInput) error {
	var total float64
	for _, s := range splits {
		total += s.Percentage
	}
	if total < 99.99 || total > 100.01 {
		return fmt.Errorf("%w: got %.2f", ErrSplitPercentageNot100, total)
	}
	return nil
}

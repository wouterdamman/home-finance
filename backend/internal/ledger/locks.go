package ledger

import "context"

// FirstLockedYear returns the lowest of years that has a locked_years row, or 0
// when none is locked. Any write or delete that adds or removes ledger rows
// dated in those years must refuse when it returns non-zero.
func FirstLockedYear(ctx context.Context, q Querier, years []int) (int, error) {
	if len(years) == 0 {
		return 0, nil
	}
	var year int
	err := q.QueryRow(ctx,
		`SELECT COALESCE(MIN(year), 0) FROM locked_years WHERE year = ANY($1)`, years).Scan(&year)
	return year, err
}

// WithdrawalEntryYears returns the distinct entry years of the booked withdrawal
// rows (pot and kid) of one period: the rows a month's re-import deletes before
// it inserts the workbook's withdrawals.
func WithdrawalEntryYears(ctx context.Context, q Querier, periodID int64) ([]int, error) {
	return entryYears(ctx, q, `
		SELECT EXTRACT(YEAR FROM entry_date)::int FROM pot_ledger WHERE period_id=$1 AND entry_type='withdrawal'
		UNION
		SELECT EXTRACT(YEAR FROM entry_date)::int FROM kid_savings_ledger WHERE period_id=$1 AND entry_type='withdrawal'`,
		periodID)
}

// LinkedDepositYearsForTransactions returns the distinct entry years of the
// deposits linked to the transactions of one period in the given categories:
// the deposits that ON DELETE CASCADE removes when those transactions are deleted.
func LinkedDepositYearsForTransactions(ctx context.Context, q Querier, periodID int64, categoryIDs []int64) ([]int, error) {
	return entryYears(ctx, q, `
		SELECT EXTRACT(YEAR FROM pl.entry_date)::int FROM pot_ledger pl
		  JOIN transactions t ON t.id = pl.transaction_id
		  WHERE t.period_id=$1 AND t.category_id = ANY($2)
		UNION
		SELECT EXTRACT(YEAR FROM kl.entry_date)::int FROM kid_savings_ledger kl
		  JOIN transactions t ON t.id = kl.transaction_id
		  WHERE t.period_id=$1 AND t.category_id = ANY($2)`,
		periodID, categoryIDs)
}

// PeriodCascadeEntryYears returns the distinct entry years of every pot and kid
// ledger row that deleting the given periods removes: withdrawals booked into
// them by period_id, and deposits linked to their transactions (both ON DELETE
// CASCADE). Allocation and carryover_out rows are left out on purpose: their
// entry_date is often an import artifact and their real year is the period's.
func PeriodCascadeEntryYears(ctx context.Context, q Querier, periodIDs []int64) ([]int, error) {
	return entryYears(ctx, q, `
		SELECT EXTRACT(YEAR FROM entry_date)::int FROM pot_ledger WHERE period_id = ANY($1) AND entry_type = 'withdrawal'
		UNION
		SELECT EXTRACT(YEAR FROM entry_date)::int FROM kid_savings_ledger WHERE period_id = ANY($1)
		UNION
		SELECT EXTRACT(YEAR FROM pl.entry_date)::int FROM pot_ledger pl
		  JOIN transactions t ON t.id = pl.transaction_id WHERE t.period_id = ANY($1)
		UNION
		SELECT EXTRACT(YEAR FROM kl.entry_date)::int FROM kid_savings_ledger kl
		  JOIN transactions t ON t.id = kl.transaction_id WHERE t.period_id = ANY($1)`,
		periodIDs)
}

func entryYears(ctx context.Context, q Querier, query string, args ...any) ([]int, error) {
	rows, err := q.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var years []int
	for rows.Next() {
		var y int
		if err := rows.Scan(&y); err != nil {
			return nil, err
		}
		years = append(years, y)
	}
	return years, rows.Err()
}

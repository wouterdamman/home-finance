// Package ledger holds period-level money math shared by the HTTP close handler
// and the importer's close, so both compute a period's totals the same way.
package ledger

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/wouterdamman/home-finance/internal/domain"
)

// Querier is satisfied by both *pgxpool.Pool and pgx.Tx.
type Querier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// PeriodTotals returns the effective income and expense totals of one period,
// computed with domain.EffectiveIncomeCentsSQL / domain.EffectiveExpenseCentsSQL,
// and the savings withdrawals booked into it (domain.BookedWithdrawalCentsSQL).
// Surplus is domain.ComputeSurplus(income, expense, withdrawals).
func PeriodTotals(ctx context.Context, q Querier, periodID int64) (incomeCents, expenseCents, withdrawalCents int64, err error) {
	if err := q.QueryRow(ctx, `SELECT `+domain.EffectiveIncomeCentsSQL+` FROM income_entries ie LEFT JOIN income_sources isrc ON isrc.id=ie.source_id WHERE ie.period_id=$1`, periodID).Scan(&incomeCents); err != nil {
		return 0, 0, 0, err
	}
	if err := q.QueryRow(ctx, `SELECT `+domain.EffectiveExpenseCentsSQL+` FROM budget_lines bl WHERE bl.period_id=$1`, periodID).Scan(&expenseCents); err != nil {
		return 0, 0, 0, err
	}
	if err := q.QueryRow(ctx, `SELECT `+domain.BookedWithdrawalCentsSQL+` FROM pot_ledger pl WHERE pl.period_id=$1`, periodID).Scan(&withdrawalCents); err != nil {
		return 0, 0, 0, err
	}
	return incomeCents, expenseCents, withdrawalCents, nil
}

// ExpectedItem is a line item still marked expected in a period. A period
// cannot close while any exist, so the close handlers report them back.
type ExpectedItem struct {
	Kind        string `json:"kind"` // "expense" or "income"
	ID          int64  `json:"id"`
	Name        string `json:"name"` // category or income source name
	Description string `json:"description"`
	AmountCents int64  `json:"amountCents"`
}

// ExpectedItems lists the expected expense and income line items of one period.
func ExpectedItems(ctx context.Context, q Querier, periodID int64) ([]ExpectedItem, error) {
	rows, err := q.Query(ctx, `
		SELECT 'expense', t.id, c.name, t.description, t.amount_cents
		FROM transactions t JOIN categories c ON c.id = t.category_id
		WHERE t.period_id=$1 AND t.status='expected'
		UNION ALL
		SELECT 'income', it.id, s.name, it.description, it.amount_cents
		FROM income_transactions it JOIN income_sources s ON s.id = it.source_id
		WHERE it.period_id=$1 AND it.status='expected'
		ORDER BY 1, 3, 2`, periodID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []ExpectedItem{}
	for rows.Next() {
		var it ExpectedItem
		if err := rows.Scan(&it.Kind, &it.ID, &it.Name, &it.Description, &it.AmountCents); err != nil {
			return nil, err
		}
		items = append(items, it)
	}
	return items, rows.Err()
}

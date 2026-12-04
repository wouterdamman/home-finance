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
// computed with domain.EffectiveIncomeCentsSQL / domain.EffectiveExpenseCentsSQL.
func PeriodTotals(ctx context.Context, q Querier, periodID int64) (incomeCents, expenseCents int64, err error) {
	if err := q.QueryRow(ctx, `SELECT `+domain.EffectiveIncomeCentsSQL+` FROM income_entries ie LEFT JOIN income_sources isrc ON isrc.id=ie.source_id WHERE ie.period_id=$1`, periodID).Scan(&incomeCents); err != nil {
		return 0, 0, err
	}
	if err := q.QueryRow(ctx, `SELECT `+domain.EffectiveExpenseCentsSQL+` FROM budget_lines bl WHERE bl.period_id=$1`, periodID).Scan(&expenseCents); err != nil {
		return 0, 0, err
	}
	return incomeCents, expenseCents, nil
}

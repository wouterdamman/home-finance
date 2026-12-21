package httpapi

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/wouterdamman/home-finance/internal/reconcile"
)

// maxReconcileUploadBytes caps the bank export. A year of a busy current
// account is well under 1MB.
const maxReconcileUploadBytes = 5 << 20

// handleReconcilePeriod compares an uploaded bank export with the month. The
// file is read in memory and dropped when the request ends: nothing from it
// is stored or logged, and nothing in the month changes. Any signed-in user
// may use it, like reading the month itself.
func (s *Server) handleReconcilePeriod(w http.ResponseWriter, r *http.Request) {
	periodID, ok := pathInt64(r, "id")
	if !ok {
		Error(w, http.StatusBadRequest, "bad_request", "invalid id")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxReconcileUploadBytes)
	if err := r.ParseMultipartForm(maxReconcileUploadBytes); err != nil {
		Error(w, http.StatusBadRequest, "bad_request", "file too large or malformed upload")
		return
	}
	defer r.MultipartForm.RemoveAll()
	file, _, err := r.FormFile("file")
	if err != nil {
		Error(w, http.StatusBadRequest, "bad_request", "a file is required")
		return
	}
	defer file.Close()
	data, err := io.ReadAll(file)
	if err != nil {
		Error(w, http.StatusBadRequest, "bad_request", "could not read the upload")
		return
	}

	ctx := r.Context()
	var year, month int
	err = s.pool.QueryRow(ctx, `SELECT year, month FROM periods WHERE id=$1`, periodID).Scan(&year, &month)
	if errors.Is(err, pgx.ErrNoRows) {
		Error(w, http.StatusNotFound, "not_found", "period not found")
		return
	}
	if err != nil {
		dbError(w, "reconcile.period", err)
		return
	}

	rows, err := reconcile.Parse(data)
	if err != nil {
		if reconcile.IsFormatError(err) {
			Error(w, http.StatusBadRequest, "reconcile_invalid", err.Error())
			return
		}
		slog.Error("reconcile: parse", "err", err)
		Error(w, http.StatusInternalServerError, "server_error", "internal error")
		return
	}

	items, err := s.reconcileItems(ctx, periodID)
	if err != nil {
		dbError(w, "reconcile.items", err)
		return
	}

	// A bank export rarely lines up with an app month, and a household's
	// month need not follow the calendar: one that runs from payday to payday
	// books late-October transactions in November. So the month's own dated
	// bookings decide which bank rows to compare, and the calendar month is
	// the fallback for a month with none. Rows outside are counted, not
	// reported as missing.
	first := time.Date(year, time.Month(month), 1, 0, 0, 0, 0, time.UTC)
	from, to := "", ""
	for _, it := range items {
		if it.Date == "" {
			continue
		}
		if from == "" || it.Date < from {
			from = it.Date
		}
		if it.Date > to {
			to = it.Date
		}
	}
	if from == "" {
		from, to = first.Format("2006-01-02"), first.AddDate(0, 1, -1).Format("2006-01-02")
	}
	inMonth := rows[:0]
	outside := 0
	for _, row := range rows {
		if row.Date < from || row.Date > to {
			outside++
			continue
		}
		inMonth = append(inMonth, row)
	}

	res := reconcile.Match(inMonth, items)
	JSON(w, http.StatusOK, map[string]any{
		"from":         from,
		"to":           to,
		"bankRows":     len(rows),
		"outsideMonth": outside,
		"matched":      res.Matched,
		"bankOnly":     res.BankOnly,
		"appOnly":      res.AppOnly,
	})
}

// reconcileItems lists what the month expects to see on the bank statement:
// paid transactions and received income with their dates, the amounts of
// lines that do not sum transactions (rent, a salary entered as one figure),
// and withdrawals from pots and kids' savings booked in the month, which come
// in as transfers from a savings account. Lines that sum transactions are left
// out, because their transactions are already in the list.
func (s *Server) reconcileItems(ctx context.Context, periodID int64) ([]reconcile.AppItem, error) {
	const q = `
		SELECT 'transaction', t.id, to_char(t.tx_date, 'YYYY-MM-DD'), t.description, c.name, t.amount_cents
		  FROM transactions t JOIN categories c ON c.id = t.category_id
		 WHERE t.period_id = $1 AND t.status = 'paid' AND t.amount_cents <> 0
		UNION ALL
		SELECT 'budget_line', b.id, NULL, COALESCE(b.label, ''), COALESCE(c.name, ''), b.amount_cents
		  FROM budget_lines b LEFT JOIN categories c ON c.id = b.category_id
		 WHERE b.period_id = $1 AND NOT b.tracks_transactions AND b.amount_cents <> 0
		UNION ALL
		SELECT 'income_transaction', it.id, to_char(it.tx_date, 'YYYY-MM-DD'), it.description, s.name, -it.amount_cents
		  FROM income_transactions it JOIN income_sources s ON s.id = it.source_id
		 WHERE it.period_id = $1 AND it.status = 'received' AND it.amount_cents <> 0
		UNION ALL
		SELECT 'income_entry', e.id, NULL, COALESCE(e.label, ''), s.name, -e.amount_cents
		  FROM income_entries e JOIN income_sources s ON s.id = e.source_id
		 WHERE e.period_id = $1 AND e.entry_type = 'normal' AND NOT s.is_itemized AND e.amount_cents <> 0
		UNION ALL
		SELECT 'pot_withdrawal', pl.id, to_char(pl.entry_date, 'YYYY-MM-DD'), COALESCE(pl.description, ''), p.name, pl.amount_cents
		  FROM pot_ledger pl JOIN pots p ON p.id = pl.pot_id
		 WHERE pl.period_id = $1 AND pl.entry_type = 'withdrawal' AND pl.amount_cents <> 0
		UNION ALL
		SELECT 'kid_withdrawal', kl.id, to_char(kl.entry_date, 'YYYY-MM-DD'), COALESCE(kl.description, ''), k.name, kl.amount_cents
		  FROM kid_savings_ledger kl JOIN kids k ON k.id = kl.kid_id
		 WHERE kl.period_id = $1 AND kl.entry_type = 'withdrawal' AND kl.amount_cents <> 0`
	rows, err := s.pool.Query(ctx, q, periodID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []reconcile.AppItem{}
	for rows.Next() {
		var it reconcile.AppItem
		var date *string
		// Signed as money leaving the current account: expenses positive,
		// income negative. A withdrawal from savings is stored negative in its
		// ledger and arrives on the current account, so it comes out negative
		// here too.
		var outCents int64
		if err := rows.Scan(&it.Kind, &it.ID, &date, &it.Description, &it.Category, &outCents); err != nil {
			return nil, err
		}
		if date != nil {
			it.Date = *date
		}
		it.Out = outCents > 0
		if outCents < 0 {
			outCents = -outCents
		}
		it.AmountCents = outCents
		items = append(items, it)
	}
	return items, rows.Err()
}

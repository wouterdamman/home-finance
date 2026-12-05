package importer

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/wouterdamman/home-finance/internal/domain"
	"github.com/wouterdamman/home-finance/internal/ledger"
)

// dbtx is satisfied by both *pgxpool.Pool and pgx.Tx, so masterdata/close
// helpers can run either standalone or, as Run does, all inside one
// transaction that spans the whole import.
type dbtx interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

type ImportOptions struct {
	Year         int
	Wipe         bool
	ResetMaster  bool // truncate masterdata before import
	CloseThrough int  // month number, inclusive; 0 = don't close
}

type Report struct {
	Months        []MonthReport `json:"months"`
	SkippedSheets []string      `json:"skippedSheets,omitempty"`
	// Problems lists cells that could not be imported (unreadable or
	// out-of-range amounts, rows missing a category). The rows they name were
	// skipped; everything else was imported.
	Problems []string `json:"problems,omitempty"`
	// ResetCounts is the per-table row count deleted by ResetMaster, captured
	// before the wipe so the audit record shows its real blast radius.
	ResetCounts map[string]int64 `json:"resetCounts,omitempty"`
}

type MonthReport struct {
	Month             int   `json:"month"`
	IncomeTotalCents  int64 `json:"incomeTotalCents"`
	ExpenseTotalCents int64 `json:"expenseTotalCents"`
	WithdrawalCents   int64 `json:"withdrawalCents"`
	SurplusCents      int64 `json:"surplusCents"`
	Closed            bool  `json:"closed"`
	// LinkedDeposits counts the savings deposits this month's paid transactions
	// produced; Withdrawals counts the booked savings withdrawals imported.
	LinkedDeposits int `json:"linkedDeposits"`
	Withdrawals    int `json:"withdrawals"`
}

// ValidationError is an import failure the caller can act on. Its Message is
// written here and never carries database or filesystem internals, and
// Month/Reference locate the offending row, so a handler can hand it straight
// back to the user — unlike every other error out of Run, which is a driver or
// constraint error and must only be logged.
type ValidationError struct {
	Month     int    `json:"month,omitempty"`
	Reference string `json:"reference,omitempty"`
	Message   string `json:"message"`
}

func (e *ValidationError) Error() string {
	switch {
	case e.Month != 0 && e.Reference != "":
		return fmt.Sprintf("month %d, %q: %s", e.Month, e.Reference, e.Message)
	case e.Month != 0:
		return fmt.Sprintf("month %d: %s", e.Month, e.Message)
	}
	return e.Message
}

// Run imports sheets inside a single transaction spanning the whole
// operation: a mid-import failure (a bad row, a constraint violation, a
// dropped connection) rolls back everything instead of leaving a
// half-imported year while the returned report claims success.
func Run(ctx context.Context, pool *pgxpool.Pool, sheets []SheetData, opts ImportOptions) (*Report, error) {
	dbTx, err := pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin transaction: %w", err)
	}
	defer dbTx.Rollback(ctx)

	var rep Report

	// Every single-row write endpoint goes through isPeriodWritable /
	// isYearWritable (httpapi/helpers.go); the bulk import path had no
	// equivalent at all. Without this check a workbook could rewrite a closed
	// period inside a locked year while leaving periods.status and the lock
	// itself untouched — after which the pot allocations the close wrote no
	// longer reconcile with the period they were derived from. The year check
	// runs before wipe/reset so a locked year can't be emptied either.
	if locked, err := yearIsLocked(ctx, dbTx, opts.Year); err != nil {
		return nil, fmt.Errorf("check locked year: %w", err)
	} else if locked {
		return nil, &ValidationError{
			Message: fmt.Sprintf("year %d is locked; unlock it before importing", opts.Year),
		}
	}

	// Index sheets by year+month. This runs before the wipe because the wipe
	// needs to know which months the workbook restores with their links.
	overviews := map[int]*SheetData{}
	details := map[int][]TxRow{}
	incomeDetails := map[int][]IncomeTxRow{}
	withdrawals := map[int][]WithdrawalRow{}
	withdrawalSection := map[int]bool{}
	// linkSafe marks months whose Details sheet states every transaction's
	// destination (HasLinkColumns). Only those can lose their transactions and
	// savings links without losing deposits: the rows are inserted again below
	// and ledger.SyncTransactionLedger recreates each link.
	linkSafe := map[int]bool{}
	for i := range sheets {
		sd := &sheets[i]
		if opts.Year != 0 && sd.Year != opts.Year {
			continue
		}
		rep.Problems = append(rep.Problems, sd.Problems...)
		if sd.Kind == "Overview" {
			overviews[sd.Month] = sd
		} else {
			details[sd.Month] = append(details[sd.Month], sd.Txs...)
			linkSafe[sd.Month] = sd.HasLinkColumns
			if sd.HasWithdrawalSection {
				withdrawalSection[sd.Month] = true
			}
			withdrawals[sd.Month] = append(withdrawals[sd.Month], sd.Withdrawals...)
		}
		incomeDetails[sd.Month] = append(incomeDetails[sd.Month], sd.IncomeTxs...)
	}

	if opts.ResetMaster {
		counts, err := resetMasterdata(ctx, dbTx)
		if err != nil {
			return nil, fmt.Errorf("reset masterdata: %w", err)
		}
		rep.ResetCounts = counts
	} else if opts.Wipe {
		if err := wipe(ctx, dbTx, opts.Year, linkSafe, withdrawalSection); err != nil {
			return nil, fmt.Errorf("wipe: %w", err)
		}
	}

	// A closed period is immutable for the same reason isPeriodWritable exists:
	// its totals have already been turned into pot allocations and a carryover
	// income entry in the next period, so rewriting its rows leaves those
	// unreconcilable with the period they came from. Checked after wipe/reset,
	// which legally remove the period outright rather than editing it in place.
	// Reported and skipped per month, like every other per-month problem: the
	// remaining months of the workbook are still worth importing, and
	// re-running the same import must stay a no-op rather than start failing.
	sheetMonths := make([]int, 0, len(overviews))
	for monthNum := 1; monthNum <= 12; monthNum++ {
		if _, ok := overviews[monthNum]; ok {
			sheetMonths = append(sheetMonths, monthNum)
		}
	}
	closed, err := closedMonths(ctx, dbTx, opts.Year, sheetMonths)
	if err != nil {
		return nil, fmt.Errorf("check closed periods: %w", err)
	}
	for _, monthNum := range closed {
		delete(overviews, monthNum)
		delete(details, monthNum)
		delete(incomeDetails, monthNum)
		rep.Problems = append(rep.Problems, fmt.Sprintf(
			"%04d-%02d: period is closed, month skipped (reopen it to import this month)",
			opts.Year, monthNum))
	}

	// Load/create masterdata
	catIDs := map[string]int64{}
	srcIDs := map[string]int64{}
	potIDs := map[string]int64{}
	if err := loadMasterdata(ctx, dbTx, catIDs, srcIDs, potIDs, nil); err != nil {
		return nil, fmt.Errorf("load masterdata: %w", err)
	}

	// First pass: ensure every pot named by any month's splits exists. Stopping
	// after the first month left a pot that first appears later uncreated, and
	// its split silently dropped — which leaves the remaining splits totalling
	// under 100% and LargestRemainderSplit piling the leftover onto one pot.
	for monthNum := 1; monthNum <= 12; monthNum++ {
		ov, ok := overviews[monthNum]
		if !ok {
			continue
		}
		for _, sp := range ov.Splits {
			name := sp.PotName
			if _, exists := potIDs[name]; exists {
				continue
			}
			kind := "normal"
			if strings.Contains(strings.ToLower(name), "doorlopen") {
				kind = "carryover"
			}
			var id int64
			err := dbTx.QueryRow(ctx, `SELECT id FROM pots WHERE name=$1`, name).Scan(&id)
			if err != nil {
				if !errors.Is(err, pgx.ErrNoRows) {
					return nil, fmt.Errorf("lookup pot %q: %w", name, err)
				}
				if err := dbTx.QueryRow(ctx,
					`INSERT INTO pots (name, kind, sort_order) VALUES ($1, $2, $3) RETURNING id`,
					name, kind, len(potIDs)).Scan(&id); err != nil {
					return nil, fmt.Errorf("create pot %q: %w", name, err)
				}
			}
			potIDs[name] = id
		}
	}
	// Reload to capture all pots including any just created
	if err := loadMasterdata(ctx, dbTx, catIDs, srcIDs, potIDs, nil); err != nil {
		return nil, fmt.Errorf("reload masterdata: %w", err)
	}

	for monthNum := 1; monthNum <= 12; monthNum++ {
		ov, ok := overviews[monthNum]
		if !ok {
			continue
		}

		// Upsert income sources
		for _, inc := range ov.Incomes {
			if err := ensureIncomeSource(ctx, dbTx, srcIDs, monthNum, inc.Label, inc.AmountCents); err != nil {
				return nil, err
			}
		}

		// Upsert income sources named only by itemized line items, and mark
		// them itemized so EffectiveIncomeCentsSQL sums those rows instead of
		// reading the (redundant) header amount.
		for _, itx := range incomeDetails[monthNum] {
			if err := ensureIncomeSource(ctx, dbTx, srcIDs, monthNum, itx.SourceLabel, 0); err != nil {
				return nil, err
			}
			if _, err := dbTx.Exec(ctx,
				`UPDATE income_sources SET is_itemized=true WHERE id=$1 AND is_itemized=false`,
				srcIDs[itx.SourceLabel]); err != nil {
				return nil, fmt.Errorf("month %d: mark income source %q itemized: %w", monthNum, itx.SourceLabel, err)
			}
		}

		// Upsert categories from budget lines
		for _, bl := range ov.Lines {
			if _, exists := catIDs[bl.Label]; !exists {
				var id int64
				err := dbTx.QueryRow(ctx, `SELECT id FROM categories WHERE name=$1`, bl.Label).Scan(&id)
				if err != nil {
					if !errors.Is(err, pgx.ErrNoRows) {
						return nil, fmt.Errorf("month %d: lookup category %q: %w", monthNum, bl.Label, err)
					}
					if err := dbTx.QueryRow(ctx,
						`INSERT INTO categories (name, default_amount_cents, is_itemized, sort_order) VALUES ($1, $2, false, $3) RETURNING id`,
						bl.Label, bl.AmountCents, len(catIDs)).Scan(&id); err != nil {
						return nil, fmt.Errorf("month %d: create category %q: %w", monthNum, bl.Label, err)
					}
				}
				catIDs[bl.Label] = id
			}
		}

		// Upsert categories from Details headers
		for _, tx := range details[monthNum] {
			if _, exists := catIDs[tx.CategoryLabel]; !exists {
				var id int64
				err := dbTx.QueryRow(ctx, `SELECT id FROM categories WHERE name=$1`, tx.CategoryLabel).Scan(&id)
				if err != nil {
					if !errors.Is(err, pgx.ErrNoRows) {
						return nil, fmt.Errorf("month %d: lookup category %q: %w", monthNum, tx.CategoryLabel, err)
					}
					// No exact-name match — check for a known alias (e.g.
					// "Bunq" -> "Boodschappen") before falling back to
					// creating a brand-new top-level category.
					var parentID int64
					aliasErr := dbTx.QueryRow(ctx, `SELECT parent_category_id FROM category_aliases WHERE alias_name=$1`, tx.CategoryLabel).Scan(&parentID)
					switch {
					case aliasErr == nil:
						if err := dbTx.QueryRow(ctx,
							`INSERT INTO categories (name, parent_id, default_amount_cents, is_itemized, sort_order) VALUES ($1, $2, 0, true, $3) RETURNING id`,
							tx.CategoryLabel, parentID, len(catIDs)).Scan(&id); err != nil {
							return nil, fmt.Errorf("month %d: create child category %q: %w", monthNum, tx.CategoryLabel, err)
						}
					case errors.Is(aliasErr, pgx.ErrNoRows):
						if err := dbTx.QueryRow(ctx,
							`INSERT INTO categories (name, default_amount_cents, is_itemized, sort_order) VALUES ($1, 0, true, $2) RETURNING id`,
							tx.CategoryLabel, len(catIDs)).Scan(&id); err != nil {
							return nil, fmt.Errorf("month %d: create category %q: %w", monthNum, tx.CategoryLabel, err)
						}
					default:
						return nil, fmt.Errorf("month %d: lookup category alias %q: %w", monthNum, tx.CategoryLabel, aliasErr)
					}
				} else {
					// Mark existing as itemized
					if _, err := dbTx.Exec(ctx, `UPDATE categories SET is_itemized=true WHERE id=$1`, id); err != nil {
						return nil, fmt.Errorf("month %d: mark category %q itemized: %w", monthNum, tx.CategoryLabel, err)
					}
				}
				catIDs[tx.CategoryLabel] = id
			}
		}

		// Create period
		if _, err := dbTx.Exec(ctx, `INSERT INTO years (year) VALUES ($1) ON CONFLICT DO NOTHING`, opts.Year); err != nil {
			return nil, fmt.Errorf("month %d: register year: %w", monthNum, err)
		}
		var periodID int64
		if err := dbTx.QueryRow(ctx,
			`INSERT INTO periods (year, month)
			 VALUES ($1, $2)
			 ON CONFLICT (year, month) DO UPDATE SET year=EXCLUDED.year
			 RETURNING id`,
			opts.Year, monthNum).Scan(&periodID); err != nil {
			return nil, fmt.Errorf("month %d: create period: %w", monthNum, err)
		}

		// Re-importing a corrected file must not append a second copy of every
		// row: transactions carry no natural key (two €5 coffees on one day are
		// both real), so idempotency comes from clearing what this sheet is
		// about to rewrite. Scoped to the sources/categories the sheet actually
		// carries — a category the sheet doesn't mention, and the carryover
		// entry that close generated, are left untouched.
		sheetSrcIDs := idsFor(srcIDs, incomeLabels(ov.Incomes))
		if len(sheetSrcIDs) > 0 {
			if _, err := dbTx.Exec(ctx,
				`DELETE FROM income_entries WHERE period_id=$1 AND entry_type='normal' AND source_id = ANY($2)`,
				periodID, sheetSrcIDs); err != nil {
				return nil, fmt.Errorf("month %d: clear income entries: %w", monthNum, err)
			}
		}
		itemizedSrcIDs := idsFor(srcIDs, incomeTxLabels(incomeDetails[monthNum]))
		if len(itemizedSrcIDs) > 0 {
			if _, err := dbTx.Exec(ctx,
				`DELETE FROM income_transactions WHERE period_id=$1 AND source_id = ANY($2)`,
				periodID, itemizedSrcIDs); err != nil {
				return nil, fmt.Errorf("month %d: clear income transactions: %w", monthNum, err)
			}
		}
		sheetCatIDs := idsFor(catIDs, txLabels(details[monthNum]))
		if len(sheetCatIDs) > 0 {
			// Deleting a transaction cascades to the savings deposit linked to it
			// (transaction_id ON DELETE CASCADE). That is safe only when the sheet
			// states destinations: the transactions inserted below are recreated
			// with their links by ledger.SyncTransactionLedger, so the deposits come
			// back. A legacy sheet cannot restore them, so refuse instead of losing money.
			if !linkSafe[monthNum] {
				var linked int64
				if err := dbTx.QueryRow(ctx,
					`SELECT count(*) FROM transactions WHERE period_id=$1 AND category_id = ANY($2)
					 AND (dest_pot_id IS NOT NULL OR dest_kid_id IS NOT NULL)`,
					periodID, sheetCatIDs).Scan(&linked); err != nil {
					return nil, fmt.Errorf("month %d: check linked transactions: %w", monthNum, err)
				}
				if linked > 0 {
					return nil, &ValidationError{Month: monthNum,
						Message: "has transactions linked to savings pots/kids; this workbook does not state their destinations, so re-importing would remove those deposits"}
				}
			}
			// The cascade also removes deposits dated by their transactions, which
			// can sit in another year that is locked.
			depositYears, err := ledger.LinkedDepositYearsForTransactions(ctx, dbTx, periodID, sheetCatIDs)
			if err != nil {
				return nil, fmt.Errorf("month %d: check linked deposits: %w", monthNum, err)
			}
			if err := refuseLockedYears(ctx, dbTx, depositYears, monthNum, "",
				"re-importing would remove a savings deposit dated in locked year %d"); err != nil {
				return nil, err
			}
			if _, err := dbTx.Exec(ctx,
				`DELETE FROM transactions WHERE period_id=$1 AND category_id = ANY($2)`,
				periodID, sheetCatIDs); err != nil {
				return nil, fmt.Errorf("month %d: clear transactions: %w", monthNum, err)
			}
		}

		// Income entries (carryover entries are generated by close, never imported)
		for i, inc := range ov.Incomes {
			// A sheet that lists the same source twice means two real payments;
			// income_entries is unique per (period, source), so fold them.
			if _, err := dbTx.Exec(ctx,
				`INSERT INTO income_entries (period_id, source_id, label, amount_cents, entry_type, notes, sort_order)
				 VALUES ($1, $2, $3, $4, 'normal', '', $5)
				 ON CONFLICT (period_id, source_id) WHERE source_id IS NOT NULL
				 DO UPDATE SET amount_cents = income_entries.amount_cents + EXCLUDED.amount_cents`,
				periodID, srcIDs[inc.Label], inc.Label, inc.AmountCents, i); err != nil {
				return nil, fmt.Errorf("month %d: insert income entry %q: %w", monthNum, inc.Label, err)
			}
		}

		// Income transactions (line items of an itemized source)
		for _, itx := range incomeDetails[monthNum] {
			txDate := itx.Date
			if txDate == "" {
				txDate = firstOfMonth(opts.Year, monthNum)
			}
			itxStatus, ok := rowStatus(itx.Status, "received")
			if !ok {
				rep.Problems = append(rep.Problems, fmt.Sprintf("%04d-%02d: income transaction %q has unknown status %q, imported as received",
					opts.Year, monthNum, itx.Description, itx.Status))
			}
			if _, err := dbTx.Exec(ctx,
				`INSERT INTO income_transactions (period_id, source_id, amount_cents, description, tx_date, status)
				 VALUES ($1, $2, $3, $4, $5, $6)`,
				periodID, srcIDs[itx.SourceLabel], itx.AmountCents, itx.Description, txDate, itxStatus); err != nil {
				return nil, fmt.Errorf("month %d: insert income transaction %q: %w", monthNum, itx.Description, err)
			}
		}

		// Budget lines
		for i, bl := range ov.Lines {
			// This app's own export carries the line's Type column, so the
			// sheet states tracks_transactions outright and is authoritative:
			// the label-matching guess below flipped an untracked line to
			// tracked the moment any transaction sat under it, after which
			// its effective amount switched from amount_cents to the
			// transaction sum and the round trip changed the period's total.
			// The legacy Fam_Finance layout has no such column, so there the
			// guess (plus the OR, which keeps a user's per-period toggle from
			// being silently undone by a sheet carrying no transactions) is
			// still the best available answer.
			explicitTracking := bl.TracksTransactions != nil
			tracksTransactions := false
			if explicitTracking {
				tracksTransactions = *bl.TracksTransactions
			} else {
				for _, tx := range details[monthNum] {
					if strings.EqualFold(tx.CategoryLabel, bl.Label) {
						tracksTransactions = true
						break
					}
				}
			}
			if _, err := dbTx.Exec(ctx,
				`INSERT INTO budget_lines (period_id, category_id, label, amount_cents, tracks_transactions, sort_order)
				 VALUES ($1, $2, $3, $4, $5, $6)
				 ON CONFLICT (period_id, category_id) DO UPDATE
				 SET label=EXCLUDED.label,
				     amount_cents=EXCLUDED.amount_cents,
				     tracks_transactions = CASE WHEN $7
				       THEN EXCLUDED.tracks_transactions
				       ELSE budget_lines.tracks_transactions OR EXCLUDED.tracks_transactions END,
				     sort_order=EXCLUDED.sort_order`,
				periodID, catIDs[bl.Label], bl.Label, bl.AmountCents, tracksTransactions, i, explicitTracking); err != nil {
				return nil, fmt.Errorf("month %d: insert budget line %q: %w", monthNum, bl.Label, err)
			}
		}

		// Transactions from Details. A row's status and destination come from the
		// sheet when it states them. A destination is stored only if it can take
		// money now; a paid row with one gets its deposit from
		// ledger.SyncTransactionLedger, the same derivation the app uses.
		linkedDeposits := 0
		for _, tx := range details[monthNum] {
			txDate := tx.Date
			if txDate == "" {
				txDate = firstOfMonth(opts.Year, monthNum)
			}
			status, ok := rowStatus(tx.Status, "paid")
			if !ok {
				rep.Problems = append(rep.Problems, fmt.Sprintf("%04d-%02d: transaction %q has unknown status %q, imported as paid",
					opts.Year, monthNum, tx.Description, tx.Status))
			}
			dest, reason, err := resolveDestination(ctx, dbTx, tx)
			if err != nil {
				return nil, fmt.Errorf("month %d: resolve destination of %q: %w", monthNum, tx.Description, err)
			}
			if reason != "" {
				rep.Problems = append(rep.Problems, fmt.Sprintf("%04d-%02d: transaction %q: %s; imported without a destination",
					opts.Year, monthNum, tx.Description, reason))
				dest = nil
			}
			var destPot, destKid, destOwner any
			if dest != nil {
				if dest.PotID != nil {
					destPot = *dest.PotID
				} else {
					destKid, destOwner = *dest.KidID, *dest.Owner
				}
			}
			var txID int64
			if err := dbTx.QueryRow(ctx,
				`INSERT INTO transactions (period_id, category_id, amount_cents, description, tx_date, status, dest_pot_id, dest_kid_id, dest_kid_owner)
				 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9) RETURNING id`,
				periodID, catIDs[tx.CategoryLabel], tx.AmountCents, tx.Description, txDate, status,
				destPot, destKid, destOwner).Scan(&txID); err != nil {
				return nil, fmt.Errorf("month %d: insert transaction %q: %w", monthNum, tx.Description, err)
			}
			if dest == nil || status != "paid" {
				continue
			}
			entryYear, err := ledger.SyncTransactionLedger(ctx, dbTx, txID)
			if err != nil {
				return nil, fmt.Errorf("month %d: link transaction %q: %w", monthNum, tx.Description, err)
			}
			// The deposit is dated by the transaction, which may fall outside
			// the imported year. A locked year must not receive a new entry.
			if entryYear != 0 && entryYear != opts.Year {
				locked, err := yearIsLocked(ctx, dbTx, entryYear)
				if err != nil {
					return nil, fmt.Errorf("month %d: check locked year %d: %w", monthNum, entryYear, err)
				}
				if locked {
					return nil, &ValidationError{Month: monthNum, Reference: tx.Description,
						Message: fmt.Sprintf("its savings deposit is dated in locked year %d", entryYear)}
				}
			}
			linkedDeposits++
		}

		// Savings withdrawals booked into this month. When the section is present
		// it is authoritative, so an empty one clears the month's withdrawals; a
		// sheet without the section leaves them alone. Never creates a pot.
		withdrawalsImported := 0
		if withdrawalSection[monthNum] {
			withdrawalYears, err := ledger.WithdrawalEntryYears(ctx, dbTx, periodID)
			if err != nil {
				return nil, fmt.Errorf("month %d: check withdrawals: %w", monthNum, err)
			}
			if err := refuseLockedYears(ctx, dbTx, withdrawalYears, monthNum, "",
				"re-importing would remove a savings withdrawal dated in locked year %d"); err != nil {
				return nil, err
			}
			if _, err := dbTx.Exec(ctx,
				`DELETE FROM pot_ledger WHERE period_id=$1 AND entry_type='withdrawal'`, periodID); err != nil {
				return nil, fmt.Errorf("month %d: clear withdrawals: %w", monthNum, err)
			}
			if _, err := dbTx.Exec(ctx,
				`DELETE FROM kid_savings_ledger WHERE period_id=$1 AND entry_type='withdrawal'`, periodID); err != nil {
				return nil, fmt.Errorf("month %d: clear kid withdrawals: %w", monthNum, err)
			}
			for _, w := range withdrawals[monthNum] {
				entryDate := w.Date
				if entryDate == "" {
					entryDate = firstOfMonth(opts.Year, monthNum)
				}
				if err := refuseLockedWithdrawal(ctx, dbTx, monthNum, w.Description, entryDate); err != nil {
					return nil, err
				}
				if w.KidName != "" {
					// A kid withdrawal goes back to a kid that already exists; the
					// import never creates kids.
					if w.KidOwner != "ours" && w.KidOwner != "theirs" {
						rep.Problems = append(rep.Problems, fmt.Sprintf("%04d-%02d: kid withdrawal %q skipped: owner must be ons or kind",
							opts.Year, monthNum, w.Description))
						continue
					}
					kidID, found, err := lookupKid(ctx, dbTx, w.KidName)
					if err != nil {
						return nil, fmt.Errorf("month %d: look up kid %q: %w", monthNum, w.KidName, err)
					}
					if !found {
						rep.Problems = append(rep.Problems, fmt.Sprintf("%04d-%02d: kid withdrawal %q skipped: no kid %q (it is archived or missing)",
							opts.Year, monthNum, w.Description, w.KidName))
						continue
					}
					if _, err := dbTx.Exec(ctx,
						`INSERT INTO kid_savings_ledger (kid_id, owner, period_id, entry_type, amount_cents, description, entry_date)
						 VALUES ($1, $2, $3, 'withdrawal', $4, $5, $6)`,
						kidID, w.KidOwner, periodID, -w.AmountCents, w.Description, entryDate); err != nil {
						return nil, fmt.Errorf("month %d: insert kid withdrawal for %q: %w", monthNum, w.KidName, err)
					}
					withdrawalsImported++
					continue
				}
				potID, found, err := lookupSavingsPot(ctx, dbTx, w.PotName)
				if err != nil {
					return nil, fmt.Errorf("month %d: look up savings pot %q: %w", monthNum, w.PotName, err)
				}
				if !found {
					rep.Problems = append(rep.Problems, fmt.Sprintf("%04d-%02d: savings withdrawal %q skipped: no savings pot %q (it is archived, a carryover pot, or missing)",
						opts.Year, monthNum, w.Description, w.PotName))
					continue
				}
				if _, err := dbTx.Exec(ctx,
					`INSERT INTO pot_ledger (pot_id, period_id, entry_type, amount_cents, description, entry_date)
					 VALUES ($1, $2, 'withdrawal', $3, $4, $5)`,
					potID, periodID, -w.AmountCents, w.Description, entryDate); err != nil {
					return nil, fmt.Errorf("month %d: insert withdrawal from %q: %w", monthNum, w.PotName, err)
				}
				withdrawalsImported++
			}
		}

		// Pot splits for this period
		if err := storeSplits(ctx, dbTx, periodID, monthNum, potIDs, ov.Splits); err != nil {
			return nil, err
		}

		// Calculate totals for report. No entry_type filter: close and every
		// list endpoint total a period the same way, and filtering here made
		// the report disagree with what the app shows for any month that
		// received a carryover during this same run.
		incTotal, expTotal, wdTotal, err := ledger.PeriodTotals(ctx, dbTx, periodID)
		if err != nil {
			return nil, fmt.Errorf("month %d: compute period totals: %w", monthNum, err)
		}

		mr := MonthReport{
			Month:             monthNum,
			IncomeTotalCents:  incTotal,
			ExpenseTotalCents: expTotal,
			WithdrawalCents:   wdTotal,
			SurplusCents:      domain.ComputeSurplus(incTotal, expTotal, wdTotal),
			LinkedDeposits:    linkedDeposits,
			Withdrawals:       withdrawalsImported,
		}

		if opts.CloseThrough >= monthNum {
			closed, err := closePeriod(ctx, dbTx, periodID, opts.Year, monthNum)
			if err != nil {
				return nil, err
			}
			mr.Closed = closed
		}

		rep.Months = append(rep.Months, mr)
	}

	if err := dbTx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit: %w", err)
	}
	return &rep, nil
}

// yearIsLocked mirrors httpapi.isYearLocked. It fails closed: Run turns any
// error here into a rolled-back import rather than treating an unreadable
// locked_years row as "not locked".
func yearIsLocked(ctx context.Context, dbTx dbtx, year int) (bool, error) {
	var locked bool
	err := dbTx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM locked_years WHERE year=$1)`, year).Scan(&locked)
	return locked, err
}

// refuseLockedYears returns a ValidationError when any of years is locked. The
// message is a format with one %d for the locked year. Every import write or
// delete that adds or removes a ledger row dated in one of these years goes
// through here: the locked-year rule covers savings rows by their own date, not
// only by the period they hang off.
func refuseLockedYears(ctx context.Context, dbTx dbtx, years []int, month int, reference, message string) error {
	locked, err := ledger.FirstLockedYear(ctx, dbTx, years)
	if err != nil {
		return fmt.Errorf("check locked years: %w", err)
	}
	if locked == 0 {
		return nil
	}
	return &ValidationError{Month: month, Reference: reference, Message: fmt.Sprintf(message, locked)}
}

// refuseLockedWithdrawal guards a withdrawal insert by its own entry date.
func refuseLockedWithdrawal(ctx context.Context, dbTx dbtx, month int, description, date string) error {
	entry, err := time.Parse(time.DateOnly, date)
	if err != nil {
		return &ValidationError{Month: month, Reference: description, Message: "withdrawal date is not a valid date"}
	}
	return refuseLockedYears(ctx, dbTx, []int{entry.Year()}, month, description,
		"savings withdrawal is dated in locked year %d")
}

// closedMonths returns which of months already have a closed period. One
// query instead of one per month, so a twelve-sheet workbook still costs a
// single round trip.
func closedMonths(ctx context.Context, dbTx dbtx, year int, months []int) ([]int, error) {
	if len(months) == 0 {
		return nil, nil
	}
	rows, err := dbTx.Query(ctx,
		`SELECT month FROM periods
		 WHERE year=$1 AND month = ANY($2) AND status='closed'
		 ORDER BY month`, year, months)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int
	for rows.Next() {
		var month int
		if err := rows.Scan(&month); err != nil {
			return nil, err
		}
		out = append(out, month)
	}
	return out, rows.Err()
}

// rowStatus maps a row's status word from the sheet to the database value. An
// empty word (an export from before the Status column) takes the default, done
// is the value meaning "paid" or "received". The second result is false for a
// word the importer does not know; the row then takes the default.
func rowStatus(raw, done string) (string, bool) {
	switch raw {
	case "":
		return done, true
	case "expected":
		return "expected", true
	case done:
		return done, true
	}
	return done, false
}

// resolveDestination reads a transaction row's savings destination. A row that
// names something the database would not accept (an unknown, archived or
// carryover pot, an unknown kid, a kid without a valid owner, or both a pot and
// a kid) yields no destination and a reason, which the caller reports before
// importing the row without one. Never creates a pot or kid.
func resolveDestination(ctx context.Context, dbTx dbtx, tx TxRow) (*ledger.Destination, string, error) {
	switch {
	case tx.DestPot == "" && tx.DestKid == "":
		return nil, "", nil
	case tx.DestPot != "" && tx.DestKid != "":
		return nil, "names both a savings pot and a kid", nil
	case tx.DestPot != "":
		potID, found, err := lookupSavingsPot(ctx, dbTx, tx.DestPot)
		if err != nil {
			return nil, "", err
		}
		if !found {
			return nil, fmt.Sprintf("savings pot %q does not exist, is archived or is the carryover pot", tx.DestPot), nil
		}
		return &ledger.Destination{PotID: &potID}, "", nil
	}
	if tx.DestOwner != "ours" && tx.DestOwner != "theirs" {
		return nil, fmt.Sprintf("kid %q needs an owner (ons or kind)", tx.DestKid), nil
	}
	kidID, found, err := lookupKid(ctx, dbTx, tx.DestKid)
	if err != nil {
		return nil, "", err
	}
	if !found {
		return nil, fmt.Sprintf("kid %q does not exist or is archived", tx.DestKid), nil
	}
	owner := tx.DestOwner
	return &ledger.Destination{KidID: &kidID, Owner: &owner}, "", nil
}

// lookupSavingsPot finds a normal, non-archived pot by name, the only kind a
// transaction or withdrawal may use. Carryover pots never receive or pay out
// savings through an import.
func lookupSavingsPot(ctx context.Context, dbTx dbtx, name string) (int64, bool, error) {
	var id int64
	err := dbTx.QueryRow(ctx,
		`SELECT id FROM pots WHERE name=$1 AND kind='normal' AND archived_at IS NULL ORDER BY id LIMIT 1`, name).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	return id, true, nil
}

// lookupKid finds a non-archived kid by name.
func lookupKid(ctx context.Context, dbTx dbtx, name string) (int64, bool, error) {
	var id int64
	err := dbTx.QueryRow(ctx,
		`SELECT id FROM kids WHERE name=$1 AND archived_at IS NULL ORDER BY id LIMIT 1`, name).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	return id, true, nil
}

func firstOfMonth(year, month int) string {
	return time.Date(year, time.Month(month), 1, 0, 0, 0, 0, time.UTC).Format("2006-01-02")
}

func incomeLabels(rows []IncomeRow) []string {
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.Label)
	}
	return out
}

func incomeTxLabels(rows []IncomeTxRow) []string {
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.SourceLabel)
	}
	return out
}

func txLabels(rows []TxRow) []string {
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.CategoryLabel)
	}
	return out
}

// idsFor resolves labels to their masterdata ids, deduplicated.
func idsFor(ids map[string]int64, labels []string) []int64 {
	seen := map[int64]bool{}
	var out []int64
	for _, label := range labels {
		id, ok := ids[label]
		if !ok || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

func ensureIncomeSource(ctx context.Context, dbTx dbtx, srcIDs map[string]int64, monthNum int, label string, defaultCents int64) error {
	if _, exists := srcIDs[label]; exists {
		return nil
	}
	var id int64
	err := dbTx.QueryRow(ctx, `SELECT id FROM income_sources WHERE name=$1`, label).Scan(&id)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("month %d: lookup income source %q: %w", monthNum, label, err)
		}
		if err := dbTx.QueryRow(ctx,
			`INSERT INTO income_sources (name, default_amount_cents, sort_order) VALUES ($1, $2, $3) RETURNING id`,
			label, defaultCents, len(srcIDs)).Scan(&id); err != nil {
			return fmt.Errorf("month %d: create income source %q: %w", monthNum, label, err)
		}
	}
	srcIDs[label] = id
	return nil
}

// storeSplits replaces a period's pot splits with the sheet's. A split naming a
// pot that couldn't be resolved, or a set that doesn't total 100%, fails the
// import: LargestRemainderSplit assumes the total is already 100 and dumps the
// whole shortfall on one arbitrary pot otherwise, which is silently wrong money.
func storeSplits(ctx context.Context, dbTx dbtx, periodID int64, monthNum int, potIDs map[string]int64, splits []SplitRow) error {
	if len(splits) == 0 {
		return nil
	}
	inputs := make([]domain.PotSplitInput, 0, len(splits))
	potIDList := make([]int64, 0, len(splits))
	for _, sp := range splits {
		potID, ok := potIDs[sp.PotName]
		if !ok {
			return &ValidationError{Month: monthNum, Reference: sp.PotName,
				Message: "pot split refers to a pot that does not exist and could not be created"}
		}
		inputs = append(inputs, domain.PotSplitInput{PotID: potID, Percentage: sp.Percentage})
		potIDList = append(potIDList, potID)
	}
	if err := domain.ValidateSplits(inputs); err != nil {
		return &ValidationError{Month: monthNum,
			Message: fmt.Sprintf("pot splits must total 100%% (%v)", err)}
	}

	if _, err := dbTx.Exec(ctx,
		`DELETE FROM pot_splits WHERE period_id=$1 AND pot_id <> ALL($2)`, periodID, potIDList); err != nil {
		return fmt.Errorf("month %d: clear pot splits: %w", monthNum, err)
	}
	for i, in := range inputs {
		if _, err := dbTx.Exec(ctx,
			`INSERT INTO pot_splits (period_id, pot_id, percentage)
			 VALUES ($1, $2, $3)
			 ON CONFLICT (period_id, pot_id) DO UPDATE SET percentage=EXCLUDED.percentage`,
			periodID, in.PotID, in.Percentage); err != nil {
			return fmt.Errorf("month %d: insert pot split %q: %w", monthNum, splits[i].PotName, err)
		}
	}
	return nil
}

// closePeriod mirrors handleClosePeriod: same guards, same allocation formula.
// Totals come from ledger.PeriodTotals, shared with handleClosePeriod — keep
// the two on that helper rather than re-deriving the income/expense SQL here.
// Returns whether the period is closed once it's done — a period that was
// already closed is left exactly as it is.
func closePeriod(ctx context.Context, dbTx dbtx, periodID int64, year, month int) (bool, error) {
	var status string
	if err := dbTx.QueryRow(ctx, `SELECT status FROM periods WHERE id=$1 FOR UPDATE`, periodID).Scan(&status); err != nil {
		return false, fmt.Errorf("month %d: read period status: %w", month, err)
	}
	if status == "closed" {
		// pot_ledger has no uniqueness, so re-running an import with
		// --close-through would otherwise write a second allocation and a
		// second carryover for every pot and double the balances.
		slog.Info("period already closed, skipping close", "period_id", periodID, "month", month)
		return true, nil
	}
	expected, err := ledger.ExpectedItems(ctx, dbTx, periodID)
	if err != nil {
		return false, fmt.Errorf("month %d: read expected transactions: %w", month, err)
	}
	if len(expected) > 0 {
		return false, &ValidationError{Month: month,
			Message: fmt.Sprintf("cannot close: %d expected transactions", len(expected))}
	}

	nextMonth, nextYear := month+1, year
	if nextMonth > 12 {
		nextMonth, nextYear = 1, year+1
	}
	var nextStatus string
	if err := dbTx.QueryRow(ctx, `SELECT status FROM periods WHERE year=$1 AND month=$2`, nextYear, nextMonth).
		Scan(&nextStatus); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return false, fmt.Errorf("month %d: read next period status: %w", month, err)
	}
	if nextStatus == "closed" {
		return false, &ValidationError{Month: month,
			Message: "cannot close: the next period is already closed"}
	}

	type splitRow struct {
		PotID int64
		Pct   float64
		Kind  string
	}
	rows, err := dbTx.Query(ctx,
		`SELECT ps.pot_id, ps.percentage, p.kind
		 FROM pot_splits ps JOIN pots p ON p.id=ps.pot_id
		 WHERE ps.period_id=$1`, periodID)
	if err != nil {
		return false, err
	}
	var rawSplits []splitRow
	for rows.Next() {
		var sr splitRow
		if err := rows.Scan(&sr.PotID, &sr.Pct, &sr.Kind); err != nil {
			rows.Close()
			return false, err
		}
		rawSplits = append(rawSplits, sr)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return false, err
	}

	if len(rawSplits) == 0 {
		slog.Info("no splits, skipping close", "period_id", periodID)
		return false, nil
	}

	inputs := make([]domain.PotSplitInput, len(rawSplits))
	for i, sr := range rawSplits {
		inputs[i] = domain.PotSplitInput{PotID: sr.PotID, Percentage: sr.Pct}
	}
	if err := domain.ValidateSplits(inputs); err != nil {
		return false, &ValidationError{Month: month,
			Message: fmt.Sprintf("cannot close: pot splits must total 100%% (%v)", err)}
	}

	incTotal, expTotal, wdTotal, err := ledger.PeriodTotals(ctx, dbTx, periodID)
	if err != nil {
		return false, err
	}
	surplus := domain.ComputeSurplus(incTotal, expTotal, wdTotal)

	allocs := domain.LargestRemainderSplit(surplus, inputs)
	lastDay := time.Date(year, time.Month(month+1), 0, 0, 0, 0, 0, time.UTC).Format("2006-01-02")

	for i, a := range allocs {
		if _, err := dbTx.Exec(ctx,
			`INSERT INTO pot_ledger (pot_id, period_id, source_period_id, entry_type, amount_cents, description, entry_date)
			 VALUES ($1, $2, $2, 'allocation', $3, 'Maandelijkse allocatie', $4)`,
			a.PotID, periodID, a.AmountCents, lastDay); err != nil {
			return false, err
		}

		if rawSplits[i].Kind == "carryover" {
			if _, err := dbTx.Exec(ctx, `INSERT INTO years (year) VALUES ($1) ON CONFLICT DO NOTHING`, nextYear); err != nil {
				return false, err
			}
			var nextPeriodID int64
			if err := dbTx.QueryRow(ctx,
				`INSERT INTO periods (year, month) VALUES ($1, $2)
				 ON CONFLICT (year, month) DO UPDATE SET year=EXCLUDED.year
				 RETURNING id`,
				nextYear, nextMonth).Scan(&nextPeriodID); err != nil {
				return false, err
			}

			if _, err := dbTx.Exec(ctx,
				`INSERT INTO pot_ledger (pot_id, period_id, source_period_id, entry_type, amount_cents, description, entry_date)
				 VALUES ($1, $2, $3, 'carryover_out', $4, 'Doorlopen', $5)`,
				a.PotID, nextPeriodID, periodID, -a.AmountCents, lastDay); err != nil {
				return false, err
			}

			monthNames := []string{"", "Januari", "Februari", "Maart", "April", "Mei", "Juni",
				"Juli", "Augustus", "September", "Oktober", "November", "December"}
			label := "Doorlopen maand " + monthNames[month]
			if _, err := dbTx.Exec(ctx,
				`INSERT INTO income_entries (period_id, source_id, label, amount_cents, entry_type, source_period_id, notes, sort_order)
				 VALUES ($1, NULL, $2, $3, 'carryover', $4, '', 0)`,
				nextPeriodID, label, a.AmountCents, periodID); err != nil {
				return false, err
			}
		}
	}

	// Freeze each line's target, exactly as handleClosePeriod does. Without
	// this the snapshot stays NULL and handleGetPeriodOverview falls back to
	// the category's live default_amount_cents, so a period closed by the
	// importer showed a target that drifted every time the category default
	// was edited afterwards.
	if _, err := dbTx.Exec(ctx,
		`UPDATE budget_lines
		 SET target_cents_at_close = COALESCE((SELECT default_amount_cents FROM categories WHERE id = budget_lines.category_id), 0)
		 WHERE period_id = $1`, periodID); err != nil {
		return false, err
	}
	if _, err := dbTx.Exec(ctx, `UPDATE periods SET status='closed', closed_at=now() WHERE id=$1`, periodID); err != nil {
		return false, err
	}
	return true, nil
}

// wipe deletes every period for the year — pot_ledger, pot_splits,
// transactions, budget_lines and income_entries all reference periods(id)
// ON DELETE CASCADE (migration 0001), so one statement is enough.
//
// Deleting the periods cascades to every transaction and, through
// transaction_id, to the savings deposit linked to each one. The import
// restores those links only for months in linkSafe (the workbook states their
// destinations), so a linked transaction in any other month refuses the wipe.
// Booked pot and kid withdrawals carry period_id and cascade the same way. The
// import restores them only for months whose sheet has a withdrawals section
// (withdrawalSection), so a withdrawal in any other month, including a month that
// exists in the database but not in the workbook, refuses the wipe as well.
func wipe(ctx context.Context, dbTx dbtx, year int, linkSafe, withdrawalSection map[int]bool) error {
	linked, err := periodMonths(ctx, dbTx, year,
		`SELECT DISTINCT p.month FROM transactions t JOIN periods p ON p.id = t.period_id
		 WHERE p.year=$1 AND (t.dest_pot_id IS NOT NULL OR t.dest_kid_id IS NOT NULL)
		 ORDER BY p.month`)
	if err != nil {
		return fmt.Errorf("check linked transactions: %w", err)
	}
	for _, month := range linked {
		if !linkSafe[month] {
			return &ValidationError{Month: month,
				Message: fmt.Sprintf("year %d has transactions linked to savings pots/kids in a month this workbook does not state their destinations for; re-importing would remove those deposits", year)}
		}
	}

	withdrawn, err := periodMonths(ctx, dbTx, year,
		`SELECT DISTINCT p.month FROM periods p
		 WHERE p.year=$1 AND (
		   EXISTS (SELECT 1 FROM pot_ledger pl WHERE pl.period_id=p.id AND pl.entry_type='withdrawal')
		   OR EXISTS (SELECT 1 FROM kid_savings_ledger kl WHERE kl.period_id=p.id AND kl.entry_type='withdrawal'))
		 ORDER BY p.month`)
	if err != nil {
		return fmt.Errorf("check booked withdrawals: %w", err)
	}
	for _, month := range withdrawn {
		if !withdrawalSection[month] {
			return &ValidationError{Month: month,
				Message: fmt.Sprintf("year %d has savings withdrawals booked in a month this workbook has no withdrawals section for; re-importing would remove those withdrawals", year)}
		}
	}

	periodIDs, err := periodIDsOf(ctx, dbTx, `SELECT id FROM periods WHERE year=$1`, year)
	if err != nil {
		return fmt.Errorf("list periods: %w", err)
	}
	if err := refuseCascadeIntoLockedYears(ctx, dbTx, periodIDs,
		"the wipe would remove savings rows dated in locked year %d"); err != nil {
		return err
	}

	_, err = dbTx.Exec(ctx, `DELETE FROM periods WHERE year=$1`, year)
	return err
}

// refuseCascadeIntoLockedYears refuses a delete of periods when the pot and kid
// rows that the cascade takes with them include one dated in a locked year.
func refuseCascadeIntoLockedYears(ctx context.Context, dbTx dbtx, periodIDs []int64, message string) error {
	years, err := ledger.PeriodCascadeEntryYears(ctx, dbTx, periodIDs)
	if err != nil {
		return fmt.Errorf("check cascaded savings rows: %w", err)
	}
	return refuseLockedYears(ctx, dbTx, years, 0, "", message)
}

// periodIDsOf runs a query that selects period ids.
func periodIDsOf(ctx context.Context, dbTx dbtx, query string, args ...any) ([]int64, error) {
	rows, err := dbTx.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// periodMonths runs a query that selects one month number per row and takes the
// year as its only parameter.
func periodMonths(ctx context.Context, dbTx dbtx, year int, query string) ([]int, error) {
	rows, err := dbTx.Query(ctx, query, year)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var months []int
	for rows.Next() {
		var month int
		if err := rows.Scan(&month); err != nil {
			return nil, err
		}
		months = append(months, month)
	}
	return months, rows.Err()
}

// resetCountTables are counted before the wipe so the audit record can state the
// real blast radius: nothing here is scoped to a year, which the audit row
// previously implied, and the four explicit deletes cascade into nine further
// tables. Untouched by a reset: kids, years, locked_years, users, audit_log,
// audit_log_export_state, sessions, and any kid_savings_ledger or pot_ledger row
// with neither a period_id nor a transaction_id. Rows with a period_id (booked
// withdrawals) or a transaction_id (linked deposits) go with their period or
// transaction.
var resetCountTables = []string{
	"periods", "income_entries", "income_transactions", "budget_lines",
	"transactions", "pot_splits", "pot_ledger", "pots", "categories",
	"income_sources", "category_aliases", "category_description_presets",
	"income_source_description_presets",
}

// resetMasterdata wipes all periods (cascading to every period-scoped table:
// income_entries, income_transactions, budget_lines, transactions, pot_splits,
// pot_ledger) plus the masterdata tables themselves, for every year — the
// year the import was requested for does not scope it. pgx v5's extended query
// protocol rejects multiple semicolon-separated statements in one Exec, so each
// DELETE runs as its own statement; the caller's transaction (Run's dbTx) makes
// a failure partway through roll back everything, not leave masterdata
// half-wiped.
func resetMasterdata(ctx context.Context, dbTx dbtx) (map[string]int64, error) {
	counts := make(map[string]int64, len(resetCountTables))
	for _, table := range resetCountTables {
		var n int64
		if err := dbTx.QueryRow(ctx, `SELECT count(*) FROM `+table).Scan(&n); err != nil {
			return nil, fmt.Errorf("count %s: %w", table, err)
		}
		counts[table] = n
	}
	allPeriodIDs, err := periodIDsOf(ctx, dbTx, `SELECT id FROM periods`)
	if err != nil {
		return nil, fmt.Errorf("list periods: %w", err)
	}
	if err := refuseCascadeIntoLockedYears(ctx, dbTx, allPeriodIDs,
		"the reset would remove savings rows dated in locked year %d"); err != nil {
		return nil, err
	}
	for _, table := range []string{"periods", "pots", "categories", "income_sources"} {
		if _, err := dbTx.Exec(ctx, `DELETE FROM `+table); err != nil {
			return nil, fmt.Errorf("delete %s: %w", table, err)
		}
	}
	return counts, nil
}

func loadMasterdata(ctx context.Context, dbTx dbtx, catIDs, srcIDs, potIDs map[string]int64, potKinds map[string]string) error {
	rows, err := dbTx.Query(ctx, `SELECT id, name FROM categories`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var id int64
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			rows.Close()
			return err
		}
		catIDs[strings.TrimSpace(name)] = id
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	rows, err = dbTx.Query(ctx, `SELECT id, name FROM income_sources`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var id int64
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			rows.Close()
			return err
		}
		srcIDs[strings.TrimSpace(name)] = id
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	rows, err = dbTx.Query(ctx, `SELECT id, name, kind FROM pots`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var id int64
		var name, kind string
		if err := rows.Scan(&id, &name, &kind); err != nil {
			rows.Close()
			return err
		}
		potIDs[strings.TrimSpace(name)] = id
		if potKinds != nil {
			potKinds[strings.TrimSpace(name)] = kind
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	return nil
}

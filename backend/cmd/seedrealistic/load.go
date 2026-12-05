package main

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/wouterdamman/home-finance/internal/importer"
)

// appTables are every table the loader replaces. users, sessions,
// integration_tokens, audit_log and audit_log_export_state are deliberately
// absent. There is no CASCADE: if a table that references one of these is
// missing from the list, TRUNCATE refuses instead of silently emptying it.
var appTables = []string{
	"periods", "years", "locked_years",
	"income_entries", "income_transactions", "budget_lines", "transactions",
	"pot_splits", "pot_ledger", "pots",
	"kids", "kid_savings_ledger",
	"categories", "category_aliases", "category_description_presets",
	"income_sources", "income_source_description_presets",
	"trends_dashboards",
}

// load replaces the database's app data with ds. Without wipeAll it refuses
// to run on a database that already holds any period, year or masterdata row.
func load(ctx context.Context, pool *pgxpool.Pool, ds *Dataset, wipeAll bool) error {
	if !wipeAll {
		existing, err := appDataRows(ctx, pool)
		if err != nil {
			return err
		}
		if existing > 0 {
			return fmt.Errorf("the database already holds %d app data rows; pass --wipe-all to replace them", existing)
		}
	} else {
		if err := wipe(ctx, pool); err != nil {
			return err
		}
		slog.Info("wiped app data", "tables", len(appTables))
	}

	if err := insertMasterdata(ctx, pool, ds); err != nil {
		return fmt.Errorf("masterdata: %w", err)
	}
	slog.Info("masterdata inserted", "pots", len(ds.Pots), "kids", len(ds.Kids),
		"categories", len(ds.Categories), "incomeSources", len(ds.IncomeSources))

	for _, y := range ds.Years {
		rep, err := importer.Run(ctx, pool, sheetsFor(y), importer.ImportOptions{
			Year:         y.Year,
			CloseThrough: y.CloseThrough,
		})
		if err != nil {
			return fmt.Errorf("import %d: %w", y.Year, err)
		}
		if len(rep.Problems) > 0 {
			return fmt.Errorf("import %d reported problems: %s", y.Year, strings.Join(rep.Problems, "; "))
		}
		closed := 0
		for _, m := range rep.Months {
			if m.Closed {
				closed++
			}
		}
		slog.Info("imported year", "year", y.Year, "months", len(rep.Months), "closed", closed)
	}

	// The importer resolves masterdata by name and creates a row when it finds
	// none. Any extra row means a name in the dataset didn't match what was
	// inserted above, which would silently split a category or pot in two.
	if err := verifyMasterdataCounts(ctx, pool, ds); err != nil {
		return err
	}

	ids, err := loadIDs(ctx, pool)
	if err != nil {
		return err
	}
	if err := insertLedgers(ctx, pool, ds, ids); err != nil {
		return fmt.Errorf("ledgers: %w", err)
	}
	links, err := verifySavingsLinks(ctx, pool, ds)
	if err != nil {
		return err
	}
	return logSummary(ctx, pool, links)
}

// savingsLinkCounts are the savings rows the import produced from the dataset's
// destinations and withdrawals, checked against what the dataset states.
type savingsLinkCounts struct {
	potDeposits, kidDeposits, withdrawals int64
	wantDeposits, wantWithdrawals         int64
}

// verifySavingsLinks fails when the linked deposits or booked withdrawals in the
// database differ from the dataset: a dropped link or withdrawal would otherwise
// load silently and skew every pot balance.
func verifySavingsLinks(ctx context.Context, pool *pgxpool.Pool, ds *Dataset) (savingsLinkCounts, error) {
	var c savingsLinkCounts
	for _, y := range ds.Years {
		for _, m := range y.Months {
			for _, tx := range m.Transactions {
				if tx.Status != "expected" && (tx.DestPot != "" || tx.DestKid != "") {
					c.wantDeposits++
				}
			}
			c.wantWithdrawals += int64(len(m.Withdrawals))
		}
	}
	err := pool.QueryRow(ctx, `
		SELECT
		  (SELECT count(*) FROM pot_ledger WHERE transaction_id IS NOT NULL),
		  (SELECT count(*) FROM kid_savings_ledger WHERE transaction_id IS NOT NULL),
		  (SELECT count(*) FROM pot_ledger WHERE entry_type='withdrawal' AND period_id IS NOT NULL)`).
		Scan(&c.potDeposits, &c.kidDeposits, &c.withdrawals)
	if err != nil {
		return c, fmt.Errorf("count savings links: %w", err)
	}
	if got := c.potDeposits + c.kidDeposits; got != c.wantDeposits {
		return c, fmt.Errorf("linked deposits: %d in the database (pot %d, kid %d), dataset has %d paid transactions with a destination",
			got, c.potDeposits, c.kidDeposits, c.wantDeposits)
	}
	if c.withdrawals != c.wantWithdrawals {
		return c, fmt.Errorf("booked withdrawals: %d in the database, dataset has %d", c.withdrawals, c.wantWithdrawals)
	}
	return c, nil
}

func appDataRows(ctx context.Context, pool *pgxpool.Pool) (int64, error) {
	var n int64
	err := pool.QueryRow(ctx, `
		SELECT (SELECT count(*) FROM periods) + (SELECT count(*) FROM years)
		     + (SELECT count(*) FROM locked_years) + (SELECT count(*) FROM pots)
		     + (SELECT count(*) FROM categories) + (SELECT count(*) FROM income_sources)
		     + (SELECT count(*) FROM kids)`).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("count existing app data: %w", err)
	}
	return n, nil
}

func wipe(ctx context.Context, pool *pgxpool.Pool) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin wipe: %w", err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, "TRUNCATE "+strings.Join(appTables, ", ")+" RESTART IDENTITY"); err != nil {
		return fmt.Errorf("truncate: %w", err)
	}
	return tx.Commit(ctx)
}

func insertMasterdata(ctx context.Context, pool *pgxpool.Pool, ds *Dataset) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer tx.Rollback(ctx)

	for _, p := range ds.Pots {
		var targetDate *time.Time
		if p.TargetDate != nil {
			t, err := time.Parse(dateLayout, *p.TargetDate)
			if err != nil {
				return fmt.Errorf("pot %q: %w", p.Name, err)
			}
			targetDate = &t
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO pots (name, kind, sort_order, target_cents, target_date)
			 VALUES ($1, $2, $3, $4, $5)`,
			p.Name, p.Kind, p.SortOrder, p.TargetCents, targetDate); err != nil {
			return fmt.Errorf("pot %q: %w", p.Name, err)
		}
	}

	for _, k := range ds.Kids {
		balance := k.ReportedBalanceCents
		var balanceDate *time.Time
		if k.ReportedBalanceDate != nil {
			t, err := time.Parse(dateLayout, *k.ReportedBalanceDate)
			if err != nil {
				return fmt.Errorf("kid %q: %w", k.Name, err)
			}
			balanceDate = &t
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO kids (name, sort_order, reported_balance_cents, reported_balance_date)
			 VALUES ($1, $2, $3, $4)`,
			k.Name, k.SortOrder, balance, balanceDate); err != nil {
			return fmt.Errorf("kid %q: %w", k.Name, err)
		}
	}

	if err := insertMasterSpecs(ctx, tx, "categories", "category_description_presets", "category_id", ds.Categories, true); err != nil {
		return err
	}
	if err := insertMasterSpecs(ctx, tx, "income_sources", "income_source_description_presets", "income_source_id", ds.IncomeSources, false); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// insertMasterSpecs writes categories or income sources and their curated
// description presets. Both tables have the same flag columns; only categories
// carry a savings pot and category presets carry a target (withTargets).
// Pots and kids are inserted before this runs, so the references are resolved
// by name in SQL.
func insertMasterSpecs(ctx context.Context, tx pgx.Tx, table, presetTable, fkCol string, specs []MasterSpec, withTargets bool) error {
	for _, s := range specs {
		var archivedAt *time.Time
		if s.Archived {
			now := time.Now()
			archivedAt = &now
		}
		var id int64
		var err error
		if withTargets {
			// Only categories have a savings pot column.
			err = tx.QueryRow(ctx,
				`INSERT INTO `+table+` (name, default_amount_cents, is_itemized, include_in_template,
				     autofill_actual, sort_order, archived_at, savings_pot_id)
				 VALUES ($1, $2, $3, $4, $5, $6, $7,
				     (SELECT id FROM pots WHERE name = $8))
				 RETURNING id`,
				s.Name, s.DefaultAmountCents, s.IsItemized, s.IncludeInTemplate,
				s.AutofillActual, s.SortOrder, archivedAt, s.SavingsPot).Scan(&id)
		} else {
			err = tx.QueryRow(ctx,
				`INSERT INTO `+table+` (name, default_amount_cents, is_itemized, include_in_template,
				     autofill_actual, sort_order, archived_at)
				 VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING id`,
				s.Name, s.DefaultAmountCents, s.IsItemized, s.IncludeInTemplate,
				s.AutofillActual, s.SortOrder, archivedAt).Scan(&id)
		}
		if err != nil {
			return fmt.Errorf("%s %q: %w", table, s.Name, err)
		}
		for i, pr := range s.Presets {
			if !withTargets || pr.Target == nil {
				if _, err := tx.Exec(ctx,
					`INSERT INTO `+presetTable+` (`+fkCol+`, description, sort_order) VALUES ($1, $2, $3)`,
					id, pr.Description, i); err != nil {
					return fmt.Errorf("%s %q preset %q: %w", table, s.Name, pr.Description, err)
				}
				continue
			}
			var potName, kidName, owner *string
			if pr.Target.Pot != "" {
				potName = &pr.Target.Pot
			} else {
				kidName = &pr.Target.Kid
				owner = &pr.Target.Owner
			}
			if _, err := tx.Exec(ctx,
				`INSERT INTO `+presetTable+` (`+fkCol+`, description, sort_order,
				     target_pot_id, target_kid_id, target_owner)
				 VALUES ($1, $2, $3,
				     (SELECT id FROM pots WHERE name = $4),
				     (SELECT id FROM kids WHERE name = $5),
				     $6)`,
				id, pr.Description, i, potName, kidName, owner); err != nil {
				return fmt.Errorf("%s %q preset %q: %w", table, s.Name, pr.Description, err)
			}
		}
	}
	return nil
}

// sheetsFor turns one dataset year into the importer's SheetData, using the
// same Overview/Details split the export parser produces: header rows and
// splits on Overview, dated line items on Details.
func sheetsFor(y YearSpec) []importer.SheetData {
	var out []importer.SheetData
	for _, m := range y.Months {
		// The dataset states every transaction's destination and every withdrawal
		// (even an empty section), so both sheets are marked as carrying them.
		ov := importer.SheetData{Year: y.Year, Month: m.Month, Kind: "Overview",
			HasLinkColumns: true, HasWithdrawalSection: true}
		for _, inc := range m.Incomes {
			ov.Incomes = append(ov.Incomes, importer.IncomeRow{Label: inc.Source, AmountCents: inc.AmountCents})
		}
		for _, bl := range m.BudgetLines {
			tracks := bl.TracksTransactions
			ov.Lines = append(ov.Lines, importer.BudgetLineRow{
				Label:              bl.Category,
				AmountCents:        bl.AmountCents,
				TracksTransactions: &tracks,
			})
		}
		for _, sp := range m.Splits {
			ov.Splits = append(ov.Splits, importer.SplitRow{PotName: sp.Pot, Percentage: sp.Percentage})
		}

		det := importer.SheetData{Year: y.Year, Month: m.Month, Kind: "Details",
			HasLinkColumns: true, HasWithdrawalSection: true}
		// Status words and destination owners are passed through unchanged: the
		// importer reads "paid"/"expected", "received"/"expected" and "ours"/"theirs".
		for _, tx := range m.Transactions {
			det.Txs = append(det.Txs, importer.TxRow{
				CategoryLabel: tx.Category,
				AmountCents:   tx.AmountCents,
				Description:   tx.Description,
				Date:          tx.Date,
				Status:        tx.Status,
				DestPot:       tx.DestPot,
				DestKid:       tx.DestKid,
				DestOwner:     tx.DestOwner,
			})
		}
		for _, itx := range m.IncomeTransactions {
			det.IncomeTxs = append(det.IncomeTxs, importer.IncomeTxRow{
				SourceLabel: itx.Source,
				AmountCents: itx.AmountCents,
				Description: itx.Description,
				Date:        itx.Date,
				Status:      itx.Status,
			})
		}
		for _, w := range m.Withdrawals {
			det.Withdrawals = append(det.Withdrawals, importer.WithdrawalRow{
				Date:        w.Date,
				PotName:     w.Pot,
				Description: w.Description,
				AmountCents: w.AmountCents,
			})
		}
		out = append(out, ov, det)
	}
	return out
}

func verifyMasterdataCounts(ctx context.Context, pool *pgxpool.Pool, ds *Dataset) error {
	want := map[string]int{
		"pots":           len(ds.Pots),
		"kids":           len(ds.Kids),
		"categories":     len(ds.Categories),
		"income_sources": len(ds.IncomeSources),
	}
	for table, n := range want {
		var got int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM `+table).Scan(&got); err != nil {
			return fmt.Errorf("count %s: %w", table, err)
		}
		if got != n {
			return fmt.Errorf("%s: %d rows after import, dataset has %d (importer created a row whose name did not match the dataset)", table, got, n)
		}
	}
	return nil
}

type nameIDs struct {
	pots, kids map[string]int64
}

func loadIDs(ctx context.Context, pool *pgxpool.Pool) (nameIDs, error) {
	pots, err := idsByName(ctx, pool, "pots")
	if err != nil {
		return nameIDs{}, err
	}
	kids, err := idsByName(ctx, pool, "kids")
	if err != nil {
		return nameIDs{}, err
	}
	return nameIDs{pots: pots, kids: kids}, nil
}

func idsByName(ctx context.Context, pool *pgxpool.Pool, table string) (map[string]int64, error) {
	rows, err := pool.Query(ctx, `SELECT id, name FROM `+table)
	if err != nil {
		return nil, fmt.Errorf("select %s: %w", table, err)
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var id int64
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		out[name] = id
	}
	return out, rows.Err()
}

func insertLedgers(ctx context.Context, pool *pgxpool.Pool, ds *Dataset, ids nameIDs) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer tx.Rollback(ctx)

	for _, pl := range ds.PotLedger {
		date, err := time.Parse(dateLayout, pl.Date)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO pot_ledger (pot_id, entry_type, amount_cents, description, entry_date)
			 VALUES ($1, $2, $3, $4, $5)`,
			ids.pots[pl.Pot], pl.EntryType, pl.AmountCents, pl.Description, date); err != nil {
			return fmt.Errorf("pot ledger %q: %w", pl.Description, err)
		}
	}
	for _, kl := range ds.KidLedger {
		date, err := time.Parse(dateLayout, kl.Date)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO kid_savings_ledger (kid_id, owner, entry_type, amount_cents, description, entry_date)
			 VALUES ($1, $2, $3, $4, $5, $6)`,
			ids.kids[kl.Kid], kl.Owner, kl.EntryType, kl.AmountCents, kl.Description, date); err != nil {
			return fmt.Errorf("kid ledger %q: %w", kl.Description, err)
		}
	}
	return tx.Commit(ctx)
}

func logSummary(ctx context.Context, pool *pgxpool.Pool, links savingsLinkCounts) error {
	var years, periods, closed, txs, incTxs, splits, potRows, allocations, carryoverOut, carryoverIncome, kidRows int64
	err := pool.QueryRow(ctx, `
		SELECT
		  (SELECT count(*) FROM years),
		  (SELECT count(*) FROM periods),
		  (SELECT count(*) FROM periods WHERE status='closed'),
		  (SELECT count(*) FROM transactions),
		  (SELECT count(*) FROM income_transactions),
		  (SELECT count(*) FROM pot_splits),
		  (SELECT count(*) FROM pot_ledger),
		  (SELECT count(*) FROM pot_ledger WHERE entry_type='allocation'),
		  (SELECT count(*) FROM pot_ledger WHERE entry_type='carryover_out'),
		  (SELECT count(*) FROM income_entries WHERE entry_type='carryover'),
		  (SELECT count(*) FROM kid_savings_ledger)`).
		Scan(&years, &periods, &closed, &txs, &incTxs, &splits, &potRows, &allocations, &carryoverOut, &carryoverIncome, &kidRows)
	if err != nil {
		return fmt.Errorf("summary: %w", err)
	}
	slog.Info("seed realistic complete",
		"years", years,
		"periods", periods,
		"periodsClosed", closed,
		"transactions", txs,
		"incomeTransactions", incTxs,
		"potSplits", splits,
		"potLedgerRows", potRows,
		"allocationRows", allocations,
		"carryoverOutRows", carryoverOut,
		"carryoverIncomeEntries", carryoverIncome,
		"kidLedgerRows", kidRows,
		"linkedPotDeposits", links.potDeposits,
		"linkedKidDeposits", links.kidDeposits,
		"bookedWithdrawals", links.withdrawals,
	)
	return nil
}

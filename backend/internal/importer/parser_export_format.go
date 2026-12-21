package importer

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/xuri/excelize/v2"
)

// exportSheetRe matches month sheets written by this app's own Excel export
// (backend/internal/httpapi/export_handlers.go), named e.g. "2026-07" —
// distinct from the legacy Fam_Finance sheet naming ("7-26-Overview").
var exportSheetRe = regexp.MustCompile(`^(\d{4})-(\d{2})$`)

const (
	modeNone       = ""
	modeIncome     = "income"
	modeExpense    = "expense"
	modeTx         = "tx"
	modeIncomeTx   = "incomeTx"
	modeWithdrawal = "withdrawal"
)

// sectionHeaders are the column-header rows the export writes directly under a
// section title. They are only skipped in that position, so a category or
// source that happens to be named "Categorie" is still imported as data.
var sectionHeaders = map[string][]string{
	modeIncome:     {"bron", "source"},
	modeExpense:    {"categorie", "category"},
	modeTx:         {"datum", "date"},
	modeIncomeTx:   {"datum", "date"},
	modeWithdrawal: {"datum", "date"},
}

// ParseXLSXExportFormat reads sheets produced by this app's own export
// (one sheet per month, named YYYY-MM in both languages: the Income/Expenses/
// Transactions/Income transactions/Savings withdrawals sections, in Dutch or
// English depending on the export's lang parameter) and returns the same SheetData shape ParseXLSX
// produces, so Run() needs no changes to consume either source. Pot splits are
// not present in the export format, so periods parsed this way import without
// splits — a close on such a period allocates nothing to pots (see mapper.go).
func ParseXLSXExportFormat(path string) ([]SheetData, []string, error) {
	f, err := openWorkbook(path)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	return parseExportWorkbook(f)
}

func parseExportWorkbook(f *excelize.File) ([]SheetData, []string, error) {
	var sheets []SheetData
	var skipped []string
	for _, sheet := range f.GetSheetList() {
		m := exportSheetRe.FindStringSubmatch(sheet)
		if m == nil {
			skipped = append(skipped, sheet)
			continue
		}
		year, _ := strconv.Atoi(m[1])
		month, _ := strconv.Atoi(m[2])

		rows, err := f.GetRows(sheet)
		if err != nil {
			return nil, nil, fmt.Errorf("read sheet %q: %w", sheet, err)
		}

		c := parseExportSheet(sheet, rows)
		sheets = append(sheets,
			SheetData{Year: year, Month: month, Kind: "Overview", Incomes: c.incomes, Lines: c.lines, Problems: c.problems},
			SheetData{
				Year: year, Month: month, Kind: "Details",
				Txs: c.txs, IncomeTxs: c.incomeTxs, Withdrawals: c.withdrawals,
				HasLinkColumns:       c.hasLinkColumns,
				HasWithdrawalSection: c.hasWithdrawalSection,
			},
		)
	}
	return sheets, skipped, nil
}

type exportSheetContent struct {
	incomes   []IncomeRow
	lines     []BudgetLineRow
	txs       []TxRow
	incomeTxs []IncomeTxRow
	// withdrawals are the rows of the savings-withdrawals section ("Opnames
	// spaargeld" / "Savings withdrawals").
	withdrawals []WithdrawalRow
	// hasLinkColumns: the transactions header carries the savings-pot and kid
	// columns (Spaarpot/Kind or Savings pot/Kid), so the sheet states every
	// transaction's destination.
	hasLinkColumns bool
	// hasWithdrawalSection: the sheet has a savings-withdrawals section, even
	// an empty one. Its absence means "says nothing about withdrawals".
	hasWithdrawalSection bool
	problems             []string
}

// headerColumns maps the labels of a section's column-header row to their
// column index (lowercased), so the newer Status/Spaarpot/Kind/Eigenaar columns
// are found by name, not position. Exports from before those columns existed
// simply lack the labels and every lookup returns -1.
func headerColumns(row []string) map[string]int {
	out := make(map[string]int, len(row))
	for i, h := range row {
		key := strings.ToLower(strings.TrimSpace(h))
		if _, seen := out[key]; key != "" && !seen {
			out[key] = i
		}
	}
	return out
}

// findColumn returns the index of the first of names present in headers, or -1.
func findColumn(headers map[string]int, names ...string) int {
	for _, n := range names {
		if i, ok := headers[n]; ok {
			return i
		}
	}
	return -1
}

func parseExportSheet(sheet string, rows [][]string) exportSheetContent {
	var c exportSheetContent
	mode := modeNone
	expectHeader := false

	// Column indexes of the optional columns, -1 when the sheet lacks them.
	txStatusCol, txPotCol, txKidCol, txOwnerCol := -1, -1, -1, -1
	incomeTxStatusCol := -1
	// Kid and owner columns of the savings-withdrawals section (absent in older exports).
	wdKidCol, wdOwnerCol := -1, -1

	col := func(row []string, i int) string {
		if i < 0 {
			return ""
		}
		if i < len(row) {
			return strings.TrimSpace(row[i])
		}
		return ""
	}
	problem := func(colLetter string, rowNum int, format string, args ...any) {
		c.problems = append(c.problems,
			fmt.Sprintf("%s!%s%d: %s", sheet, colLetter, rowNum, fmt.Sprintf(format, args...)))
	}
	// amount reads one amount cell, reporting anything unreadable. Blank is
	// distinguished from unreadable so a genuinely empty row stays silent.
	amount := func(raw, colLetter string, rowNum int) (int64, bool) {
		cents, err := parseCents(raw)
		if err != nil {
			if errors.Is(err, errEmptyAmount) {
				problem(colLetter, rowNum, "row has no amount, skipped")
			} else {
				problem(colLetter, rowNum, "%v", err)
			}
			return 0, false
		}
		return cents, true
	}
	// normalizeStatus maps the Dutch or English status words to the values the
	// mapper expects. Unknown words pass through unchanged so the mapper can
	// report them; a blank cell stays blank (an old export: paid or received).
	normalizeStatus := func(raw, done string) string {
		switch strings.ToLower(strings.TrimSpace(raw)) {
		case "":
			return ""
		case "verwacht", "expected":
			return "expected"
		case "betaald", "paid", "ontvangen", "received":
			return done
		}
		return strings.TrimSpace(raw)
	}
	// normalizeOwner maps the owner cell (ons/kind, or ours/theirs) to
	// ours/theirs. Unknown values pass through so the mapper can report them.
	normalizeOwner := func(raw string) string {
		switch strings.ToLower(strings.TrimSpace(raw)) {
		case "":
			return ""
		case "ons", "ours":
			return "ours"
		case "kind", "theirs":
			return "theirs"
		}
		return strings.TrimSpace(raw)
	}

	for i, row := range rows {
		rowNum := i + 1
		a := col(row, 0)
		al := strings.ToLower(a)

		// A section word is a heading only when it stands alone in its row, and
		// a totals word ends a section only when the row has no Type cell.
		// Without that, a category named "Transactions" or "Surplus" (which has
		// an amount and a Type next to it) ended the expenses section and every
		// line after it was silently dropped.
		restEmpty := true
		for _, cellValue := range row[min(1, len(row)):] {
			if strings.TrimSpace(cellValue) != "" {
				restEmpty = false
				break
			}
		}
		keyword := al
		switch al {
		case "inkomsten", "income", "inkomsten transacties", "income transactions",
			"uitgaven", "expenses", "transacties", "transactions",
			"opnames spaargeld", "savings withdrawals":
			if !restEmpty {
				keyword = ""
			}
		case "totaal inkomsten", "total income", "totaal uitgaven", "total expenses",
			"totaal opnames", "total withdrawals", "surplus":
			if mode == modeExpense && col(row, 2) != "" {
				keyword = ""
			}
		}

		switch keyword {
		case "inkomsten", "income":
			mode, expectHeader = modeIncome, true
			continue
		case "inkomsten transacties", "income transactions":
			mode, expectHeader = modeIncomeTx, true
			continue
		case "uitgaven", "expenses":
			mode, expectHeader = modeExpense, true
			continue
		case "transacties", "transactions":
			mode, expectHeader = modeTx, true
			continue
		case "opnames spaargeld", "savings withdrawals":
			mode, expectHeader = modeWithdrawal, true
			c.hasWithdrawalSection = true
			continue
		// Anchored on the exact strings the export writes: a prefix match ends
		// the section on a real category named "Totaal onderhoud" (a Dutch
		// category name, "Total maintenance") too, silently discarding every
		// row after it.
		case "totaal inkomsten", "total income",
			"totaal uitgaven", "total expenses",
			"totaal opnames", "total withdrawals",
			"surplus":
			mode, expectHeader = modeNone, false
			continue
		}

		if expectHeader {
			expectHeader = false
			headers := headerColumns(row)
			if isSectionHeader(mode, al) {
				switch mode {
				case modeTx:
					txStatusCol = findColumn(headers, "status")
					txPotCol = findColumn(headers, "spaarpot", "savings pot")
					txKidCol = findColumn(headers, "kind", "kid")
					txOwnerCol = findColumn(headers, "eigenaar", "owner")
					c.hasLinkColumns = txPotCol >= 0 && txKidCol >= 0
				case modeIncomeTx:
					incomeTxStatusCol = findColumn(headers, "status")
				case modeWithdrawal:
					wdKidCol = findColumn(headers, "kind", "kid")
					wdOwnerCol = findColumn(headers, "eigenaar", "owner")
				}
				continue
			}
		}

		switch mode {
		case modeIncome:
			amt := col(row, 1)
			if a == "" && amt == "" {
				continue
			}
			// close() writes its own carryover entry; re-importing the exported
			// one double-counts it and invents an income source named after it.
			if isCarryoverLabel(a) {
				continue
			}
			cents, ok := amount(amt, "B", rowNum)
			if !ok {
				continue
			}
			if a == "" {
				problem("A", rowNum, "income row has no source name, skipped")
				continue
			}
			c.incomes = append(c.incomes, IncomeRow{Label: unescapeExportCell(a), AmountCents: cents})

		case modeExpense:
			amt := col(row, 1)
			if a == "" && amt == "" {
				continue
			}
			cents, ok := amount(amt, "B", rowNum)
			if !ok {
				continue
			}
			if a == "" {
				problem("A", rowNum, "expense row has no category name, skipped")
				continue
			}
			c.lines = append(c.lines, BudgetLineRow{
				Label:              unescapeExportCell(a),
				AmountCents:        cents,
				TracksTransactions: parseExpenseType(col(row, 2)),
			})

		case modeTx:
			// The Datum column is nullable and the export writes it empty for a
			// dateless transaction, so the row's identity comes from the
			// category/amount columns, never from column A being non-empty.
			catLabel, desc, amt := col(row, 1), col(row, 2), col(row, 3)
			if catLabel == "" && amt == "" {
				continue
			}
			cents, ok := amount(amt, "D", rowNum)
			if !ok {
				continue
			}
			if catLabel == "" {
				problem("B", rowNum, "transaction row has no category, skipped")
				continue
			}
			tx := TxRow{CategoryLabel: unescapeExportCell(catLabel), AmountCents: cents, Description: unescapeExportCell(desc), Date: a}
			tx.Status = normalizeStatus(col(row, txStatusCol), "paid")
			tx.DestPot = unescapeExportCell(col(row, txPotCol))
			tx.DestKid = unescapeExportCell(col(row, txKidCol))
			tx.DestOwner = normalizeOwner(col(row, txOwnerCol))
			c.txs = append(c.txs, tx)

		case modeIncomeTx:
			srcLabel, desc, amt := col(row, 1), col(row, 2), col(row, 3)
			if srcLabel == "" && amt == "" {
				continue
			}
			cents, ok := amount(amt, "D", rowNum)
			if !ok {
				continue
			}
			if srcLabel == "" {
				problem("B", rowNum, "income transaction row has no source, skipped")
				continue
			}
			c.incomeTxs = append(c.incomeTxs, IncomeTxRow{
				SourceLabel: unescapeExportCell(srcLabel),
				AmountCents: cents,
				Description: unescapeExportCell(desc),
				Date:        a,
				Status:      normalizeStatus(col(row, incomeTxStatusCol), "received"),
			})

		case modeWithdrawal:
			pot, desc, amt := col(row, 1), col(row, 2), col(row, 3)
			kid, ownerRaw := col(row, wdKidCol), col(row, wdOwnerCol)
			if a == "" && pot == "" && kid == "" && amt == "" {
				continue
			}
			cents, ok := amount(amt, "D", rowNum)
			if !ok {
				continue
			}
			if pot == "" && kid == "" {
				problem("B", rowNum, "withdrawal row has no savings pot or kid, skipped")
				continue
			}
			if pot != "" && kid != "" {
				problem("B", rowNum, "withdrawal row names both a savings pot and a kid, skipped")
				continue
			}
			if cents <= 0 {
				problem("D", rowNum, "withdrawal amount must be positive, skipped")
				continue
			}
			date := a
			if _, err := time.Parse("2006-01-02", date); err != nil {
				if date != "" {
					problem("A", rowNum, "withdrawal date %q is not YYYY-MM-DD, booked on the 1st of the month", date)
				}
				date = ""
			}
			c.withdrawals = append(c.withdrawals, WithdrawalRow{
				Date:        date,
				PotName:     unescapeExportCell(pot),
				KidName:     unescapeExportCell(kid),
				KidOwner:    normalizeOwner(ownerRaw),
				Description: unescapeExportCell(desc),
				AmountCents: cents,
			})
		}
	}
	return c
}

// parseExpenseType reads the expenses section's Type column, which the export
// writes as "Vast"/"Fixed" (amount_cents is the line's amount) or
// "Boekingen"/"Transactions" (the amount is the sum of its transactions). Carrying it back is what makes the
// round trip exact: inferring tracks_transactions from a label match against
// the Transacties section flipped an untracked line to tracked as soon as it
// had any stale transactions under it — legitimate data, since the toggle is
// deliberately per-period — and its effective amount then switched from
// amount_cents to the transaction sum. An unrecognized or missing value
// returns nil, leaving the fallback in place.
func parseExpenseType(raw string) *bool {
	tracked := true
	untracked := false
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "boekingen", "transactions":
		return &tracked
	case "vast", "fixed":
		return &untracked
	}
	return nil
}

// unescapeExportCell undoes the apostrophe the export prefixes to any text that
// a spreadsheet would otherwise read back as a formula (sanitizeExportCell in
// export_handlers.go), so a category literally named "-Onderhoud" round-trips
// to itself instead of creating a second category named "'-Onderhoud".
func unescapeExportCell(s string) string {
	if len(s) >= 2 && s[0] == '\'' {
		switch s[1] {
		case '=', '+', '-', '@', '\t', '\r':
			return s[1:]
		}
	}
	return s
}

func isSectionHeader(mode, labelLower string) bool {
	for _, h := range sectionHeaders[mode] {
		if labelLower == h {
			return true
		}
	}
	return false
}

// DetectAndParse picks the legacy Fam_Finance parser or this app's own
// export-format parser based on which sheet-naming pattern the workbook
// uses, so callers don't need to know the format in advance.
func DetectAndParse(path string) ([]SheetData, []string, error) {
	f, err := openWorkbook(path)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()

	sheetList := f.GetSheetList()
	for _, s := range sheetList {
		if sheetRe.MatchString(s) {
			return parseLegacyWorkbook(f)
		}
	}
	for _, s := range sheetList {
		if exportSheetRe.MatchString(s) {
			return parseExportWorkbook(f)
		}
	}
	return nil, nil, errors.New("unrecognized workbook format: no legacy or export sheet names found")
}

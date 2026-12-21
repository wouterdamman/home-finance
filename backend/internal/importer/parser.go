package importer

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/xuri/excelize/v2"
)

// openOpts bounds what excelize inflates from an uploaded workbook. Its
// default UnzipSizeLimit is ~16GB and readFile pre-allocates an entry's
// *declared* uncompressed size, so a 15MB upload declaring a 15GB entry would
// OOM the process long before the 20MB upload cap ever mattered.
var openOpts = excelize.Options{UnzipSizeLimit: 100 << 20, UnzipXMLSizeLimit: 16 << 20}

func openWorkbook(path string) (*excelize.File, error) {
	f, err := excelize.OpenFile(path, openOpts)
	if err != nil {
		return nil, fmt.Errorf("open xlsx: %w", err)
	}
	return f, nil
}

type SheetData struct {
	Year      int
	Month     int
	Kind      string // "Overview" or "Details"
	Incomes   []IncomeRow
	Lines     []BudgetLineRow
	Splits    []SplitRow
	Txs       []TxRow
	IncomeTxs []IncomeTxRow
	// Withdrawals are the savings withdrawals booked into the month (the export's
	// savings-withdrawals section, "Opnames spaargeld" or "Savings withdrawals").
	// Only the export-format Details sheet carries them.
	Withdrawals []WithdrawalRow
	// HasLinkColumns is set when the sheet's transactions header carries the
	// savings-pot and kid columns, i.e. it states every transaction's destination.
	// Exports from before those columns never set it.
	HasLinkColumns bool
	// HasWithdrawalSection is set when the sheet has a savings-withdrawals
	// section, even an empty one. When it is false the sheet says nothing about
	// withdrawals and the month's booked withdrawals are left untouched.
	HasWithdrawalSection bool
	// Problems lists cells this sheet carried that could not be imported
	// (unreadable or out-of-range amounts). They are surfaced in the import
	// Report instead of being silently turned into a zero or dropped.
	Problems []string
}

type IncomeRow struct {
	Label       string
	AmountCents int64
}

type BudgetLineRow struct {
	Label       string
	AmountCents int64
	// TracksTransactions carries the export's Type column (Vast/Boekingen),
	// so a reimport restores the period's own tracks_transactions value. nil
	// means the sheet did not say; mapper.Run then leaves an existing line's
	// setting alone and creates a new line as not tracking.
	TracksTransactions *bool
}

type SplitRow struct {
	PotName    string
	Percentage float64 // 0–100
}

type TxRow struct {
	CategoryLabel string
	AmountCents   int64
	Description   string
	// Date is the transaction date in YYYY-MM-DD form. mapper.Run() falls back
	// to day 1 of the month when it is empty.
	Date string
	// Status is "paid" or "expected" as the export's Status column says. Empty
	// when the sheet has no Status column (an older export): the mapper then
	// treats the row as paid. Any other value is passed through for the mapper
	// to report.
	Status string
	// DestPot names the savings pot the row feeds, DestKid the kid whose savings
	// it feeds, and DestOwner is "ours" or "theirs" for DestKid. All empty when
	// the row has no destination.
	DestPot   string
	DestKid   string
	DestOwner string
}

// IncomeTxRow is one line item of an itemized income source, the income-side
// mirror of TxRow.
type IncomeTxRow struct {
	SourceLabel string
	AmountCents int64
	Description string
	Date        string
	// Status is "received" or "expected"; empty means received (older exports).
	Status string
}

// WithdrawalRow is one savings withdrawal booked into a month (the export's
// savings-withdrawals section). AmountCents is positive; the mapper stores it
// as a negative pot_ledger row, the same way the app books one.
type WithdrawalRow struct {
	// Date is YYYY-MM-DD, or empty when the cell was blank or unreadable (the
	// mapper then uses the first day of the month).
	Date string
	// PotName is set for a pot withdrawal; KidName (and KidOwner, ours|theirs)
	// for a kid withdrawal. Exactly one of the two is set.
	PotName     string
	KidName     string
	KidOwner    string
	Description string
	AmountCents int64
}

// isCarryoverLabel reports whether an income label is one of the
// "Doorlopen maand <maand>" entries that closing a period generates ("Carryover
// from <month>" is accepted too: the UI shows that wording and older demo data
// stored it). They must never be re-imported as ordinary income: close writes
// its own copy, so an imported one double-counts the carryover and invents an
// income source for it.
func isCarryoverLabel(label string) bool {
	l := strings.ToLower(strings.TrimSpace(label))
	return strings.HasPrefix(l, "doorlopen maand") || strings.HasPrefix(l, "carryover from")
}

// maxImportAmountCents mirrors httpapi.maxAmountCents (1,000,000.00 in the
// app's currency). The importer cannot reference that constant directly
// (httpapi imports this package), but a cell must obey the same bound as an
// amount typed into the UI: "1e300" otherwise saturates int64, and every
// aggregate over that month then fails with "bigint out of range", leaving it
// permanently unloadable with no UI path to delete the row.
const maxImportAmountCents = 100_000_000

var (
	// errEmptyAmount means the cell was blank — usually "not a data row",
	// which callers distinguish from a cell that held something unreadable.
	errEmptyAmount = errors.New("empty amount cell")
	// errAmountRange means the cell held a number the app cannot store.
	errAmountRange = errors.New("amount out of range")
)

// amountRe finds the numeric core of a cell, skipping any currency prefix
// ("€ 1.234,56") or suffix ("1 234,56 EUR").
var amountRe = regexp.MustCompile(`[0-9][0-9.,]*(?:[eE][-+]?[0-9]+)?`)

// parseCents converts a spreadsheet cell to integer cents. GetRows returns
// *formatted* values, so the same amount reaches us as "1234.56", "1.234,56"
// or "€ 1 234,56" depending on what the user's Excel locale wrote: whichever
// of "." or "," comes last is the decimal separator, every other one is a
// thousands separator. Returns an error rather than 0 for anything it cannot
// read, so a bad cell is reported instead of silently importing as zero — and
// bounds the result, so an absurd value can't poison the month's aggregates.
func parseCents(s string) (int64, error) {
	t := strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s)
	if t == "" {
		return 0, errEmptyAmount
	}

	loc := amountRe.FindStringIndex(t)
	if loc == nil {
		return 0, fmt.Errorf("could not read %q as an amount", s)
	}
	num := t[loc[0]:loc[1]]
	// A minus can sit before the currency symbol ("-€ 5,00") as easily as
	// after it, and accountants' parentheses mean the same thing.
	neg := strings.ContainsAny(t[:loc[0]], "-−") ||
		(strings.HasPrefix(t, "(") && strings.HasSuffix(t, ")"))

	mantissa, exp := num, ""
	if i := strings.IndexAny(num, "eE"); i >= 0 {
		mantissa, exp = num[:i], num[i:]
	}
	intPart, frac := mantissa, ""
	if i := strings.LastIndexAny(mantissa, ".,"); i >= 0 {
		intPart, frac = mantissa[:i], mantissa[i+1:]
	}
	intPart = strings.NewReplacer(".", "", ",", "").Replace(intPart)
	if intPart == "" {
		intPart = "0"
	}
	normalized := intPart
	if frac != "" {
		normalized += "." + frac
	}

	f, err := strconv.ParseFloat(normalized+exp, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, fmt.Errorf("%w: %q", errAmountRange, s)
	}
	cents := math.Round(f * 100)
	if math.Abs(cents) > maxImportAmountCents {
		return 0, fmt.Errorf("%w: %q", errAmountRange, s)
	}
	if neg {
		cents = -cents
	}
	return int64(cents), nil
}

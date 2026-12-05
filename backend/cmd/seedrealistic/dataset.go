package main

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"math"
	"time"
)

//go:embed dataset.json
var datasetJSON []byte

const dateLayout = "2006-01-02"

type Dataset struct {
	Kids          []KidSpec       `json:"kids"`
	Pots          []PotSpec       `json:"pots"`
	Categories    []MasterSpec    `json:"categories"`
	IncomeSources []MasterSpec    `json:"incomeSources"`
	Years         []YearSpec      `json:"years"`
	PotLedger     []PotLedgerSpec `json:"potLedger"`
	KidLedger     []KidLedgerSpec `json:"kidLedger"`
}

type KidSpec struct {
	Name                 string  `json:"name"`
	SortOrder            int     `json:"sortOrder"`
	ReportedBalanceCents *int64  `json:"reportedBalanceCents"`
	ReportedBalanceDate  *string `json:"reportedBalanceDate"`
}

// PotSpec describes a savings pot. A savings target is optional and only
// allowed on a normal pot; TargetDate is YYYY-MM-DD.
type PotSpec struct {
	Name        string  `json:"name"`
	Kind        string  `json:"kind"`
	SortOrder   int     `json:"sortOrder"`
	TargetCents *int64  `json:"targetCents,omitempty"`
	TargetDate  *string `json:"targetDate,omitempty"`
}

// MasterSpec describes a category or an income source; both tables carry the
// same flags. SavingsPot is set on categories only.
type MasterSpec struct {
	Name               string       `json:"name"`
	IsItemized         bool         `json:"isItemized"`
	IncludeInTemplate  bool         `json:"includeInTemplate"`
	AutofillActual     bool         `json:"autofillActual"`
	DefaultAmountCents int64        `json:"defaultAmountCents"`
	SortOrder          int          `json:"sortOrder"`
	Archived           bool         `json:"archived"`
	SavingsPot         *string      `json:"savingsPot"`
	Presets            []PresetSpec `json:"presets"`
}

// PresetSpec is a curated description. Target is nil for a plain preset; only
// category presets may carry one (income source presets have no target columns).
type PresetSpec struct {
	Description string        `json:"description"`
	Target      *PresetTarget `json:"target"`
}

// PresetTarget names either a savings pot, or a kid with the owner ("ours" or
// "theirs") whose savings the transaction feeds.
type PresetTarget struct {
	Pot   string `json:"pot,omitempty"`
	Kid   string `json:"kid,omitempty"`
	Owner string `json:"owner,omitempty"`
}

type YearSpec struct {
	Year         int         `json:"year"`
	CloseThrough int         `json:"closeThrough"`
	Months       []MonthSpec `json:"months"`
}

type MonthSpec struct {
	Month              int              `json:"month"`
	Incomes            []IncomeSpec     `json:"incomes"`
	IncomeTransactions []IncomeTxSpec   `json:"incomeTransactions"`
	BudgetLines        []BudgetLineSpec `json:"budgetLines"`
	Transactions       []TxSpec         `json:"transactions"`
	Splits             []SplitSpec      `json:"splits"`
	Withdrawals        []WithdrawalSpec `json:"withdrawals"`
}

type IncomeSpec struct {
	Source      string `json:"source"`
	AmountCents int64  `json:"amountCents"`
}

type IncomeTxSpec struct {
	Source      string `json:"source"`
	AmountCents int64  `json:"amountCents"`
	Description string `json:"description"`
	Date        string `json:"date"`
	// Status is "received" (the default when empty) or "expected".
	Status string `json:"status,omitempty"`
}

type BudgetLineSpec struct {
	Category           string `json:"category"`
	AmountCents        int64  `json:"amountCents"`
	TracksTransactions bool   `json:"tracksTransactions"`
}

type TxSpec struct {
	Category    string `json:"category"`
	AmountCents int64  `json:"amountCents"`
	Description string `json:"description"`
	Date        string `json:"date"`
	// Status is "paid" (the default when empty) or "expected".
	Status string `json:"status,omitempty"`
	// DestPot or DestKid (with DestOwner "ours" or "theirs") is the savings
	// destination the transaction feeds. At most one of them is set.
	DestPot   string `json:"destPot,omitempty"`
	DestKid   string `json:"destKid,omitempty"`
	DestOwner string `json:"destOwner,omitempty"`
}

type SplitSpec struct {
	Pot        string  `json:"pot"`
	Percentage float64 `json:"percentage"`
}

// WithdrawalSpec is a savings withdrawal booked into a month. AmountCents is
// positive; the loader stores it as a negative pot_ledger row.
type WithdrawalSpec struct {
	Pot         string `json:"pot"`
	AmountCents int64  `json:"amountCents"`
	Description string `json:"description"`
	Date        string `json:"date"`
}

type PotLedgerSpec struct {
	Pot         string `json:"pot"`
	EntryType   string `json:"entryType"`
	AmountCents int64  `json:"amountCents"`
	Description string `json:"description"`
	Date        string `json:"date"`
}

type KidLedgerSpec struct {
	Kid         string `json:"kid"`
	Owner       string `json:"owner"`
	EntryType   string `json:"entryType"`
	AmountCents int64  `json:"amountCents"`
	Description string `json:"description"`
	Date        string `json:"date"`
}

func parseDataset(raw []byte) (*Dataset, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var ds Dataset
	if err := dec.Decode(&ds); err != nil {
		return nil, fmt.Errorf("decode dataset: %w", err)
	}
	return &ds, nil
}

// Validate returns every structural problem in the dataset. The loader runs it
// before touching the database, so a bad file never leaves a half-wiped DB.
func (ds *Dataset) Validate() []string {
	var p []string
	add := func(format string, args ...any) { p = append(p, fmt.Sprintf(format, args...)) }

	kidNames := map[string]bool{}
	for _, k := range ds.Kids {
		if kidNames[k.Name] {
			add("kid %q listed twice", k.Name)
		}
		kidNames[k.Name] = true
		if k.ReportedBalanceDate != nil {
			if _, err := time.Parse(dateLayout, *k.ReportedBalanceDate); err != nil {
				add("kid %q: reportedBalanceDate %q: %v", k.Name, *k.ReportedBalanceDate, err)
			}
		}
	}

	potKinds := map[string]string{}
	carryovers := 0
	for _, pot := range ds.Pots {
		if _, dup := potKinds[pot.Name]; dup {
			add("pot %q listed twice", pot.Name)
		}
		switch pot.Kind {
		case "normal":
		case "carryover":
			carryovers++
		default:
			add("pot %q: unknown kind %q", pot.Name, pot.Kind)
		}
		if pot.TargetCents != nil || pot.TargetDate != nil {
			if pot.Kind != "normal" {
				add("pot %q: a savings target is only allowed on a normal pot, not %s", pot.Name, pot.Kind)
			}
			if pot.TargetCents == nil || *pot.TargetCents <= 0 {
				add("pot %q: targetCents must be set and positive", pot.Name)
			}
			if pot.TargetDate == nil {
				add("pot %q: targetDate must be set with targetCents", pot.Name)
			} else if _, err := time.Parse(dateLayout, *pot.TargetDate); err != nil {
				add("pot %q: targetDate %q: %v", pot.Name, *pot.TargetDate, err)
			}
		}
		potKinds[pot.Name] = pot.Kind
	}
	if carryovers > 1 {
		add("more than one carryover pot (%d); the schema allows one", carryovers)
	}

	categories := map[string]MasterSpec{}
	for _, c := range ds.Categories {
		if _, dup := categories[c.Name]; dup {
			add("category %q listed twice", c.Name)
		}
		categories[c.Name] = c
		if c.SavingsPot != nil {
			switch kind, ok := potKinds[*c.SavingsPot]; {
			case !ok:
				add("category %q: savingsPot %q is not a pot", c.Name, *c.SavingsPot)
			case kind != "normal":
				add("category %q: savingsPot %q is the %s pot; only normal pots take savings", c.Name, *c.SavingsPot, kind)
			}
			if !c.IsItemized {
				add("category %q: savingsPot needs an itemized category", c.Name)
			}
		}
		seen := map[string]bool{}
		for _, pr := range c.Presets {
			if seen[pr.Description] {
				add("category %q: preset %q listed twice", c.Name, pr.Description)
			}
			seen[pr.Description] = true
			if pr.Target != nil {
				checkPresetTarget(&p, fmt.Sprintf("category %q: preset %q", c.Name, pr.Description), pr.Target, potKinds, kidNames)
			}
		}
	}
	sources := map[string]MasterSpec{}
	for _, s := range ds.IncomeSources {
		if _, dup := sources[s.Name]; dup {
			add("income source %q listed twice", s.Name)
		}
		sources[s.Name] = s
		if s.SavingsPot != nil {
			add("income source %q: savingsPot is only for categories", s.Name)
		}
		seen := map[string]bool{}
		for _, pr := range s.Presets {
			if seen[pr.Description] {
				add("income source %q: preset %q listed twice", s.Name, pr.Description)
			}
			seen[pr.Description] = true
			if pr.Target != nil {
				add("income source %q: preset %q has a target; income source presets cannot target a pot or kid", s.Name, pr.Description)
			}
		}
	}

	prevYear := 0
	for _, y := range ds.Years {
		if y.Year <= prevYear {
			add("year %d is not after year %d; years must be ascending", y.Year, prevYear)
		}
		prevYear = y.Year
		if y.CloseThrough < 0 || y.CloseThrough > 12 {
			add("year %d: closeThrough %d outside 0..12", y.Year, y.CloseThrough)
		}
		seenMonth := map[int]bool{}
		for _, m := range y.Months {
			where := fmt.Sprintf("%d-%02d", y.Year, m.Month)
			if m.Month < 1 || m.Month > 12 {
				add("%s: month outside 1..12", where)
				continue
			}
			if seenMonth[m.Month] {
				add("%s: month listed twice", where)
			}
			seenMonth[m.Month] = true

			for _, inc := range m.Incomes {
				if _, ok := sources[inc.Source]; !ok {
					add("%s: income references unknown source %q", where, inc.Source)
				}
			}
			for _, itx := range m.IncomeTransactions {
				src, ok := sources[itx.Source]
				if !ok {
					add("%s: income transaction references unknown source %q", where, itx.Source)
				} else if !src.IsItemized {
					add("%s: income transaction on %q, which is not isItemized; the importer would flip it", where, itx.Source)
				}
				checkDateInYear(&p, where, "income transaction", itx.Date, y.Year)
				checkStatus(&p, where, "income transaction", itx.Status, "received", "expected")
				if itx.Status == "expected" && m.Month <= y.CloseThrough {
					add("%s: expected income transaction in a closed month; closing refuses expected rows", where)
				}
			}
			seenLine := map[string]bool{}
			for _, bl := range m.BudgetLines {
				if _, ok := categories[bl.Category]; !ok {
					add("%s: budget line references unknown category %q", where, bl.Category)
				}
				if seenLine[bl.Category] {
					add("%s: budget line for %q listed twice", where, bl.Category)
				}
				seenLine[bl.Category] = true
			}
			for _, tx := range m.Transactions {
				c, ok := categories[tx.Category]
				if !ok {
					add("%s: transaction references unknown category %q", where, tx.Category)
				} else if !c.IsItemized {
					add("%s: transaction on %q, which is not isItemized; the importer would flip it", where, tx.Category)
				}
				checkDateInYear(&p, where, "transaction", tx.Date, y.Year)
				checkStatus(&p, where, "transaction", tx.Status, "paid", "expected")
				if tx.Status == "expected" && m.Month <= y.CloseThrough {
					add("%s: expected transaction in a closed month; closing refuses expected rows", where)
				}
				checkDestination(&p, where, tx, potKinds, kidNames)
			}
			for _, w := range m.Withdrawals {
				if kind, ok := potKinds[w.Pot]; !ok {
					add("%s: withdrawal references unknown pot %q", where, w.Pot)
				} else if kind != "normal" {
					add("%s: withdrawal from %s pot %q; withdrawals come from normal pots", where, kind, w.Pot)
				}
				if w.AmountCents <= 0 {
					add("%s: withdrawal from %q of %d must be positive", where, w.Pot, w.AmountCents)
				}
				checkDateInYear(&p, where, "withdrawal", w.Date, y.Year)
			}
			if len(m.Splits) == 0 {
				add("%s: no pot splits", where)
			}
			total := 0.0
			seenPot := map[string]bool{}
			for _, sp := range m.Splits {
				if _, ok := potKinds[sp.Pot]; !ok {
					add("%s: split references unknown pot %q", where, sp.Pot)
				}
				if seenPot[sp.Pot] {
					add("%s: split for pot %q listed twice", where, sp.Pot)
				}
				seenPot[sp.Pot] = true
				if sp.Percentage < 0 || math.IsNaN(sp.Percentage) {
					add("%s: split %q has invalid percentage %v", where, sp.Pot, sp.Percentage)
				}
				total += sp.Percentage
			}
			if math.Abs(total-100) > 0.001 {
				add("%s: splits total %.3f, want 100", where, total)
			}
		}
	}

	for _, pl := range ds.PotLedger {
		kind, ok := potKinds[pl.Pot]
		if !ok {
			add("pot ledger references unknown pot %q", pl.Pot)
		} else if kind == "carryover" {
			add("pot ledger row on carryover pot %q; carryover rows come from close", pl.Pot)
		}
		checkSignedEntry(&p, "pot ledger "+pl.Pot, pl.EntryType, pl.AmountCents,
			[]string{"deposit", "withdrawal", "interest", "adjustment", "opening_balance"})
		checkDate(&p, "pot ledger "+pl.Pot, pl.Date)
	}
	for _, kl := range ds.KidLedger {
		if !kidNames[kl.Kid] {
			add("kid ledger references unknown kid %q", kl.Kid)
		}
		if kl.Owner != "ours" && kl.Owner != "theirs" {
			add("kid ledger %q: owner %q must be ours or theirs", kl.Kid, kl.Owner)
		}
		checkSignedEntry(&p, "kid ledger "+kl.Kid, kl.EntryType, kl.AmountCents,
			[]string{"opening_balance", "deposit", "withdrawal", "interest", "adjustment"})
		checkDate(&p, "kid ledger "+kl.Kid, kl.Date)
	}
	return p
}

// checkPresetTarget requires a target to name exactly one normal pot, or one
// existing kid with an owner.
func checkPresetTarget(p *[]string, where string, t *PresetTarget, potKinds map[string]string, kidNames map[string]bool) {
	if (t.Pot != "") == (t.Kid != "") {
		*p = append(*p, fmt.Sprintf("%s: target needs exactly one of pot or kid", where))
		return
	}
	if t.Pot != "" {
		if kind, ok := potKinds[t.Pot]; !ok || kind != "normal" {
			*p = append(*p, fmt.Sprintf("%s: target pot %q is not a normal pot", where, t.Pot))
		}
		if t.Owner != "" {
			*p = append(*p, fmt.Sprintf("%s: owner only applies to a kid target", where))
		}
		return
	}
	if !kidNames[t.Kid] {
		*p = append(*p, fmt.Sprintf("%s: target kid %q is not a kid", where, t.Kid))
	}
	if t.Owner != "ours" && t.Owner != "theirs" {
		*p = append(*p, fmt.Sprintf("%s: target kid %q needs owner ours or theirs, got %q", where, t.Kid, t.Owner))
	}
}

// checkDestination validates a transaction's savings destination: at most one
// of a pot or a kid, each naming an existing normal pot or kid, and a kid with
// an owner. The category itself is checked by the caller (it must be itemized).
func checkDestination(p *[]string, where string, tx TxSpec, potKinds map[string]string, kidNames map[string]bool) {
	switch {
	case tx.DestPot != "" && tx.DestKid != "":
		*p = append(*p, fmt.Sprintf("%s: transaction %q names both destPot and destKid", where, tx.Description))
		return
	case tx.DestPot == "" && tx.DestKid == "":
		if tx.DestOwner != "" {
			*p = append(*p, fmt.Sprintf("%s: transaction %q has destOwner but no destKid", where, tx.Description))
		}
		return
	case tx.DestPot != "":
		if kind, ok := potKinds[tx.DestPot]; !ok || kind != "normal" {
			*p = append(*p, fmt.Sprintf("%s: transaction %q: destPot %q does not name a normal savings pot", where, tx.Description, tx.DestPot))
		}
		if tx.DestOwner != "" {
			*p = append(*p, fmt.Sprintf("%s: transaction %q: destOwner only applies to destKid", where, tx.Description))
		}
		return
	}
	if !kidNames[tx.DestKid] {
		*p = append(*p, fmt.Sprintf("%s: transaction %q: destKid %q does not name a kid", where, tx.Description, tx.DestKid))
	}
	if tx.DestOwner != "ours" && tx.DestOwner != "theirs" {
		*p = append(*p, fmt.Sprintf("%s: transaction %q: destKid %q needs destOwner ours or theirs, got %q", where, tx.Description, tx.DestKid, tx.DestOwner))
	}
}

// checkStatus accepts an empty status (the default) or one of the allowed words.
func checkStatus(p *[]string, where, what, status string, allowed ...string) {
	if status == "" {
		return
	}
	for _, a := range allowed {
		if status == a {
			return
		}
	}
	*p = append(*p, fmt.Sprintf("%s: %s status %q must be one of %v", where, what, status, allowed))
}

func checkDateInYear(p *[]string, where, what, date string, year int) {
	t, err := time.Parse(dateLayout, date)
	if err != nil {
		*p = append(*p, fmt.Sprintf("%s: %s date %q: %v", where, what, date, err))
		return
	}
	if t.Year() != year {
		*p = append(*p, fmt.Sprintf("%s: %s date %s is not in %d", where, what, date, year))
	}
}

func checkDate(p *[]string, where, date string) {
	if _, err := time.Parse(dateLayout, date); err != nil {
		*p = append(*p, fmt.Sprintf("%s: date %q: %v", where, date, err))
	}
}

// checkSignedEntry enforces the storage sign convention: deposits, interest and
// opening balances are positive, withdrawals negative, and the entry type is known.
func checkSignedEntry(p *[]string, where, entryType string, amount int64, allowed []string) {
	ok := false
	for _, a := range allowed {
		if a == entryType {
			ok = true
		}
	}
	if !ok {
		*p = append(*p, fmt.Sprintf("%s: entry type %q not allowed here", where, entryType))
		return
	}
	switch {
	case entryType == "withdrawal" && amount >= 0:
		*p = append(*p, fmt.Sprintf("%s: withdrawal of %d must be negative", where, amount))
	case entryType == "deposit" && amount <= 0:
		*p = append(*p, fmt.Sprintf("%s: deposit of %d must be positive", where, amount))
	case entryType == "interest" && amount <= 0:
		*p = append(*p, fmt.Sprintf("%s: interest of %d must be positive", where, amount))
	}
}

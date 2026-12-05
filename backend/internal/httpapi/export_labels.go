package httpapi

// exportLabels is every human-readable string the Excel year export writes:
// section titles, column headers, total rows, status and owner cells, month
// names and sheet names. handleExportYear picks one instance from the `lang`
// query parameter. The importer reads both instances back
// (internal/importer/parser_export_format.go), so a label added or changed here
// must also be accepted there, or the export stops round-tripping.
type exportLabels struct {
	// Months is indexed 1-12 (index 0 is unused).
	Months [13]string

	// Month sheets: section titles.
	Income             string // "Inkomsten"
	IncomeTransactions string // "Inkomsten transacties"
	Expenses           string // "Uitgaven"
	Transactions       string // "Transacties"
	Withdrawals        string // "Opnames spaargeld"

	// Month sheets: total rows and the surplus row.
	TotalIncome      string // "Totaal inkomsten"
	TotalExpenses    string // "Totaal uitgaven"
	TotalWithdrawals string // "Totaal opnames"
	Surplus          string // "Surplus"

	// Month sheets: column headers.
	Source      string // "Bron"
	Category    string // "Categorie"
	Amount      string // "Bedrag"
	Type        string // "Type"
	Date        string // "Datum"
	Description string // "Omschrijving"
	Status      string // "Status"
	SavingsPot  string // "Spaarpot"
	Kid         string // "Kind"
	Owner       string // "Eigenaar"

	// Month sheets: cell values.
	Fixed          string // "Vast": Type of a budget line with a fixed amount
	Tracked        string // "Boekingen": Type of a budget line summed from its transactions
	StatusExpected string // "Verwacht"
	StatusPaid     string // "Betaald"
	StatusReceived string // "Ontvangen"
	OwnerOurs      string // "ons": the household's own kid savings
	OwnerTheirs    string // "kind": the other side

	// Year overview sheet.
	YearOverviewSheet string // "Jaaroverzicht", also the title prefix
	Month             string // "Maand": column header
	WithdrawalsShort  string // "Opnames": column header
	Total             string // "Totaal": total row
	PeriodOpen        string // "Open": period status
	PeriodClosed      string // "Afgesloten": period status
	NoStatus          string // "—": month without a period

	// Pot balances sheet.
	PotBalancesSheet string // "Potbalansen"
	Name             string // "Naam"
	Balance          string // "Saldo"
	KindNormal       string // "Normaal"
	KindCarryover    string // "Doorlopend"
}

var exportLabelsEN = exportLabels{
	Months: [13]string{"", "January", "February", "March", "April", "May", "June",
		"July", "August", "September", "October", "November", "December"},

	Income:             "Income",
	IncomeTransactions: "Income transactions",
	Expenses:           "Expenses",
	Transactions:       "Transactions",
	Withdrawals:        "Savings withdrawals",

	TotalIncome:      "Total income",
	TotalExpenses:    "Total expenses",
	TotalWithdrawals: "Total withdrawals",
	Surplus:          "Surplus",

	Source:      "Source",
	Category:    "Category",
	Amount:      "Amount",
	Type:        "Type",
	Date:        "Date",
	Description: "Description",
	Status:      "Status",
	SavingsPot:  "Savings pot",
	Kid:         "Kid",
	Owner:       "Owner",

	Fixed:          "Fixed",
	Tracked:        "Transactions",
	StatusExpected: "Expected",
	StatusPaid:     "Paid",
	StatusReceived: "Received",
	OwnerOurs:      "ours",
	OwnerTheirs:    "theirs",

	YearOverviewSheet: "Year overview",
	Month:             "Month",
	WithdrawalsShort:  "Withdrawals",
	Total:             "Total",
	PeriodOpen:        "Open",
	PeriodClosed:      "Closed",
	NoStatus:          "—",

	PotBalancesSheet: "Pot balances",
	Name:             "Name",
	Balance:          "Balance",
	KindNormal:       "Normal",
	KindCarryover:    "Carryover",
}

var exportLabelsNL = exportLabels{
	Months: [13]string{"", "Januari", "Februari", "Maart", "April", "Mei", "Juni",
		"Juli", "Augustus", "September", "Oktober", "November", "December"},

	Income:             "Inkomsten",
	IncomeTransactions: "Inkomsten transacties",
	Expenses:           "Uitgaven",
	Transactions:       "Transacties",
	Withdrawals:        "Opnames spaargeld",

	TotalIncome:      "Totaal inkomsten",
	TotalExpenses:    "Totaal uitgaven",
	TotalWithdrawals: "Totaal opnames",
	Surplus:          "Surplus",

	Source:      "Bron",
	Category:    "Categorie",
	Amount:      "Bedrag",
	Type:        "Type",
	Date:        "Datum",
	Description: "Omschrijving",
	Status:      "Status",
	SavingsPot:  "Spaarpot",
	Kid:         "Kind",
	Owner:       "Eigenaar",

	Fixed:          "Vast",
	Tracked:        "Boekingen",
	StatusExpected: "Verwacht",
	StatusPaid:     "Betaald",
	StatusReceived: "Ontvangen",
	OwnerOurs:      "ons",
	OwnerTheirs:    "kind",

	YearOverviewSheet: "Jaaroverzicht",
	Month:             "Maand",
	WithdrawalsShort:  "Opnames",
	Total:             "Totaal",
	PeriodOpen:        "Open",
	PeriodClosed:      "Afgesloten",
	NoStatus:          "—",

	PotBalancesSheet: "Potbalansen",
	Name:             "Naam",
	Balance:          "Saldo",
	KindNormal:       "Normaal",
	KindCarryover:    "Doorlopend",
}

// exportLabelsFor returns the label set for the export's `lang` parameter.
// Anything other than "nl" (including a missing parameter) gets English.
func exportLabelsFor(lang string) exportLabels {
	if lang == "nl" {
		return exportLabelsNL
	}
	return exportLabelsEN
}

// txStatus is the Status cell of a Transacties row.
func (lb exportLabels) txStatus(status string) string {
	if status == "expected" {
		return lb.StatusExpected
	}
	return lb.StatusPaid
}

// incomeStatus is the Status cell of an Inkomsten transacties row.
func (lb exportLabels) incomeStatus(status string) string {
	if status == "expected" {
		return lb.StatusExpected
	}
	return lb.StatusReceived
}

// owner is the Owner cell: the ours/theirs side of a kid savings row. Empty
// when the row has no kid target.
func (lb exportLabels) owner(owner string) string {
	switch owner {
	case "ours":
		return lb.OwnerOurs
	case "theirs":
		return lb.OwnerTheirs
	}
	return ""
}

// periodStatus is the Status cell of the year overview. A month without a
// period gets NoStatus.
func (lb exportLabels) periodStatus(status *string) string {
	switch {
	case status == nil:
		return lb.NoStatus
	case *status == "closed":
		return lb.PeriodClosed
	case *status == "open":
		return lb.PeriodOpen
	}
	return *status
}

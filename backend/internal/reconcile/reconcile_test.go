package reconcile

import (
	"strings"
	"testing"
)

// The two layouts ING exports, with invented rows.
const bankCSV = "\ufeff" + `"Datum";"Naam / Omschrijving";"Rekening";"Tegenrekening";"Code";"Af Bij";"Bedrag (EUR)";"Mutatiesoort";"Mededelingen";"Saldo na mutatie";"Tag"
"20261203";"Supermarkt Zuid";"NL00TEST0000000001";"";"BA";"Af";"42,10";"Betaalautomaat";"Pasvolgnr: 001 03-12-2026";"1.957,90";""
"20261202";"Oranje Spaarrekening";"NL00TEST0000000001";"";"GT";"Af";"150,00";"Online bankieren";"Naar spaarrekening";"2.000,00";""
"20261201";"Werkgever BV";"NL00TEST0000000001";"NL00TEST0000000002";"OV";"Bij";"1.234,56";"Overschrijving";"Salaris december";"2.150,00";""
"20261201";"Creditcard More";"NL00TEST0000000001";"NL00TEST0000000003";"GT";"Af";"9,99";"Online bankieren";"Streamingdienst";"915,44";""
`

const cardCSV = `"Datum";"Naam / Omschrijving";"Mutatiesoort";"Af Bij";"Bedrag (EUR)";"Mededelingen";"Kaartnummer"
"2026-12-04";"Boekwinkel Online";"Aankoop";"Af";"19,95";"Transactiedatum: 03-12-2026,";"0000 **** **** 0001"
"2026-12-05";"Incasso";"Betaling";"Bij";"19,95";"";""
`

func TestParseBankExport(t *testing.T) {
	rows, err := Parse([]byte(bankCSV))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(rows) != 4 {
		t.Fatalf("want 4 rows, got %d", len(rows))
	}
	want := []Row{
		{Date: "2026-12-03", Name: "Supermarkt Zuid", AmountCents: 4210, Out: true},
		{Date: "2026-12-02", Name: "Oranje Spaarrekening", AmountCents: 15000, Out: true},
		{Date: "2026-12-01", Name: "Werkgever BV", AmountCents: 123456, Out: false},
		{Date: "2026-12-01", Name: "Creditcard More", AmountCents: 999, Out: true},
	}
	for i, w := range want {
		g := rows[i]
		if g.Date != w.Date || g.Name != w.Name || g.AmountCents != w.AmountCents || g.Out != w.Out {
			t.Errorf("row %d: got %+v, want %+v", i, g, w)
		}
	}
	if rows[2].Description != "Salaris december" {
		t.Errorf("description: got %q", rows[2].Description)
	}
}

func TestParseCardExportAndCommaSeparated(t *testing.T) {
	rows, err := Parse([]byte(cardCSV))
	if err != nil {
		t.Fatalf("card export: %v", err)
	}
	if len(rows) != 2 || rows[0].Date != "2026-12-04" || rows[0].AmountCents != 1995 || !rows[0].Out || rows[1].Out {
		t.Errorf("card export: got %+v", rows)
	}

	comma := "Datum,Naam / Omschrijving,Af Bij,Bedrag (EUR)\n20261201,Bakker,Af,\"3,50\"\n"
	rows, err = Parse([]byte(comma))
	if err != nil {
		t.Fatalf("comma separated: %v", err)
	}
	if len(rows) != 1 || rows[0].AmountCents != 350 {
		t.Errorf("comma separated: got %+v", rows)
	}
}

func TestParseRefusesOtherFiles(t *testing.T) {
	cases := map[string]string{
		"empty":             "",
		"other columns":     "date;amount\n2026-12-01;3\n",
		"bad date":          "Datum;Naam / Omschrijving;Af Bij;Bedrag (EUR)\n1 dec;Bakker;Af;3,50\n",
		"bad amount":        "Datum;Naam / Omschrijving;Af Bij;Bedrag (EUR)\n20261201;Bakker;Af;drie\n",
		"three decimals":    "Datum;Naam / Omschrijving;Af Bij;Bedrag (EUR)\n20261201;Bakker;Af;3,505\n",
		"negative amount":   "Datum;Naam / Omschrijving;Af Bij;Bedrag (EUR)\n20261201;Bakker;Af;-3,50\n",
		"unknown direction": "Datum;Naam / Omschrijving;Af Bij;Bedrag (EUR)\n20261201;Bakker;Debet;3,50\n",
	}
	for name, data := range cases {
		if _, err := Parse([]byte(data)); !IsFormatError(err) {
			t.Errorf("%s: want a format error, got %v", name, err)
		}
	}
}

func TestParseAmount(t *testing.T) {
	for in, want := range map[string]int64{"0,01": 1, "12": 1200, "12,5": 1250, "1.234,56": 123456, "12.34": 1234, "1.234.567,00": 123456700} {
		got, err := parseAmount(in)
		if err != nil || got != want {
			t.Errorf("parseAmount(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
}

func TestMatch(t *testing.T) {
	bank, err := Parse([]byte(bankCSV))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	app := []AppItem{
		{Kind: "transaction", ID: 1, Date: "2026-12-02", Description: "Boodschappen", AmountCents: 4210, Out: true},
		{Kind: "income_entry", ID: 2, Description: "Salaris", AmountCents: 123456, Out: false},
		{Kind: "transaction", ID: 3, Date: "2026-12-01", Description: "Kapper", AmountCents: 2500, Out: true},
		// Same amount as the salary, but going out: must not match it.
		{Kind: "budget_line", ID: 4, Description: "Hypotheek", AmountCents: 123456, Out: true},
	}
	res := Match(bank, app)

	if len(res.Matched) != 2 {
		t.Fatalf("want 2 matches, got %d: %+v", len(res.Matched), res.Matched)
	}
	byApp := map[int64]Pair{}
	for _, p := range res.Matched {
		byApp[p.App.ID] = p
	}
	if p := byApp[1]; p.Bank.Name != "Supermarkt Zuid" || p.DateDiffers {
		t.Errorf("groceries: got %+v", p)
	}
	if p := byApp[2]; p.Bank.Name != "Werkgever BV" {
		t.Errorf("salary: got %+v", p)
	}

	hints := map[string]string{}
	for _, u := range res.BankOnly {
		hints[u.Name] = u.Hint
	}
	if len(hints) != 2 || hints["Oranje Spaarrekening"] != HintOwnTransfer || hints["Creditcard More"] != HintCardPayment {
		t.Errorf("bank only: got %v", hints)
	}
	if len(res.AppOnly) != 2 || res.AppOnly[0].ID != 3 || res.AppOnly[1].ID != 4 {
		t.Errorf("app only: got %+v", res.AppOnly)
	}
}

// Two payments of the same amount: each goes to the booking nearest in date,
// and one dated far away is still paired but flagged.
func TestMatchPrefersTheNearestDate(t *testing.T) {
	header := "Datum;Naam / Omschrijving;Af Bij;Bedrag (EUR)\n"
	bank, err := Parse([]byte(header + strings.Join([]string{
		"20261210;Zwembad;Af;7,50",
		"20261203;Zwembad;Af;7,50",
		"20261120;Tandarts;Af;80,00",
	}, "\n") + "\n"))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	res := Match(bank, []AppItem{
		{Kind: "transaction", ID: 1, Date: "2026-12-03", Description: "Zwemmen", AmountCents: 750, Out: true},
		{Kind: "transaction", ID: 2, Date: "2026-12-09", Description: "Zwemmen", AmountCents: 750, Out: true},
		{Kind: "transaction", ID: 3, Date: "2026-12-15", Description: "Tandarts", AmountCents: 8000, Out: true},
	})
	if len(res.Matched) != 3 || len(res.BankOnly) != 0 || len(res.AppOnly) != 0 {
		t.Fatalf("want 3 matches and nothing left, got %+v", res)
	}
	for _, p := range res.Matched {
		switch p.App.ID {
		case 1:
			if p.Bank.Date != "2026-12-03" || p.DateDiffers {
				t.Errorf("booking 1: got %+v", p)
			}
		case 2:
			if p.Bank.Date != "2026-12-10" || p.DateDiffers {
				t.Errorf("booking 2: got %+v", p)
			}
		case 3:
			if !p.DateDiffers {
				t.Errorf("booking 3 is 25 days off and should be flagged: %+v", p)
			}
		}
	}
}

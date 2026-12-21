//go:build integration

package httpapi_test

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"
)

func reconcileUpload(t *testing.T, c *apiClient, periodID int64, file []byte) *http.Response {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if file != nil {
		fw, err := mw.CreateFormFile("file", "bank.csv")
		if err != nil {
			t.Fatalf("create form file: %v", err)
		}
		fw.Write(file)
	}
	mw.Close()
	req, err := http.NewRequest(http.MethodPost, c.srv.URL+periodPath(periodID, "/reconcile"), &buf)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	resp, err := c.hc.Do(req)
	if err != nil {
		t.Fatalf("POST reconcile: %v", err)
	}
	return resp
}

// The month's paid transactions, its fixed lines, its income and a pot
// withdrawal are compared with a bank file; the file changes nothing.
func TestReconcilePeriod(t *testing.T) {
	srv, pool := newIntegrationServer(t)
	c := newAPIClient(t, srv)
	ctx := context.Background()
	wipeTestYear(t, pool, 2022)

	groceries := createTestCategory(t, c, pool, "ZTest Reconcile Groceries 2022", true)
	rent := createTestCategory(t, c, pool, "ZTest Reconcile Rent 2022", false)
	salary := createTestIncomeSource(t, c, pool, "ZTest Reconcile Salary 2022")
	pot := createTestPot(t, pool, "ZTest Reconcile Pot 2022", "normal", 9022)
	periodID := createTestPeriod(t, c, 2022, 3)

	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	exec(`INSERT INTO budget_lines (period_id, category_id, amount_cents, tracks_transactions, sort_order) VALUES ($1, $2, 0, true, 1), ($1, $3, 95000, false, 2)`, periodID, groceries, rent)
	exec(`INSERT INTO transactions (period_id, category_id, amount_cents, description, tx_date, status) VALUES
		($1, $2, 4210, 'Supermarket', '2022-03-03', 'paid'),
		($1, $2, 1999, 'Bakery', '2022-03-10', 'paid'),
		($1, $2, 777, 'Booked after the February payday', '2022-02-26', 'paid'),
		($1, $2, 888, 'Last booking', '2022-03-28', 'paid'),
		($1, $2, 5000, 'Not paid yet', '2022-03-20', 'expected')`, periodID, groceries)
	exec(`INSERT INTO income_entries (period_id, source_id, amount_cents, entry_type, sort_order) VALUES ($1, $2, 300000, 'normal', 1)`, periodID, salary)
	exec(`INSERT INTO pot_ledger (pot_id, period_id, entry_type, amount_cents, description, entry_date) VALUES ($1, $2, 'withdrawal', -2500, 'Bike repair', '2022-03-12')`, pot, periodID)
	before := countRows(t, pool, `SELECT count(*) FROM transactions WHERE period_id=$1`, periodID)

	csv := `"Datum";"Naam / Omschrijving";"Rekening";"Tegenrekening";"Code";"Af Bij";"Bedrag (EUR)";"Mutatiesoort";"Mededelingen";"Saldo na mutatie";"Tag"
"20220402";"After the month";"NL00TEST0000000001";"NL00TEST0000000009";"BA";"Af";"1,00";"Betaalautomaat";"";"1,00";""
"20220328";"Corner shop";"NL00TEST0000000001";"NL00TEST0000000009";"BA";"Af";"8,88";"Betaalautomaat";"";"1,00";""
"20220226";"Corner shop";"NL00TEST0000000001";"NL00TEST0000000009";"BA";"Af";"7,77";"Betaalautomaat";"";"1,00";""
"20220325";"Employer";"NL00TEST0000000001";"NL00TEST0000000002";"OV";"Bij";"3.000,00";"Overschrijving";"Salary";"1,00";""
"20220313";"Savings account";"NL00TEST0000000001";"";"GT";"Bij";"25,00";"Online bankieren";"";"1,00";""
"20220305";"Supermarket";"NL00TEST0000000001";"NL00TEST0000000003";"BA";"Af";"42,10";"Betaalautomaat";"";"1,00";""
"20220301";"Landlord";"NL00TEST0000000001";"NL00TEST0000000004";"IC";"Af";"950,00";"Incasso";"Rent";"1,00";""
"20220301";"Savings account";"NL00TEST0000000001";"";"GT";"Af";"200,00";"Online bankieren";"";"1,00";""
"20220225";"Before the month";"NL00TEST0000000001";"NL00TEST0000000009";"BA";"Af";"1,00";"Betaalautomaat";"";"1,00";""
`
	resp := reconcileUpload(t, c, periodID, []byte(csv))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("reconcile: want 200, got %d", resp.StatusCode)
	}
	var got struct {
		From, To     string
		BankRows     int `json:"bankRows"`
		OutsideMonth int `json:"outsideMonth"`
		Matched      []struct {
			Bank struct{ Name string }
			App  struct {
				Kind string
				ID   int64
			}
		}
		BankOnly []struct {
			Name        string
			AmountCents int64 `json:"amountCents"`
			Hint        string
		} `json:"bankOnly"`
		AppOnly []struct {
			Kind        string
			Description string
		} `json:"appOnly"`
	}
	c.decode(resp, &got)

	// The range follows the month's own dated bookings (02-26 to 03-28), not
	// the calendar: a household month that starts on payday books late
	// February in March.
	if got.From != "2022-02-26" || got.To != "2022-03-28" || got.BankRows != 9 || got.OutsideMonth != 2 {
		t.Errorf("range: got from=%s to=%s rows=%d outside=%d", got.From, got.To, got.BankRows, got.OutsideMonth)
	}

	kinds := map[string]string{}
	for _, m := range got.Matched {
		kinds[m.Bank.Name] = m.App.Kind
	}
	want := map[string]string{"Supermarket": "transaction", "Landlord": "budget_line", "Employer": "income_entry", "Savings account": "pot_withdrawal", "Corner shop": "transaction"}
	if len(kinds) != len(want) || len(got.Matched) != 6 {
		t.Errorf("matched: got %v", kinds)
	}
	for name, kind := range want {
		if kinds[name] != kind {
			t.Errorf("matched %s: want %s, got %q", name, kind, kinds[name])
		}
	}
	if len(got.BankOnly) != 1 || got.BankOnly[0].AmountCents != 20000 || got.BankOnly[0].Hint != "own_transfer" {
		t.Errorf("bank only: got %+v", got.BankOnly)
	}
	// The expected (unpaid) transaction and the groceries line that sums
	// transactions are not things the bank should show.
	if len(got.AppOnly) != 1 || got.AppOnly[0].Description != "Bakery" {
		t.Errorf("app only: got %+v", got.AppOnly)
	}

	if after := countRows(t, pool, `SELECT count(*) FROM transactions WHERE period_id=$1`, periodID); after != before {
		t.Errorf("reconcile changed the month: %d transactions before, %d after", before, after)
	}

	wantStatus(t, c, reconcileUpload(t, c, periodID, []byte("date;amount\n2022-03-01;1\n")), "not a bank export", http.StatusBadRequest, "reconcile_invalid")
	wantStatus(t, c, reconcileUpload(t, c, periodID, nil), "no file", http.StatusBadRequest, "bad_request")
	wantStatus(t, c, reconcileUpload(t, c, 999999999, []byte(strings.SplitN(csv, "\n", 2)[0]+"\n")), "unknown period", http.StatusNotFound, "not_found")
}

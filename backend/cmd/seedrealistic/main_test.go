package main

import (
	"strings"
	"testing"
)

func TestDatasetInvariants(t *testing.T) {
	ds, err := parseDataset(datasetJSON)
	if err != nil {
		t.Fatal(err)
	}
	if len(ds.Years) == 0 {
		t.Fatal("dataset has no years")
	}
	for _, p := range ds.Validate() {
		t.Error(p)
	}
}

// The validator is the only thing standing between a bad dataset and a wiped
// database, so it must actually reject a broken one.
func TestValidateRejectsBrokenDataset(t *testing.T) {
	ds, err := parseDataset(datasetJSON)
	if err != nil {
		t.Fatal(err)
	}
	ds.Years[0].Months[0].Splits[0].Percentage += 10
	ds.Years[0].Months[0].Transactions[0].Category = "Onbekend"
	deposit := -1
	for i, e := range ds.PotLedger {
		if e.EntryType == "deposit" {
			deposit = i
			break
		}
	}
	if deposit < 0 {
		t.Fatal("dataset has no pot deposit to break")
	}
	ds.PotLedger[deposit].AmountCents = -1

	problems := strings.Join(ds.Validate(), "\n")
	for _, want := range []string{"splits total", "unknown category", "deposit of -1"} {
		if !strings.Contains(problems, want) {
			t.Errorf("expected a problem containing %q, got:\n%s", want, problems)
		}
	}
}

func TestValidateRejectsDanglingDestination(t *testing.T) {
	ds, err := parseDataset(datasetJSON)
	if err != nil {
		t.Fatal(err)
	}
	ds.Years[0].Months[0].Transactions[0].DestPot = "Bestaat niet"

	problems := strings.Join(ds.Validate(), "\n")
	if !strings.Contains(problems, `destPot "Bestaat niet" does not name a normal savings pot`) {
		t.Errorf("expected a dangling destPot problem, got:\n%s", problems)
	}
}

func TestRequireLocalHost(t *testing.T) {
	ok := []string{
		"postgres://homefinance:homefinance@localhost:5434/homefinance?sslmode=disable",
		"postgres://u:p@127.0.0.1:5432/db",
		"host=localhost port=5432 dbname=db",
	}
	bad := []string{
		"postgres://u:p@localhost/db?host=prod-db.internal",
		"postgres://u:p@prod-db.internal/db",
		"host=prod.internal port=5432 dbname=db",
		"postgres://u:p@localhost/db?host=localhost,prod.internal",
	}
	for _, dsn := range ok {
		if err := requireLocalHost(dsn); err != nil {
			t.Errorf("expected accept %q, got %v", dsn, err)
		}
	}
	for _, dsn := range bad {
		if err := requireLocalHost(dsn); err == nil {
			t.Errorf("expected reject %q", dsn)
		}
	}
}

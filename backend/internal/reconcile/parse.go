// Package reconcile compares a bank's CSV export with what the app has booked
// in a month. It reads the file and the month and reports the differences;
// it stores nothing and changes nothing.
package reconcile

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Row is one line of the bank's export.
type Row struct {
	Date        string `json:"date"` // YYYY-MM-DD
	Name        string `json:"name"`
	Description string `json:"description"`
	AmountCents int64  `json:"amountCents"` // always positive; Out says which way
	Out         bool   `json:"out"`

	// hasCounterparty and code are only used to recognise transfers between
	// the household's own accounts; account numbers are never kept.
	hasCounterparty bool
	knowsAccounts   bool
	code            string
}

// ErrFormat means the file is not an export this parser understands. Its
// message is safe to show to the user.
type ErrFormat struct{ msg string }

func (e *ErrFormat) Error() string { return e.msg }

func formatErr(format string, args ...any) error {
	return &ErrFormat{msg: fmt.Sprintf(format, args...)}
}

// The column names of ING's Dutch export, for both the current account and the
// credit card. Other banks can be added by mapping their names here.
const (
	colDate         = "datum"
	colName         = "naam / omschrijving"
	colDirection    = "af bij"
	colAmount       = "bedrag (eur)"
	colDescription  = "mededelingen"
	colCounterparty = "tegenrekening"
	colCode         = "code"
)

// Parse reads a bank export. The separator (semicolon or comma) is detected
// from the header line; dates may be YYYYMMDD or YYYY-MM-DD; amounts use a
// decimal comma.
func Parse(data []byte) ([]Row, error) {
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	header, _, _ := bytes.Cut(data, []byte("\n"))
	r := csv.NewReader(bytes.NewReader(data))
	if bytes.Count(header, []byte(";")) > bytes.Count(header, []byte(",")) {
		r.Comma = ';'
	}
	r.FieldsPerRecord = -1
	r.LazyQuotes = true
	records, err := r.ReadAll()
	if err != nil {
		return nil, formatErr("the file is not a readable CSV: %v", err)
	}
	if len(records) == 0 {
		return nil, formatErr("the file is empty")
	}

	cols := map[string]int{}
	for i, h := range records[0] {
		cols[strings.ToLower(strings.TrimSpace(h))] = i
	}
	for _, need := range []string{colDate, colName, colDirection, colAmount} {
		if _, ok := cols[need]; !ok {
			return nil, formatErr("this does not look like an ING export: the column %q is missing", need)
		}
	}
	get := func(rec []string, col string) string {
		i, ok := cols[col]
		if !ok || i >= len(rec) {
			return ""
		}
		return strings.TrimSpace(rec[i])
	}
	_, knowsAccounts := cols[colCounterparty]

	rows := make([]Row, 0, len(records)-1)
	for n, rec := range records[1:] {
		if len(rec) == 1 && strings.TrimSpace(rec[0]) == "" {
			continue
		}
		line := n + 2
		date, err := parseDate(get(rec, colDate))
		if err != nil {
			return nil, formatErr("line %d: %v", line, err)
		}
		cents, err := parseAmount(get(rec, colAmount))
		if err != nil {
			return nil, formatErr("line %d: %v", line, err)
		}
		var out bool
		switch strings.ToLower(get(rec, colDirection)) {
		case "af":
			out = true
		case "bij":
			out = false
		default:
			return nil, formatErr("line %d: the direction is %q, expected Af or Bij", line, get(rec, colDirection))
		}
		rows = append(rows, Row{
			Date:            date,
			Name:            get(rec, colName),
			Description:     get(rec, colDescription),
			AmountCents:     cents,
			Out:             out,
			hasCounterparty: get(rec, colCounterparty) != "",
			knowsAccounts:   knowsAccounts,
			code:            strings.ToUpper(get(rec, colCode)),
		})
	}
	return rows, nil
}

func parseDate(s string) (string, error) {
	for _, layout := range []string{"20060102", "2006-01-02", "02-01-2006"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.Format("2006-01-02"), nil
		}
	}
	return "", fmt.Errorf("the date %q is not understood", s)
}

// parseAmount turns "1.234,56", "12,5", "12" or "12.34" into cents without
// going through a float.
func parseAmount(s string) (int64, error) {
	orig := s
	s = strings.TrimPrefix(strings.ReplaceAll(s, " ", ""), "+")
	if strings.Contains(s, ",") {
		s = strings.ReplaceAll(s, ".", "") // thousands separators
		s = strings.Replace(s, ",", ".", 1)
	}
	whole, frac, _ := strings.Cut(s, ".")
	if whole == "" || len(frac) > 2 {
		return 0, fmt.Errorf("the amount %q is not understood", orig)
	}
	frac += strings.Repeat("0", 2-len(frac))
	var cents int64
	for _, c := range whole + frac {
		if c < '0' || c > '9' {
			return 0, fmt.Errorf("the amount %q is not understood", orig)
		}
		cents = cents*10 + int64(c-'0')
		if cents > 1e13 {
			return 0, fmt.Errorf("the amount %q is too large", orig)
		}
	}
	return cents, nil
}

// IsFormatError reports whether err is a problem with the file itself.
func IsFormatError(err error) bool {
	var f *ErrFormat
	return errors.As(err, &f)
}

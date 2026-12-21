package reconcile

import (
	"sort"
	"strings"
	"time"
)

// AppItem is something booked in the app's month that should show up on the
// bank statement.
type AppItem struct {
	// Kind is transaction, budget_line, income_transaction, income_entry,
	// pot_withdrawal or kid_withdrawal.
	Kind        string `json:"kind"`
	ID          int64  `json:"id"`
	Date        string `json:"date,omitempty"` // empty for lines that carry only an amount
	Description string `json:"description"`
	Category    string `json:"category"`
	AmountCents int64  `json:"amountCents"` // always positive
	Out         bool   `json:"out"`
}

// Pair is a bank row and the app item it was matched with.
type Pair struct {
	Bank Row     `json:"bank"`
	App  AppItem `json:"app"`
	// DateDiffers is set when the amounts agree but the dates are more than
	// a few days apart: probably the same payment, worth a look.
	DateDiffers bool `json:"dateDiffers"`
}

// Hints for a bank row with nothing in the app, where that is usually fine.
const (
	// HintOwnTransfer is a transfer to or from one of the household's own
	// accounts. Pot allocations move money between accounts without being an
	// expense, so they are not in the month.
	HintOwnTransfer = "own_transfer"
	// HintCardPayment settles a credit card charge; the charge itself is what
	// the app books.
	HintCardPayment = "card_payment"
)

// Unmatched is a bank row the app has nothing for.
type Unmatched struct {
	Row
	Hint string `json:"hint,omitempty"`
}

// Result is the outcome of comparing a file with a month.
type Result struct {
	Matched  []Pair      `json:"matched"`
	BankOnly []Unmatched `json:"bankOnly"`
	AppOnly  []AppItem   `json:"appOnly"`
}

// dateWindowDays is how far apart a booking and its bank row may be dated and
// still count as an ordinary match: card payments settle a few days late.
const dateWindowDays = 5

// Match pairs bank rows with app items. A pair always agrees on direction and
// on the exact amount. Among candidates the closest date wins, then the most
// shared words. Pairs further apart than dateWindowDays are still made, but
// flagged; items without a date are matched last, on amount alone.
func Match(bank []Row, app []AppItem) Result {
	type candidate struct {
		b, a   int
		days   int
		shared int
	}
	var cands []candidate
	for bi, b := range bank {
		for ai, a := range app {
			if b.Out != a.Out || b.AmountCents != a.AmountCents || a.Date == "" {
				continue
			}
			cands = append(cands, candidate{bi, ai, daysApart(b.Date, a.Date), sharedWords(b.Name+" "+b.Description, a.Description+" "+a.Category)})
		}
	}
	sort.SliceStable(cands, func(i, j int) bool {
		if cands[i].days != cands[j].days {
			return cands[i].days < cands[j].days
		}
		if cands[i].shared != cands[j].shared {
			return cands[i].shared > cands[j].shared
		}
		if cands[i].b != cands[j].b {
			return cands[i].b < cands[j].b
		}
		return cands[i].a < cands[j].a
	})

	bankUsed := make([]bool, len(bank))
	appUsed := make([]bool, len(app))
	res := Result{Matched: []Pair{}, BankOnly: []Unmatched{}, AppOnly: []AppItem{}}
	// Sorted by distance, so every in-window pair is made before any
	// out-of-window one can take its bank row.
	for _, c := range cands {
		if bankUsed[c.b] || appUsed[c.a] {
			continue
		}
		bankUsed[c.b], appUsed[c.a] = true, true
		res.Matched = append(res.Matched, Pair{Bank: bank[c.b], App: app[c.a], DateDiffers: c.days > dateWindowDays})
	}
	for ai, a := range app {
		if appUsed[ai] || a.Date != "" {
			continue
		}
		best, bestShared := -1, -1
		for bi, b := range bank {
			if bankUsed[bi] || b.Out != a.Out || b.AmountCents != a.AmountCents {
				continue
			}
			if s := sharedWords(b.Name+" "+b.Description, a.Description+" "+a.Category); s > bestShared {
				best, bestShared = bi, s
			}
		}
		if best >= 0 {
			bankUsed[best], appUsed[ai] = true, true
			res.Matched = append(res.Matched, Pair{Bank: bank[best], App: a})
		}
	}

	sort.SliceStable(res.Matched, func(i, j int) bool { return res.Matched[i].Bank.Date > res.Matched[j].Bank.Date })
	for bi, b := range bank {
		if !bankUsed[bi] {
			res.BankOnly = append(res.BankOnly, Unmatched{Row: b, Hint: hintFor(b)})
		}
	}
	for ai, a := range app {
		if !appUsed[ai] {
			res.AppOnly = append(res.AppOnly, a)
		}
	}
	return res
}

func hintFor(b Row) string {
	if strings.HasPrefix(strings.ToLower(b.Name), "creditcard") {
		return HintCardPayment
	}
	// ING leaves the counter account empty for a transfer between the
	// customer's own accounts made in online banking (code GT).
	if b.knowsAccounts && !b.hasCounterparty && b.code == "GT" {
		return HintOwnTransfer
	}
	return ""
}

func daysApart(a, b string) int {
	ta, errA := time.Parse("2006-01-02", a)
	tb, errB := time.Parse("2006-01-02", b)
	if errA != nil || errB != nil {
		return 1 << 20
	}
	d := int(ta.Sub(tb).Hours() / 24)
	if d < 0 {
		d = -d
	}
	return d
}

// sharedWords counts the words of three letters or more that both texts have.
func sharedWords(a, b string) int {
	words := func(s string) map[string]bool {
		m := map[string]bool{}
		for _, w := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
			return !(r >= 'a' && r <= 'z') && !(r >= '0' && r <= '9')
		}) {
			if len(w) >= 3 {
				m[w] = true
			}
		}
		return m
	}
	wa, n := words(a), 0
	for w := range words(b) {
		if wa[w] {
			n++
		}
	}
	return n
}

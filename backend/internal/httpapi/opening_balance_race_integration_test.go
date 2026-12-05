//go:build integration

package httpapi_test

import (
	"net/http"
	"sync"
	"testing"
)

// Concurrent opening balances for the same pot, and for the same kid owner, must
// not both succeed: the row lock taken before the emptiness check serializes them.
// Owns 2079.
func TestConcurrentOpeningBalanceOnlyOneWins(t *testing.T) {
	srv, pool := newIntegrationServer(t)
	c := newAPIClient(t, srv)
	const year = 2079
	wipeTestYear(t, pool, year)

	potPath := "/api/pots/" + itoa(createTestPot(t, pool, "ZTest Race Pot 2079", "normal", 9079)) + "/entries"
	kidID := tkInsertKid(t, pool, "ZTest Race Kid 2079", false)
	kidPath := "/api/kids/" + itoa(kidID) + "/entries"

	for _, target := range []struct {
		name string
		path string
		body map[string]any
	}{
		{"pot", potPath, map[string]any{"entryType": "opening_balance", "amountCents": 1000, "entryDate": "2079-01-01"}},
		{"kid ours", kidPath, map[string]any{"owner": "ours", "entryType": "opening_balance", "amountCents": 1000, "entryDate": "2079-01-01"}},
	} {
		const attempts = 4
		codes := make(chan int, attempts)
		var wg sync.WaitGroup
		for i := 0; i < attempts; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				resp := ieCreateEntry(c, target.path, target.body)
				resp.Body.Close()
				codes <- resp.StatusCode
			}()
		}
		wg.Wait()
		close(codes)

		created := 0
		for code := range codes {
			switch code {
			case http.StatusCreated:
				created++
			case http.StatusConflict:
			default:
				t.Errorf("%s: unexpected status %d", target.name, code)
			}
		}
		if created != 1 {
			t.Errorf("%s: concurrent opening balances created %d, want exactly 1", target.name, created)
		}
	}
}

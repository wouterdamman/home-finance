package httpapi

import "testing"

func TestExportLabelsFor(t *testing.T) {
	for _, lang := range []string{"", "en", "de", "NL", "nl-NL"} {
		if got := exportLabelsFor(lang); got != exportLabelsEN {
			t.Errorf("lang %q: want English labels", lang)
		}
	}
	if got := exportLabelsFor("nl"); got != exportLabelsNL {
		t.Errorf(`lang "nl": want Dutch labels`)
	}
}

func TestExportLabelsStatusAndOwnerValues(t *testing.T) {
	open, closed := "open", "closed"
	if got := exportLabelsEN.periodStatus(nil); got != "—" {
		t.Errorf("no period: got %q", got)
	}
	if got := exportLabelsEN.periodStatus(&closed); got != "Closed" {
		t.Errorf("closed: got %q", got)
	}
	if got := exportLabelsNL.periodStatus(&open); got != "Open" {
		t.Errorf("open (nl): got %q", got)
	}
	if got := exportLabelsNL.periodStatus(&closed); got != "Afgesloten" {
		t.Errorf("closed (nl): got %q", got)
	}
	if got := exportLabelsEN.txStatus("expected"); got != "Expected" {
		t.Errorf("tx expected: got %q", got)
	}
	if got := exportLabelsNL.incomeStatus("paid"); got != "Ontvangen" {
		t.Errorf("income done (nl): got %q", got)
	}
	if got := exportLabelsEN.owner("theirs"); got != "theirs" {
		t.Errorf("owner: got %q", got)
	}
	if got := exportLabelsNL.owner(""); got != "" {
		t.Errorf("empty owner: got %q", got)
	}
}

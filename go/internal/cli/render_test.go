package cli

import (
	"bytes"
	"testing"
	"time"

	"nestbox/internal/textfmt"
)

func TestAPendingChangeShowsWhenItExpiresAndARevertedOneByWhichChange(t *testing.T) {
	t.Parallel()
	var b bytes.Buffer
	out := textfmt.New(&b, textfmt.Plain, 0)
	err := renderRecord([]byte(`{"id":"chg-A","state":"pending","description":"Change chg-A\n","expires_at":"2026-12-17T12:57:00Z"}`), out, time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	hasField(t, b.String(), "State", "pending")
	hasField(t, b.String(), "Expires", "2026-12-17 12:57")
	b.Reset()
	_ = renderRecord([]byte(`{"id":"chg-B","state":"applied","description":"Change chg-B\n","reverted_by":"chg-C"}`), out, time.UTC)
	hasField(t, b.String(), "State", "applied")
	hasField(t, b.String(), "Reverted by", "chg-C")
}

func TestTheStateLineOfAConfirmedChangeSaysWhyItIsNotAppliedYet(t *testing.T) {
	t.Parallel()
	for want, s := range map[string]stateReply{
		"chg-1: confirmed, applying.": {ID: "chg-1", State: "applying"},
		"chg-1: confirmed, applying. It failed once and is retried. Reason: the file cannot be written.": {ID: "chg-1", State: "applying", Failures: 1, Reason: "the file cannot be written"},
		"chg-1: confirmed; it waits for chg-2, which is being applied.":                                  {ID: "chg-1", State: "applying", WaitsFor: "chg-2", Reason: "waits for chg-2, which is being applied"},
	} {
		if got := stateLine(s, time.UTC); got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}

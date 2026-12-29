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

func TestUpdateIsATableOfTheProgramsWithTheSentenceOfAPartWithoutARow(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	err := renderUpdate([]byte(`{"parts":[`+
		`{"text":"x","row":{"program":"Claude Code","version":"2.1.350","channel":"latest","mode":"auto","last_check":"2026-12-16T13:59:00Z","state":"switching to 2.1.368, one folder first"}},`+
		`{"text":"y","row":{"program":"nestbox","version":"0.2.0","mode":"auto","state":"no checks: this build has no release key"}},`+
		`{"text":"Something else is up to date."}]}`), textfmt.New(&out, textfmt.Plain, 0), time.UTC)
	want := "PROGRAM  VERSION  CHANNEL  MODE  LAST CHECK  STATE\n" +
		"Claude Code  2.1.350  latest  auto  2026-12-16 13:59  switching to 2.1.368, one folder first\n" +
		"nestbox  0.2.0  -  auto  -  no checks: this build has no release key\n\nSomething else is up to date.\n"
	if err != nil || out.String() != want {
		t.Errorf("%v:\n%s\nwant\n%s", err, out.String(), want)
	}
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

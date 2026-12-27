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

func TestUpdateRunAnswersInOneLineAndNamesWhereTheOutcomeShows(t *testing.T) {
	t.Parallel()
	var out, hints bytes.Buffer
	o := textfmt.New(&out, textfmt.Plain, 0)
	o.SetHints(textfmt.New(&hints, textfmt.Plain, 0))
	err := renderUpdateRun([]byte(`{"parts":[{"text":"Claude Code is being checked on the latest channel."},{"text":"nestbox is not checked (this build has no release key)."}]}`),
		o, time.UTC)
	if err != nil || out.String() != "Claude Code is being checked on the latest channel; nestbox is not checked (this build has no release key).\n" ||
		hints.String() != "\nNext: nestbox update\n" {
		t.Errorf("%v: %q %q", err, out.String(), hints.String())
	}
}

func TestUpdateIsATableOfTheProgramsWithTheSentenceOfAPartWithoutARow(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	err := renderUpdate([]byte(`{"parts":[`+
		`{"text":"x","row":{"program":"Claude Code","version":"2.1.330","channel":"latest","mode":"auto","last_check":"2026-12-16T13:59:00Z","state":"switching to 2.1.348, one folder first"}},`+
		`{"text":"y","row":{"program":"nestbox","version":"0.2.0","mode":"auto","state":"no checks: this build has no release key"}},`+
		`{"text":"Something else is up to date."}]}`), textfmt.New(&out, textfmt.Plain, 0), time.UTC)
	want := "PROGRAM  VERSION  CHANNEL  MODE  LAST CHECK  STATE\n" +
		"Claude Code  2.1.330  latest  auto  2026-12-16 13:59  switching to 2.1.348, one folder first\n" +
		"nestbox  0.2.0  -  auto  -  no checks: this build has no release key\n\nSomething else is up to date.\n"
	if err != nil || out.String() != want {
		t.Errorf("%v:\n%s\nwant\n%s", err, out.String(), want)
	}
}

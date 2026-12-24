package usage

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"nestbox/internal/textfmt"
)

// notReadLine is the line the usage command prints for one login whose
// reading has no figures.
func notReadLine(t *testing.T, l LoginOut, others ...LoginOut) string {
	t.Helper()
	var b bytes.Buffer
	writeUsage(textfmt.New(&b, textfmt.Plain, 0), append([]LoginOut{l}, others...), time.UTC)
	return b.String()
}

func failed(reason string) LoginOut {
	login := "9032acc3"
	return LoginOut{Login: &login, State: "unavailable", Reason: &reason, ReadAt: "2026-12-17T13:58:00Z"}
}

// Each reason a reading has no figures is one line a reader understands
// alone: what happened and what to do, with no code repeating the sentence
// and no bare id for the only login.
func TestEveryReasonAReadingHasNoFiguresIsOneLineOfWhatHappenedAndWhatToDo(t *testing.T) {
	const at = "Usage not read at 2026-12-17 13:58: "
	for reason, want := range map[string]string{
		reasonClaudeUnavailable: "no usable Claude Code is installed; run 'nestbox status' to see why.",
		reasonLoginInvalid:      "the login cannot be used; run 'nestbox login renew' to log in again.",
		reasonRenewing:          "a login renewal is under way; run 'nestbox usage' again once it has ended.",
		reasonUnreachable:       "no network.",
		"not_available":         "Claude Code gives no usage for this login; use a claude.ai login on a plan with usage limits.",
		"rate_limited":          "the usage backend gave no figures this time; run 'nestbox usage' again later.",
		"timeout":               "Claude Code did not answer in time; run 'nestbox usage' to try again.",
		"start_failed":          "Claude Code did not start; run 'nestbox usage' to try again.",
		"unreadable":            "Claude Code's answer could not be read; run 'nestbox usage' to try again.",
		"spent_usage": "reading usage spent usage itself, so reading is stopped; " +
			"acknowledge its event (see 'nestbox events') or update Claude Code to read again.",
	} {
		if got := notReadLine(t, failed(reason)); got != at+want+"\n" {
			t.Errorf("%s:\n got %q\nwant %q", reason, got, at+want+"\n")
		}
	}
}

// With more than one login each line names its login as the table's LOGIN
// column does.
func TestANotReadLineNamesItsLoginOnlyBesideAnother(t *testing.T) {
	other := "a1b2c3d4"
	ok := LoginOut{Login: &other, State: "ok", ReadAt: "2026-12-17T13:58:00Z"}
	got := notReadLine(t, failed("timeout"), ok)
	want := "9032acc3: Usage not read at 2026-12-17 13:58: Claude Code did not answer in time; run 'nestbox usage' to try again.\n"
	if !bytes.Contains([]byte(got), []byte(want)) {
		t.Fatalf("got\n%s\nwant the line %q", got, want)
	}
}

// A reading without figures given again a moment later is the same reading,
// its time says so; given again at a session's cap it says why, and there is
// nothing to do but wait, so no to-do is given.
func TestAReadingWithoutFiguresGivenAgainSaysSo(t *testing.T) {
	short, capped := reuseShort, reuseCap
	l := failed("rate_limited")
	l.Reused, l.ReuseReason = true, &short
	want := "Usage not read at 2026-12-17 13:58: the usage backend gave no figures this time; run 'nestbox usage' again later.\n"
	if got := notReadLine(t, l); got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	l.ReuseReason = &capped
	want = "Usage not read at 2026-12-17 13:58: the usage backend gave no figures this time; " +
		"given again because this session reached the cap on usage reads.\n"
	if got := notReadLine(t, l); got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

// A history row's figures say why a reading has none in words, without the
// code the row's state already carries.
func TestAHistoryRowWithoutFiguresSaysWhyInWords(t *testing.T) {
	reason := "timeout"
	if got := recordFigures(Record{LoginOut: LoginOut{State: "unavailable", Reason: &reason}}, time.UTC); got != "Claude Code did not answer in time" {
		t.Fatalf("%q", got)
	}
}

// With figures, the reading's line says when it was read; given again a
// moment later it says nothing more, at a session's cap why.
func TestAReadingGivenAgainSaysSoOnlyWhenItsTimeDoesNot(t *testing.T) {
	short, capped := reuseShort, reuseCap
	pct := 61.0
	l := LoginOut{State: "ok", ReadAt: "2026-12-17T09:57:00Z", Reused: true, ReuseReason: &short,
		Quotas: []QuotaOut{{Kind: "weekly_all", Percent: &pct}}}
	if got := notReadLine(t, l); !strings.Contains(got, "\nRead 2026-12-17 09:57.\n") {
		t.Errorf("a moment later:\n%s", got)
	}
	l.ReuseReason = &capped
	if got := notReadLine(t, l); !strings.Contains(got, "\nRead 2026-12-17 09:57; given again because this session reached the cap on usage reads.\n") {
		t.Errorf("at the cap:\n%s", got)
	}
}

// Beside another login each row names its login; alone it needs no column.
func TestTheLoginColumnShowsOnlyBesideAnotherLogin(t *testing.T) {
	pct := 61.0
	a, b := "9032acc3", "a1b2c3d4"
	one := LoginOut{Login: &a, State: "ok", ReadAt: "2026-12-17T09:57:00Z", Quotas: []QuotaOut{{Kind: "weekly_all", Percent: &pct}}}
	two := one
	two.Login = &b
	if got := notReadLine(t, one); strings.Contains(got, "LOGIN") || strings.Contains(got, a) {
		t.Errorf("one login:\n%s", got)
	}
	if got := notReadLine(t, one, two); !strings.Contains(got, "LOGIN     QUOTA") && !strings.Contains(got, "LOGIN  QUOTA") || !strings.Contains(got, b+"  Current week (all models)") {
		t.Errorf("two logins:\n%s", got)
	}
}

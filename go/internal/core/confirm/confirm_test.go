package confirm

import (
	"slices"
	"strings"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

func TestIDsUseTheReadableAlphabet(t *testing.T) {
	seen := map[string]bool{"chg-AAAA": true}
	for i := 0; i < 200; i++ {
		id := NewID(func(s string) bool { return seen[s] })
		if !strings.HasPrefix(id, "chg-") || len(id) != 4+changeIDChars || seen[id] {
			t.Fatalf("id %q", id)
		}
		seen[id] = true
		if strings.Trim(strings.TrimPrefix(id, "chg-"), idAlphabet) != "" {
			t.Fatalf("id %q", id)
		}
	}
}

func pending() Record {
	d := Statement(Parts{Target: "folder web", What: "start mode plan", Timing: "at the next restart", Lines: []string{"One line.", "Another."}})
	return Record{ID: "chg-AAAA", State: Pending, NeedsConfirm: true, Statement: d, StatementHash: Hash(d),
		Expires: t0.Add(24 * time.Hour)}
}

func TestAConfirmationNeedsThePendingChangeAndItsExactDescription(t *testing.T) {
	r := pending()
	if e := CheckStatement(r, strings.ReplaceAll(strings.TrimSpace(r.Statement), "\n", "  \n\t"), t0); e != nil {
		t.Fatalf("the same words, spaced otherwise: %+v", e)
	}
	if e := CheckStatement(r, r.Statement, t0); e != nil {
		t.Fatal(e)
	}
	if e := CheckStatement(r, r.Statement+" too", t0); e == nil || e.Code != "description_mismatch" {
		t.Fatalf("changed description: %v", e)
	}
	if e := CheckStatement(r, r.Statement, t0.Add(24*time.Hour)); e == nil || e.Code != "change_expired" {
		t.Fatalf("expired: %v", e)
	}
	r.NeedsConfirm = false
	if e := CheckStatement(r, r.Statement, t0); e == nil || e.Code != "no_confirmation_needed" {
		t.Fatalf("no confirmation needed: %v", e)
	}
	r = pending()
	r.State = Applied
	if e := CheckStatement(r, r.Statement, t0); e == nil || e.Code != "change_not_pending" {
		t.Fatalf("applied: %v", e)
	}
}

func TestATerminalsYesNeedsOnlyThePendingChange(t *testing.T) {
	r := pending()
	if e := CheckTerminal(r, t0); e != nil {
		t.Fatal(e)
	}
	if e := CheckTerminal(r, t0.Add(24*time.Hour)); e == nil || e.Code != "change_expired" {
		t.Fatalf("expired: %v", e)
	}
	r.State = Rejected
	if e := CheckTerminal(r, t0); e == nil || e.Code != "change_not_pending" {
		t.Fatalf("rejected: %v", e)
	}
}

// There is one text, for a session and a terminal, and it is short: the kind's
// sentence and lines, no id and no source, which the command that asks says. Only a
// session that read other sessions' messages is said to have, in a line that names
// it, since the question of Claude Code shows the text alone.
func TestTheStatementIsShortAndSaysOnlyThatOtherSessionsWereRead(t *testing.T) {
	for _, c := range []struct {
		p    Parts
		want string
	}{
		{Parts{Target: "folder docs", What: "enable it", Timing: "at once", Sentence: "Enable docs: its service starts again now."}, "Enable docs: its service starts again now."},
		{Parts{Target: "the host", What: `blacklist.flags: [] -> ["--beta"]`, Timing: "at once"}, `Blacklist.flags: [] -> ["--beta"] for the host at once.`},
		{Parts{Sentence: "Set x.", ReadOthers: true}, "Set x.\nThe session that asked read other sessions' messages in the same turn."},
		{Parts{Sentence: "Set x now?"}, "Set x now?"},
		{Parts{Sentence: "Set x now?", Lines: []string{"More."}}, "Set x now.\nMore."},
		{Parts{Sentence: "Set x now?", ReadOthers: true}, "Set x now.\nThe session that asked read other sessions' messages in the same turn."},
		{Parts{Sentence: "Set x.", Lines: []string{"+ a"}, RevertOf: "chg-AAAA"}, "Set x, undoing chg-AAAA.\n+ a"},
		{Parts{Sentence: "Set x to [] now (currently [a])?", RevertOf: "chg-AAAA"}, "Set x to [] now (currently [a]), undoing chg-AAAA?"},
	} {
		if got := Statement(c.p); got != c.want {
			t.Errorf("%q, want %q", got, c.want)
		}
	}
}

func TestRetriesBackOffAndTheThirdFailureStalls(t *testing.T) {
	want := []time.Duration{30 * time.Second, time.Minute, 2 * time.Minute, 4 * time.Minute, 5 * time.Minute,
		5 * time.Minute}
	for i, w := range want {
		if got := RetryAfter(i + 1); got != w {
			t.Errorf("failure %d: %v", i+1, got)
		}
	}
	if Stalls(2) || !Stalls(3) || Stalls(4) {
		t.Error("stall count")
	}
}

func at(file, folder, key string) Target { return Target{File: file, Folder: folder, Key: key} }

func TestANewPendingChangeReplacesThoseThatShareATargetWithIt(t *testing.T) {
	interval, nightly, web := at("host.toml", "", "usage.interval"), at("host.toml", "", "backup.schedule"), at("folders.toml", "web", "capacity")
	recs := []Record{{ID: "same", State: Pending, Targets: []Target{interval}, Created: time.Unix(2, 0)},
		{ID: "applying", State: Applying, Targets: []Target{interval}},
		{ID: "file", State: Pending, Targets: []Target{nightly}},
		{ID: "one-of-two", State: Pending, Targets: []Target{web, interval}, Created: time.Unix(1, 0)},
		{ID: "edit", State: Pending, Targets: []Target{at("host.toml", "", "")}},
		{ID: "folder", State: Pending, Targets: []Target{at("folders.toml", "web", "")}}}
	var got []string
	for _, r := range Replaced(recs, Record{ID: "new", Targets: []Target{interval}}) {
		got = append(got, r.ID)
	}
	if !slices.Equal(got, []string{"one-of-two", "same"}) {
		t.Errorf("replaced %v", got)
	}
}

func TestWhatIsReplacedIsNamedWithWhatThenDoesNotHappen(t *testing.T) {
	r := Record{Targets: []Target{at("host.toml", "", "usage.interval")}}
	for want, targets := range map[string][]Target{
		"This replaces chg-A.": r.Targets,
		"This replaces chg-A, which also changes backup.schedule, folder.capacity of web, model in /home/a/.claude/settings.json.": {
			at("host.toml", "", "backup.schedule"), r.Targets[0], at("folders.toml", "web", "capacity"), at("/home/a/.claude/settings.json", "", "model")},
	} {
		if got := ReplacesText(r, Record{ID: "chg-A", Targets: targets}); got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}

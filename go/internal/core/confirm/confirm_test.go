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
	d := Describe("chg-AAAA", Parts{Target: "folder web", Change: "start mode plan", Source: "the terminal",
		Timing: "at the next restart"})
	return Record{ID: "chg-AAAA", State: Pending, NeedsConfirm: true, Description: d, DescriptionHash: Hash(d),
		Expires: t0.Add(24 * time.Hour)}
}

func TestAConfirmationNeedsThePendingChangeAndItsExactDescription(t *testing.T) {
	r := pending()
	if e := CheckDescription(r, strings.ReplaceAll(strings.TrimSpace(r.Description), "\n", "  \n\t"), t0); e != nil {
		t.Fatalf("the same words, spaced otherwise: %+v", e)
	}
	if e := CheckDescription(r, r.Description, t0); e != nil {
		t.Fatal(e)
	}
	if e := CheckDescription(r, r.Description+" too", t0); e == nil || e.Code != "description_mismatch" {
		t.Fatalf("changed description: %v", e)
	}
	if e := CheckDescription(r, r.Description, t0.Add(24*time.Hour)); e == nil || e.Code != "change_expired" {
		t.Fatalf("expired: %v", e)
	}
	r.NeedsConfirm = false
	if e := CheckDescription(r, r.Description, t0); e == nil || e.Code != "no_confirmation_needed" {
		t.Fatalf("no confirmation needed: %v", e)
	}
	r = pending()
	r.State = Applied
	if e := CheckDescription(r, r.Description, t0); e == nil || e.Code != "change_not_pending" {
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

// A terminal's statement is short: the kind's sentence and lines, no id,
// no source, which the command asking says; a session that read other
// sessions' messages is said to have.
func TestATerminalStatementIsShortAndSaysOnlyThatOtherSessionsWereRead(t *testing.T) {
	got := Statement(Parts{Target: "folder docs", Change: "enable it", Source: "the terminal", Timing: "at once",
		Sentence: "Enable docs: its service starts again now.", Terminal: true})
	if got != "Enable docs: its service starts again now." {
		t.Errorf("own terminal: %q", got)
	}
	got = Statement(Parts{Target: "the host", Change: "blacklist.flags: [] -> [\"--beta\"]", Timing: "at once",
		Source: "session studio/entry/1", FromSession: true})
	if want := "Blacklist.flags: [] -> [\"--beta\"] for the host at once."; got != want {
		t.Errorf("from a session:\n%s\nwant\n%s", got, want)
	}
	got = Statement(Parts{Sentence: "Set x.", FromSession: true, ReadOthers: true})
	if got != "Set x.\nIn the turn that asked, it read other sessions' messages." {
		t.Errorf("read others: %q", got)
	}
	got = Statement(Parts{Sentence: "Set x.", Lines: []string{"+ a"}, RevertOf: "chg-AAAA", Terminal: true})
	if got != "Set x, undoing chg-AAAA.\n+ a" {
		t.Errorf("revert: %q", got)
	}
	got = Statement(Parts{Sentence: "Set x to [] now (currently [a])?", RevertOf: "chg-AAAA", Terminal: true})
	if got != "Set x to [] now (currently [a]), undoing chg-AAAA?" {
		t.Errorf("a revert asked in one line: %q", got)
	}
}

func TestTheDescriptionStatesEveryPart(t *testing.T) {
	d := Describe("chg-AAAA", Parts{Target: "the user settings", Change: "set model", Source: "session x",
		Timing: "at once", Affected: []string{"every folder"}, Notes: []string{"dontAsk"}, FromSession: true})
	for _, want := range []string{"Change chg-AAAA", "Target: the user settings", "Change: set model",
		"Source: session x", "Takes effect: at once", "Also affects: every folder", "dontAsk",
		"Read other sessions' messages in the turn that asked: no"} {
		if !strings.Contains(d, want) {
			t.Errorf("lacks %q", want)
		}
	}
	if strings.Contains(Describe("chg-AAAA", Parts{}), "session's messages") {
		t.Error("a terminal change states no read mark")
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

func TestTheOneLineOfAChangeEndsBeforeTheColonThatIntroducesItsChangedLines(t *testing.T) {
	d := "Change chg-A\nTarget: f\nChange: remove cleanupPeriodDays:\n-{\n-  \"cleanupPeriodDays\": 30\n-}\nSource: the terminal\n"
	if got := What(d); got != "remove cleanupPeriodDays" {
		t.Errorf("What = %q", got)
	}
	if got := What("Change: usage.interval: \"10m\" -> \"25m\"\n"); got != `usage.interval: "10m" -> "25m"` {
		t.Errorf("What = %q", got)
	}
}

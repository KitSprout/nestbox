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

func TestAConfirmationNeedsThePendingChangeAndItsTextWordForWord(t *testing.T) {
	r := pending()
	summary, details := Question(r)
	if summary != "Start mode plan for folder web at the next restart." || details != "One line.\nAnother." {
		t.Fatalf("the question shows %q and %q", summary, details)
	}
	if e := CheckStatement(r, summary, details, t0); e != nil {
		t.Fatal(e)
	}
	for _, given := range [][2]string{{"", ""}, {summary, ""}, {"", details}, {summary, "One line."}, {summary, "Another.\nOne line."},
		{summary, details + "\nMore."}, {summary + " ", details}, {summary, "One line. Another."}, {r.Statement, ""}, {details, summary}} {
		if e := CheckStatement(r, given[0], given[1], t0); e == nil || e.Code != "description_mismatch" || !strings.Contains(e.Message, "'nestbox changes confirm chg-AAAA'") {
			t.Errorf("%q: %v", given, e)
		} else if strings.Contains(e.Message, "plan") {
			t.Errorf("the refusal tells the change: %s", e.Message)
		}
	}
	if e := CheckStatement(r, summary, details, t0.Add(24*time.Hour)); e == nil || e.Code != "change_expired" {
		t.Fatalf("expired: %v", e)
	}
	r.StatementHash = Hash("another")
	if e := CheckStatement(r, summary, details, t0); e == nil || e.Code != "description_mismatch" {
		t.Fatalf("a record whose text was changed: %v", e)
	}
	r = pending()
	r.NeedsConfirm = false
	if e := CheckStatement(r, summary, details, t0); e == nil || e.Code != "no_confirmation_needed" {
		t.Fatalf("no confirmation needed: %v", e)
	}
	r = pending()
	r.State = Applied
	if e := CheckStatement(r, summary, details, t0); e == nil || e.Code != "change_not_pending" {
		t.Fatalf("applied: %v", e)
	}
}

// A text of an earlier version has no line that is true alone: the change's one line
// stands above it, and the whole is below.
func TestTheQuestionOfAChangeOfAnEarlierVersionHasItsOneLineAndTheWholeText(t *testing.T) {
	const old = "Change chg-AAAA\nTarget: the host\nChange: a:\n+\n\n+b"
	for _, c := range []struct{ what, statement, summary, details string }{
		{"a: 1 -> 2", old, "a: 1 -> 2", old},
		{"", old, "Change chg-AAAA", old},
		{"a: 1 -> 2", "Set a to 2 now?", "Set a to 2 now.", ""}, // Claude Code asks, not the text
	} {
		r := Record{ID: "chg-AAAA", State: Pending, NeedsConfirm: true, What: c.what, Statement: c.statement, StatementHash: Hash(c.statement)}
		if s, d := Question(r); s != c.summary || d != c.details {
			t.Errorf("%q: %q and %q", c.statement, s, d)
		}
		if e := CheckStatement(r, c.summary, c.details, t0); e != nil {
			t.Errorf("%q: %v", c.statement, e)
		}
		if c.details != "" && CheckStatement(r, c.summary, "", t0) == nil {
			t.Errorf("%q: confirmed without the whole text", c.statement)
		}
	}
}

// No value of a text can hide or turn what stands beside it, and a text of an earlier
// version is compared as it comes back through JSON.
func TestATextHasNoCharacterThatChangesHowItReads(t *testing.T) {
	got := Statement(Parts{Sentence: "Add ~/w\x1b[2K\u202efas\u2066.", Lines: []string{"File: a\vb\u0085c \u5b57\U0001f468\u200d\U0001f469"}})
	if want := "Add ~/w?[2K?fas?.\n\nFile: a?b?c \u5b57\U0001f468\u200d\U0001f469"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	r := Record{ID: "chg-AAAA", State: Pending, NeedsConfirm: true, What: "add", Statement: "Change\nPath: \xff", StatementHash: Hash("Change\nPath: \xff")}
	if e := CheckStatement(r, "add", "Change\nPath: \uFFFD", t0); e != nil {
		t.Error(e)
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
		{Parts{Sentence: "Set x.", ReadOthers: true}, "Set x. The session that asked was given messages from others in the same turn, so the request may come from one of them."},
		{Parts{Sentence: "Set x now?"}, "Set x now?"},
		{Parts{Sentence: "Set x now?", Lines: []string{"More."}}, "Set x now.\n\nMore."},
		{Parts{Sentence: "Set x now?", ReadOthers: true}, "Set x now. The session that asked was given messages from others in the same turn, so the request may come from one of them."},
		{Parts{Sentence: "Set x.", Lines: []string{"A: a", "B: b"}, RevertOf: "chg-AAAA"}, "Set x, undoing chg-AAAA.\n\nA: a\nB: b"},
		{Parts{Sentence: "Set x.", Lines: []string{"A: a\nB: made up"}}, "Set x.\n\nA: a B: made up"},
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

// A value and one inside it are the same thing, whichever was first; items of a list
// are, where they are the same item, and the whole list is the same as any of them.
func TestTwoTargetsAreAboutTheSameThing(t *testing.T) {
	item := func(key, it string) Target { return Target{File: "/f", Key: key, Item: it} }
	for _, c := range []struct {
		a, b Target
		want bool
	}{
		{at("/f", "", "permissions"), at("/f", "", "permissions.allow"), true},
		{at("/f", "", "permissions"), item("permissions.allow", `"a"`), true},
		{at("/f", "", "permissions.allow"), item("permissions.allow", `"a"`), true},
		{item("permissions.allow", `"a"`), item("permissions.allow", `"a"`), true},
		{item("permissions.allow", `"a"`), item("permissions.allow", `"b"`), false},
		{item("permissions.allow", `"a"`), item("permissions.deny", `"a"`), false},
		{at("/f", "", "permissions.all"), at("/f", "", "permissions.allow"), false},
		{at("/f", "", "permissions"), at("/g", "", "permissions.allow"), false},
		{at("folders.toml", "a", "x"), at("folders.toml", "b", "x.y"), false},
		// The entry of a folder is not all that is in it, and the hand edit of a file
		// not all of its settings; a path has no other one inside.
		{at("folders.toml", "a", ""), at("folders.toml", "a", "capacity"), false},
		{at("host.toml", "", ""), at("host.toml", "", "usage.interval"), false},
		{at("folders.toml", "", "/srv/site"), at("folders.toml", "", "/srv/site.old"), false},
	} {
		if a, b := c.a.shares(c.b), c.b.shares(c.a); a != c.want || b != c.want {
			t.Errorf("%v and %v: %v, %v", c.a, c.b, a, b)
		}
	}
}

func TestWhatIsReplacedIsNamedWithWhatThenDoesNotHappen(t *testing.T) {
	r := Record{Targets: []Target{at("host.toml", "", "usage.interval")}}
	home := func(p string) string { return strings.Replace(p, "/home/a/", "~/", 1) }
	for want, targets := range map[string][]Target{
		"Replaces: chg-A": r.Targets,
		"Replaces: chg-A, which also changes backup.schedule, folder.capacity of web, model in ~/.claude/settings.json, ~/notes, 1 other item of permissions.allow in ~/.claude/settings.json": {
			at("host.toml", "", "backup.schedule"), at("host.toml", "", "usage.interval.x"), r.Targets[0], at("folders.toml", "web", "capacity"), at("/home/a/.claude/settings.json", "", "model"),
			at("folders.toml", "", "/home/a/notes"), {File: "/home/a/.claude/settings.json", Key: "permissions.allow", Item: `"Read"`}},
	} {
		if got := ReplacesText(r, Record{ID: "chg-A", Targets: targets}, home); got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}

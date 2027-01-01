package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nestbox/internal/changes"
	"nestbox/internal/core/change"
	"nestbox/internal/core/coredecl"
)

// typedSetting is one command at a terminal of the user's, with the answer to its question,
// and what it says.
type typedSetting struct {
	command string
	answer  string
	code    int
	says    []string // each is in what is shown
	last    string   // the last line; "" for any
}

func (m *menuHost) all(t *testing.T, commands []typedSetting) {
	t.Helper()
	for _, c := range commands {
		code, _, shown := m.run(c.answer, asShell(c.command)...)
		lines := strings.Split(strings.TrimSpace(shown), "\n")
		if code != c.code || c.last != "" && lines[len(lines)-1] != c.last {
			t.Errorf("nestbox %s: exit %d\n%s\nwant exit %d and the last line %q", c.command, code, shown, c.code, c.last)
		}
		for _, s := range c.says {
			if !strings.Contains(shown, s) {
				t.Errorf("nestbox %s does not say %q:\n%s", c.command, s, shown)
			}
		}
	}
}

// asShell splits a command as a shell does, single quotes alone.
func asShell(command string) []string {
	var out []string
	for i, part := range strings.Split(command, "'") {
		if i%2 == 1 {
			out = append(out, part)
		} else {
			out = append(out, strings.Fields(part)...)
		}
	}
	return out
}

func TestOneCommandChangesNestboxsSettingsAndClaudeCodes(t *testing.T) {
	m := newMenuHost(t)
	local := filepath.Join(m.journal, ".claude", "settings.local.json")
	m.all(t, []typedSetting{
		{command: "settings set env.exclude --add FOO", last: "env.exclude is [FOO]."},
		{command: "settings set env.exclude --add FOO", code: 2, says: []string{"env.exclude has FOO already"}},
		{command: "settings set env.exclude --drop FOO", last: "env.exclude is []."},
		{command: "settings set env.exclude --drop FOO", code: 2, says: []string{"env.exclude does not have FOO"}},
		{command: "settings set env.exclude --remove", last: "env.exclude is []."},
		{command: "settings set usage.interval --add 1", code: 2, says: []string{"usage.interval is no list"}},
		{command: `settings set --claude local --folder journal permissions.deny --add WebFetch`, answer: "y\n",
			says: []string{"Refuse 1 tool use in the folder journal: WebFetch.", "~/git/journal/.claude/settings.local.json"}},
	})
	if s := m.file(t, local); !strings.Contains(s, `"WebFetch"`) {
		t.Errorf("the local file:\n%s", s)
	}
	if s := m.file(t, m.Layout.HostSettings()); strings.Contains(s, "exclude") {
		t.Errorf("the key is there still:\n%s", s)
	}
	if s := m.states(t); s != "applied applied applied applied" {
		t.Errorf("changes: %s", s)
	}
}

// Of several items one that does nothing is left out and named, in nestbox's lists as
// in Claude Code's.
func TestAnItemThatDoesNothingIsNamedInAListOfNestboxs(t *testing.T) {
	m := newMenuHost(t)
	m.all(t, []typedSetting{
		{command: "settings set env.exclude --add FOO --add BAR", last: "env.exclude is [FOO, BAR]."},
		{command: "settings set env.exclude --add FOO --add BAZ --add BAR", last: "env.exclude is [FOO, BAR, BAZ]. There already, left out: FOO, BAR."},
		{command: "settings set env.exclude --drop BAZ --drop QUX", last: "env.exclude is [FOO, BAR]. Not there, left out: QUX."},
		// One that is asked about names them in the question, and not again.
		{command: "settings set blacklist.flags --add --a", answer: "y\n", says: []string{"blacklist.flags is [--a]."}},
		{command: "settings set blacklist.flags --add --a --add --b", answer: "y\n",
			says: []string{"\nThere already, left out: --a\n", "blacklist.flags is [--a, --b].\n"}},
	})
}

// Undoing a change of items gives a list that was not set back as it was: the key goes
// out of the file. One that was set, though with nothing in it, stays.
func TestUndoingItemsOfAListThatWasNotSetTakesTheKeyOut(t *testing.T) {
	m := newMenuHost(t)
	undo := func(last string) {
		t.Helper()
		m.all(t, []typedSetting{{command: "changes revert " + m.records(t)[0].ID, last: last}})
	}
	m.all(t, []typedSetting{{command: "settings set env.exclude --add FOO", last: "env.exclude is [FOO]."}})
	undo("env.exclude is [].")
	if s := m.file(t, m.Layout.HostSettings()); strings.Contains(s, "exclude") {
		t.Errorf("the key is there still:\n%s", s)
	}
	m.all(t, []typedSetting{
		{command: "settings set env.exclude --add FOO"},
		{command: "settings set env.exclude --drop FOO", last: "env.exclude is []."},
		{command: "settings set env.exclude --add FOO", last: "env.exclude is [FOO]."},
	})
	undo("env.exclude is [].")
	if s := m.file(t, m.Layout.HostSettings()); !strings.Contains(s, "exclude = []") {
		t.Errorf("the list that was set is not there:\n%s", s)
	}
	// An edit by hand that nestbox has not taken up yet stays as well.
	edit := func(from, to string) {
		t.Helper()
		s := m.file(t, m.Layout.HostSettings())
		if !strings.Contains(s, from) {
			t.Fatalf("no %s in\n%s", from, s)
		}
		if err := os.WriteFile(m.Layout.HostSettings(), []byte(strings.Replace(s, from, to, 1)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	m.all(t, []typedSetting{{command: "settings set blacklist.flags --add --a", answer: "y\n"}})
	edit(`["--a"]`, `["--a", "--mine"]`)
	m.all(t, []typedSetting{{command: "changes revert " + m.records(t)[0].ID, answer: "y\n", says: []string{"Drop --a from blacklist.flags now"}}})
	if s := m.file(t, m.Layout.HostSettings()); !strings.Contains(s, `flags = ["--mine"]`) {
		t.Errorf("the edit by hand is gone:\n%s", s)
	}
	// Undoing the undoing brings the item back, and undoing that takes the key out again.
	m.all(t, []typedSetting{{command: "settings set env.exclude --remove"}, {command: "settings set env.exclude --add FOO"}})
	undo("env.exclude is [].")
	undo("env.exclude is [FOO].")
	undo("env.exclude is [].")
	if s := m.file(t, m.Layout.HostSettings()); strings.Contains(s, "exclude") {
		t.Errorf("the key is there still:\n%s", s)
	}
	// What came into the list since stays, and so does the key.
	m.all(t, []typedSetting{{command: "settings set env.exclude --add FOO"}})
	first := m.records(t)[0].ID
	m.all(t, []typedSetting{{command: "settings set env.exclude --add BAR"},
		{command: "changes revert " + first, last: "env.exclude is [BAR]."}})
}

// An empty value is a value: a text takes it, and any other setting names the
// operation that takes it out.
func TestAnEmptyValueIsNoWayToTakeASettingOut(t *testing.T) {
	m := newMenuHost(t)
	m.all(t, []typedSetting{
		{command: "settings set usage.interval 20m", last: "usage.interval is 20m."},
		{command: "settings set usage.interval ''", code: 2, says: []string{"usage.interval takes no empty value; --remove takes the setting out"}},
		{command: "settings set env.exclude ''", code: 2, says: []string{"--remove takes the setting out"}},
		{command: "settings set usage.interval --remove", last: "usage.interval is 10m."},
		{command: "settings set backup.destination ~/copies", answer: "y\n"},
		{command: "settings set backup.destination ''", answer: "y\n", says: []string{"backup.destination is unset."}},
	})
	if s := m.file(t, m.Layout.HostSettings()); strings.Contains(s, "interval") || !strings.Contains(s, `destination = ""`) {
		t.Errorf("host settings:\n%s", s)
	}
}

// Items of the delivery lists that these tests set.
const (
	ofDocs  = `{ from = "docs", way = "next_turn" }`
	replies = `{ kind = "reply", way = "automatic" }`
	others  = `{ way = "ask_first" }`
)

// Taking the list out has the folder follow the host's again, and says so: what counts then is
// no list of its own.
func TestAFoldersListTakenOutSaysThatTheHostsCounts(t *testing.T) {
	m := newMenuHost(t)
	m.all(t, []typedSetting{
		{command: "settings set defaults.deliver --add '" + ofDocs + "'", last: "defaults.deliver is [" + ofDocs + "]."},
		{command: "settings set folder.deliver '[" + replies + "]' --folder journal", last: "folder.deliver is [" + replies + "] for journal."},
		{command: "settings set folder.deliver --remove --folder journal", last: "journal follows defaults.deliver again, which is [" + ofDocs + "]."},
	})
}

// Adding an item to the list of a folder that follows the host gives it a list of its
// own, which is said; undoing that has it follow the host again.
func TestAnItemOfAFoldersListSaysThatItLeavesTheHosts(t *testing.T) {
	m := newMenuHost(t)
	const leaves = "From here on: journal has a list of its own and no longer follows defaults.deliver"
	m.all(t, []typedSetting{
		{command: "settings set defaults.deliver --add '" + ofDocs + "'", last: "defaults.deliver is [" + ofDocs + "]."},
		{command: "settings set folder.deliver --add '" + replies + "' --folder journal",
			last: "folder.deliver is [" + ofDocs + ", " + replies + "] for journal. " + leaves + "."},
		{command: "settings set folder.deliver --add '" + others + "' --folder journal",
			last: "folder.deliver is [" + ofDocs + ", " + replies + ", " + others + "] for journal."},
		{command: "settings set folder.deliver --drop '" + others + "' --folder journal", last: "folder.deliver is [" + ofDocs + ", " + replies + "] for journal."},
	})
	id := ""
	for _, r := range m.records(t) {
		if strings.HasSuffix(r.New, replies+"]") && !strings.Contains(r.Old, replies) {
			id = r.ID
		}
	}
	m.all(t, []typedSetting{{command: "changes revert " + id}})
	if s := m.file(t, m.Layout.FolderSettings()); strings.Contains(s, "deliver") {
		t.Errorf("journal has a list of its own still:\n%s", s)
	}
}

// A name with a dot in it, without quotes and not in the file yet, would become an
// object where Claude Code has none.
func TestANameWithADotIsRefusedWithItsQuotedForm(t *testing.T) {
	m := newMenuHost(t)
	was := m.file(t, m.Layout.UserSettings())
	m.all(t, []typedSetting{{command: "settings set --claude user enabledPlugins.y@my.market true", code: 2,
		says: []string{`enabledPlugins holds no objects`, `enabledPlugins."y@my.market"`}}})
	if now := m.file(t, m.Layout.UserSettings()); now != was {
		t.Errorf("the file:\n%s", now)
	}
	m.all(t, []typedSetting{
		{command: `settings set --claude user 'enabledPlugins."y@my.market"' true`, answer: "y\n"},
		{command: "settings set --claude user enabledPlugins.y@my.market false", answer: "y\n"}, // it is there: found without them
		{command: "settings set --claude user env.A b", answer: "y\n"},
		{command: "settings set --claude user skillOverrides.my.skill off", code: 2, says: []string{`skillOverrides."my.skill"`}},
		{command: "settings set --claude user permissions.defaultMode plan", answer: "y\n"},
	})
	if now := m.file(t, m.Layout.UserSettings()); !strings.Contains(now, `"y@my.market":false`) || !strings.Contains(now, `"A":"b"`) {
		t.Errorf("the file:\n%s", now)
	}
}

func TestAPlaceOfClaudeCodesSettingIsGivenWhole(t *testing.T) {
	m := newMenuHost(t)
	m.all(t, []typedSetting{
		{command: "settings set --claude local model opus", code: 2, says: []string{"--claude local goes with --folder <name>"}},
		{command: "settings set --claude user --folder journal model sonnet", code: 2, says: []string{"--claude user goes without --folder"}},
		{command: "settings set --claude mine model sonnet", code: 2, says: []string{"--claude takes user, entry, local or shared, not mine"}},
		{command: "settings set --claude managed model sonnet", code: 1, says: []string{"managed settings are never written by nestbox"}},
		{command: "settings set --claude user model", code: 2, says: []string{"exactly one operation"}},
		{command: "settings set --claude user model sonnet --remove", code: 2, says: []string{"exactly one operation"}},
		{command: "settings set model sonnet --user", code: 2, says: []string{"Usage: nestbox settings set --claude user <key path> <operation>"}},
	})
	if s := m.states(t); s != "" {
		t.Errorf("changes: %s", s)
	}
}

// Two changes that wait can both add to the list of a folder that follows the host. The
// first one makes the folder's list; undoing the second takes its own item alone.
func TestUndoingAnItemLeavesTheOneOfAnotherChange(t *testing.T) {
	m := newMenuHost(t)
	m.all(t, []typedSetting{{command: "settings set defaults.deliver --add '" + ofDocs + "'"}})
	var ids []string
	for _, item := range []string{replies, others} {
		raw, _ := json.Marshal(map[string]any{"key": "folder.deliver", "folder": "journal", "add": item})
		var p change.Proposed
		m.Decode(m.Tool("entry", "cse_e", coredecl.ToolPropose, change.ProposeArgs{Kind: changes.KindSetting, Content: raw}), &p)
		ids = append(ids, p.ID)
	}
	for i, says := range []bool{true, false} {
		var st change.StateReply
		m.Decode(m.Confirm("cse_e", ids[i]), &st)
		if strings.Contains(st.Outcome, "no longer follows") != says {
			t.Errorf("change %d: %q", i+1, st.Outcome)
		}
	}
	m.all(t, []typedSetting{{command: "changes revert " + ids[1], last: "folder.deliver is [" + ofDocs + ", " + replies + "] for journal."}})
}

// Undoing gives a folder's place back as it was: where it held nothing, the folder follows
// the host again, however often it is undone.
func TestUndoingHasAFolderFollowTheHostAgain(t *testing.T) {
	for _, set := range []string{"folder.deliver --add '" + replies + "'", "folder.capacity 8"} {
		m := newMenuHost(t)
		m.all(t, []typedSetting{{command: "settings set defaults.deliver --add '" + ofDocs + "'"}, {command: "settings set defaults.capacity 4", answer: "y\n"},
			{command: "settings set " + set + " --folder journal", answer: "y\n"}})
		was := strings.Contains(set, "capacity")
		for i := range 3 {
			m.all(t, []typedSetting{{command: "changes revert " + m.records(t)[0].ID, answer: "y\n"}})
			own := strings.Contains(m.file(t, m.Layout.FolderSettings()), map[bool]string{true: "capacity", false: "deliver"}[was])
			if own != (i == 1) {
				t.Errorf("%s, undone %d times: a value of its own %v", set, i+1, own)
			}
		}
	}
}

func TestTakingASettingOutSaysSo(t *testing.T) {
	m := newMenuHost(t)
	m.all(t, []typedSetting{
		{command: "settings set defaults.capacity 4", answer: "y\n"},
		{command: "settings set folder.capacity 8 --folder journal", answer: "y\n"},
		{command: "settings set folder.capacity --remove --folder journal", answer: "y\n", says: []string{"Take out folder.capacity, so that it is 4 for journal."}},
		{command: "settings set folder.capacity --remove --folder journal", code: 2, says: []string{"folder.capacity has no value of its own to take out; it is 4"}},
		{command: "settings set --claude user theme --remove", code: 2, says: []string{"theme is not in the file; there is nothing to take out"}},
		{command: "settings set rules.schema --remove", code: 1, says: []string{"it is no setting"}},
		{command: "settings set --claude  --folder journal model sonnet", code: 2},
	})
}

// Several settings say of a list that it leaves the host's too, and what was taken out of
// an object, where Claude Code has none, comes back to its place.
func TestSeveralSettingsSayWhatOneSaysAndAreUndone(t *testing.T) {
	m := newMenuHost(t)
	const nested = `{"enabledPlugins":{"y@my":{"market":true}}}`
	writeText(t, m.Layout.UserSettings(), nested)
	raw := json.RawMessage(`{"changes":[{"key":"folder.deliver","folder":"journal","add":"{way = \"next_turn\"}"},{"target":"user","key_path":"enabledPlugins.y@my.market","remove":true}]}`)
	var p change.Proposed
	m.Decode(m.Tool("entry", "cse_e", coredecl.ToolPropose, change.ProposeArgs{Kind: changes.KindMany, Content: raw}), &p)
	if !strings.Contains(p.Statement, "From here on: journal has a list of its own and no longer follows defaults.deliver") {
		t.Errorf("the text:\n%s", p.Statement)
	}
	m.Confirm("cse_e", p.ID)
	m.Settle()
	m.all(t, []typedSetting{{command: "changes revert " + p.ID, answer: "y\n"}})
	if now := m.file(t, m.Layout.UserSettings()); !strings.Contains(now, `"y@my":{"market":true}`) || strings.Contains(m.file(t, m.Layout.FolderSettings()), "deliver") {
		t.Errorf("the file:\n%s", now)
	}
}

// The menu, which changes several settings at once, says the same of a list it takes out.
func TestAListTakenOutAmongSeveralSettingsSaysThatTheHostsCounts(t *testing.T) {
	m := newMenuHost(t)
	m.all(t, []typedSetting{{command: "settings set folder.deliver '[" + replies + "]' --folder journal"}})
	raw := json.RawMessage(`{"changes":[{"key":"folder.deliver","folder":"journal","remove":true}]}`)
	var p change.Proposed
	m.Decode(m.Tool("entry", "cse_e", coredecl.ToolPropose, change.ProposeArgs{Kind: changes.KindMany, Content: raw}), &p)
	r := m.Confirm("cse_e", p.ID)
	m.Settle()
	if said := string(r.Data); !strings.Contains(said, "journal follows defaults.deliver again, which is ") || strings.Contains(said, "folder.deliver is [") {
		t.Errorf("the answer: %s", said)
	}
}

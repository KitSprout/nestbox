package app

import (
	"path/filepath"
	"strings"
	"testing"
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

// Adding an item to the list of a folder that follows the host gives it a list of its
// own, which is said; undoing that has it follow the host again.
func TestAnItemOfAFoldersListSaysThatItLeavesTheHosts(t *testing.T) {
	m := newMenuHost(t)
	const leaves = "From here on: journal has a list of its own and no longer follows defaults.subscribe"
	m.all(t, []typedSetting{
		{command: "settings set defaults.subscribe --add messages", last: "defaults.subscribe is [messages]."},
		{command: "settings set folder.subscribe --add events --folder journal", last: "folder.subscribe is [messages, events] for journal. " + leaves + "."},
		{command: "settings set folder.subscribe --add direct --folder journal", last: "folder.subscribe is [messages, events, direct] for journal."},
		{command: "settings set folder.subscribe --drop direct --folder journal", last: "folder.subscribe is [messages, events] for journal."},
	})
	id := ""
	for _, r := range m.records(t) {
		if strings.HasSuffix(r.New, `"events"]`) && !strings.Contains(r.Old, "events") {
			id = r.ID
		}
	}
	m.all(t, []typedSetting{{command: "changes revert " + id}})
	if s := m.file(t, m.Layout.FolderSettings()); strings.Contains(s, "subscribe") {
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

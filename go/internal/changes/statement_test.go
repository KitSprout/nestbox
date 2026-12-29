package changes_test

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"nestbox/internal/changes"
	"nestbox/internal/core/change"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/coretest"
)

// A setting is stated to a terminal in one sentence; a Claude Code setting
// keeps its file once and its changed lines, without the headers of a
// unified difference.
func TestASettingIsStatedShortAndAClaudeCodeSettingKeepsItsChangedLines(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	p := w.proposed(w.Call(coretest.Terminal(), true, changes.KindSetting, setArgs{Key: "blacklist.flags", Value: `["--beta"]`}))
	if p.Statement != `Set blacklist.flags to [--beta] now (currently [])?` {
		t.Errorf("setting: %q", p.Statement)
	}
	p = w.proposed(w.Call(coretest.Terminal(), true, changes.KindClaudeSetting, changes.ClaudeContent{Target: "user",
		Path: "cleanupPeriodDays", Value: json.RawMessage(`30`)}))
	want := "Set cleanupPeriodDays to 30 in " + w.Layout.UserSettings() + " (a new file); applies to new sessions, maybe sooner."
	lines := strings.Split(p.Statement, "\n")
	if !strings.HasPrefix(lines[0], want) || strings.Join(lines[1:], "\n") != "+{\n+  \"cleanupPeriodDays\": 30\n+}" {
		t.Errorf("Claude Code setting:\n%s", p.Statement)
	}
	for _, header := range []string{"--- ", "+++ ", "@@ "} {
		if strings.Contains(p.Statement, header) || strings.Contains(p.Description, header) {
			t.Errorf("a diff header %q:\n%s\n%s", header, p.Statement, p.Description)
		}
	}
}

// A Claude Code setting at the terminal says in its sentence that the file is
// the folder's shared one, and its result says what the file holds now.
func TestAClaudeCodeSettingsResultSaysWhatTheFileHoldsNow(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	file := filepath.Join(w.web, ".claude", "settings.json")
	for _, c := range []struct {
		args      changes.ClaudeContent
		statement string
		outcome   string
	}{
		{changes.ClaudeContent{Folder: "web", Target: "shared", Path: "permissions.allow", Add: json.RawMessage(`"Bash(ls)"`)},
			`Add "Bash(ls)" to permissions.allow in ` + file + ` (a new file, the folder's shared file, which may be in its repository); applies at once, also in running sessions.`,
			`permissions.allow has "Bash(ls)" in ` + file + `.`},
		{changes.ClaudeContent{Folder: "web", Target: "shared", Path: "permissions.allow", Drop: json.RawMessage(`"Bash(ls)"`)},
			`Drop "Bash(ls)" from permissions.allow in ` + file + ` (the folder's shared file, which may be in its repository); applies at once, also in running sessions.`,
			`permissions.allow no longer has "Bash(ls)" in ` + file + `.`},
		{changes.ClaudeContent{Folder: "web", Target: "shared", Path: "outputStyle", Value: json.RawMessage(`"concise"`)},
			`Set outputStyle to "concise" in ` + file + ` (the folder's shared file, which may be in its repository); applies to new sessions, maybe sooner.`,
			`outputStyle is "concise" in ` + file + `.`},
		{changes.ClaudeContent{Folder: "web", Target: "shared", Path: "outputStyle", Remove: true},
			`Remove outputStyle from ` + file + ` (the folder's shared file, which may be in its repository); applies to new sessions, maybe sooner.`,
			`outputStyle is removed from ` + file + `.`},
	} {
		p := w.proposed(w.Call(coretest.Terminal(), true, changes.KindClaudeSetting, c.args))
		if first := strings.SplitN(p.Statement, "\n", 2)[0]; first != c.statement {
			t.Errorf("statement\n%s\nwant\n%s", first, c.statement)
		}
		w.confirmByCode(p)
		w.Settle()
		var st change.StateReply
		w.Decode(w.Call(coretest.Terminal(), true, coredecl.OpStatus, change.IDArgs{ID: p.ID}), &st)
		if st.State != "applied" || st.Outcome != c.outcome {
			t.Errorf("%s, outcome %q, want %q", st.State, st.Outcome, c.outcome)
		}
	}
}

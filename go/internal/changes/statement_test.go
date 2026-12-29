package changes_test

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"nestbox/internal/changes"
	"nestbox/internal/core/change"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
)

// A setting is stated in one sentence; a Claude Code setting in a summary and rows
// of words. Its changed lines are kept beside the text, without the headers of a
// unified difference.
func TestASettingIsStatedShortAndAClaudeCodeSettingKeepsItsChangedLinesBesideIt(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	p := w.proposed(w.Call(coretest.Terminal(), true, changes.KindSetting, setArgs{Key: "blacklist.flags", Value: `["--beta"]`}))
	if p.Statement != `Set blacklist.flags to [--beta] now (currently [])?` {
		t.Errorf("setting: %q", p.Statement)
	}
	p = w.proposed(w.Call(coretest.Terminal(), true, changes.KindClaudeSetting, changes.ClaudeContent{Target: "user",
		Path: "cleanupPeriodDays", Value: json.RawMessage(`30`)}))
	want := "Set cleanupPeriodDays to 30 in every folder.\n\nFile: " + w.Layout.UserSettings() + " (new)\n" +
		"cleanupPeriodDays: 30 (not set now)\nApplies to new sessions, maybe sooner."
	if p.Statement != want || p.Diff != "+{\n+  \"cleanupPeriodDays\": 30\n+}\n" {
		t.Errorf("Claude Code setting:\n%s\nits lines\n%s", p.Statement, p.Diff)
	}
}

// A Claude Code setting says in its summary what it does and where, in a row that
// the file is the folder's shared one, and its result says what the file holds now.
func TestAClaudeCodeSettingsResultSaysWhatTheFileHoldsNow(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	file := filepath.Join(w.web, ".claude", "settings.json")
	for _, c := range []struct {
		args      changes.ClaudeContent
		statement string
		outcome   string
	}{
		{changes.ClaudeContent{Folder: "web", Target: "shared", Path: "permissions.allow", Add: decl.Items{json.RawMessage(`"Bash(ls)"`)}},
			"Allow 1 command without asking in the folder web: ls.\n\nFile: " + file + " (new; shared, may be in its repository)\nAdd to permissions.allow: Bash(ls)\nApplies at once, also in running sessions.",
			`permissions.allow has "Bash(ls)" in ` + file + `.`},
		{changes.ClaudeContent{Folder: "web", Target: "shared", Path: "permissions.allow", Drop: decl.Items{json.RawMessage(`"Bash(ls)"`)}},
			"Take 1 command off the allow list in the folder web: ls.\n\nFile: " + file + " (shared, may be in its repository)\nDrop from permissions.allow: Bash(ls)\nApplies at once, also in running sessions.",
			`permissions.allow no longer has "Bash(ls)" in ` + file + `.`},
		{changes.ClaudeContent{Folder: "web", Target: "shared", Path: "outputStyle", Value: json.RawMessage(`"concise"`)},
			"Set outputStyle to concise in the folder web.\n\nFile: " + file + " (shared, may be in its repository)\noutputStyle: concise (not set now)\nApplies to new sessions, maybe sooner.",
			`outputStyle is "concise" in ` + file + `.`},
		{changes.ClaudeContent{Folder: "web", Target: "shared", Path: "outputStyle", Remove: true},
			"Remove outputStyle in the folder web.\n\nFile: " + file + " (shared, may be in its repository)\noutputStyle: removed (now concise)\nApplies to new sessions, maybe sooner.",
			`outputStyle is removed from ` + file + `.`},
	} {
		p := w.proposed(w.Call(coretest.Terminal(), true, changes.KindClaudeSetting, c.args))
		if p.Statement != c.statement {
			t.Errorf("statement\n%s\nwant\n%s", p.Statement, c.statement)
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

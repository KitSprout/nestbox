package changes_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"nestbox/internal/changes"
	"nestbox/internal/core"
	"nestbox/internal/coretest"
	"nestbox/internal/textfmt"
)

// rowsOf are a screen's rows by key, as "value | levels".
func rowsOf(s changes.Shown) map[string]string {
	out := map[string]string{}
	for _, r := range s.Rows {
		out[r.Key] = r.Value + " | " + strings.Join(r.Levels, ", ")
	}
	return out
}

func wantRows(t *testing.T, s changes.Shown, want map[string]string) {
	t.Helper()
	got := rowsOf(s)
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: %q, want %q (rows %v)", k, got[k], v, got)
		}
	}
}

// A key's value in effect comes from the highest level that sets it; a
// rule list combines every file's rules, with each level they come from;
// an object's leaves are one row counting what it holds; a key no level
// sets shows none, the mode and the sandbox their defaults.
func TestAFoldersScreenShowsEachKindOfKeyWithItsValueInEffectAndLevel(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	writeFile(t, w.Layout.UserSettings(), `{"model":"opus","effortLevel":"high",
		"permissions":{"deny":["WebFetch"],"allow":["Read"]},
		"enabledPlugins":{"a@m":true,"b@m":false},"env":{"A":"1"},
		"hooks":{"Stop":[{"hooks":[{"type":"command","command":"a"},{"type":"command","command":"b"}]}]}}`)
	writeFile(t, filepath.Join(w.web, ".claude", "settings.local.json"), `{"permissions":{"deny":["Bash(rm *)"]},
		"enabledPlugins":{"c@m":true},"env":{"B":"2","C":"3"},"statusLine":{"type":"command","command":"x"}}`)
	writeFile(t, filepath.Join(w.web, ".claude", "settings.json"), `{"model":"sonnet",
		"sandbox":{"autoAllowBashIfSandboxed":true},"permissions":{"additionalDirectories":["/a","/b"]}}`)
	s := w.show(coretest.Other(), changes.ShowArgs{Folder: "web"})
	wantRows(t, s, map[string]string{
		"permissions.defaultMode":           "default | ",
		"sandbox.enabled":                   "false | ",
		"sandbox.autoAllowBashIfSandboxed":  "true | shared",
		"permissions.deny":                  "2 rules | local, user",
		"permissions.allow":                 "1 rule | user",
		"permissions.additionalDirectories": "2 directories | shared",
		"model":                             "sonnet | shared",
		"effortLevel":                       "high | user",
		"enabledPlugins":                    "2 plugins | local, user",
		"env":                               "3 variables | local, user",
		"hooks":                             "2 hooks | user",
		"crossSessionInbound":               " | ",
		"folder.subscribe":                  " | ",
		"folder.messaging.scope":            "host | ",
		"folder.peer_messages":              "request | ",
	})
	for _, r := range s.Rows {
		if r.Levels == nil {
			t.Errorf("%s: the levels are null in the JSON", r.Key)
		}
	}
	if _, ok := rowsOf(s)["permissions.ask"]; ok {
		t.Error("an ask row with no ask rule")
	}
	// statusLine is of no kind the screen is for: counted, not a row.
	if _, ok := rowsOf(s)["statusLine"]; ok || s.OtherKeys != 1 {
		t.Errorf("statusLine is a row, or the others count %d", s.OtherKeys)
	}
	// The rows read in the order of the questions: the mode and the
	// sandbox, the rules, the model, the other keys, then nestbox's.
	var keys []string
	for _, r := range s.Rows {
		keys = append(keys, r.Key)
	}
	if got := strings.Join(keys, " "); got != "permissions.defaultMode sandbox.enabled permissions.deny permissions.allow "+
		"permissions.additionalDirectories sandbox.autoAllowBashIfSandboxed model effortLevel enabledPlugins env hooks "+
		"crossSessionInbound folder.subscribe folder.messaging.scope folder.peer_messages" {
		t.Errorf("order %s", got)
	}
}

// The MCP keys count MCP servers in the protocol's own word: a server of
// .mcp.json is not one of nestbox's services.
func TestTheMCPKeysCountServersInTheProtocolsWord(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	writeFile(t, w.Layout.UserSettings(), `{"mcpServers":{"a":{"command":"a"},"b":{"command":"b"}},
		"enabledMcpjsonServers":["c"],"disabledMcpjsonServers":["d","e"]}`)
	s := w.show(coretest.Other(), changes.ShowArgs{Folder: "web"})
	wantRows(t, s, map[string]string{
		"mcpServers":             "2 servers | user",
		"enabledMcpjsonServers":  "1 server | user",
		"disabledMcpjsonServers": "2 servers | user",
	})
}

// A permissions.defaultMode of auto in a folder's own file has no effect:
// the mode row shows the level that counts, and a warning names the file.
func TestAnIgnoredDefaultModeInAFolderFileShowsTheModeThatCountsAndAWarning(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	writeFile(t, w.Layout.UserSettings(), `{"permissions":{"defaultMode":"acceptEdits"}}`)
	local := filepath.Join(w.web, ".claude", "settings.local.json")
	writeFile(t, local, `{"permissions":{"defaultMode":"auto"}}`)
	s := w.show(coretest.Other(), changes.ShowArgs{Folder: "web"})
	wantRows(t, s, map[string]string{"permissions.defaultMode": "acceptEdits | user"})
	if len(s.Warnings) != 1 || !strings.HasPrefix(s.Warnings[0], "permissions.defaultMode auto in ") ||
		!strings.Contains(s.Warnings[0], "settings.local.json has no effect; Claude Code ignores it in a folder's own files") {
		t.Errorf("warnings %q", s.Warnings)
	}
	if text := renderSettings(t, s); !strings.HasPrefix(text, "warning: permissions.defaultMode auto in ") {
		t.Errorf("the warning does not come first:\n%s", text)
	}
}

// The entry's screen reads the entry's own keys: its permission mode as
// the mode row when set, its subscription and peer messages, and the
// host's messaging scope it sends under.
func TestTheEntrysScreenShowsTheEntrysOwnKeys(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "schema = 1\n\n[entry]\npermission_mode = \"dontAsk\"\npeer_messages = \"accept\"\n"+
		"subscribe = [\"messages\", \"events\"]\n\n[defaults.messaging]\nscope = \"folder\"\n")
	s := w.show(coretest.Other(), changes.ShowArgs{Folder: core.EntryFolder})
	wantRows(t, s, map[string]string{
		"entry.permission_mode":    "dontAsk | entry",
		"entry.subscribe":          "messages,events | entry",
		"defaults.messaging.scope": "folder | host",
		"entry.peer_messages":      "accept | entry",
	})
	for _, k := range []string{"permissions.defaultMode", "folder.subscribe", "folder.messaging.scope"} {
		if _, ok := rowsOf(s)[k]; ok {
			t.Errorf("the entry's screen shows %s", k)
		}
	}
	if text := renderSettings(t, s); !strings.Contains(text,
		"\n\nThe entry's dontAsk mode denies confirm_change; run 'nestbox changes confirm <id>' at a terminal to confirm a change.\n") {
		t.Errorf("no word on dontAsk:\n%s", text)
	}
}

// renderAt is the settings command's text of a reply at a styled terminal
// of the width given.
func renderAt(t *testing.T, s changes.Shown, width int) string {
	t.Helper()
	var buf bytes.Buffer
	b, _ := json.Marshal(s)
	for _, d := range declsOf() {
		for _, c := range d.Commands() {
			if c.Name == "settings" {
				out := textfmt.New(&buf, textfmt.Styled, width)
				if err := c.Render(b, out); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	return regexp.MustCompile("\x1b\\[[0-9;]*m").ReplaceAllString(buf.String(), "")
}

// With twelve folders of long names and the widest values, the overview
// keeps its header, the folders, their permission modes and their models
// whole at 80, 100 and 120 columns; the subscription gives way first.
func TestTheOverviewKeepsTheFolderModeAndModelWholeInANarrowWindow(t *testing.T) {
	s := changes.Shown{Scope: "host", Folder: core.EntryFolder}
	for i := range 12 {
		s.Folders = append(s.Folders, changes.FolderRow{Folder: fmt.Sprintf("folder-name-%04d", i),
			PermissionMode: "bypassPermissions", Sandbox: "unknown", Model: "claude-sonnet-5-5",
			Subscribe: json.RawMessage(`["messages","events"]`), Messaging: "host", Inbound: "refuse"})
	}
	for _, width := range []int{80, 100, 120} {
		text := renderAt(t, s, width)
		lines := strings.Split(text, "\n")
		var header string
		rows := 0
		for _, l := range lines {
			if strings.HasPrefix(l, "FOLDER") {
				header = l
			}
			if strings.HasPrefix(l, "folder-name-") {
				rows++
				if !strings.Contains(l, "  bypassPermissions  ") || !strings.Contains(l, "  claude-sonnet-5-5  ") {
					t.Errorf("at %d a row is cut where it must not be: %q", width, l)
				}
				if width >= 100 && !strings.Contains(l, "messages,events") {
					t.Errorf("at %d the subscription is cut: %q", width, l)
				}
			}
		}
		if header != "FOLDER            PERMISSION MODE    SANDBOX  MODEL              SUBSCRIBE        MESSAGING  INBOUND" &&
			!strings.HasPrefix(header, "FOLDER            PERMISSION MODE    SANDBOX  MODEL              SUBSCRIBE") {
			t.Errorf("at %d the header is %q", width, header)
		}
		for _, h := range []string{"FOLDER", "PERMISSION MODE", "SANDBOX", "MODEL", "SUBSCRIBE", "MESSAGING", "INBOUND"} {
			if !strings.Contains(header, h) {
				t.Errorf("at %d the header lacks %s: %q", width, h, header)
			}
		}
		if rows != 12 {
			t.Errorf("at %d %d rows:\n%s", width, rows, text)
		}
	}
}

// A value that does not take effect carries a note: the overview prints it
// beside the value.
func TestTheOverviewPrintsTheNoteOfAValueThatDoesNotTakeEffect(t *testing.T) {
	s := changes.Shown{Scope: "host", Folder: core.EntryFolder, Nestbox: []changes.NestboxValue{
		{Key: "update.nestbox", Value: `"auto"`, Note: "not in effect: this build has no release key"}}}
	text := renderAt(t, s, 100)
	if !strings.Contains(text, "update.nestbox  = auto (not in effect: this build has no release key)") {
		t.Errorf("the overview:\n%s", text)
	}
}

// On a build without a release key the overview notes that update.nestbox
// does not take effect, as status and update say.
func TestTheOverviewNotesThatTheNestboxUpdateModeIsNotInEffectWithoutAReleaseKey(t *testing.T) {
	w := newWorldWith(t, "", &others{noKey: true})
	s := w.show(coretest.Other(), changes.ShowArgs{})
	for _, v := range s.Nestbox {
		if v.Key == "update.nestbox" {
			if v.Note != "not in effect: this build has no release key" {
				t.Errorf("the note: %q", v.Note)
			}
			return
		}
	}
	t.Errorf("no update.nestbox in %+v", s.Nestbox)
}

package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/clock"
	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/core/confirm"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/coretest"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/switchlog"
)

// atHome is the data location that 0.4.1 left, on a host whose home is a folder of
// the test: the paths in it lead there, and the folders exist.
func atHome(t *testing.T) layout.Layout {
	t.Helper()
	lay := releaseLocation(t, "0.4.1")
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	lay.Home, lay.ConfigDir = home, filepath.Join(home, ".claude")
	lay.Entry = filepath.Join(home, "Library", "Application Support", "nestbox-entry")
	for _, name := range []string{"notes", "web", "docs", "api", "mobile", "infra", "data", "ops", "blog", "lab", "extra"} {
		if err := os.MkdirAll(filepath.Join(home, name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	const was = "/Users/you"
	for _, dir := range []string{"config", filepath.Join("state", "confirmed")} {
		_ = filepath.WalkDir(filepath.Join(lay.Data, dir), func(p string, e fs.DirEntry, err error) error {
			if err == nil && !e.IsDir() {
				b, _ := os.ReadFile(p)
				putFile(t, p, strings.ReplaceAll(string(b), was, home))
			}
			return err
		})
	}
	var moves []string
	for table, columns := range map[string][]string{"changes": {"target", "lock", "content", "details", "progress", "description", "statement", "old_value", "new_value"},
		"changes_snapshots": {"content"}, "folders_names": {"path"}, "folders_trust": {"key"}} {
		for _, c := range columns {
			moves = append(moves, fmt.Sprintf(`UPDATE %s SET %s = replace(%s, '%s', '%s')`, table, c, c, was, home))
		}
	}
	execRaw(t, lay, moves...)
	// The texts were changed with the paths, so they have hashes of their own.
	var hashes []string
	for _, row := range rowsOf(t, openRaw(t, lay.DB()), `SELECT id, description, content FROM changes`, []string{"id", "description", "content"}) {
		hashes = append(hashes, fmt.Sprintf(`UPDATE changes SET description_hash = '%s' WHERE id = '%s'`, confirm.Hash(row["description"]), row["id"]))
		var edit map[string]any
		if json.Unmarshal([]byte(row["content"]), &edit) == nil && edit["hash"] != nil {
			edit["hash"] = hashText(edit["content"].(string))
			hashes = append(hashes, fmt.Sprintf(`UPDATE changes SET content = %s WHERE id = '%s'`, sqlQuote(jsonText(t, edit)), row["id"]))
		}
	}
	execRaw(t, lay, hashes...)
	return lay
}

// askedByEntry is the call of a tool by a session of the entry.
func askedByEntry(t *testing.T, w *core.Warden, tool string, args any) api.Response {
	t.Helper()
	req, err := api.NewRequest(coredecl.OpToolCall, "", coredecl.ToolCallArgs{Name: tool, Args: json.RawMessage(jsonText(t, args))})
	if err != nil {
		t.Fatal(err)
	}
	req.V, req.PV = api.Version, api.PluginProtocol
	var got *api.Response
	w.Request(coretest.ToolOf(core.EntryFolder, "cse_entry"), req, func(r api.Response) { got = &r })
	quiet(t, w)
	if got == nil {
		t.Fatalf("%s: no answer", tool)
	}
	return *got
}

// questionOf is what the hook of a session of the entry puts into the question.
func questionOf(t *testing.T, w *core.Warden, id string) (q change.QuestionReply) {
	t.Helper()
	req, err := api.NewPluginRequest(coredecl.OpQuestion, "", change.IDArgs{ID: id})
	if err != nil {
		t.Fatal(err)
	}
	var got *api.Response
	w.Request(coretest.HookOf(core.EntryFolder, "cse_entry", "ChangesConfirm"), req, func(r api.Response) { got = &r })
	quiet(t, w)
	if got == nil || !got.OK || json.Unmarshal(got.Data, &q) != nil {
		t.Fatalf("the question of %s: %+v", id, got)
	}
	return q
}

// quiet runs the warden's loop until nothing of it is under way.
func quiet(t *testing.T, w *core.Warden) {
	t.Helper()
	for range 5000 {
		w.RunPending()
		if w.Quiet() {
			return
		}
		clock.Sleep(context.Background(), clock.Real(), time.Millisecond) // its workers write files
	}
	t.Fatal("the loop did not become quiet")
}

// confirmedAsShown gives a change that is confirmed as it was shown, by a session of
// the entry with text, once it ended. A terminal states that text too.
func confirmedAsShown(t *testing.T, w *core.Warden, id, text string) change.RecordReply {
	t.Helper()
	shown := recordOf(t, w, id)
	if shown.State != "pending" {
		t.Fatalf("%s is %s: %s", id, shown.State, shown.Reason)
	}
	var stated change.Proposed
	if r := asked(t, w, coredecl.OpDisplay, change.IDArgs{ID: id}); !r.OK || json.Unmarshal(r.Data, &stated) != nil || stated.Statement != strings.TrimSpace(text) {
		t.Errorf("a terminal states\n%s\nwant\n%s", stated.Statement, text)
	}
	q := questionOf(t, w, id)
	// A text of this version is divided; one of before stands whole below its one line.
	whole := strings.TrimSpace(text)
	if line, asks := strings.CutSuffix(whole, "?"); asks && !strings.Contains(line, "\n") {
		whole = line + "." // Claude Code asks
	}
	if q.Summary+"\n\n"+q.Details != whole && q.Details != whole && q.Summary != whole || strings.Contains(q.Summary, "\n") || q.Summary == "" {
		t.Errorf("the question shows %q above\n%s\nwant below it\n%s", q.Summary, q.Details, whole)
	}
	r := askedByEntry(t, w, coredecl.ToolConfirm, change.ConfirmArgs{ID: id, Summary: q.Summary, Details: q.Details})
	if !r.OK {
		t.Fatalf("%s: %+v", id, r.Error)
	}
	quiet(t, w)
	return recordOf(t, w, id)
}

// Each change that waited for its yes when 0.4.1 was left, one of every kind that
// can wait, does after the conversion what its text said; and so does undoing it.
//
//gate:slow its cases each convert the data of a release
func TestEveryKindOfWaitingChangeDoesAfterTheConversionWhatItSaid(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		id string
		// does and undone are what is true after the yes and after the revert: a part of
		// a file, "!" before it for one that is not there. No undone: it has no revert.
		file         func(layout.Layout) string
		does, undone string
	}{
		"setting":        {"chg-DN4G", layout.Layout.HostSettings, "\ncapacity = 3\n", "!capacity"},
		"claude_setting": {"chg-9AFF", layout.Layout.UserSettings, `"theme": "dark"`, "!theme"},
		"settings":       {"chg-TT3N", layout.Layout.EntryProjectSettings, `"includeCoAuthoredBy": false`, "!includeCoAuthoredBy"},
		"settings, ours": {"chg-TT3N", layout.Layout.HostSettings, `scope = "folder"`, `!scope = "folder"`},
		"folder_add":     {"chg-EX9H", layout.Layout.FolderSettings, "short = \"extra\"", ""},
		"folder_state":   {"chg-3APT", layout.Layout.FolderSettings, "blog\"\nstate = \"disabled\"", "!blog\"\nstate"},
		"folder_remove":  {"chg-UVXQ", layout.Layout.FolderSettings, "!mobile", ""},
		"folder_expiry":  {"chg-D63W", layout.Layout.FolderSettings, `2027-01-26T16:00:08`, "!expires"},
		"direct_edit":    {"chg-9CYD", layout.Layout.FolderSettings, "\ncapacity = 3\n", "!capacity"},
		"inbox_delete":   {"chg-X7UT", nil, `SELECT count(*) FROM inbox_messages WHERE id = 'msg-01MAW3NGQDSQ3C1W70VHTM4ZNR'`, ""},
		"blocked_delete": {"chg-XGTN", nil, `SELECT count(*) FROM blocked_entries WHERE id = 'blk-562dc64b' AND file <> ''`, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			lay := atHome(t)
			was := storedChanges(t, openRaw(t, lay.DB()), false)[c.id]
			convertData(t, newSwitching(lay))
			w := startCoreAt(t, lay, soonAfter)
			quiet(t, w)
			// What the version before had given the session is what is confirmed. A hand
			// edit was given to none: it is shown anew, with the terminal's text, and the
			// other text of before is refused.
			text := was["description"]
			if was["kind"] == "direct_edit" {
				if r := askedByEntry(t, w, coredecl.ToolConfirm, change.ConfirmArgs{ID: c.id, Summary: recordOf(t, w, c.id).What, Details: text}); r.OK || r.Error.Code != "description_mismatch" {
					t.Errorf("confirmed with a text that nothing shows: %+v", r.Error)
				}
				text = was["statement"]
			}
			rec := confirmedAsShown(t, w, c.id, text)
			if rec.State != "applied" && !(rec.State == "applying" && rec.Kind == "folder_add") { // its service never comes online here
				t.Fatalf("%s: %s", rec.State, rec.Reason)
			}
			if c.file == nil {
				if n := queryAll(t, openRaw(t, lay.DB()), c.does)[0]; n != "0" {
					t.Errorf("%s rows are left", n)
				}
				return
			}
			holds := func(when, what string) {
				b, _ := os.ReadFile(c.file(lay))
				part, not := strings.CutPrefix(what, "!")
				if strings.Contains(string(b), part) == not {
					t.Errorf("%s: %q in\n%s", when, what, b)
				}
			}
			holds("after the yes", c.does)
			if c.undone == "" {
				return
			}
			var p change.Proposed
			if r := asked(t, w, coredecl.OpRevert, change.IDArgs{ID: c.id}); !r.OK || json.Unmarshal(r.Data, &p) != nil {
				t.Fatalf("%+v", r.Error)
			}
			if p.NeedsConfirm {
				confirmedAsShown(t, w, p.ID, p.Statement)
			}
			holds("undone", c.undone)
		})
	}
}

// What else can wait, each row as 0.4.1 writes it: a revert of every kind that has
// one, a revert of a revert, what was confirmed and not applied yet, and a restore.
//
//gate:slow its cases each convert the data of a release
func TestAWaitingRevertAndWhatWasConfirmedDoAfterTheConversionWhatTheySaid(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		file    func(layout.Layout) string
		before  func(text string) string // what the file holds when the host is left; nil for what it has
		rows    []storedChange           // the last one waits; HOME stands for the home folder
		does    string
		folder  string
		content string // of the last one, "" where it stays
	}{
		"of a revert of an added item": {file: func(l layout.Layout) string { return filepath.Join(l.Home, "web", ".claude", "settings.local.json") },
			rows: []storedChange{
				{id: "chg-ADD1", kind: "claude_setting", state: "applied", target: "HOME/web/.claude/settings.local.json", lock: "claude:HOME/web/.claude/settings.local.json",
					content: `{"target":"local","folder":"web","key_path":"permissions.allow","op":"add","value":"Bash(ls)"}`,
					details: `{"file":"HOME/web/.claude/settings.local.json","key":["permissions","allow"],"before":{"present":false},"written":{"present":true,"value":["Bash(ls)"]}}`},
				{id: "chg-ADD2", kind: "claude_setting", state: "applied", revertOf: "chg-ADD1", target: "HOME/web/.claude/settings.local.json", lock: "claude:HOME/web/.claude/settings.local.json",
					content: `{"target":"","key_path":"","op":"","revert":{"file":"HOME/web/.claude/settings.local.json","key":["permissions","allow"],"before":{"present":false},"written":{"present":true,"value":["Bash(ls)"]}}}`,
					details: `{"file":"HOME/web/.claude/settings.local.json","key":["permissions","allow"],"before":{"present":true,"value":["Bash(ls)"]},"written":{"present":false}}`},
				{revertOf: "chg-ADD2", kind: "claude_setting", target: "HOME/web/.claude/settings.local.json", lock: "claude:HOME/web/.claude/settings.local.json",
					content: `{"target":"","key_path":"","op":"","revert":{"file":"HOME/web/.claude/settings.local.json","key":["permissions","allow"],"before":{"present":true,"value":["Bash(ls)"]},"written":{"present":false}}}`,
					details: `{"file":"HOME/web/.claude/settings.local.json","key":["permissions","allow"],"before":{"present":false},"written":{"present":true,"value":["Bash(ls)"]}}`}},
			does: `"Bash(ls)"`, folder: "web",
			content: `{"target":"local","folder":"web","key_path":"permissions.allow","revert":{"file":"HOME/web/.claude/settings.local.json","key":["permissions","allow"],"before":{"present":true,"value":["Bash(ls)"]},"written":{"present":false}}}`},
		"of a user setting whose change is no longer recorded": {file: layout.Layout.UserSettings, before: func(string) string { return `{"model": "opus", "theme": "light"}` },
			rows: []storedChange{{revertOf: "chg-GONE", kind: "claude_setting", target: "HOME/.claude/settings.json", lock: "claude:HOME/.claude/settings.json",
				content: `{"target":"","key_path":"","op":"","revert":{"file":"HOME/.claude/settings.json","key":["model"],"before":{"present":false},"written":{"present":true,"value":"opus"}}}`,
				details: `{"file":"HOME/.claude/settings.json","key":["model"],"before":{"present":true,"value":"opus"},"written":{"present":false}}`}},
			does: "!opus"},
		"of a setting": {file: layout.Layout.HostSettings, rows: []storedChange{{revertOf: "chg-MJPY", kind: "setting", lock: "setting:host.toml::defaults.messaging.scope",
			content: `{"key":"defaults.messaging.scope","value":"\"folder\""}`, details: "{}", old: `"host"`, new: `"folder"`}}, does: `scope = "folder"`},
		"of a setting that had no value": {file: layout.Layout.HostSettings, rows: []storedChange{{revertOf: "chg-MJPY", kind: "setting", lock: "setting:host.toml::backup.destination",
			content: `{"key":"backup.destination","value":"","unset":true}`, details: "{}", old: `"HOME/backups"`}}, does: "!destination",
			content: `{"key":"backup.destination","remove":true}`},
		"of several settings": {file: layout.Layout.HostSettings, rows: []storedChange{{revertOf: "chg-GONE", kind: "settings", target: "2 settings", lock: "settings",
			content: `{"keys":[{"key":"backup.destination","set":"\"/elsewhere\""}],"claude":[{"folder":"web","key_path":"outputStyle","value":"x","any":true,"set":"y"}]}`,
			details: `{"keys":[{"path":"backup.destination","name":"backup.destination","old":"\"HOME/backups\"","new":""}],"claude":[{"folder":"web","record":{"file":"HOME/web/.claude/settings.local.json","key":["outputStyle"],"before":{"present":false},"written":{"present":true,"value":"x"}}}],"rows":[]}`}},
			does:    "!destination",
			content: `{"changes":[{"key":"backup.destination","remove":true,"set":"\"/elsewhere\""},{"target":"local","folder":"web","key_path":"outputStyle","value":"x","any":true,"set":"y"}]}`},
		"of a hand edit": {file: layout.Layout.FolderSettings, rows: []storedChange{{revertOf: "chg-GONE", kind: "direct_edit", target: "nestbox's folders.toml", lock: "direct_edit_revert:chg-GONE",
			content: `{"file":"folders.toml","content":"","hash":"","revert":{"keys":[{"folder":"docs","path":"capacity","name":"folder.capacity","old":"7","new":""}],"list":{}}}`,
			details: `{"changes":["folders.toml: folder docs: capacity: (absent) -\u003e 7"],"keys":[{"folder":"docs","path":"capacity","name":"folder.capacity","old":"","new":"7"}],"list":{}}`, new: "7"}},
			does: "capacity = 7"},
		"of a disabling": {file: layout.Layout.FolderSettings, rows: []storedChange{{revertOf: "chg-9DW7", kind: "folder_state", target: "folder lab", lock: "folder:lab",
			content: `{"short":"lab","state":"enabled"}`, details: "{}", old: "disabled", new: "enabled"}}, does: `!state = "disabled"`, folder: "lab", content: `{"folder":"lab","state":"enabled"}`},
		"of an expiry": {file: layout.Layout.FolderSettings, before: func(text string) string {
			return strings.Replace(text, "short = \"docs\"\n", "short = \"docs\"\nexpires = { at = 2027-12-01T10:00:00Z, action = \"remove\" }\n", 1)
		}, rows: []storedChange{{revertOf: "chg-GONE", kind: "folder_expiry", target: "the expiry of folder docs", lock: "folder:docs",
			content: `{"short":"docs","cancel":true}`, details: "{}", old: "2027-12-01T10:00:00Z remove"}}, does: "!expires", folder: "docs", content: `{"folder":"docs","cancel":true}`},
		"a setting that was confirmed": {file: layout.Layout.HostSettings, rows: []storedChange{{state: "applying", kind: "setting", lock: "setting:host.toml::defaults.messaging.scope",
			content: `{"key":"defaults.messaging.scope","value":"folder"}`, details: "{}", old: `"host"`, new: `"folder"`}}, does: `scope = "folder"`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			lay := atHome(t)
			at := func(text string) string { return strings.ReplaceAll(text, "HOME", lay.Home) }
			if c.before != nil {
				b, _ := os.ReadFile(c.file(lay))
				text := c.before(string(b))
				putFile(t, c.file(lay), text)
				if copied := filepath.Join(lay.Confirmed(), filepath.Base(c.file(lay))); strings.HasSuffix(copied, ".toml") {
					putFile(t, copied, text)
				}
			}
			last := &c.rows[len(c.rows)-1]
			last.id = "chg-LAST"
			if last.state == "" {
				last.state = "pending"
			}
			for _, r := range c.rows {
				execRaw(t, lay, at(r.insert()))
			}
			convertData(t, newSwitching(lay))
			row := storedChanges(t, openRaw(t, lay.DB()), true)["chg-LAST"]
			if want := at(c.content); want != "" && row["content"] != want {
				t.Errorf("converted to\n%s\nwant\n%s", row["content"], want)
			}
			if row["folder"] != c.folder {
				t.Errorf("it is for %q, want %q", row["folder"], c.folder)
			}
			w := startCoreAt(t, lay, soonAfter)
			quiet(t, w)
			rec := recordOf(t, w, "chg-LAST")
			if last.state == "pending" {
				rec = confirmedAsShown(t, w, "chg-LAST", "As asked?")
			}
			if rec.State != "applied" && last.new != "enabled" { // no service comes online here
				t.Fatalf("%s: %s", rec.State, rec.Reason)
			}
			b, _ := os.ReadFile(c.file(lay))
			part, not := strings.CutPrefix(c.does, "!")
			if strings.Contains(string(b), part) == not {
				t.Errorf("%q in\n%s", c.does, b)
			}
		})
	}
}

// A restore that waits is of the kind that has the name of its operation now, what was
// asked for apart from the files that were found, and is carried out by it: where the
// backups do not have the file any more nothing is changed, and where they do the file
// that it named is replaced.
func TestAWaitingRestoreIsOfItsKindAfterTheConversion(t *testing.T) {
	t.Parallel()
	for name, held := range map[string]bool{"the backups hold it": true, "they do not": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			lay := atHome(t)
			const backedUp, run, rel = "{\"type\":\"user\"}\n", "studio/20261201T090000Z", "projects/web/c1.jsonl"
			dest, place := filepath.Join(lay.Home, "backups"), filepath.Join(lay.ConfigDir, filepath.FromSlash(rel))
			entry := map[string]any{"rel": rel, "path": place, "run": run, "sha256": confirm.Hash(backedUp), "size": len(backedUp), "mtime": "2026-12-01T08:00:00Z"}
			putFile(t, place, "newer\n")
			putFile(t, filepath.Join(dest, filepath.FromSlash(run), "manifest.json"), jsonText(t, map[string]any{"schema": 1, "host": "studio",
				"at": "2026-12-01T09:00:00Z", "dir": run, "files": []any{entry}}))
			if held {
				putFile(t, filepath.Join(dest, filepath.FromSlash(run), filepath.FromSlash(rel)), backedUp)
			}
			item := maps.Clone(entry)
			item["target"], item["exists"] = place, true
			found := map[string]any{"what": "session c1", "destination": dest, "items": []any{item}}
			content := maps.Clone(found)
			content["request"] = map[string]any{"address_or_id": "c1"}
			execRaw(t, lay, storedChange{id: "chg-BACK", kind: "restore", target: "session c1", lock: "backup.restore", content: jsonText(t, content), state: "pending"}.insert())
			convertData(t, newSwitching(lay))
			row := storedChanges(t, openRaw(t, lay.DB()), true)["chg-BACK"]
			if row["kind"] != "backup_restore" || row["lock"] != `[{"file":"backup.restore"}]` || row["content"] != `{"session":"c1"}` {
				t.Errorf("%+v", row)
			}
			var is, want any
			if json.Unmarshal([]byte(row["details"]), &is) != nil || json.Unmarshal([]byte(jsonText(t, found)), &want) != nil || !reflect.DeepEqual(is, want) {
				t.Errorf("the details %s\nwant %s", row["details"], jsonText(t, found))
			}
			w := startCoreAt(t, lay, soonAfter)
			quiet(t, w)
			// A restore waits until the keeper has said that no new version is on trial.
			w.KeeperMessage(ipc.Message{V: ipc.ProtocolVersion, Type: ipc.TypeHello, Version: "0.5.0", KnownGoodWarden: "0.5.0"})
			quiet(t, w)
			rec := confirmedAsShown(t, w, "chg-BACK", "As asked?")
			b, _ := os.ReadFile(place)
			if held && (rec.State != "applied" || string(b) != backedUp) {
				t.Errorf("%s: %s; the file holds %q", rec.State, rec.Reason, b)
			}
			if !held && (rec.State != "failed" || !strings.Contains(rec.Reason, "nothing was changed") || string(b) != "newer\n") {
				t.Errorf("%s: %s; the file holds %q", rec.State, rec.Reason, b)
			}
		})
	}
}

// A conversion of what 0.4.1 left that is cut wherever it is, run again gives every
// change and every settings file as one that was not cut; and the way back gives what
// was there.
//
//gate:slow it converts the data of a whole release several times
func TestAConversionThatWasCutAndRunAgainGivesTheSameChangesAndSettings(t *testing.T) {
	t.Parallel()
	once := releaseLocation(t, "0.4.1")
	convertData(t, newSwitching(once))
	want, wantFiles := storedChanges(t, openRaw(t, once.DB()), true), settingsFilesOf(t, once)
	for _, point := range []string{"converting settings", "converting database", "in the database", "copying the database", "recording"} {
		t.Run(point, func(t *testing.T) {
			t.Parallel()
			lay := releaseLocation(t, "0.4.1")
			was, wasFiles := storedChanges(t, openRaw(t, lay.DB()), false), settingsFilesOf(t, lay)
			j := save(t, newSwitching(lay))
			atStage(t, lay, j, switchlog.StageConvert)
			cutAt(t, lay, "convert", point)
			if err := newSwitching(lay).run(context.Background(), switchlog.StageConvert, lay.SwitchJournal()); err != nil {
				t.Fatal(err)
			}
			if got := storedChanges(t, openRaw(t, lay.DB()), true); !reflect.DeepEqual(got, want) {
				t.Errorf("%d changes, want %d:\n%v", len(got), len(want), got)
			}
			if got := settingsFilesOf(t, lay); !maps.Equal(got, wantFiles) {
				t.Errorf("the settings are\n%v\nwant\n%v", got, wantFiles)
			}
			if err := switchlog.PutBack(lay, j.Set); err != nil {
				t.Fatal(err)
			}
			if got := storedChanges(t, openRaw(t, lay.DB()), false); !reflect.DeepEqual(got, was) {
				t.Errorf("put back:\n%v", got)
			}
			if got := settingsFilesOf(t, lay); !maps.Equal(got, wasFiles) {
				t.Errorf("put back:\n%v", got)
			}
		})
	}
}

// settingsFilesOf are the settings files and their confirmed copies, by their paths.
func settingsFilesOf(t *testing.T, lay layout.Layout) map[string]string {
	t.Helper()
	files := filesOf(t, lay)
	maps.DeleteFunc(files, func(p, _ string) bool {
		return !strings.HasPrefix(p, "config/") && !strings.HasPrefix(p, "state/confirmed/") || strings.HasPrefix(p, "config/rejected/")
	})
	return files
}

// Every change that the version before recorded reads in the list as before; the one
// text of each is the one it was asked about with.
func TestTheListOfTheChangesOfBeforeReadsAsBefore(t *testing.T) {
	t.Parallel()
	lay := atHome(t)
	before := storedChanges(t, openRaw(t, lay.DB()), false)
	convertData(t, newSwitching(lay))
	w := startCoreAt(t, lay, soonAfter)
	quiet(t, w)
	var l change.ListReply
	if err := json.Unmarshal(asked(t, w, coredecl.OpList, change.ListArgs{All: true}).Data, &l); err != nil || len(l.Changes) != len(before) {
		t.Fatalf("%d changes, want %d: %v", len(l.Changes), len(before), err)
	}
	for _, r := range l.Changes {
		was := before[r.ID]
		_, what, _ := strings.Cut(was["description"], "\nChange: ")
		what, _, _ = strings.Cut(what, "\n")
		if r.What == "" || r.What != strings.TrimSuffix(what, ":") || r.State != was["state"] {
			t.Errorf("%s: %s, %q; was %s, %q", r.ID, r.State, r.What, was["state"], what)
		}
		if r.Statement == "" || r.Statement != was["statement"] && (r.State != "pending" || r.Statement+"\n" != was["description"]) {
			t.Errorf("%s has the text\n%s", r.ID, r.Statement)
		}
	}
}

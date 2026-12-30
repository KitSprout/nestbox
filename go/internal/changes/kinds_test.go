package changes_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/changes"
	"nestbox/internal/changes/stored"
	"nestbox/internal/core/change"
	"nestbox/internal/core/confirm"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/settings"
)

// stored is a change as its row holds it.
func (w *world) stored(id string) confirm.Record {
	w.T.Helper()
	recs, err := w.o.c.Changes().Records()
	if err != nil {
		w.T.Fatal(err)
	}
	i := slices.IndexFunc(recs, func(r confirm.Record) bool { return r.ID == id })
	if i < 0 {
		w.T.Fatalf("no change %s", id)
	}
	return recs[i]
}

func (w *world) state(id string) string { return string(w.stored(id).State) }

// byCommand asks for a change by the operation of its kind, as a command does.
func (w *world) byCommand(kind string, content any) change.Proposed {
	w.T.Helper()
	return w.proposed(w.Call(coretest.Terminal(), true, kind, content))
}

func raw(s string) json.RawMessage { return json.RawMessage(s) }

// A session writes a number and true or false as they are: each counts as its text. What
// cannot be a value, or is of another sort than its field takes, is refused in words.
func TestAValueThatASessionWritesWithoutQuotesIsTaken(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	ask := func(kind, content string) api.Response {
		return w.Tool("entry", "s1", coredecl.ToolPropose, change.ProposeArgs{Kind: kind, Content: raw(content)})
	}
	for content, stored := range map[string]string{
		`{"key":"folder.capacity","folder":"web","value":4}`:     `{"key":"folder.capacity","folder":"web","value":"4"}`,
		`{"value":false,"key":"actions.unattended"}`:             `{"key":"actions.unattended","value":"false"}`,
		`{"key":"actions.unattended","value":true}`:              `{"key":"actions.unattended","value":"true"}`,
		`{"key":"folder.capacity","folder":"web","value":" 5 "}`: `{"key":"folder.capacity","folder":"web","value":" 5 "}`,
	} {
		r := ask(changes.KindSetting, content)
		if !r.OK {
			if stored == `{"key":"actions.unattended","value":"false"}` && !strings.Contains(r.Error.Message, "json") {
				continue // it has that value already
			}
			t.Errorf("%s: %+v", content, r.Error)
			continue
		}
		if got := w.stored(w.proposed(r).ID).Content; got != stored {
			t.Errorf("%s is stored as %s", content, got)
		}
	}
	const looks = ` is a text as the settings file writes it, such as "4", "true" or, for a list, "[\"a\", \"b\"]"; `
	const reads = "The content of a change of kind "
	for _, c := range [][3]string{
		{changes.KindSetting, `{"key":"blacklist.flags","value":["--a"]}`, "The value of blacklist.flags" + looks + "a list was given."},
		{changes.KindSetting, `{"value":{"a":1}}`, "The value of a setting" + looks + "an object was given."},
		{changes.KindSetting, `{"key":4,"value":"4"}`, reads + "setting does not read: key takes a text, not a number."},
		{changes.KindSetting, `{"key":"folder.capacity","folder":"web","value":4,"now":"yes"}`, reads + "setting does not read: now takes true or false, not a text."},
		{changes.KindSetting, `"{}"`, reads + "setting does not read: it takes an object with its fields, not a text."},
		{changes.KindClaudeSetting, `{"target":"user","key_path":["model"],"value":"x"}`, reads + "claude_setting does not read: key_path takes a text, not a list."},
		{changes.KindMany, `{"changes":{"key":"folder.capacity"}}`, reads + changes.KindMany + " does not read: changes takes a list, not an object."},
	} {
		if r := ask(c[0], c[1]); r.OK || r.Error.Code != api.CodeBadArgs || r.Error.Message != c[2] {
			t.Errorf("%s:\n got %+v\nwant %s", c[1], r.Error, c[2])
		}
	}
}

// One change asked for by a command and by a session is stored alike, whatever
// the order of its fields and however a value is taken out.
func TestAChangeHasOneContentWhoeverAsksForIt(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "[update]\nclaude = \"off\"\n[blacklist]\nflags = [\"--a\"]\n")
	local := func(more string) string { return `{"target":"local","folder":"web","key_path":"model",` + more + `}` }
	for name, c := range map[string]struct {
		kind            string
		command         any
		session, stored string
	}{
		"a value": {changes.KindSetting, setArgs{Key: "folder.capacity", Folder: "web", Value: "4", Now: true}, `{"now":true,"value":"4","folder":"web","key":"folder.capacity"}`,
			`{"key":"folder.capacity","folder":"web","value":"4","now":true}`},
		"a value taken out": {changes.KindSetting, map[string]any{"key": "defaults.messaging.scope", "remove": true}, `{"remove":true,"key":"defaults.messaging.scope"}`,
			`{"key":"defaults.messaging.scope","remove":true}`},
		"an item": {changes.KindSetting, map[string]string{"key": "blacklist.flags", "add": "--b"}, `{"add":"--b","key":"blacklist.flags"}`,
			`{"key":"blacklist.flags","add":"--b"}`},
		"Claude Code's": {changes.KindClaudeSetting, map[string]any{"key_path": "model", "folder": "web", "value": "opus"}, local(`"value":"opus"`), local(`"value":"opus"`)},
		"Claude Code's, of the entry": {changes.KindClaudeSetting, map[string]any{"key_path": "model", "target": "entry", "value": "opus"},
			`{"folder":"entry","target":"entry","key_path":"model","value":"opus"}`, `{"target":"entry","key_path":"model","value":"opus"}`},
		"Claude Code's, of the entry as a folder": {changes.KindClaudeSetting, map[string]any{"key_path": "model", "folder": "entry", "value": "opus"},
			`{"folder":"entry","key_path":"model","value":"opus"}`, `{"target":"local","folder":"entry","key_path":"model","value":"opus"}`},
	} {
		if name == "a value taken out" {
			w.confirmByCode(w.byCommand(changes.KindSetting, setArgs{Key: "defaults.messaging.scope", Value: "folder"}))
		}
		one := w.byCommand(c.kind, c.command)
		two := w.proposed(w.Tool("entry", "cse_e", coredecl.ToolPropose, change.ProposeArgs{Kind: c.kind, Content: raw(c.session)}))
		a, b := w.stored(one.ID), w.stored(two.ID)
		if a.Content != c.stored || b.Content != c.stored {
			t.Errorf("%s: by a command\n%s\nby a session\n%s\nwant\n%s", name, a.Content, b.Content, c.stored)
		}
		if !slices.Equal(a.Targets, b.Targets) || a.Folder != b.Folder || a.Kind != b.Kind || a.State != confirm.Superseded {
			t.Errorf("%s: %+v and %+v", name, a, b)
		}
	}
}

// So are several settings: a folder named alone means its
// local file, and each has what its place held, given or not.
func TestSeveralSettingsHaveOneContentWhoeverAsksForThem(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "[update]\nclaude = \"off\"\n")
	const want = `{"changes":[{"key":"update.claude","remove":true,"old":"\"off\""},{"target":"local","folder":"web","key_path":"model","value":"opus","old":null},{"target":"entry","key_path":"model","value":"opus","old":null}]}`
	for _, given := range []string{want,
		`{"changes":[{"key":"update.claude","remove":true},{"target":"local","folder":"web","key_path":"model","value":"opus"},{"target":"entry","key_path":"model","value":"opus"}]}`,
		`{"changes":[{"remove":true,"key":"update.claude"},{"key_path":"model","folder":"web","value":"opus"},{"value":"opus","key_path":"model","folder":"entry"}]}`} {
		p := w.byCommand(changes.KindMany, raw(given))
		if got := w.stored(p.ID).Content; got != want {
			t.Errorf("stored\n%s\nwant\n%s", got, want)
		}
		w.confirmByCode(p)
		w.Settle()
		back := w.revert(p.ID)
		w.Settle()
		const undone = `{"changes":[{"key":"update.claude","value":"\"off\"","old":"","set":""},{"target":"local","folder":"web","key_path":"model","remove":true,"old":"opus","any":true,"set":"opus"},` +
			`{"target":"entry","key_path":"model","remove":true,"old":"opus","any":true,"set":"opus"}]}`
		if got := w.stored(back.ID); got.Content != undone || got.State != confirm.Applied {
			t.Errorf("the revert is %s and holds\n%s\nwant\n%s", got.State, got.Content, undone)
		}
	}
}

func TestAChangeKeepsTheFolderItIsFor(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	part := func(folder string) stored.Part {
		return stored.Part{Folder: folder, Path: "model", Value: raw(`"opus"`)}
	}
	for want, content := range map[string]any{
		"web":   stored.Many{Changes: []stored.Part{part("web"), {Key: "folder.capacity", Folder: "web", Value: raw(`"3"`)}}},
		"entry": stored.Many{Changes: []stored.Part{part("entry")}},
		"":      stored.Many{Changes: []stored.Part{part("entry"), part("web")}},
	} {
		p := w.byCommand(changes.KindMany, content)
		if got := w.record(p.ID).Folder; got != want {
			t.Errorf("several settings are for %q, want %q", got, want)
		}
	}
	for want, content := range map[string]any{
		"web":   stored.Claude{Target: "shared", Folder: "web", Path: "model", Value: raw(`"opus"`)},
		"entry": stored.Claude{Target: "entry", Path: "model", Value: raw(`"opus"`)},
		"":      stored.Claude{Target: "user", Path: "model", Value: raw(`"opus"`)},
	} {
		p := w.byCommand(changes.KindClaudeSetting, content)
		w.confirmByCode(p)
		w.Settle()
		if got := w.record(p.ID).Folder; got != want {
			t.Errorf("Claude Code's setting is for %q, want %q", got, want)
		}
		// Its revert is for the same one.
		if got := w.record(w.revert(p.ID).ID).Folder; got != want {
			t.Errorf("its revert is for %q, want %q", got, want)
		}
	}
}

// A single setting and several with it are about the same thing, in either order;
// two changes of several without a setting in common both stand.
func TestSettingsReplaceEachOtherOnlyWhereTheyShareOne(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	scope := setArgs{Key: "defaults.messaging.scope", Value: "folder"}
	many := func(keys ...string) stored.Many {
		values := map[string]string{"defaults.messaging.scope": `"folder"`, "usage.interval": `"20m"`, "blacklist.flags": `"[\"--a\"]"`}
		var out stored.Many
		for _, k := range keys {
			out.Changes = append(out.Changes, stored.Part{Key: k, Value: raw(values[k])})
		}
		return out
	}
	one := w.byCommand(changes.KindSetting, scope)
	two := w.byCommand(changes.KindMany, many("defaults.messaging.scope", "usage.interval"))
	three := w.byCommand(changes.KindMany, many("blacklist.flags"))
	if a, b, c := w.state(one.ID), w.state(two.ID), w.state(three.ID); a != "superseded" || b != "pending" || c != "pending" {
		t.Errorf("%s, %s, %s", a, b, c)
	}
	if !strings.HasSuffix(two.Statement, "\nReplaces: "+one.ID) || strings.Contains(three.Statement, "Replaces") {
		t.Errorf("%q\n%q", two.Statement, three.Statement)
	}
	four := w.byCommand(changes.KindSetting, scope)
	if want := "\nReplaces: " + two.ID + ", which also changes usage.interval"; !strings.HasSuffix(four.Statement, want) || w.state(two.ID) != "superseded" || w.state(three.ID) != "pending" {
		t.Errorf("%q, want it to end in %q; %s, %s", four.Statement, want, w.state(two.ID), w.state(three.ID))
	}
	// Two settings of one file of Claude Code's are two things, one is one.
	model := w.byCommand(changes.KindClaudeSetting, stored.Claude{Target: "local", Folder: "web", Path: "model", Value: raw(`"opus"`)})
	style := w.byCommand(changes.KindClaudeSetting, stored.Claude{Target: "local", Folder: "web", Path: "outputStyle", Value: raw(`"concise"`)})
	both := w.byCommand(changes.KindMany, stored.Many{Changes: []stored.Part{{Folder: "web", Path: "model", Value: raw(`"haiku"`)}}})
	if a, b := w.state(model.ID), w.state(style.ID); a != "superseded" || b != "pending" || !strings.Contains(both.Statement, "\nReplaces: "+model.ID) {
		t.Errorf("%s, %s; %q", a, b, both.Statement)
	}
}

// A hand edit that waits is replaced by a newer one of its file alone, and
// replaces nothing else.
func TestAHandEditThatWaitsAndOtherChangesLeaveEachOtherAlone(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	set := w.byCommand(changes.KindSetting, setArgs{Key: "defaults.messaging.scope", Value: "folder"})
	writeFile(t, w.Layout.HostSettings(), "schema = 2\n[defaults]\nmessaging.scope = \"folder\"\n[blacklist]\nflags = [\"--a\"]\n")
	w.Advance(6 * time.Second)
	edit, ok := w.pendingEdit()
	if !ok || strings.Contains(edit.Statement, "Replaces") || w.state(set.ID) != "pending" {
		t.Fatalf("%+v; the setting is %s", edit, w.state(set.ID))
	}
	again := w.byCommand(changes.KindSetting, setArgs{Key: "blacklist.flags", Value: `["--b"]`})
	if w.state(edit.ID) != "pending" || strings.Contains(again.Statement, "Replaces") {
		t.Fatalf("the edit is %s; %q", w.state(edit.ID), again.Statement)
	}
	// One of its settings is changed at a terminal and applied: the rest of the edit
	// still waits.
	w.confirmByCode(set)
	w.Advance(6 * time.Second)
	if rest, ok := w.pendingEdit(); !ok || rest.ID != edit.ID {
		t.Fatalf("of the edit there is %+v", rest)
	}
	writeFile(t, w.Layout.HostSettings(), "schema = 2\n[defaults]\nmessaging.scope = \"folder\"\n[blacklist]\nflags = [\"--c\"]\n")
	w.Advance(6 * time.Second)
	newer, _ := w.pendingEdit()
	if newer.ID == edit.ID || w.state(edit.ID) != "superseded" || w.state(again.ID) != "pending" || !strings.Contains(newer.Statement, "\nReplaces: "+edit.ID) {
		t.Errorf("%s then %s; %s", w.state(edit.ID), newer.Statement, w.state(again.ID))
	}
}

// Items are added and dropped one at a time, and what is applied is what was shown.
func TestAnItemIsAddedToAListAndDroppedFromIt(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "[blacklist]\nflags = [\"--a\"]\n")
	flags := func() string { return strings.Join(keyBlackFl.Get(w.o.c.Settings()), " ") }
	item := func(op, value string) map[string]any { return map[string]any{"key": "blacklist.flags", op: value} }
	p := w.byCommand(changes.KindSetting, item("add", "--b"))
	if st := w.confirmByCode(p); st.State != "applied" || flags() != "--a --b" {
		t.Fatalf("%+v; %s", st, flags())
	}
	if p = w.revert(p.ID); w.state(p.ID) != "applied" || flags() != "--a" {
		t.Errorf("undone: %s", flags())
	}
	w.confirmByCode(w.byCommand(changes.KindSetting, item("drop", "--a")))
	if flags() != "" {
		t.Errorf("dropped: %s", flags())
	}
	for says, content := range map[string]any{
		"does not have --a":                          item("drop", "--a"),
		"usage.interval is no list":                  map[string]any{"key": "usage.interval", "add": "1"},
		"exactly one operation":                      map[string]any{"key": "blacklist.flags"},
		"exactly one operation for blacklist.flags:": map[string]any{"key": "blacklist.flags", "add": "--x", "remove": true},
	} {
		if r := w.Call(coretest.Terminal(), true, changes.KindSetting, content); r.OK || r.Error.Exit != api.ExitUsage || !strings.Contains(r.Error.Message, says) {
			t.Errorf("%v: %+v", content, r.Error)
		}
	}
	// The list became another one before the yes: the item goes into that.
	add := w.byCommand(changes.KindSetting, item("add", "--x"))
	if _, err := w.o.c.SettingsFiles().Edit(settings.HostFile, func(b []byte) ([]byte, error) {
		return settings.SetText(b, settings.HostFile, "", "blacklist.flags", `["--y"]`)
	}); err != nil {
		t.Fatal(err)
	}
	if st := w.confirmByCode(add); st.State != "applied" || st.Outcome != "blacklist.flags is [--y, --x]." || flags() != "--y --x" {
		t.Errorf("%+v; %s", st, flags())
	}
	w.confirmByCode(w.byCommand(changes.KindSetting, item("drop", "--x")))
	// Among several an item is stored as an item too.
	many := w.byCommand(changes.KindMany, stored.Many{Changes: []stored.Part{{Key: "blacklist.flags", Add: decl.Items{raw(`"--z"`)}},
		{Folder: "web", Path: "permissions.deny", Add: decl.Items{raw(`"WebFetch"`)}}}})
	want := `{"changes":[{"key":"blacklist.flags","add":"--z"},{"target":"local","folder":"web","key_path":"permissions.deny","add":"WebFetch"}]}`
	if got := w.stored(many.ID).Content; got != want {
		t.Errorf("stored\n%s\nwant\n%s", got, want)
	}
	if st := w.carriedOut(many); st.State != "applied" || flags() != "--y --z" || !strings.Contains(readFile(t, w.local()), `"WebFetch"`) {
		t.Errorf("%+v; %s; %s", st, flags(), readFile(t, w.local()))
	}
}

// Several items are one change, of nestbox's lists and of Claude Code's, whether they
// are asked for by a command, a session or among several settings.
func TestSeveralItemsAreOneChange(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "[blacklist]\nflags = [\"--a\"]\n")
	flags := func() string { return strings.Join(keyBlackFl.Get(w.o.c.Settings()), " ") }
	const rules = `["Bash(ls:*)","Bash(cat:*)","Bash(git status:*)"]`
	p := w.proposed(w.propose(w.entry(), changes.KindClaudeSetting, raw(`{"target":"shared","folder":"web","key_path":"permissions.allow","add":`+rules+`}`)))
	shared := strings.Replace(w.local(), ".local", "", 1)
	if want := "Allow 3 commands without asking in the folder web: ls, cat, git status.\n\nFile: " + shared + " (new; shared, may be in its repository)\n" +
		"Add to permissions.allow: Bash(ls:*), Bash(cat:*), Bash(git status:*)\nApplies at once, also in running sessions."; p.Statement != want {
		t.Errorf("the text is\n%s\nwant\n%s", p.Statement, want)
	}
	w.confirmInEntry(p)
	w.Settle()
	holds := func() string {
		var doc struct{ Permissions struct{ Allow []string } }
		_ = json.Unmarshal([]byte(readFile(t, shared)), &doc)
		return strings.Join(doc.Permissions.Allow, " ")
	}
	if holds() != "Bash(ls:*) Bash(cat:*) Bash(git status:*)" {
		t.Fatalf("the file holds %s", readFile(t, shared))
	}
	// What is there already is left out and said.
	p = w.byCommand(changes.KindClaudeSetting, raw(`{"target":"shared","folder":"web","key_path":"permissions.allow","add":["Bash(cat:*)","Bash(rm:*)"]}`))
	if !strings.HasPrefix(p.Statement, "Allow 1 command without asking in the folder web: rm.\n") || !strings.Contains(p.Statement, "\nAdd to permissions.allow: Bash(rm:*)\nThere already, left out: Bash(cat:*)\n") {
		t.Errorf("%s", p.Statement)
	}
	w.confirmByCode(p)
	w.Settle()
	w.confirmByCode(w.byCommand(changes.KindClaudeSetting, raw(`{"target":"shared","folder":"web","key_path":"permissions.allow","drop":["Bash(ls:*)","Bash(rm:*)","Read"]}`)))
	w.Settle()
	if holds() != "Bash(cat:*) Bash(git status:*)" {
		t.Errorf("the file holds %s", readFile(t, shared))
	}

	p = w.proposed(w.propose(w.entry(), changes.KindSetting, raw(`{"key":"blacklist.flags","add":["--b","--a","--c"]}`)))
	if want := "Add 2 items to blacklist.flags: --b, --c.\n\nAdd to blacklist.flags: --b, --c\nThere already, left out: --a\nApplies now."; p.Statement != want {
		t.Errorf("the text is\n%s\nwant\n%s", p.Statement, want)
	}
	if w.confirmInEntry(p); flags() != "--a --b --c" {
		t.Errorf("in force: %s", flags())
	}
	if p = w.byCommand(changes.KindSetting, raw(`{"key":"blacklist.flags","drop":["--a","--c"]}`)); p.Statement != "Drop --a, --c from blacklist.flags now?" {
		t.Errorf("%s", p.Statement)
	}
	if w.confirmByCode(p); flags() != "--b" {
		t.Errorf("in force: %s", flags())
	}

	p = w.byCommand(changes.KindMany, raw(`{"changes":[{"key":"blacklist.flags","add":["--x","--y","--b"]},{"target":"shared","folder":"web","key_path":"permissions.deny","add":["WebFetch","Read"]}]}`))
	for _, want := range []string{"Change 2 settings: blacklist.flags add --x, --y, permissions.deny of web adds 2 tool uses (WebFetch, Read).\n\n", "\nblacklist.flags: add --x, --y, now\n",
		"\npermissions.deny of web: add WebFetch, Read, now\n", "\nLeft out, as nothing changes: --b in blacklist.flags"} {
		if !strings.Contains(p.Statement, want) {
			t.Errorf("no %q in\n%s", want, p.Statement)
		}
	}
	if st := w.carriedOut(p); st.State != "applied" || flags() != "--b --x --y" || !strings.Contains(readFile(t, shared), "WebFetch") || !strings.Contains(readFile(t, shared), `"Read"`) {
		t.Errorf("%+v; %s; %s", st, flags(), readFile(t, shared))
	}
}

// An item that is a list itself is refused with the way to give several, and so is
// a change that every item would leave as it is.
func TestAnItemThatIsAListIsRefusedWithTheWayToDoIt(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "[blacklist]\nflags = [\"--a\"]\n")
	for content, says := range map[string]string{
		`{"target":"user","key_path":"permissions.allow","add":[["Read","Edit"]]}`:       `permissions.allow takes items, and ["Read","Edit"] is a list itself; give its items one beside the other`,
		`{"target":"user","key_path":"permissions.allow","drop":["Read",["Edit"]]}`:      `["Edit"] is a list itself`,
		`{"target":"user","key_path":"permissions.allow","add":[]}`:                      "Give exactly one operation",
		`{"target":"user","key_path":"permissions.allow","drop":["Read"]}`:               "permissions.allow does not have Read",
		`{"key":"blacklist.flags","add":[["--b"]]}`:                                      `["--b"] is a list itself`,
		`{"key":"blacklist.flags","add":["--a"]}`:                                        "blacklist.flags has --a already",
		`{"changes":[{"key":"blacklist.flags","add":[["--b"]]}]}`:                        `["--b"] is a list itself`,
		`{"changes":[{"folder":"web","key_path":"permissions.allow","add":[["Read"]]}]}`: `["Read"] is a list itself`,
	} {
		kind := changes.KindClaudeSetting
		if strings.HasPrefix(content, `{"key"`) {
			kind = changes.KindSetting
		} else if strings.HasPrefix(content, `{"changes"`) {
			kind = changes.KindMany
		}
		if r := w.Call(coretest.Terminal(), true, kind, raw(content)); r.OK || r.Error.Exit != api.ExitUsage || !strings.Contains(r.Error.Message, says) {
			t.Errorf("%s: %+v", content, r.Error)
		}
	}
}

// Several settings can be of any of Claude Code's files, and are put back there.
func TestSeveralSettingsReachTheUserSettingsAndTheSharedFile(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	writeFile(t, w.Layout.UserSettings(), `{"model": "sonnet"}`)
	p := w.byCommand(changes.KindMany, stored.Many{Changes: []stored.Part{{Target: "user", Path: "model", Remove: true},
		{Target: "shared", Folder: "web", Path: "model", Value: raw(`"opus"`)}, {Target: "entry", Path: "model", Value: raw(`"haiku"`)}}})
	if st := w.carriedOut(p); st.State != "applied" {
		t.Fatalf("%+v", st)
	}
	shared := strings.Replace(w.local(), ".local", "", 1)
	if user := readFile(t, w.Layout.UserSettings()); strings.Contains(user, "model") || !strings.Contains(readFile(t, shared), "opus") ||
		!strings.Contains(readFile(t, w.Layout.EntryProjectSettings()), "haiku") {
		t.Fatalf("user %s, shared %s", user, readFile(t, shared))
	}
	back := w.revert(p.ID)
	w.Settle()
	if s := w.state(back.ID); s != "applied" {
		t.Fatalf("the revert is %s", s)
	}
	if user := readFile(t, w.Layout.UserSettings()); !strings.Contains(user, "sonnet") || strings.Contains(readFile(t, shared), "opus") ||
		strings.Contains(readFile(t, w.Layout.EntryProjectSettings()), "haiku") {
		t.Errorf("undone: user %s, shared %s", user, readFile(t, shared))
	}
}

// A hand edit that needs no yes waits for its turn behind a change of its file that
// cannot be written, once and not once at every look.
func TestAHandEditBehindAStalledChangeIsTakenUpOnce(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	folder := filepath.Dir(w.local())
	if err := os.MkdirAll(folder, 0o500); err != nil {
		t.Fatal(err)
	}
	if f, err := os.CreateTemp(folder, "x"); err == nil {
		f.Close()
		t.Skip("this user writes into a folder that is read-only")
	}
	stalled := w.byCommand(changes.KindMany, stored.Many{Changes: []stored.Part{{Key: "update.claude", Value: raw(`"off"`)},
		{Folder: "web", Path: "model", Value: raw(`"opus"`)}}})
	if st := w.carriedOut(stalled); st.State != "applying" {
		t.Fatalf("%+v", st)
	}
	writeFile(t, w.Layout.HostSettings(), "schema = 2\n[usage]\ninterval = \"25m\"\n")
	set := w.byCommand(changes.KindSetting, setArgs{Key: "limits.log_retention", Value: "100h"})
	for range 5 {
		w.Advance(6 * time.Second)
	}
	var edits []confirm.Record
	recs, _ := w.o.c.Changes().Records()
	for _, r := range recs {
		if r.Kind == changes.KindDirectEdit {
			edits = append(edits, r)
		}
	}
	if len(edits) != 1 || edits[0].State != confirm.Applying || w.state(set.ID) != "applying" || keyInterval.Get(w.o.c.Settings()) != 10*time.Minute {
		t.Fatalf("%d edits: %+v; the setting is %s", len(edits), edits, w.state(set.ID))
	}
	// Both say which change they wait for, the edit too, which no command made.
	if rec := w.record(edits[0].ID); rec.WaitsFor != stalled.ID || !strings.HasPrefix(rec.Reason, "waits for "+stalled.ID+", which failed to apply 2 times and is tried again") {
		t.Errorf("the edit: %+v", rec)
	}
	if rec := w.record(set.ID); rec.WaitsFor != stalled.ID || rec.Reason != w.record(edits[0].ID).Reason || !strings.HasPrefix(set.Outcome, set.ID+" waits for "+stalled.ID+", ") {
		t.Errorf("the setting: %+v; it was answered %q", rec, set.Outcome)
	}
	w.Call(coretest.Terminal(), true, coredecl.OpReject, change.IDArgs{ID: stalled.ID}) // not stalled yet: nothing
	if err := os.Chmod(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	w.Advance(time.Hour)
	w.Settle()
	if a, b, c := w.state(stalled.ID), w.state(edits[0].ID), w.state(set.ID); a != "applied" || b != "applied" || c != "applied" {
		t.Errorf("%s, %s, %s", a, b, c)
	}
	all := w.o.c.Settings()
	if keyInterval.Get(all) != 25*time.Minute || keyUpdate.Get(all) != "off" || keyRetention.Get(all) != 100*time.Hour {
		t.Errorf("in force: %s", readFile(t, w.Layout.HostSettings()))
	}
}

// A file that is edited again while no warden runs: the next one replaces the edit
// that waits, so that answering that one cannot take the newer away.
func TestAHandEditMadeWhileNoWardenRunsReplacesTheOneThatWaits(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	writeFile(t, w.Layout.HostSettings(), "schema = 2\n[blacklist]\nflags = [\"--a\"]\n")
	w.Advance(6 * time.Second)
	old, _ := w.pendingEdit()
	writeFile(t, w.Layout.HostSettings(), "schema = 2\n[blacklist]\nflags = [\"--b\"]\n")
	w.Restart()
	newer, ok := w.pendingEdit()
	if !ok || newer.ID == old.ID || w.state(old.ID) != "superseded" || !strings.Contains(newer.Statement, "\nReplaces: "+old.ID) {
		t.Errorf("the older is %s, the newer %+v", w.state(old.ID), newer)
	}
	// One that needs no yes is in force after the start.
	writeFile(t, w.Layout.HostSettings(), "schema = 2\n[usage]\ninterval = \"25m\"\n")
	w.Restart()
	if got := keyInterval.Get(w.o.c.Settings()); got != 25*time.Minute {
		t.Errorf("in force: %s", got)
	}
}

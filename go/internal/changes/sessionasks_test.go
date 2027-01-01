package changes_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nestbox/internal/changes"
	"nestbox/internal/changes/stored"
	"nestbox/internal/core/change"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/coretest"
)

// undoInEntry proposes in the entry that a change be undone.
func (w *world) undoInEntry(id string) change.Proposed {
	w.T.Helper()
	return w.proposed(w.propose(w.entry(), change.KindRevert, change.RevertContent{ID: id}))
}

// Every setting that a session asks for waits for a yes, whether it asks for one at a
// terminal or not, alone, among several and as a revert, and says the old and the new
// value. The same at a terminal goes by the setting.
func TestEverySettingASessionAsksForWaitsForAYes(t *testing.T) {
	t.Parallel()
	const interval, scope = "usage.interval", "defaults.messaging.scope"
	for _, c := range []struct {
		name, kind string
		content    string
		atOnce     bool // at a terminal
		says       string
		holds      string // what host.toml holds once it is applied
	}{
		{"applied at once", changes.KindSetting, `{"key":"usage.interval","value":"20m"}`, true, "Set usage.interval to 20m now (currently 10m)?", `interval = "20m"`},
		{"asked about", changes.KindSetting, `{"key":"defaults.messaging.scope","value":"folder"}`, false, "Set defaults.messaging.scope to folder now for every folder without its own value (currently host)?", `scope = "folder"`},
		{"one item", changes.KindSetting, `{"key":"blacklist.flags","add":["--a"]}`, false, "Add --a to blacklist.flags now?", `"--a"`},
		{"several, none asked about", changes.KindMany, `{"changes":[{"key":"usage.interval","value":"20m"},{"key":"update.claude","value":"off"}]}`, true,
			"Change 2 settings: usage.interval to 20m, update.claude to off.\n\nusage.interval: from 10m to 20m, now\nupdate.claude: from auto to off, now", `interval = "20m"`},
		{"several, one asked about", changes.KindMany, `{"changes":[{"key":"usage.interval","value":"20m"},{"key":"defaults.messaging.scope","value":"folder"}]}`, false,
			"Change 2 settings: usage.interval to 20m, defaults.messaging.scope to folder for every folder without its own value.\n\nusage.interval: from 10m to 20m, now\ndefaults.messaging.scope: from host to folder, now", `interval = "20m"`},
		{"one as several", changes.KindMany, `{"changes":[{"key":"usage.interval","value":"20m"}]}`, true, "Change 1 setting: usage.interval to 20m.\n\nusage.interval: from 10m to 20m, now", `interval = "20m"`},
	} {
		w := newWorld(t, "")
		before := readFile(t, w.Layout.HostSettings())
		p := w.proposed(w.propose(w.entry(), c.kind, raw(c.content)))
		w.Advance(6 * time.Second)
		if p.State != "pending" || p.Statement != c.says || readFile(t, w.Layout.HostSettings()) != before {
			t.Errorf("%s: %s\n%s", c.name, p.State, p.Statement)
		}
		if st := w.confirmInEntry(p); st.State != "applied" || !strings.Contains(readFile(t, w.Layout.HostSettings()), c.holds) {
			t.Errorf("%s: %+v", c.name, st)
		}
		held := readFile(t, w.Layout.HostSettings())
		back := w.undoInEntry(p.ID)
		if back.State != "pending" || back.Kind != c.kind || back.RevertOf != p.ID || readFile(t, w.Layout.HostSettings()) != held {
			t.Errorf("%s, undone: %+v", c.name, back)
		}
		if st := w.confirmInEntry(back); st.State != "applied" || strings.Contains(readFile(t, w.Layout.HostSettings()), c.holds) {
			t.Errorf("%s, undone: %+v\n%s", c.name, st, readFile(t, w.Layout.HostSettings()))
		}
		if at := w.proposed(w.Call(coretest.Terminal(), true, c.kind, raw(c.content))); at.AppliedAtOnce != c.atOnce {
			t.Errorf("%s, at a terminal: %+v", c.name, at)
		}
	}
}

// A hand edit of what needs no yes is taken up at once, and its undoing asked for in
// the entry waits.
func TestAHandEditTakenUpAtOnceIsUndoneInTheEntryWithAYes(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	writeFile(t, w.Layout.HostSettings(), "schema = 2\n\n[usage]\ninterval = \"20m\"\n")
	w.Advance(6 * time.Second)
	var l change.ListReply
	w.Decode(w.Call(coretest.Other(), false, coredecl.OpList, map[string]bool{"all": true}), &l)
	if len(l.Changes) != 1 || l.Changes[0].State != "applied" {
		t.Fatalf("%+v", l.Changes)
	}
	back := w.undoInEntry(l.Changes[0].ID)
	if back.State != "pending" || !strings.Contains(readFile(t, w.Layout.HostSettings()), "20m") {
		t.Fatalf("%+v", back)
	}
	if st := w.confirmInEntry(back); st.State != "applied" || strings.Contains(readFile(t, w.Layout.HostSettings()), "20m") {
		t.Errorf("%+v", st)
	}
	if r := w.propose(w.entry(), changes.KindDirectEdit, raw(`{"file":"host.toml","content":""}`)); r.OK {
		t.Errorf("a session proposes a hand edit: %s", r.Data)
	}
}

// While a settings file does not read, a change of it is refused at once with the file,
// the line and the reason, whoever asks; changes of other files go on. One that waits
// goes on waiting until the file is put right.
func TestAChangeOfAFileThatDoesNotReadIsRefusedAtOnce(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "schema = 2\n")
	waits := w.proposed(w.propose(w.entry(), changes.KindSetting, setArgs{Key: "defaults.messaging.scope", Value: "folder"}))
	past := w.proposed(w.Call(coretest.Terminal(), true, changes.KindSetting, setArgs{Key: "update.claude", Value: "off"}))
	good := readFile(t, w.Layout.HostSettings())
	bad := good + "\n[usage]\ninterval = \"20m\n"
	line := strings.Count(bad, "\n")
	writeFile(t, w.Layout.HostSettings(), bad)
	refused := func(what, code, text string) {
		t.Helper()
		for _, part := range []string{"Nothing was changed: ", "host.toml cannot be read (", "line " + string(rune('0'+line)), "Put the file right, then ask again."} {
			if code != "config_invalid" || !strings.Contains(text, part) {
				t.Errorf("%s: %s: %s\nwithout %s", what, code, text, part)
			}
		}
	}
	for what, c := range map[string][2]string{
		"a setting":     {changes.KindSetting, `{"key":"usage.interval","value":"30m"}`},
		"an item":       {changes.KindSetting, `{"key":"blacklist.flags","add":["--a"]}`},
		"among several": {changes.KindMany, `{"changes":[{"key":"usage.interval","value":"30m"},{"folder":"web","key_path":"model","value":"opus"}]}`},
		"a revert":      {change.KindRevert, `{"id":"` + past.ID + `"}`},
	} {
		if r := w.propose(w.entry(), c[0], raw(c[1])); r.OK {
			t.Errorf("%s in the entry: %s", what, r.Data)
		} else {
			refused(what+" in the entry", r.Error.Code, r.Error.Message)
		}
		if r := w.Call(coretest.Terminal(), true, c[0], raw(c[1])); r.OK {
			t.Errorf("%s at a terminal: %s", what, r.Data)
		} else {
			refused(what+" at a terminal", r.Error.Code, r.Error.Message)
		}
	}
	for what, op := range map[string]string{"shown at a terminal": coredecl.OpDisplay, "confirmed there": coredecl.OpConfirm} {
		if r := w.Call(coretest.Terminal(), true, op, change.IDArgs{ID: waits.ID}); r.OK {
			t.Errorf("%s: %s", what, r.Data)
		} else {
			refused(what, r.Error.Code, r.Error.Message)
		}
	}
	if r := w.Confirm("cse_e", waits.ID); r.OK {
		t.Errorf("confirmed in the entry: %s", r.Data)
	} else {
		refused("confirmed in the entry", r.Error.Code, r.Error.Message)
	}
	if st := w.state(waits.ID); st != "pending" || readFile(t, w.Layout.HostSettings()) != bad {
		t.Errorf("the change that waited is %s", st)
	}
	other := w.proposed(w.Call(coretest.Terminal(), true, changes.KindSetting, setArgs{Key: "folder.capacity", Value: "4", Folder: "web"}))
	if st := w.confirmByCode(other); st.State != "applied" {
		t.Errorf("a change of another file: %+v", st)
	}
	writeFile(t, w.Layout.HostSettings(), good)
	w.Advance(6 * time.Second)
	if st := w.confirmInEntry(waits); st.State != "applied" || !strings.Contains(readFile(t, w.Layout.HostSettings()), `scope = "folder"`) {
		t.Errorf("once it is put right: %+v", st)
	}
}

// Several settings asked for in the entry hold what each place held then: a value that
// somebody changed before the yes refuses the whole, naming it. An item goes into its
// list as it is.
func TestSeveralSettingsOfASessionAreHeldAgainstWhatWasThereWhenItAsked(t *testing.T) {
	t.Parallel()
	const asked = `{"changes":[{"key":"usage.interval","value":"20m"},{"folder":"web","key_path":"model","value":"opus"},{"folder":"web","key_path":"permissions.allow","add":["Edit"]}]}`
	for what, c := range map[string]struct {
		meanwhile func(w *world)
		says      string // "" where it is applied
	}{
		"nothing": {func(*world) {}, ""},
		"nestbox's own": {func(w *world) {
			w.proposed(w.Call(coretest.Terminal(), true, changes.KindSetting, setArgs{Key: "usage.interval", Value: "45m"}))
		}, "usage.interval was changed meanwhile and is 45m now; nothing was changed."},
		"Claude Code's": {func(w *world) { writeFile(w.T.(*testing.T), localOf(w.web), `{"model":"haiku"}`) },
			"model of web was changed meanwhile and is haiku now; nothing was changed."},
		"the list of the item": {func(w *world) { writeFile(w.T.(*testing.T), localOf(w.web), `{"permissions":{"allow":["Read"]}}`) }, ""},
	} {
		w := newWorld(t, "")
		p := w.proposed(w.propose(w.entry(), changes.KindMany, raw(asked)))
		c.meanwhile(w)
		host, local := readFile(t, w.Layout.HostSettings()), readFile(t, localOf(w.web))
		w.confirmInEntry(p)
		w.Settle()
		st := w.stored(p.ID)
		if c.says != "" {
			if st.State != "failed" || st.Reason != c.says || readFile(t, w.Layout.HostSettings()) != host || readFile(t, localOf(w.web)) != local {
				t.Errorf("%s: %s: %s\n%s\n%s", what, st.State, st.Reason, readFile(t, w.Layout.HostSettings()), readFile(t, localOf(w.web)))
			}
			continue
		}
		if st.State != "applied" || !strings.Contains(readFile(t, w.Layout.HostSettings()), `"20m"`) || !strings.Contains(readFile(t, localOf(w.web)), "Edit") {
			t.Errorf("%s: %s: %s", what, st.State, st.Reason)
		}
	}
	// So is the undoing of several, in either sort of file.
	w := newWorld(t, "")
	p := w.proposed(w.propose(w.entry(), changes.KindMany, raw(`{"changes":[{"folder":"web","key_path":"model","value":"opus"}]}`)))
	w.confirmInEntry(p)
	w.Settle()
	back := w.undoInEntry(p.ID)
	writeFile(t, localOf(w.web), `{"model":"haiku"}`)
	w.confirmInEntry(back)
	w.Settle()
	if st := w.stored(back.ID); st.State != "failed" || !strings.Contains(st.Reason, "model of web was changed meanwhile and is haiku now") || !strings.Contains(readFile(t, localOf(w.web)), "haiku") {
		t.Errorf("the undoing: %s: %s", st.State, st.Reason)
	}
}

// The undoing of a setting that was changed since says so with both values, and one
// whose value is as before already is refused.
func TestUndoingASettingSaysWhatBecameOfItSince(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "[usage]\ninterval = \"15m\"\n")
	set := func(v string) change.Proposed {
		return w.proposed(w.Call(coretest.Terminal(), true, changes.KindSetting, setArgs{Key: "usage.interval", Value: v}))
	}
	first := set("20m")
	set("45m")
	back := w.undoInEntry(first.ID)
	if want := "Set usage.interval to 15m, though it was changed since, undoing " + first.ID + ".\n\nValue now: 45m\nChanged since: " + first.ID + " set it to 20m\nApplies now."; back.Statement != want {
		t.Errorf("%s\nwant\n%s", back.Statement, want)
	}
	w.Tool("entry", "cse_e", coredecl.ToolReject, change.IDArgs{ID: back.ID})
	set("15m")
	r := w.propose(w.entry(), change.KindRevert, change.RevertContent{ID: first.ID})
	if r.OK || !strings.Contains(r.Error.Message, "usage.interval is 15m already, as before "+first.ID+"; there is nothing to undo.") {
		t.Errorf("as before already: %+v", r)
	}
	late := set("30m")
	if back := w.undoInEntry(late.ID); back.Statement != "Set usage.interval to 15m now (currently 30m), undoing "+late.ID+"?" {
		t.Errorf("not changed since: %s", back.Statement)
	}
}

// A Claude Code setting asked for in the entry is undone there too, and the file of a
// change is refused where it does not read.
func TestAClaudeCodeSettingIsUndoneInTheEntry(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	p := w.proposed(w.propose(w.entry(), changes.KindClaudeSetting, stored.Claude{Folder: "web", Path: "model", Value: raw(`"opus"`)}))
	w.confirmInEntry(p)
	w.Settle()
	back := w.undoInEntry(p.ID)
	if back.State != "pending" || !strings.HasPrefix(back.Statement, "Remove model again in the folder web, undoing "+p.ID+".\n") {
		t.Fatalf("%+v", back)
	}
	w.confirmInEntry(back)
	w.Settle()
	if got := readFile(t, localOf(w.web)); strings.Contains(got, "opus") {
		t.Errorf("not undone: %s", got)
	}
	writeFile(t, filepath.Join(w.web, ".claude", "settings.local.json"), `{"model": `)
	r := w.propose(w.entry(), changes.KindClaudeSetting, stored.Claude{Folder: "web", Path: "model", Value: raw(`"opus"`)})
	if r.OK || r.Error.Code != "settings_file_invalid" || !strings.Contains(r.Error.Message, "settings.local.json") {
		t.Errorf("%+v", r)
	}
}

// A value that somebody else put into a group meanwhile is not told: it may be a secret.
func TestAGroupChangedMeanwhileIsNotShown(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	p := w.proposed(w.propose(w.entry(), changes.KindMany, raw(`{"changes":[{"folder":"web","key_path":"env","value":{"A":"x"}}]}`)))
	writeFile(t, localOf(w.web), `{"env":{"TOKEN":"sk-secret"}}`)
	w.confirmInEntry(p)
	w.Settle()
	if st := w.stored(p.ID); st.State != "failed" || st.Reason != "env of web was changed meanwhile; nothing was changed." {
		t.Errorf("%s: %s", st.State, st.Reason)
	}
}

// Undoing the removal of a folder's own value does not say that it was changed since
// when only the host default was.
func TestAnInheritedValueIsNotTakenForAChangeSince(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "[defaults.messaging]\nscope = \"folder\"\n")
	do := func(content string) change.Proposed {
		return w.carried(w.proposed(w.propose(w.entry(), changes.KindSetting, raw(content))))
	}
	const own = `{"key":"folder.messaging.scope","folder":"web",`
	do(own + `"value":"host"}`)
	out := do(own + `"remove":true}`)
	do(`{"key":"defaults.messaging.scope","value":"host"}`)
	do(`{"key":"defaults.messaging.scope","value":"folder"}`)
	do(`{"key":"defaults.messaging.scope","remove":true}`)
	if r := w.propose(w.entry(), change.KindRevert, change.RevertContent{ID: out.ID}); !r.OK || strings.Contains(string(r.Data), "since") {
		t.Errorf("%+v", r)
	}
	do(own + `"value":"folder"}`)
	if back := w.undoInEntry(out.ID); !strings.Contains(back.Statement, "\nChanged since: "+out.ID+" took it out\n") {
		t.Errorf("%s", back.Statement)
	}
}

// Several settings that are as before already, or none at all, are refused in words of
// their own; rejecting a hand edit that waits says what becomes of the file.
func TestARefusalOfSeveralSettingsSaysWhy(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	p := w.carried(w.proposed(w.propose(w.entry(), changes.KindMany, raw(`{"changes":[{"folder":"web","key_path":"model","value":"opus"}]}`))))
	writeFile(t, localOf(w.web), `{}`)
	refused := func(kind string, content any, want string) {
		t.Helper()
		if r := w.propose(w.entry(), kind, content); r.OK || !strings.Contains(r.Error.Message, want) {
			t.Errorf("%+v, want %s", r, want)
		}
	}
	refused(change.KindRevert, change.RevertContent{ID: p.ID}, "Everything that "+p.ID+" changed is as it was before already; there is nothing to undo.")
	refused(changes.KindMany, raw(`{"changes":[]}`), "needs them in changes")
	writeFile(t, w.Layout.FolderSettings(), w.folder+"capacity = 3\n")
	w.Advance(6 * time.Second)
	var l change.ListReply
	w.Decode(w.Call(coretest.Other(), false, coredecl.OpList, nil), &l)
	refused(change.KindRevert, change.RevertContent{ID: l.Changes[0].ID}, "ends it. That puts the file back as it was confirmed.")
}

// One setting alone is held against the value that its question named, too.
func TestASettingOfASessionIsHeldAgainstTheValueItsQuestionNamed(t *testing.T) {
	t.Parallel()
	for what, c := range map[string]struct {
		kind, asked, says string
		meanwhile         func(w *world)
	}{
		"nestbox's own": {changes.KindSetting, `{"key":"usage.interval","value":"20m"}`, "usage.interval was changed meanwhile and is 45m now; nothing was changed.", func(w *world) {
			w.proposed(w.Call(coretest.Terminal(), true, changes.KindSetting, setArgs{Key: "usage.interval", Value: "45m"}))
		}},
		"Claude Code's": {changes.KindClaudeSetting, `{"folder":"web","key_path":"model","value":"opus"}`, "model of web was changed meanwhile and is haiku now; nothing was changed.",
			func(w *world) { writeFile(w.T.(*testing.T), localOf(w.web), `{"model":"haiku"}`) }},
	} {
		w := newWorld(t, "")
		same := w.proposed(w.propose(w.entry(), c.kind, raw(c.asked)))
		c.meanwhile(w)
		host, local := readFile(t, w.Layout.HostSettings()), readFile(t, localOf(w.web))
		w.confirmInEntry(same)
		w.Settle()
		if st := w.stored(same.ID); st.State != "failed" || st.Reason != c.says || readFile(t, w.Layout.HostSettings()) != host || readFile(t, localOf(w.web)) != local {
			t.Errorf("%s: %s: %s", what, st.State, st.Reason)
		}
		again := w.proposed(w.propose(w.entry(), c.kind, raw(c.asked)))
		w.confirmInEntry(again)
		w.Settle()
		if st := w.stored(again.ID); st.State != "applied" {
			t.Errorf("%s, asked anew: %s: %s", what, st.State, st.Reason)
		}
	}
}

// A setting that asks nothing at a terminal named no value: two that wait behind a
// change that cannot be written are both applied, and the last one counts.
func TestTwoSettingsOfATerminalBehindAStalledChangeAreBothApplied(t *testing.T) {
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
	w.carriedOut(stalled)
	first := w.byCommand(changes.KindSetting, setArgs{Key: "usage.interval", Value: "20m"})
	last := w.byCommand(changes.KindSetting, setArgs{Key: "usage.interval", Value: "45m"})
	if a, b := w.state(first.ID), w.state(last.ID); a != "applying" || b != "applying" {
		t.Fatalf("%s, %s", a, b)
	}
	if err := os.Chmod(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	w.Advance(time.Hour)
	w.Settle()
	if a, b, now := w.state(first.ID), w.state(last.ID), keyInterval.Get(w.o.c.Settings()); a != "applied" || b != "applied" || now != 45*time.Minute {
		t.Errorf("%s, %s; the setting is %s", a, b, now)
	}
}

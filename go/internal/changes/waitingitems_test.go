package changes_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nestbox/internal/changes"
	"nestbox/internal/core/change"
	"nestbox/internal/core/confirm"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/coretest"
	"nestbox/internal/settings"
	"nestbox/internal/store"
)

// lists are the two sorts of list: one of Claude Code's and one of nestbox's.
type list struct {
	kind  string
	place string // the fields that name it
	key   string
	holds func(w *world) string
}

var lists = map[string]list{
	"Claude Code's": {changes.KindClaudeSetting, `"target":"local","folder":"web","key_path":"permissions.allow"`, "permissions.allow", func(w *world) string {
		var doc struct{ Permissions struct{ Allow []string } }
		b, _ := os.ReadFile(w.local())
		_ = json.Unmarshal(b, &doc)
		return strings.Join(doc.Permissions.Allow, " ")
	}},
	"nestbox's": {changes.KindSetting, `"key":"blacklist.flags"`, "blacklist.flags", func(w *world) string {
		return strings.Join(keyBlackFl.Get(w.o.c.Settings()), " ")
	}},
}

func (w *world) reject(id string) change.StateReply {
	w.T.Helper()
	var st change.StateReply
	w.Decode(w.Call(coretest.Terminal(), true, coredecl.OpReject, change.IDArgs{ID: id}), &st)
	w.Settle()
	return st
}

// Two items of one list wait side by side, asked for by a session and at a terminal:
// each is applied to the list as it is then, in either order, and one that is
// rejected takes nothing from the other.
func TestTwoWaitingItemsOfAListBothStand(t *testing.T) {
	t.Parallel()
	for name, l := range lists {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, "")
			ask := func(session bool, op string) change.Proposed {
				content := raw("{" + l.place + "," + op + "}")
				if session {
					return w.proposed(w.propose(w.entry(), l.kind, content))
				}
				return w.byCommand(l.kind, content)
			}
			yes := func(p change.Proposed, session bool, want string) {
				t.Helper()
				if session {
					w.confirmInEntry(p)
				} else {
					w.confirmByCode(p)
				}
				w.Settle()
				if got := l.holds(w); w.state(p.ID) != "applied" || got != want {
					t.Fatalf("%s: %s; the list is %q, want %q", p.Statement, w.state(p.ID), got, want)
				}
			}
			a, b, c := ask(true, `"add":"--a"`), ask(false, `"add":"--b"`), ask(true, `"add":["--c","--d"]`)
			for _, p := range []change.Proposed{a, b, c} {
				if w.state(p.ID) != "pending" || strings.Contains(p.Statement, "Replaces") {
					t.Fatalf("%s: %s", w.state(p.ID), p.Statement)
				}
			}
			yes(b, false, "--b")
			w.reject(c.ID)
			yes(a, true, "--b --a")
			if !strings.Contains(w.record(a.ID).What, "add ") || w.state(c.ID) != "rejected" {
				t.Errorf("%+v; %s", w.record(a.ID), w.state(c.ID))
			}
			// One is dropped and another added, the drop asked for first.
			drop, add := ask(false, `"drop":"--b"`), ask(true, `"add":"--e"`)
			yes(add, false, "--b --a --e")
			yes(drop, true, "--a --e")
			// The same item in another change takes the place of the older one, and so
			// does the whole list, which any item of it then replaces.
			first := ask(true, `"add":["--x","--y"]`)
			same := ask(false, `"add":"--y"`)
			if w.state(first.ID) != "superseded" || !strings.HasSuffix(same.Statement, "\nReplaces: "+first.ID+", which also changes 1 other item of "+l.key+
				map[bool]string{true: " in " + w.local()}[l.kind == changes.KindClaudeSetting]) {
				t.Errorf("%s: %s", w.state(first.ID), same.Statement)
			}
			other := ask(false, `"add":"--z"`)
			value := `"value":["--w"]`
			if l.kind == changes.KindSetting {
				value = `"value":"[\"--w\"]"`
			}
			whole := ask(true, value)
			if w.state(same.ID) != "superseded" || w.state(other.ID) != "superseded" || !strings.Contains(whole.Statement, "\nReplaces: "+same.ID) || !strings.Contains(whole.Statement, "\nReplaces: "+other.ID) {
				t.Errorf("%s, %s: %s", w.state(same.ID), w.state(other.ID), whole.Statement)
			}
			last := ask(false, `"drop":"--a"`)
			if w.state(whole.ID) != "superseded" || !strings.Contains(last.Statement, "\nReplaces: "+whole.ID) {
				t.Errorf("%s: %s", w.state(whole.ID), last.Statement)
			}
			yes(last, false, "--e")
		})
	}
}

// Undoing one of two items leaves the other: each change keeps the list as it found
// it, not as it was when it was asked for.
func TestUndoingAnItemLeavesTheOthersOfItsList(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "[blacklist]\nflags = [\"--a\", \"--b\"]\n")
	flags := func() string { return lists["nestbox's"].holds(w) }
	set := func(op string) change.Proposed {
		return w.byCommand(changes.KindSetting, raw(`{"key":"blacklist.flags",`+op+`}`))
	}
	undo := func(p change.Proposed, want string) {
		t.Helper()
		back := w.revert(p.ID)
		if w.Settle(); flags() != want {
			t.Errorf("%s: the list is %s, want %s", back.Statement, flags(), want)
		}
	}
	x, y := set(`"add":"--x"`), set(`"add":"--y"`)
	w.confirmByCode(x)
	w.confirmByCode(y)
	if r := w.stored(y.ID); r.Old != `["--a", "--b", "--x"]` || r.New != `["--a", "--b", "--x", "--y"]` {
		t.Errorf("kept: %s, %s", r.Old, r.New)
	}
	undo(x, "--a --b --y")
	undo(y, "--a --b")
	// What was dropped comes back to its place, also in a list that became another one since.
	a := set(`"drop":"--a"`)
	w.confirmByCode(a)
	undo(a, "--a --b")
	a = set(`"drop":"--a"`)
	w.confirmByCode(a)
	w.confirmByCode(set(`"add":"--c"`))
	undo(a, "--a --b --c")
	// One of several settings.
	many := w.byCommand(changes.KindMany, raw(`{"changes":[{"key":"blacklist.flags","add":"--m"},{"key":"usage.interval","value":"20m"}]}`))
	w.confirmByCode(many)
	w.confirmByCode(set(`"add":"--n"`))
	undo(many, "--a --b --c --n")
	if got := keyInterval.Get(w.o.c.Settings()); got != 10*time.Minute {
		t.Errorf("the other setting is %s", got)
	}
	// An item that somebody else put there meanwhile: nothing is written, and there is
	// nothing to undo.
	late := set(`"add":"--late"`)
	if _, err := w.o.c.SettingsFiles().Edit(settings.HostFile, func(b []byte) ([]byte, error) {
		return settings.SetText(b, settings.HostFile, "", "blacklist.flags", `["--late"]`)
	}); err != nil {
		t.Fatal(err)
	}
	if st := w.confirmByCode(late); st.State != "applied" || flags() != "--late" {
		t.Errorf("%+v; %s", st, flags())
	}
	if r := w.Call(coretest.Terminal(), true, coredecl.OpRevert, change.IDArgs{ID: late.ID}); r.OK || r.Error.Code != "not_revertible" {
		t.Errorf("%+v", r)
	}
}

// Two settings changes with items in them wait as single ones do, and what a text
// says is left out is not done later either.
func TestItemsAmongSeveralSettingsWaitBesideOthers(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "[blacklist]\nflags = [\"--a\"]\n")
	many := w.byCommand(changes.KindMany, raw(`{"changes":[{"key":"blacklist.flags","add":["--a","--b"]},{"folder":"web","key_path":"permissions.allow","add":"Read"}]}`))
	one := w.byCommand(changes.KindSetting, raw(`{"key":"blacklist.flags","drop":"--a"}`))
	rule := w.byCommand(changes.KindClaudeSetting, raw(`{"folder":"web","key_path":"permissions.allow","add":"Edit"}`))
	if a, b, c := w.state(many.ID), w.state(one.ID), w.state(rule.ID); a != "pending" || b != "pending" || c != "pending" {
		t.Fatalf("%s, %s, %s", a, b, c)
	}
	w.confirmByCode(one)
	w.confirmByCode(rule)
	w.Settle()
	if st := w.carriedOut(many); st.State != "applied" || lists["nestbox's"].holds(w) != "--b" || lists["Claude Code's"].holds(w) != "Edit Read" {
		t.Errorf("%+v; %s; %s", st, lists["nestbox's"].holds(w), lists["Claude Code's"].holds(w))
	}
	// A part that would do nothing is no part of the change.
	p := w.byCommand(changes.KindMany, raw(`{"changes":[{"key":"blacklist.flags","add":"--b"},{"folder":"web","key_path":"permissions.allow","drop":["Write"]},{"key":"usage.interval","value":"20m"}]}`))
	if got := w.stored(p.ID); got.Content != `{"changes":[{"key":"usage.interval","value":"20m","old":""}]}` || len(got.Targets) != 1 ||
		!strings.Contains(p.Statement, "\nLeft out, as nothing changes: --b in blacklist.flags") || !strings.Contains(p.Statement, "Write in permissions.allow of web") {
		t.Errorf("%s; %v\n%s", got.Content, got.Targets, p.Statement)
	}
}

// What a replaced change was going to write is named as every other row names it, with ~
// for the home folder.
func TestAReplacedChangeOfAFileInTheHomeFolderIsNamedWithATilde(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	set := func(path, value string) change.Proposed {
		return w.byCommand(changes.KindClaudeSetting, raw(`{"target":"user","key_path":"`+path+`","value":`+value+`}`))
	}
	outer := set("statusLine", `{"type":"command","command":"a"}`)
	inner := set("statusLine.command", `"b"`)
	if want := "\nReplaces: " + outer.ID + ", which also changes statusLine in ~/.claude/settings.json"; !strings.HasSuffix(inner.Statement, want) {
		t.Errorf("%s\nwant at its end %s", inner.Statement, want)
	}
}

// A key and one inside it are the same thing, whichever was asked for first.
func TestAKeyAndOneInsideItReplaceEachOther(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	set := func(path, op string) change.Proposed {
		return w.byCommand(changes.KindClaudeSetting, raw(`{"folder":"web","key_path":"`+path+`",`+op+`}`))
	}
	outer := set("permissions", `"value":{"allow":["Read"]}`)
	item := set("permissions.allow", `"add":"Edit"`)
	if w.state(outer.ID) != "superseded" || !strings.HasSuffix(item.Statement, "\nReplaces: "+outer.ID+", which also changes permissions in "+w.local()) {
		t.Errorf("%s: %s", w.state(outer.ID), item.Statement)
	}
	again := set("permissions", `"remove":false,"value":{"deny":["Read"]}`)
	if w.state(item.ID) != "superseded" || !strings.HasSuffix(again.Statement, "\nReplaces: "+item.ID) {
		t.Errorf("%s: %s", w.state(item.ID), again.Statement)
	}
	if other := set("permissionsX", `"value":1`); w.state(again.ID) != "pending" || strings.Contains(other.Statement, "Replaces") {
		t.Errorf("%s: %s", w.state(again.ID), other.Statement)
	}
}

// One of two items cannot be written: the other waits for its turn behind it, and
// goes into the list once that one is ended.
func TestAnItemGoesOnOnceAStalledOneOfItsListIsEnded(t *testing.T) {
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
	a := w.byCommand(changes.KindClaudeSetting, raw(`{"folder":"web","key_path":"permissions.allow","add":"Read"}`))
	b := w.proposed(w.propose(w.entry(), changes.KindClaudeSetting, raw(`{"folder":"web","key_path":"permissions.allow","add":"Edit"}`)))
	w.confirmByCode(a)
	w.Settle()
	for range 3 {
		w.Advance(time.Hour)
		w.Settle()
	}
	w.confirmInEntry(b)
	w.Settle()
	if rec := w.record(b.ID); rec.State != "applying" || rec.WaitsFor != a.ID {
		t.Fatalf("%+v", rec)
	}
	if err := os.Chmod(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	w.reject(a.ID)
	if got := lists["Claude Code's"].holds(w); w.state(a.ID) != "rejected" || w.state(b.ID) != "applied" || got != "Edit" {
		t.Errorf("%s, %s: %s", w.state(a.ID), w.state(b.ID), got)
	}
}

// Changes that an earlier build stored name the key alone. An item of Claude Code's
// was shown as one and counts as one, a list that was given as one item too; an item
// of nestbox's was shown with the whole list, and is about that.
func TestWaitingItemsOfAnEarlierBuildCountAsTheyWereShown(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "[blacklist]\nflags = [\"--a\"]\n")
	claude := w.byCommand(changes.KindClaudeSetting, raw(`{"folder":"web","key_path":"permissions.allow","add":"Read"}`))
	nested := w.byCommand(changes.KindClaudeSetting, raw(`{"folder":"web","key_path":"permissions.ask","add":"Read"}`))
	ours := w.byCommand(changes.KindSetting, raw(`{"key":"blacklist.flags","add":"--b"}`))
	stale := w.byCommand(changes.KindSetting, raw(`{"key":"folder.service.extra_flags","folder":"web","add":"--b"}`))
	if err := w.o.c.Tx(func(tx *store.Tx) error {
		for id, content := range map[string]string{claude.ID: "", ours.ID: "", stale.ID: "", nested.ID: `{"target":"local","folder":"web","key_path":"permissions.ask","add":["Read","Edit"]}`} {
			r, err := confirm.Get(tx.Tx, id)
			if err != nil {
				return err
			}
			if r.Targets[0].Item = ""; content != "" {
				r.Content = content
			}
			if err := confirm.Save(tx.Tx, r); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	w.Restart()
	other := w.byCommand(changes.KindClaudeSetting, raw(`{"folder":"web","key_path":"permissions.allow","add":"Edit"}`))
	if w.state(claude.ID) != "pending" || strings.Contains(other.Statement, "Replaces") {
		t.Errorf("%s: %s", w.state(claude.ID), other.Statement)
	}
	w.confirmByCode(claude)
	w.confirmByCode(nested)
	w.Settle()
	if b := readFile(t, w.local()); lists["Claude Code's"].holds(w) != "Read" || !strings.Contains(strings.Join(strings.Fields(b), ""), `"ask":[["Read","Edit"]]`) {
		t.Errorf("%s", b)
	}
	same := w.byCommand(changes.KindClaudeSetting, raw(`{"folder":"web","key_path":"permissions.allow","add":["Edit"]}`))
	if w.state(other.ID) != "superseded" || !strings.Contains(same.Statement, "Replaces: "+other.ID) {
		t.Errorf("%s: %s", w.state(other.ID), same.Statement)
	}
	newer := w.byCommand(changes.KindSetting, raw(`{"key":"blacklist.flags","add":"--c"}`))
	if w.state(ours.ID) != "superseded" || !strings.Contains(newer.Statement, "Replaces: "+ours.ID) {
		t.Errorf("%s: %s", w.state(ours.ID), newer.Statement)
	}
	// What was shown was a whole list, made from one that is another one by now.
	if _, err := w.o.c.SettingsFiles().Edit(settings.FoldersFile, func(b []byte) ([]byte, error) {
		return settings.SetText(b, settings.FoldersFile, "web", "service.extra_flags", `["--y"]`)
	}); err != nil {
		t.Fatal(err)
	}
	if st := w.confirmByCode(stale); st.State != "failed" || !strings.Contains(st.Reason, "changed meanwhile") {
		t.Errorf("%+v", st)
	}
}

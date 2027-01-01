package changes_test

import (
	"encoding/json"
	"strings"
	"testing"

	"nestbox/internal/changes"
	"nestbox/internal/core/change"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/coretest"
)

const allowIn = `{"folder":"web","key_path":"permissions.allow",`

// allowed is what web's local file allows, in its order; "-" for no list.
func (w *world) allowed() string {
	var f struct {
		Permissions struct {
			Allow *[]string `json:"allow"`
		} `json:"permissions"`
	}
	_ = json.Unmarshal([]byte(readFile(w.T.(*testing.T), localOf(w.web))), &f)
	if f.Permissions.Allow == nil {
		return "-"
	}
	return strings.Join(*f.Permissions.Allow, " ")
}

// carried asks for a change in the entry, says yes and lets it be written.
func (w *world) carried(p change.Proposed) change.Proposed {
	w.T.Helper()
	w.confirmInEntry(p)
	w.Settle()
	if st := w.stored(p.ID); st.State != "applied" {
		w.T.Fatalf("%s: %s", st.State, st.Reason)
	}
	return p
}

// Undoing a change of items of a Claude Code list takes back these alone: what else
// came into the list or left it since stays as it is.
func TestUndoingItemsOfAClaudeCodeListLeavesTheOthers(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	set := func(content string) change.Proposed {
		t.Helper()
		return w.carried(w.proposed(w.propose(w.entry(), changes.KindClaudeSetting, raw(content))))
	}
	ls := set(allowIn + `"add":["Bash(ls:*)"]}`)
	set(allowIn + `"add":["Bash(cat:*)"]}`)
	back := w.undoInEntry(ls.ID)
	if want := "Take 1 command off the allow list in the folder web: ls, undoing " + ls.ID + ".\n\n"; !strings.HasPrefix(back.Statement, want) ||
		!strings.Contains(back.Statement, "\nDrop from permissions.allow: Bash(ls:*)\n") || strings.Contains(back.Statement, "cat") {
		t.Errorf("%s", back.Statement)
	}
	// What comes into the list before the yes stays too.
	writeFile(t, localOf(w.web), `{"permissions":{"allow":["Bash(ls:*)","Bash(cat:*)","Read"]}}`)
	w.carried(back)
	if got := w.allowed(); got != "Bash(cat:*) Read" {
		t.Fatalf("the list is %s", got)
	}
	var st change.StateReply
	w.Decode(w.Call(coretest.Other(), false, coredecl.OpStatus, change.IDArgs{ID: back.ID}), &st)
	if out := st.Outcome; !strings.HasPrefix(out, `permissions.allow no longer has "Bash(ls:*)" in `) {
		t.Errorf("the outcome: %s", out)
	}
	// And back again, by undoing the undoing, to its place, as nobody touched the list since.
	again := w.undoInEntry(back.ID)
	if !strings.HasPrefix(again.Statement, "Allow 1 command without asking in the folder web: ls, undoing "+back.ID+".\n") {
		t.Errorf("%s", again.Statement)
	}
	w.carried(again)
	if got := w.allowed(); got != "Bash(ls:*) Bash(cat:*) Read" {
		t.Errorf("the list is %s", got)
	}

	// Of two dropped items one is back already: it is left out and named.
	gone := set(allowIn + `"drop":["Bash(cat:*)","Read"]}`)
	set(allowIn + `"add":["Read"]}`)
	some := w.undoInEntry(gone.ID)
	if !strings.HasPrefix(some.Statement, "Allow 1 command without asking in the folder web: cat, undoing "+gone.ID+".\n") ||
		!strings.Contains(some.Statement, "\nThere already, left out: Read\n") {
		t.Errorf("%s", some.Statement)
	}
	w.carried(some)
	if got := w.allowed(); got != "Bash(ls:*) Read Bash(cat:*)" {
		t.Errorf("the list is %s", got)
	}

	// All of it is gone already: nothing to undo.
	last := set(allowIn + `"add":["Edit"]}`)
	set(allowIn + `"drop":["Edit"]}`)
	if r := w.propose(w.entry(), change.KindRevert, change.RevertContent{ID: last.ID}); r.OK || !strings.Contains(r.Error.Message, "is as it was before already; there is nothing to undo.") {
		t.Errorf("%+v", r)
	}
}

// What a change left out, since it was there before it, is not taken away by undoing it;
// and where the list is as the change left it, everything has its place again.
func TestUndoingItemsTakesOnlyWhatTheChangeDid(t *testing.T) {
	t.Parallel()
	for before, c := range map[string][2]string{
		`{"permissions":{"allow":["Read"]}}`: {`"add":["Read","Edit"]}`, "Read"},
		`{}`:                                 {`"add":["Edit"]}`, "-"},
		`{"permissions":{"allow":["Read","Edit","Write"]}}`: {`"drop":["Edit"]}`, "Read Edit Write"},
	} {
		w := newWorld(t, "")
		writeFile(t, localOf(w.web), before)
		p := w.carried(w.proposed(w.propose(w.entry(), changes.KindClaudeSetting, raw(allowIn+c[0]))))
		w.carried(w.undoInEntry(p.ID))
		if got := w.allowed(); got != c[1] {
			t.Errorf("%s, %s undone: %s", before, c[0], got)
		}
	}
}

// So it is among several settings.
func TestUndoingItemsAmongSeveralSettingsLeavesTheOthers(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	p := w.carried(w.proposed(w.propose(w.entry(), changes.KindMany, raw(`{"changes":[{"key":"usage.interval","value":"20m"},`+allowIn+`"add":["Bash(ls:*)"]}]}`))))
	w.carried(w.proposed(w.propose(w.entry(), changes.KindClaudeSetting, raw(allowIn+`"add":["Bash(cat:*)"]}`))))
	back := w.undoInEntry(p.ID)
	if !strings.Contains(back.Statement, "permissions.allow of web: drop Bash(ls:*), now") || strings.Contains(back.Statement, "cat") {
		t.Errorf("%s", back.Statement)
	}
	w.carried(back)
	if got := w.allowed(); got != "Bash(cat:*)" || strings.Contains(readFile(t, w.Layout.HostSettings()), "20m") {
		t.Errorf("the list is %s", got)
	}
}

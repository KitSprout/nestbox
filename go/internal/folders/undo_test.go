package folders_test

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"nestbox/internal/core/change"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/coretest"
	"nestbox/internal/folders"
)

// An add and a removal are not undone by a revert: the refusal names the command that
// does it, with the folder's own name and path, and what became of the folder since.
func TestAnAddAndARemovalNameTheCommandThatUndoesThem(t *testing.T) {
	w := newWorld(t)
	dir, spaced := w.dir("web"), w.dir("my notes")
	refusal := func(id string) string {
		t.Helper()
		r := w.h.Call(coretest.Terminal(), true, coredecl.OpRevert, change.IDArgs{ID: id})
		if w.errCode(r) != "not_revertible" {
			t.Errorf("%+v", r.Error)
		}
		return r.Error.Message
	}
	is := func(id, want string) {
		t.Helper()
		if got := refusal(id); got != id+" cannot be undone by a revert. "+want {
			t.Errorf("%q\nwant %q", got, want)
		}
	}
	add := w.do(folders.KindAdd, folders.AddContent{Path: dir})
	is(add.ID, "Run 'nestbox remove web' to take web off the list.")
	removal := w.do(folders.KindRemove, folders.RemoveContent{Folder: "web"})
	is(removal.ID, "Run 'nestbox add "+dir+"' to add it as a new folder.")
	is(add.ID, "web is no longer on the list.")
	w.do(folders.KindAdd, folders.AddContent{Path: dir, Folder: "site"})
	is(removal.ID, dir+" is on the list again, as site.")
	w.do(folders.KindAdd, folders.AddContent{Path: spaced, Folder: "notes"})
	notes := w.do(folders.KindRemove, folders.RemoveContent{Folder: "notes"}).ID
	is(notes, "Run nestbox add '"+spaced+"' to add it as a new folder.")
	if err := os.Remove(spaced); err != nil {
		t.Fatal(err)
	}
	is(notes, "Its folder "+spaced+" is no longer there.")

	// While it is still being done, the same.
	w.setBusy("site", true)
	is(w.do(folders.KindRemove, folders.RemoveContent{Folder: "site"}).ID, "Once the folder is off the list, run 'nestbox add "+dir+"' to add it as a new one.")
	w.noOnline = true
	late := w.do(folders.KindAdd, folders.AddContent{Path: w.dir("late")})
	if st := w.state(late.ID); st != "applying" {
		t.Fatalf("the add is %s", st)
	}
	is(late.ID, "Run 'nestbox remove late' to take late off the list.")
}

// While folders.toml does not read, a change of the list is refused at once, with the
// line, in the entry and at a terminal.
func TestAChangeOfTheListIsRefusedWhileItsFileDoesNotRead(t *testing.T) {
	w := newWorld(t)
	w.add(w.dir("web"), "")
	good := w.foldersToml()
	bad := good + "\n[[folder]\n"
	if err := os.WriteFile(w.h.Layout.FolderSettings(), []byte(bad), 0o600); err != nil {
		t.Fatal(err)
	}
	other := w.dir("other")
	for kind, content := range map[string]any{folders.KindAdd: folders.AddContent{Path: other}, folders.KindState: folders.StateContent{Folder: "web", State: "disabled"},
		folders.KindRemove: folders.RemoveContent{Folder: "web"}, folders.KindExpiry: folders.ExpireContent{Folder: "web", At: "30d", Action: "disable"}} {
		_, at := w.propose(kind, content)
		b, _ := json.Marshal(content)
		in := w.h.Tool("entry", "cse_e", coredecl.ToolPropose, change.ProposeArgs{Kind: kind, Content: b})
		for by, r := range map[string]struct{ code, text string }{"a terminal": {w.errCode(at), at.Error.Message}, "a session": {w.errCode(in), in.Error.Message}} {
			if r.code != "config_invalid" || !strings.Contains(r.text, "folders.toml cannot be read (") || !strings.Contains(r.text, " line ") {
				t.Errorf("%s by %s: %s: %s", kind, by, r.code, r.text)
			}
		}
	}
	if err := os.WriteFile(w.h.Layout.FolderSettings(), []byte(good), 0o600); err != nil {
		t.Fatal(err)
	}
	if short := w.add(other, ""); short != "other" {
		t.Errorf("once it is put right: %q", short)
	}
}

// The undoing of an expiry that another change replaced says so, and what the first had
// set; one that waits for its folder says what it waits for.
func TestUndoingAnExpiryChangedSinceSaysSo(t *testing.T) {
	w := newWorld(t)
	web := w.add(w.dir("web"), "")
	first := w.do(folders.KindExpiry, folders.ExpireContent{Folder: web, At: "30d", Action: "disable"})
	second := w.do(folders.KindExpiry, folders.ExpireContent{Folder: web, At: "60d", Action: "remove"})
	back, _ := w.propose(coredecl.OpRevert, change.IDArgs{ID: first.ID})
	if !strings.Contains(back.Statement, ", though it was changed since, undoing "+first.ID+".\n") || !strings.Contains(back.Statement, "\nChanged since: "+first.ID+" set it to disable at ") {
		t.Errorf("%s", back.Statement)
	}
	if back, _ = w.propose(coredecl.OpRevert, change.IDArgs{ID: second.ID}); strings.Contains(back.Statement, "since") {
		t.Errorf("%s", back.Statement)
	}
	w.setBusy(web, true)
	off := w.do(folders.KindState, folders.StateContent{Folder: web, State: "disabled"})
	if _, r := w.propose(coredecl.OpRevert, change.IDArgs{ID: off.ID}); r.OK || r.Error.Message != off.ID+" is confirmed and still being applied; undo it once it is applied: web will be disabled when it is idle." {
		t.Errorf("%+v", r.Error)
	}
}

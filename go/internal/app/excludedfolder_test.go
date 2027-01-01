package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/backup"
	"nestbox/internal/changes"
	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/records"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/folders"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/store"
)

// excludedHost is a host whose folder secret is left out of the backups, and is not the
// last on its list. Each folder has a session that is recorded under its short name.
type excludedHost struct {
	*coretest.Harness
	t        *testing.T
	c        core.Core
	secret   string
	sessions []records.SessionRecord
	busy     bool // secret's service is busy
}

func (*excludedHost) Name() string       { return "sessions" }
func (*excludedHost) Declare(*decl.Decl) {}
func (e *excludedHost) Start(c core.Core) error {
	e.c = c
	c.Contribute(core.SessionReader(func(*store.Tx) ([]records.SessionRecord, error) { return slices.Clone(e.sessions), nil }))
	c.Contribute(core.SpecPart(func(_ string, d *core.SpecDraft) { d.Exe, d.Args = "/c/claude", []string{"remote-control"} }))
	busy := func(folder string) {
		c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder(folder), e.busy && folder == "secret"))
	}
	for _, f := range c.Facts().Folders() {
		busy(f)
	}
	c.On(core.OnFact(facts.FactEnabled, core.Observe, func(ch facts.Change) {
		if _, ok := ch.New.(bool); ok {
			busy(ch.Key)
		}
	}))
	return nil
}

func newExcludedHost(t *testing.T) *excludedHost {
	t.Helper()
	e := &excludedHost{t: t}
	e.Harness = coretest.New(t, coretest.Options{Before: func(l layout.Layout) {
		root, err := filepath.EvalSymlinks(filepath.Dir(l.ConfigDir))
		if err != nil {
			t.Fatal(err)
		}
		e.secret = filepath.Join(root, "git", "secret")
		web := filepath.Join(root, "git", "web")
		for _, d := range []string{e.secret, web, filepath.Join(l.Home, "backups")} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		writeText(t, l.HostSettings(), "schema = 2\n\n[backup]\ndestination = \""+filepath.Join(l.Home, "backups")+"\"\n")
		writeText(t, l.FolderSettings(), "schema = 2\n\n[[folder]]\nshort = \"secret\"\npath = \""+e.secret+"\"\n\n[folder.backup]\nexclude = true\n\n[[folder]]\nshort = \"web\"\npath = \""+web+"\"\n")
	}}, folders.New(folders.WithServed(func(string) bool { return false })), changes.New(changes.WithManagedDir(filepath.Join(t.TempDir(), "none"))), backup.New(), e)
	e.Settle()
	e.session("secret", e.secret, "s1")
	e.session("web", filepath.Join(filepath.Dir(e.secret), "web"), "w1")
	return e
}

// session records a session of a folder and writes its transcript.
func (e *excludedHost) session(short, path, id string) {
	file := filepath.Join(e.Layout.ClaudeProjectDir(path), id+".jsonl")
	writeText(e.t, file, "{}\n")
	e.sessions = append(e.sessions, records.SessionRecord{ID: id, LocalID: id, Address: "box/" + short + "/1", Folder: short, State: "ended", Transcript: file})
}

// change carries a change out, with the user's yes.
func (e *excludedHost) change(op string, args any) {
	e.t.Helper()
	r := e.Call(coretest.Terminal(), true, op, args)
	if !r.OK {
		e.t.Fatalf("%s: %+v", op, r.Error)
	}
	var p change.Proposed
	if e.Decode(r, &p); p.NeedsConfirm {
		e.yes(p.ID)
	}
	e.Settle()
}

func (e *excludedHost) yes(id string) {
	e.t.Helper()
	if r := e.Call(coretest.Terminal(), true, coredecl.OpConfirm, change.ConfirmArgs{ID: id}); !r.OK {
		e.t.Fatalf("confirm: %+v", r.Error)
	}
}

// byHand writes the list of folders as somebody edited it, and says yes to it.
func (e *excludedHost) byHand(edit func(string) string) {
	e.t.Helper()
	b, err := os.ReadFile(e.Layout.FolderSettings())
	if err != nil {
		e.t.Fatal(err)
	}
	writeText(e.t, e.Layout.FolderSettings(), edit(string(b)))
	e.Advance(time.Minute)
	var list change.ListReply
	e.Decode(e.Call(coretest.Terminal(), true, coredecl.OpList, nil), &list)
	if len(list.Changes) != 1 {
		e.t.Fatalf("the edit by hand is not asked about: %+v", list.Changes)
	}
	e.yes(list.Changes[0].ID)
	e.Settle()
}

// copies are the sessions in a backup made now, each "id" once.
func (e *excludedHost) copies() string {
	e.t.Helper()
	e.Advance(time.Minute) // a backup of its own
	r := e.Call(coretest.Terminal(), true, backup.OpBackupNow, nil)
	if !r.OK {
		e.t.Fatalf("backup: %+v", r.Error)
	}
	var run backup.RunReply
	e.Decode(r, &run)
	b, err := os.ReadFile(filepath.Join(e.Layout.Home, "backups", filepath.FromSlash(run.Run.RunDir), "manifest.json"))
	if err != nil {
		e.t.Fatal(err)
	}
	var out []string
	for _, s := range e.sessions {
		if strings.Contains(string(b), s.ID+".jsonl") {
			out = append(out, s.ID)
		}
	}
	return strings.Join(out, " ")
}

// short is the short name of the folder that is listed at secret's path.
func (e *excludedHost) short() string {
	e.t.Helper()
	for _, s := range e.c.Settings().Folders() {
		if s != "web" {
			return s
		}
	}
	return ""
}

func (e *excludedHost) want(when, want string) {
	e.t.Helper()
	if got := e.copies(); got != want {
		e.t.Errorf("%s the backup holds %q, want %q", when, got, want)
	}
}

func withoutSecret(list string) string {
	return list[:strings.Index(list, "[[folder]]")] + list[strings.LastIndex(list, "[[folder]]"):]
}

func TestAFolderThatWasExcludedStaysOutWhateverItsName(t *testing.T) {
	for name, remove := range map[string]func(e *excludedHost){
		"removed by a command":       func(e *excludedHost) { e.change(folders.KindRemove, folders.RemoveContent{Folder: "secret"}) },
		"taken off the list by hand": func(e *excludedHost) { e.byHand(withoutSecret) },
	} {
		t.Run(name, func(t *testing.T) {
			e := newExcludedHost(t)
			e.want("while it is listed", "w1")
			remove(e)
			if e.short() != "" {
				t.Fatalf("still listed as %s", e.short())
			}
			e.want("once it is removed", "w1")
			e.Restart()
			e.want("after a restart", "w1")

			e.change(folders.KindAdd, folders.AddContent{Path: e.secret})
			again := e.short()
			if again == "" || again == "secret" {
				t.Fatalf("added again as %q", again)
			}
			e.session(again, e.secret, "s2")
			e.want("once it is added again, not excluded,", "s1 w1 s2")
			e.change(changes.KindSetting, json.RawMessage(`{"key":"folder.backup.exclude","folder":"`+again+`","value":"true"}`))
			e.want("excluded under its new name", "w1")
			e.change(changes.KindSetting, json.RawMessage(`{"key":"folder.backup.exclude","folder":"`+again+`","value":"false"}`))
			e.change(folders.KindRemove, folders.RemoveContent{Folder: again})
			e.want("removed again when it was not excluded", "s1 w1 s2")
		})
	}
}

// A folder taken off the list by hand is gone from it at once, and removed when it is
// idle: a backup in between leaves it out too.
func TestAnExcludedFolderStaysOutWhileItsRemovalWaits(t *testing.T) {
	e := newExcludedHost(t)
	e.busy = true
	e.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder("secret"), true))
	e.byHand(withoutSecret)
	if e.short() != "" || !slices.Contains(e.W.Facts().Folders(), "secret") {
		t.Fatalf("the removal does not wait: listed %q, served %v", e.short(), e.W.Facts().Folders())
	}
	e.want("while the removal waits", "w1")
	e.Restart()
	e.want("after a restart meanwhile", "w1")
}

// Version 0.4.1 kept no entry of a folder that was taken off the list by hand. While the
// change is recorded, its record says what was set.
func TestAFolderRemovedByHandUnderAnEarlierVersionStaysOut(t *testing.T) {
	e := newExcludedHost(t)
	e.byHand(withoutSecret)
	if err := os.RemoveAll(e.Layout.Removed()); err != nil {
		t.Fatal(err)
	}
	e.want("with no entry kept", "s1 w1")
	e.Restart()
	e.want("after a start of this version", "w1")
}

// Of the folders that were at the path the one removed last decides, whatever they are called.
func TestTheFolderRemovedLastDecides(t *testing.T) {
	e := newExcludedHost(t)
	e.change(folders.KindRemove, folders.RemoveContent{Folder: "secret"})
	e.change(folders.KindAdd, folders.AddContent{Path: e.secret, Folder: "aaa"})
	e.change(folders.KindRemove, folders.RemoveContent{Folder: "aaa"})
	e.want("removed last as aaa, not excluded,", "s1 w1")
}

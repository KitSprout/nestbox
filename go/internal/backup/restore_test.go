package backup_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/backup"
	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/core/confirm"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/jobs"
	"nestbox/internal/coretest"
	"nestbox/internal/store"
	"nestbox/internal/switchlog"
	"nestbox/internal/textfmt"
)

// restoring is a host whose folder web has n ended sessions, w0 and on, and a memory
// file, and whose entry has one, all of them backed up with the text "old".
type restoring struct {
	t           *testing.T
	w           *world
	h           *coretest.Harness
	transcripts []string // of web
	memory      string
	entry       string // the entry's transcript
	dest        string
}

func newRestoring(t *testing.T, n int, opts ...backup.Option) *restoring {
	t.Helper()
	w, h := newWorld(t, opts...)
	r := &restoring{t: t, w: w, h: h, dest: dest(t, h)}
	web := filepath.Join(h.Layout.Home, "web")
	must(t, os.MkdirAll(web, 0o700))
	w.folder("web", web)
	for i := range n {
		id := fmt.Sprintf("w%d", i)
		tr := transcript(t, h, web, id, "old\n")
		r.transcripts = append(r.transcripts, tr)
		w.session(id, fmt.Sprintf("box/web/%d", i+1), "web", "", "ended", tr, h.Clock.Now())
	}
	real, err := filepath.EvalSymlinks(web) // as Claude Code names the project of a memory; the temporary folder can be a link
	must(t, err)
	r.memory = filepath.Join(h.Layout.ClaudeProjectDir(real), "memory", "MEMORY.md")
	write(t, r.memory, "old\n")
	r.entry = transcript(t, h, h.Layout.Entry, "e1", "old\n")
	w.session("e1", "box/entry/1", "entry", "", "ended", r.entry, h.Clock.Now())
	w.settings(h, "[backup]\ndestination = \""+r.dest+"\"\n", "")
	if a := h.Call(coretest.Terminal(), true, backup.OpBackupNow, nil); !a.OK {
		t.Fatalf("backup now: %+v", a.Error)
	}
	h.Advance(time.Minute)
	return r
}

func (r *restoring) home(p string) string { return textfmt.HomePath(p, r.h.Layout.Home) }

// state sets what a session is doing.
func (r *restoring) state(id string, active bool) {
	for i := range r.w.sessions {
		if r.w.sessions[i].ID == id {
			r.w.sessions[i].Active = active
		}
	}
}

// inEntry asks for a restore as a session of the entry does, by the tool.
func (r *restoring) inEntry(content any) api.Response {
	b, err := json.Marshal(content)
	must(r.t, err)
	return r.h.Tool(core.EntryFolder, "s1", coredecl.ToolPropose, change.ProposeArgs{Kind: backup.KindRestore, Content: b})
}

func (r *restoring) atTerminal(content any) api.Response {
	return r.h.Call(coretest.Terminal(), true, backup.KindRestore, content)
}

func (r *restoring) proposed(a api.Response) change.Proposed {
	r.t.Helper()
	if !a.OK {
		r.t.Fatalf("refused: %+v", a.Error)
	}
	var p change.Proposed
	r.h.Decode(a, &p)
	if p.State != "pending" || !p.NeedsConfirm {
		r.t.Fatalf("it does not wait for a yes: %+v", p)
	}
	return p
}

// confirmed says yes to a change and gives its state once the restore has ended.
func (r *restoring) confirmed(id string) change.StateReply {
	r.t.Helper()
	if a := r.h.Call(coretest.Terminal(), true, coredecl.OpConfirm, change.ConfirmArgs{ID: id}); !a.OK {
		r.t.Fatalf("confirm: %+v", a.Error)
	}
	r.h.Settle()
	return r.stateOf(id)
}

func (r *restoring) stateOf(id string) change.StateReply {
	r.t.Helper()
	var st change.StateReply
	r.h.Decode(r.h.Call(coretest.Terminal(), false, coredecl.OpStatus, change.IDArgs{ID: id}), &st)
	return st
}

func (r *restoring) holds(path, want string) {
	r.t.Helper()
	b, err := os.ReadFile(path)
	if want == "" && os.IsNotExist(err) {
		return
	}
	if err != nil || string(b) != want {
		r.t.Errorf("%s holds %q (%v), want %q", path, b, err, want)
	}
}

// beside lists what a restore left beside the transcripts of web: files it kept, and
// staged copies.
func (r *restoring) beside() (out []string) {
	ents, _ := os.ReadDir(filepath.Dir(r.transcripts[0]))
	for _, e := range ents {
		if strings.Contains(e.Name(), "restore-") {
			out = append(out, e.Name())
		}
	}
	return out
}

func TestARestoreInTheEntryIsTheOneOfTheCommand(t *testing.T) {
	for name, content := range map[string]backup.RestoreContent{
		"a session":           {Session: "box/web/1"},
		"a folder":            {Folder: "web"},
		"the entry":           {Folder: "entry"},
		"to another place":    {Folder: "web", To: "~/restored"},
		"a session elsewhere": {Session: "w1", To: "~/restored"},
	} {
		t.Run(name, func(t *testing.T) {
			var texts, results []string
			for _, ask := range []func(*restoring) api.Response{
				func(r *restoring) api.Response { return r.inEntry(content) },
				func(r *restoring) api.Response { return r.atTerminal(content) },
			} {
				r := newRestoring(t, 3)
				write(t, r.transcripts[0], "newer\n")
				write(t, r.entry, "newer\n")
				must(t, os.Remove(r.transcripts[1]))
				p := r.proposed(ask(r))
				r.holds(r.transcripts[0], "newer\n")
				texts = append(texts, p.Statement+"|"+p.What+"|"+p.Folder)
				st := r.confirmed(p.ID)
				if st.State != "applied" {
					t.Fatalf("%s: %s", st.State, st.Reason)
				}
				anywhere := strings.NewReplacer(filepath.Base(r.h.Layout.Home), "HOME")
				texts[len(texts)-1] = anywhere.Replace(texts[len(texts)-1])
				var files []string
				_ = filepath.WalkDir(r.h.Layout.Home, func(path string, e os.DirEntry, _ error) error {
					if e.Type().IsRegular() && (strings.Contains(path, "projects") || strings.Contains(path, "/restored/")) && !strings.Contains(path, "/backups/") {
						b, _ := os.ReadFile(path)
						files = append(files, r.home(path)+"="+string(b))
					}
					return nil
				})
				results = append(results, anywhere.Replace(st.Outcome+"|"+strings.Join(files, "|")))
			}
			if texts[0] != texts[1] || strings.Contains(texts[0], "address") {
				t.Errorf("in the entry\n%s\nat a terminal\n%s", texts[0], texts[1])
			}
			if results[0] != results[1] {
				t.Errorf("in the entry\n%s\nat a terminal\n%s", results[0], results[1])
			}
		})
	}
}

func TestARestoreIsConfirmedInTheEntryWithItsSummaryAndRows(t *testing.T) {
	r := newRestoring(t, 3)
	write(t, r.transcripts[0], "newer\n")
	p := r.proposed(r.inEntry(backup.RestoreContent{Folder: "web"}))
	want := "Restore folder web (4 files) to its original place and replace 1 file there.\n\nFrom: ~/backups\nFile replaced: " + r.home(r.transcripts[0]) +
		"\nReplaced: each file there is kept, with .pre-restore-<time> added to its name\nLeft as it is, the same as the backup: 3 files"
	if p.Statement != want || p.Folder != "web" {
		t.Errorf("for %q:\n%s\nwant\n%s", p.Folder, p.Statement, want)
	}
	if a := r.h.Confirm("s1", p.ID); !a.OK {
		t.Fatalf("confirm: %+v", a.Error)
	}
	r.h.Settle()
	st := r.stateOf(p.ID)
	kept := r.transcripts[0] + ".pre-restore-" + r.h.Clock.Now().UTC().Format("20060102T150405Z")
	if st.Outcome != "web is restored to its original place. The file it replaced is kept as "+r.home(kept)+"." {
		t.Errorf("the result: %s", st.Outcome)
	}
	r.holds(r.transcripts[0], "old\n")
	r.holds(kept, "newer\n")
}

// What a session asks for names a session, a folder and a place, and nothing that a
// file could be written by.
func TestARestoreInTheEntryTakesItsThreeFieldsAlone(t *testing.T) {
	r := newRestoring(t, 1)
	for content, want := range map[string]string{
		`{"session":"w0","destination":"/tmp"}`:      `A change of kind backup_restore has no field "destination"; its fields are session, folder, to.`,
		`{"session":"w0","items":[{"target":"/x"}]}`: `A change of kind backup_restore has no field "items"; its fields are session, folder, to.`,
		`{"address_or_id":"w0"}`:                     `A change of kind backup_restore has no field "address_or_id"; its fields are session, folder, to.`,
		`{}`:                                         "A restore needs either session (an address or an id) or folder (a short name).",
		`{"session":"w0","folder":"web"}`:            "A restore needs either session (an address or an id) or folder (a short name).",
		`{"session":"w0","to":"restored"}`:           "The field to needs an absolute path.",
		`{"session":7}`:                              "The content of a change of kind backup_restore does not read: session takes a text, not a number.",
		`{"folder":"nosuch"}`:                        "This host has no folder nosuch (listed, the entry or removed); nestbox folders lists them.",
		`{"session":"nosuch"}`:                       "The backups hold no session nosuch; give one of: entry/1, web/1.",
		`{"session":"w0"}`:                           "All 1 backed-up files of session web/1 are already in place with the backup's content.",
		`{"session":"w0","to":"` + r.dest + `/x"}`:   "Nothing can be restored: " + r.dest + "/x overlaps the backup destination; choose a folder that is neither inside it nor holds it",
	} {
		if e := failure(t, r.inEntry(json.RawMessage(content))); e.Message != want {
			t.Errorf("%s:\n %s\nwant\n %s", content, e.Message, want)
		}
	}
	if evs := r.h.EventsOf("change_refused"); len(evs) == 0 {
		t.Error("a refusal for the content is not recorded")
	}
	w, h := newWorld(t)
	w.settings(h, "", "")
	if e := failure(t, h.Tool(core.EntryFolder, "s1", coredecl.ToolPropose, change.ProposeArgs{Kind: backup.KindRestore,
		Content: []byte(`{"session":"w0"}`)})); !strings.Contains(e.Message, "No backup destination is set") {
		t.Errorf("without a destination: %s", e.Message)
	}
}

// The statement names ten files at most and says where all of them are; the change
// has them all, whoever asked and whatever becomes of it.
func TestARestoreOfManyFilesNamesTenAndTheChangeNamesAll(t *testing.T) {
	for _, n := range []int{10, 11, 40} {
		for name, ask := range map[string]func(*restoring) api.Response{
			"in the entry":  func(r *restoring) api.Response { return r.inEntry(backup.RestoreContent{Folder: "web"}) },
			"at a terminal": func(r *restoring) api.Response { return r.atTerminal(backup.RestoreContent{Folder: "web"}) },
		} {
			t.Run(fmt.Sprintf("%d %s", n, name), func(t *testing.T) {
				t.Parallel()
				r := newRestoring(t, n)
				all := slices.Sorted(slices.Values(r.transcripts))
				for _, tr := range all {
					write(t, tr, "newer\n")
				}
				shown := func(id, state string) {
					t.Helper()
					var c change.RecordReply
					r.h.Decode(r.h.Call(coretest.Other(), false, coredecl.OpShow, change.IDArgs{ID: id}), &c)
					if c.State != state || !slices.Equal(c.Replaces, all) {
						t.Errorf("%s, want %s; it has %d files: %q", c.State, state, len(c.Replaces), c.Replaces)
					}
				}
				p := r.proposed(ask(r))
				shown(p.ID, "pending")
				if named := strings.Count(p.Statement, "\nFile replaced: ~/"); named != 10 {
					t.Errorf("%d are named:\n%s", named, p.Statement)
				}
				more := fmt.Sprintf("\nFile replaced: %d more; 'nestbox changes show %s' lists them all\n", n-10, p.ID)
				if strings.Contains(p.Statement, more) != (n > 10) || strings.Contains(p.Statement, " more") != (n > 10) {
					t.Errorf("the statement:\n%s", p.Statement)
				}
				rejected := r.proposed(ask(r))
				r.h.Call(coretest.Terminal(), true, coredecl.OpReject, change.IDArgs{ID: rejected.ID})
				shown(rejected.ID, "rejected")

				failing := r.proposed(ask(r))
				write(t, all[0], "newest\n")
				r.confirmed(failing.ID)
				shown(failing.ID, "failed")

				p = r.proposed(ask(r))
				if a := r.h.Confirm("s1", p.ID); !a.OK { // the question's text is the change's
					t.Fatalf("confirm: %+v", a.Error)
				}
				r.h.Settle()
				shown(p.ID, "applied")
				if kept := len(r.beside()); kept != n {
					t.Errorf("%d files are kept", kept)
				}
			})
		}
	}
}

// The files of a session that came into progress since are left out, and were stated.
func TestAChangeNamesTheFilesThatWereStated(t *testing.T) {
	r := newRestoring(t, 2)
	for _, tr := range r.transcripts {
		write(t, tr, "newer\n")
	}
	p := r.proposed(r.inEntry(backup.RestoreContent{Folder: "web"}))
	r.state("w1", true)
	r.confirmed(p.ID)
	var c change.RecordReply
	r.h.Decode(r.h.Call(coretest.Other(), false, coredecl.OpShow, change.IDArgs{ID: p.ID}), &c)
	if !slices.Equal(c.Replaces, r.transcripts) {
		t.Errorf("%q", c.Replaces)
	}
}

// Between the question and the yes the files can change. What is not as it was stated
// is not written over, and then nothing is.
func TestARestoreWritesOverNothingThatWasNotStated(t *testing.T) {
	again := " is not as it was when this restore was stated; nothing was changed. Ask for the restore again; it then states what it replaces now."
	for name, c := range map[string]struct {
		meanwhile func(r *restoring) string // what is not as it was; "" where the restore goes on
		then      []string                  // what the three transcripts hold after it; nil: as before the yes
	}{
		"a replaced one changed": {func(r *restoring) string { write(t, r.transcripts[0], "newest\n"); return r.transcripts[0] }, []string{"newest\n", "", "old\n"}},
		"one that was the same as the backup changed": {func(r *restoring) string { write(t, r.transcripts[2], "newest\n"); return r.transcripts[2] },
			[]string{"newer\n", "", "newest\n"}},
		"one was added": {func(r *restoring) string { write(t, r.transcripts[1], "new\n"); return r.transcripts[1] }, []string{"newer\n", "new\n", "old\n"}},
		"a replaced one is a link now": {func(r *restoring) string {
			must(t, os.Rename(r.transcripts[0], r.transcripts[0]+".x"))
			must(t, os.Symlink(r.transcripts[0]+".x", r.transcripts[0]))
			return r.transcripts[0]
		}, []string{"newer\n", "", "old\n"}},
		"a replaced one was deleted":             {func(r *restoring) string { must(t, os.Remove(r.transcripts[0])); return "" }, []string{"old\n", "old\n", "old\n"}},
		"one that was the same was deleted":      {func(r *restoring) string { must(t, os.Remove(r.transcripts[2])); return "" }, []string{"old\n", "old\n", "old\n"}},
		"one was added that is as in the backup": {func(r *restoring) string { write(t, r.transcripts[1], "old\n"); return "" }, []string{"old\n", "old\n", "old\n"}},
		"a newer backup was made": {func(r *restoring) string {
			if a := r.h.Call(coretest.Terminal(), true, backup.OpBackupNow, nil); !a.OK {
				t.Fatalf("backup now: %+v", a.Error)
			}
			return ""
		}, []string{"old\n", "old\n", "old\n"}},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRestoring(t, 3)
			write(t, r.transcripts[0], "newer\n")
			must(t, os.Remove(r.transcripts[1]))
			p := r.proposed(r.inEntry(backup.RestoreContent{Folder: "web"}))
			changed := c.meanwhile(r)
			st := r.confirmed(p.ID)
			if changed == "" && st.State != "applied" {
				t.Errorf("%s: %s", st.State, st.Reason)
			}
			if changed != "" && (st.State != "failed" || st.Reason != r.home(changed)+again) {
				t.Errorf("%s: %s", st.State, st.Reason)
			}
			for i, want := range c.then {
				r.holds(r.transcripts[i], want)
			}
			if changed != "" && len(r.beside()) > 0 {
				t.Errorf("left behind: %v", r.beside())
			}
			if changed != "" { // asked for again, it goes through
				if st := r.confirmed(r.proposed(r.inEntry(backup.RestoreContent{Folder: "web"})).ID); st.State != "applied" {
					t.Errorf("again: %s: %s", st.State, st.Reason)
				}
				for _, tr := range r.transcripts {
					r.holds(tr, "old\n")
				}
			}
		})
	}
}

func TestARestoreThatCannotBeWrittenChangesNothingAndSaysWhy(t *testing.T) {
	r := newRestoring(t, 2)
	write(t, r.transcripts[0], "newer\n")
	must(t, os.RemoveAll(filepath.Dir(r.memory)))
	write(t, filepath.Dir(r.memory), "no folder")
	p := r.proposed(r.inEntry(backup.RestoreContent{Folder: "web"}))
	st := r.confirmed(p.ID)
	if st.State != "failed" || st.Reason != r.home(r.memory)+" cannot be written (not a directory); nothing was changed. Put that right, then ask for the restore again." {
		t.Errorf("%s: %s", st.State, st.Reason)
	}
	r.holds(r.transcripts[0], "newer\n")
	if len(r.beside()) > 0 {
		t.Errorf("left behind: %v", r.beside())
	}
	if e := failure(t, r.h.Call(coretest.Terminal(), true, change.KindRevert, change.RevertContent{ID: p.ID})); !strings.Contains(e.Message, "changed nothing, so there is nothing to undo") {
		t.Errorf("undoing it: %s", e.Message)
	}

	// The backups are gone by the time of the yes.
	must(t, os.Remove(filepath.Dir(r.memory)))
	p = r.proposed(r.inEntry(backup.RestoreContent{Folder: "web"}))
	must(t, os.Rename(r.dest, r.dest+".away"))
	st = r.confirmed(p.ID)
	if st.State != "failed" || !strings.HasPrefix(st.Reason, "the backup destination cannot be used: ") || !strings.Contains(st.Reason, "; nothing was changed. Put that right") {
		t.Errorf("%s: %s", st.State, st.Reason)
	}
	r.holds(r.transcripts[0], "newer\n")
}

// A file that cannot be kept under the longer name stops the restore where it is.
func TestARestoreThatFailsPartwaySaysWhatStands(t *testing.T) {
	r := newRestoring(t, 2)
	long := transcript(t, r.h, filepath.Join(r.h.Layout.Home, "web"), "x"+strings.Repeat("y", 223), "old\n")
	if a := r.h.Call(coretest.Terminal(), true, backup.OpBackupNow, nil); !a.OK {
		t.Fatalf("backup now: %+v", a.Error)
	}
	write(t, r.transcripts[0], "newer\n")
	write(t, long, "newer\n")
	p := r.proposed(r.inEntry(backup.RestoreContent{Folder: "web"}))
	st := r.confirmed(p.ID)
	r.holds(r.transcripts[0], "old\n")
	r.holds(long, "newer\n")
	kept := r.beside()
	if len(kept) != 1 {
		t.Fatalf("beside: %v", kept)
	}
	stamp := kept[0][strings.Index(kept[0], ".pre-restore-"):]
	if want := r.home(long) + " cannot be written (file name too long); 3 of 4 files are in place, what they replaced is kept with " + stamp +
		" added to its name. Not restored: " + r.home(long) + ". Ask for the restore again for the rest."; st.State != "failed" || st.Reason != want {
		t.Errorf("%s: %s\nwant\n%s", st.State, st.Reason, want)
	}
	e := failure(t, r.h.Call(coretest.Terminal(), true, change.KindRevert, change.RevertContent{ID: p.ID}))
	if want := p.ID + " was ended before it was applied whole, and nestbox does not undo a part; steps already made: 1 file restored, " +
		"what they replaced is kept with " + stamp + " added to its name. Change back what is not wanted."; e.Message != want {
		t.Errorf("undoing it: %s\nwant\n%s", e.Message, want)
	}
}

func TestARestoreInTheProjectFolderThatIsGoneMakesItAnew(t *testing.T) {
	r := newRestoring(t, 2)
	must(t, os.RemoveAll(filepath.Dir(r.transcripts[0])))
	must(t, os.RemoveAll(filepath.Join(r.h.Layout.Home, "web")))
	st := r.confirmed(r.proposed(r.inEntry(backup.RestoreContent{Folder: "web"})).ID)
	if st.State != "applied" || st.Outcome != "web is restored to its original place." {
		t.Errorf("%s: %s %s", st.State, st.Outcome, st.Reason)
	}
	r.holds(r.transcripts[1], "old\n")
	r.holds(r.memory, "old\n")
}

func TestASessionIsRestoredByItsAddressWithAnyNameOfTheHostOrNone(t *testing.T) {
	r := newRestoring(t, 2)
	r.w.folders.HostNames = []string{"attic", "box"}
	r.w.sessions[0].Address = "attic/web/1" // it began before the host was renamed
	for id, names := range map[string][]string{
		"w0": {"web/1", "box/web/1", "attic/web/1", "w0"},
		"w1": {"web/2", "box/web/2", "attic/web/2"},
	} {
		for _, name := range names {
			for by, ask := range map[string]func(any) api.Response{"the tool": r.inEntry, "the command": r.atTerminal} {
				p := r.proposed(ask(backup.RestoreContent{Session: name, To: "~/restored"}))
				if !strings.Contains(p.Statement, id+".jsonl") {
					t.Errorf("%s, by %s:\n%s", name, by, p.Statement)
				}
			}
		}
	}
	// Its text is short; what it is of, by which two restores are the same, is whole.
	p := r.proposed(r.inEntry(backup.RestoreContent{Session: "w0", To: "~/restored"}))
	if p.Target != "session attic/web/1" || !strings.HasPrefix(p.What, "restore session web/1 (") || !strings.HasPrefix(p.Statement, "Restore session web/1 (") {
		t.Errorf("of %q: %s\n%s", p.Target, p.What, p.Statement)
	}
	for _, name := range []string{"shed/web/1", "web/3", "box/web"} {
		if a := r.inEntry(backup.RestoreContent{Session: name}); a.OK || !strings.Contains(a.Error.Message, name) {
			t.Errorf("%s: %+v", name, a.Error)
		}
	}
}

func TestAReplacedLinkIsNamedAsOneAndKept(t *testing.T) {
	r := newRestoring(t, 1)
	elsewhere := filepath.Join(r.h.Layout.Home, "elsewhere.jsonl")
	write(t, elsewhere, "mine\n")
	must(t, os.Remove(r.transcripts[0]))
	must(t, os.Symlink(elsewhere, r.transcripts[0]))
	p := r.proposed(r.inEntry(backup.RestoreContent{Session: "w0"}))
	if !strings.Contains(p.Statement, "\nFile: "+r.home(r.transcripts[0])+" (a link is there now)\n") {
		t.Errorf("the statement:\n%s", p.Statement)
	}
	if st := r.confirmed(p.ID); st.State != "applied" {
		t.Fatalf("%s: %s", st.State, st.Reason)
	}
	r.holds(elsewhere, "mine\n")
	r.holds(r.transcripts[0], "old\n")
	if to, err := os.Readlink(filepath.Join(filepath.Dir(r.transcripts[0]), r.beside()[0])); to != elsewhere {
		t.Errorf("the link is not kept: %q %v", to, err)
	}
}

// Of a folder with a session at work the files of that one are left out, by the time
// of the question and by that of the yes; the session that asks is one of the entry's.
func TestTheFilesOfASessionInProgressAreLeftOut(t *testing.T) {
	r := newRestoring(t, 3)
	for _, tr := range append(slices.Clone(r.transcripts), r.entry) {
		write(t, tr, "newer\n")
	}
	r.state("w0", true)
	p := r.proposed(r.inEntry(backup.RestoreContent{Folder: "web"}))
	if !strings.HasPrefix(p.Statement, "Restore folder web (3 files) to its original place and replace 2 files there.") ||
		!strings.Contains(p.Statement, "\nLeft out, in progress: session web/1 (1 file)") {
		t.Errorf("the statement:\n%s", p.Statement)
	}
	r.state("w0", false)
	r.state("w1", true)
	st := r.confirmed(p.ID)
	if st.State != "applied" || !strings.HasSuffix(st.Outcome, " Left out, since in progress: session web/1 (1 file) and session web/2 (1 file).") {
		t.Errorf("%s: %s %s", st.State, st.Outcome, st.Reason)
	}
	for i, want := range []string{"newer\n", "newer\n", "old\n"} {
		r.holds(r.transcripts[i], want)
	}

	p = r.proposed(r.inEntry(backup.RestoreContent{Session: "w0"}))
	r.state("w0", true)
	if st := r.confirmed(p.ID); st.State != "failed" || !strings.Contains(st.Reason, "is in progress") {
		t.Errorf("%s: %s", st.State, st.Reason)
	}
	r.holds(r.transcripts[0], "newer\n")

	r.state("e1", true)
	if e := failure(t, r.inEntry(backup.RestoreContent{Folder: "entry"})); e.Message !=
		"The backed-up files of the entry all belong to sessions in progress, which a restore in place leaves out; give the field to, another path, to restore elsewhere." {
		t.Errorf("the entry at work: %s", e.Message)
	}
	p = r.proposed(r.inEntry(backup.RestoreContent{Folder: "entry", To: "~/restored"}))
	if st := r.confirmed(p.ID); st.Outcome != "The entry is restored to ~/restored." {
		t.Errorf("%s: %s %s", st.State, st.Outcome, st.Reason)
	}
	r.holds(r.entry, "newer\n")
}

// While the sessions' records do not read, nobody knows which are in progress.
func TestARestoreWaitsForTheSessionsRecords(t *testing.T) {
	r := newRestoring(t, 1)
	write(t, r.transcripts[0], "newer\n")
	p := r.proposed(r.inEntry(backup.RestoreContent{Folder: "web"}))
	r.w.readErr = os.ErrDeadlineExceeded
	if a := r.inEntry(backup.RestoreContent{Folder: "web"}); a.OK {
		t.Error("a restore was proposed")
	}
	if st := r.confirmed(p.ID); st.State != "applying" {
		t.Errorf("%s: %s", st.State, st.Reason)
	}
	r.holds(r.transcripts[0], "newer\n")
	r.w.readErr = nil
	r.h.Advance(time.Minute)
	if st := r.stateOf(p.ID); st.State != "applied" {
		t.Errorf("%s: %s", st.State, st.Reason)
	}
}

func TestARefusedUndoingOfARestoreSaysHowToHaveTheStateOfBefore(t *testing.T) {
	r := newRestoring(t, 2)
	write(t, r.transcripts[0], "newer\n")
	undo := func(id string) string {
		b, _ := json.Marshal(change.RevertContent{ID: id})
		return failure(t, r.h.Tool(core.EntryFolder, "s1", coredecl.ToolPropose, change.ProposeArgs{Kind: change.KindRevert, Content: b})).Message
	}
	p := r.proposed(r.inEntry(backup.RestoreContent{Session: "w0"}))
	r.confirmed(p.ID)
	kept := r.beside()[0]
	stamp := kept[strings.Index(kept, ".pre-restore-"):]
	if got, want := undo(p.ID), p.ID+" cannot be undone by a revert. The file it replaced is kept as "+r.home(r.transcripts[0])+stamp+
		". To have it back, rename it to its name without "+stamp+"."; got != want {
		t.Errorf("%s\nwant\n%s", got, want)
	}
	must(t, os.Remove(r.transcripts[1]))
	p = r.proposed(r.inEntry(backup.RestoreContent{Session: "w1"}))
	r.confirmed(p.ID)
	if got, want := undo(p.ID), p.ID+" cannot be undone by a revert. It replaced no file; to be without what it wrote, delete "+r.home(r.transcripts[1])+"."; got != want {
		t.Errorf("%s\nwant\n%s", got, want)
	}
}

// Two restores of different things both stand; of the same thing at the same place the
// newer one counts.
func TestRestoresOfDifferentThingsBothStand(t *testing.T) {
	r := newRestoring(t, 2)
	for _, tr := range r.transcripts {
		must(t, os.Remove(tr))
	}
	first := r.proposed(r.inEntry(backup.RestoreContent{Session: "w0"}))
	second := r.proposed(r.inEntry(backup.RestoreContent{Session: "w1"}))
	all := r.proposed(r.inEntry(backup.RestoreContent{Folder: "web"}))
	newer := r.proposed(r.inEntry(backup.RestoreContent{Session: "box/web/2"}))
	if !strings.Contains(newer.Statement, "\nReplaces: "+second.ID) || strings.Contains(newer.Statement, first.ID) {
		t.Errorf("the statement:\n%s", newer.Statement)
	}
	for _, id := range []string{first.ID, all.ID, newer.ID} {
		if st := r.confirmed(id); st.State != "applied" {
			t.Errorf("%s: %s", st.State, st.Reason)
		}
	}
	if len(r.beside()) > 0 {
		t.Errorf("kept, though each file was there already: %v", r.beside())
	}
}

// A restore that the end of the warden cut off is told by the next one: what is in
// place, what is not, and nothing is written any more.
func TestARestoreThatWasCutOffSaysWhatStands(t *testing.T) {
	for name, c := range map[string]struct {
		undone int // of the three files it was to replace, how many are as before again
		state  string
		reason string
	}{
		"before the first file": {3, "failed", "nestbox was stopped while it restored; nothing was changed. Ask for the restore again; it then states what it replaces now."},
		"after the first":       {2, "failed", "nestbox was stopped while it restored; 2 of 4 files are in place, what they replaced is kept with STAMP added to its name. Not restored: T1 and T2. Ask for the restore again for the rest."},
		"after the last":        {0, "applied", ""},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRestoring(t, 3)
			for _, tr := range r.transcripts {
				write(t, tr, "newer\n")
			}
			p := r.proposed(r.inEntry(backup.RestoreContent{Folder: "web"}))
			r.confirmed(p.ID)
			kept := r.beside()
			stamp := kept[0][strings.Index(kept[0], ".pre-restore-"):]
			must(t, r.w.c.Tx(func(tx *store.Tx) error {
				rec, err := confirm.Get(tx.Tx, p.ID)
				rec.State, rec.Progress, rec.AppliedAt = confirm.Applying, "started", time.Time{}
				if err != nil {
					return err
				}
				return confirm.Save(tx.Tx, rec)
			}))
			for i := 3 - c.undone; i < 3; i++ {
				must(t, os.Rename(r.transcripts[i]+stamp, r.transcripts[i]))
				write(t, filepath.Join(filepath.Dir(r.transcripts[i]), ".nestbox-restore-"+strings.TrimPrefix(stamp, ".pre-restore-")+"-"+strconv.Itoa(i)), "ol")
			}
			mine := filepath.Join(filepath.Dir(r.memory), ".MEMORY.md.restore-notes")
			write(t, mine, "mine\n")
			r.h.Restart()
			r.h.Settle()
			r.holds(mine, "mine\n")
			st := r.stateOf(p.ID)
			want := strings.NewReplacer("STAMP", stamp, "T1", r.home(r.transcripts[1]), "T2", r.home(r.transcripts[2])).Replace(c.reason)
			if st.State != c.state || st.Reason != want {
				t.Errorf("%s: %s\nwant\n%s", st.State, st.Reason, want)
			}
			if left := r.beside(); len(left) != 3-c.undone {
				t.Errorf("left behind: %v", left)
			}
			for i, tr := range r.transcripts {
				r.holds(tr, map[bool]string{true: "old\n", false: "newer\n"}[i < 3-c.undone])
			}
		})
	}
}

// A file that is written on after the restore put it in place, before the next warden
// looks, was replaced all the same.
func TestACutOffRestoreCountsAFileThatWentOnSince(t *testing.T) {
	r := newRestoring(t, 2)
	for _, tr := range r.transcripts {
		write(t, tr, "newer\n")
	}
	p := r.proposed(r.inEntry(backup.RestoreContent{Folder: "web"}))
	r.confirmed(p.ID)
	kept := r.beside()
	stamp := kept[0][strings.Index(kept[0], ".pre-restore-"):]
	r.cutOff(p.ID, nil)
	must(t, os.Rename(r.transcripts[1]+stamp, r.transcripts[1]))
	write(t, r.transcripts[0], "old\nand on\n")
	r.h.Restart()
	r.h.Settle()
	st := r.stateOf(p.ID)
	if want := "nestbox was stopped while it restored; 2 of 3 files are in place, what they replaced is kept with " + stamp +
		" added to its name. Not restored: " + r.home(r.transcripts[1]) + ". Ask for the restore again for the rest."; st.Reason != want {
		t.Errorf("%s\nwant\n%s", st.Reason, want)
	}
	r.holds(r.transcripts[0]+stamp, "newer\n")
}

// Of a restore that 0.4.1 began nobody knows which files it kept.
func TestACutOffRestoreOfAVersionBeforeSaysThatWhatItReplacedStays(t *testing.T) {
	r := newRestoring(t, 2)
	write(t, r.transcripts[0], "newer\n")
	p := r.proposed(r.inEntry(backup.RestoreContent{Folder: "web"}))
	r.confirmed(p.ID)
	r.cutOff(p.ID, []string{"stamp", "written", "kept"})
	must(t, os.Remove(r.transcripts[0]))
	write(t, filepath.Join(filepath.Dir(r.transcripts[0]), ".w0.jsonl.restore-123"), "ol")
	r.h.Restart()
	r.h.Settle()
	st := r.stateOf(p.ID)
	if st.State != "failed" || st.Reason != "nestbox was stopped while it restored; the files that were written stay, and those that were replaced, "+
		"with .pre-restore-<time> added to their names. Ask for the restore again for the rest." {
		t.Errorf("%s: %s", st.State, st.Reason)
	}
	if left := r.beside(); len(left) != 1 || !strings.Contains(left[0], ".pre-restore-") {
		t.Errorf("beside: %v", left)
	}
}

// cutOff makes of an applied restore one that a warden began and did not end, without
// these of its details.
func (r *restoring) cutOff(id string, without []string) {
	must(r.t, r.w.c.Tx(func(tx *store.Tx) error {
		rec, err := confirm.Get(tx.Tx, id)
		if err != nil {
			return err
		}
		rec.State, rec.Progress, rec.AppliedAt = confirm.Applying, "started", time.Time{}
		var d map[string]json.RawMessage
		if err := json.Unmarshal([]byte(rec.Details), &d); err != nil {
			return err
		}
		for _, name := range without {
			delete(d, name)
		}
		b, _ := json.Marshal(d)
		rec.Details = string(b)
		return confirm.Save(tx.Tx, rec)
	}))
}

// A restore holds a restart back while it writes, and does not begin while a switch of
// versions is under way, whose end would cut it off.
func TestARestoreIsNotCutOffByARestart(t *testing.T) {
	r := newRestoring(t, 1)
	write(t, r.transcripts[0], "newer\n")
	p := r.proposed(r.inEntry(backup.RestoreContent{Session: "w0"}))
	j := &switchlog.Journal{ID: "sw-1", Caller: switchlog.CallerUpdate, Kind: switchlog.KindRolling, From: "1.0.0", To: "1.1.0", Driver: &switchlog.Driver{PID: 1}}
	j.Begin(switchlog.StageKeeper, r.h.Clock.Now())
	r.h.SwitchGoesTo(j)
	if !r.w.c.Facts().JobsWait() {
		t.Fatal("no switch is under way")
	}
	if st := r.confirmed(p.ID); st.State != "applying" || !strings.Contains(st.Reason, "waits for the switch") {
		t.Errorf("%s: %s", st.State, st.Reason)
	}
	r.h.Advance(5 * time.Minute) // as long as two trials take: it waits, and nothing failed
	if n := len(r.h.EventsOf("change_apply_stalled")); n != 0 {
		t.Errorf("%d events tell of a change that fails", n)
	}
	r.holds(r.transcripts[0], "newer\n")
	j.End(switchlog.OutcomeDone, "", "", r.h.Clock.Now())
	r.h.SwitchGoesTo(j)
	r.w.blocks = nil
	r.h.Advance(time.Minute)
	if st := r.stateOf(p.ID); st.State != "applied" || !slices.Equal(r.w.blocks, []bool{true, false}) {
		t.Errorf("%s: %s; held back %v", st.State, st.Reason, r.w.blocks)
	}
}

func TestARestoreToADestinationThatWasChangedSinceChangesNothing(t *testing.T) {
	r := newRestoring(t, 1)
	write(t, r.transcripts[0], "newer\n")
	p := r.proposed(r.inEntry(backup.RestoreContent{Session: "w0"}))
	other := filepath.Join(r.h.Layout.Home, "other")
	must(t, os.Rename(r.dest, other))
	must(t, os.Symlink(other, r.dest))
	r.w.settings(r.h, "[backup]\ndestination = \""+other+"\"\n", "")
	if st := r.confirmed(p.ID); st.State != "failed" || !strings.HasPrefix(st.Reason, "the backup destination was changed since; nothing was restored.") {
		t.Errorf("%s: %s", st.State, st.Reason)
	}
	r.holds(r.transcripts[0], "newer\n")
}

// What changes while the copies are made, or while others are put in place, is not
// written over either.
func TestARestoreLooksAgainBeforeItWrites(t *testing.T) {
	for name, c := range map[string]struct {
		point  string
		time   int // the how manieth of that name
		change int // which transcript changes then
		then   []string
		reason string
	}{
		"one that is replaced, while the copies are made":  {"staged", 1, 1, []string{"newer\n", "newest\n", ""}, "; nothing was changed."},
		"one that was not there, while the others are put": {"next", 3, 2, []string{"old\n", "old\n", "newest\n"}, "; 3 of 4 files are in place"},
		"one that was not there, in the last moment":       {"kept", 3, 2, []string{"old\n", "old\n", "newest\n"}, "; 3 of 4 files are in place"},
	} {
		t.Run(name, func(t *testing.T) {
			var r *restoring
			times := 0
			r = newRestoring(t, 3, backup.WithAtRestore(func(point string) {
				if point == c.point {
					if times++; times == c.time {
						_ = os.WriteFile(r.transcripts[c.change], []byte("newest\n"), 0o600)
					}
				}
			}))
			write(t, r.transcripts[0], "newer\n")
			write(t, r.transcripts[1], "newer\n")
			must(t, os.Remove(r.transcripts[2]))
			st := r.confirmed(r.proposed(r.inEntry(backup.RestoreContent{Folder: "web"})).ID)
			if st.State != "failed" || !strings.HasPrefix(st.Reason, r.home(r.transcripts[c.change])+" is not as it was when this restore was stated"+c.reason) {
				t.Errorf("%s: %s", st.State, st.Reason)
			}
			for i, want := range c.then {
				r.holds(r.transcripts[i], want)
			}
		})
	}
}

// At no moment is there no file at a place that had one.
func TestAReplacedFileIsAlwaysThere(t *testing.T) {
	var r *restoring
	gone := 0
	r = newRestoring(t, 1, backup.WithAtRestore(func(string) {
		if _, err := os.Stat(r.transcripts[0]); err != nil {
			gone++
		}
	}))
	write(t, r.transcripts[0], "newer\n")
	if st := r.confirmed(r.proposed(r.inEntry(backup.RestoreContent{Session: "w0"})).ID); st.State != "applied" || gone > 0 {
		t.Errorf("%s: %s; gone %d times", st.State, st.Reason, gone)
	}
}

// A path that is a file in one backup and a folder in another is restored as the
// newer one has it, and the other is named.
func TestTheNewerBackupDecidesWhatAPathIs(t *testing.T) {
	r := newRestoring(t, 1)
	topics := filepath.Join(filepath.Dir(r.memory), "topics")
	write(t, topics, "a file\n")
	r.h.Call(coretest.Terminal(), true, backup.OpBackupNow, nil)
	r.h.Advance(time.Minute)
	must(t, os.Remove(topics))
	write(t, filepath.Join(topics, "a.md"), "in a folder\n")
	r.h.Call(coretest.Terminal(), true, backup.OpBackupNow, nil)
	must(t, os.RemoveAll(filepath.Dir(r.memory)))
	p := r.proposed(r.inEntry(backup.RestoreContent{Folder: "web"}))
	if !strings.Contains(p.Statement, "\nNot restored, a newer backup has a file or a folder in its place: "+r.home(topics)) {
		t.Errorf("the statement:\n%s", p.Statement)
	}
	if st := r.confirmed(p.ID); st.State != "applied" || !strings.HasSuffix(st.Outcome, " Not restored: "+r.home(topics)+".") {
		t.Errorf("%s: %s %s", st.State, st.Outcome, st.Reason)
	}
	r.holds(filepath.Join(topics, "a.md"), "in a folder\n")
}

func TestUndoingARestoreNamesWhatItAddedToo(t *testing.T) {
	r := newRestoring(t, 2)
	write(t, r.transcripts[0], "newer\n")
	must(t, os.Remove(r.transcripts[1]))
	p := r.proposed(r.inEntry(backup.RestoreContent{Folder: "web"}))
	r.confirmed(p.ID)
	e := failure(t, r.h.Call(coretest.Terminal(), true, change.KindRevert, change.RevertContent{ID: p.ID}))
	if !strings.Contains(e.Message, "The file it replaced is kept as ") ||
		!strings.HasSuffix(e.Message, " Where no file was it wrote "+r.home(r.transcripts[1])+"; to be without them, delete them.") {
		t.Errorf("%s", e.Message)
	}
}

// Of a backup that is given up the copies stay that a kept one names: a session that
// has not changed since is restored from there by the newest.
func TestASessionIsRestoredFromTheCopyInABackupThatWasGivenUp(t *testing.T) {
	r := newRestoring(t, 2) // the first backup, of w0, w1 and more, each "old"
	r.w.settings(r.h, "[backup]\ndestination = \""+r.dest+"\"\nkeep_count = 2\nkeep_age = \"1h\"\n", "")
	for _, text := range []string{"newer\n", "newest\n"} {
		r.h.Advance(2 * time.Hour)
		write(t, r.transcripts[1], text)
		if a := r.h.Call(coretest.Terminal(), true, backup.OpBackupNow, nil); !a.OK {
			t.Fatalf("backup now: %+v", a.Error)
		}
	}
	dirs := runDirs(t, r.dest)
	if len(dirs) != 3 {
		t.Fatalf("run folders %v, want the first one's too", dirs)
	}
	first := filepath.Join(r.dest, "box", dirs[0])
	in := func(run, transcript string) string {
		rel, err := filepath.Rel(r.h.Layout.ConfigDir, transcript)
		must(t, err)
		return filepath.Join(run, rel)
	}
	r.holds(filepath.Join(first, "manifest.json"), "")
	r.holds(in(first, r.transcripts[1]), "")
	r.holds(in(first, r.transcripts[0]), "old\n")
	for _, later := range dirs[1:] {
		r.holds(in(filepath.Join(r.dest, "box", later), r.transcripts[0]), "") // copied once only
	}

	must(t, os.Remove(r.transcripts[0]))
	p := r.proposed(r.atTerminal(backup.RestoreContent{Session: "w0"}))
	if st := r.confirmed(p.ID); st.State != "applied" {
		t.Errorf("the restore: %+v", st)
	}
	r.holds(r.transcripts[0], "old\n")
	r.holds(r.transcripts[1], "newest\n")
}

// A new version on trial, which no journal names, is waited for in the same way.
func TestARestoreWaitsForATrial(t *testing.T) {
	r := newRestoring(t, 1)
	write(t, r.transcripts[0], "newer\n")
	p := r.proposed(r.inEntry(backup.RestoreContent{Session: "w0"}))
	r.w.jobs.Set(jobs.Switch, true)
	r.h.Settle()
	if st := r.confirmed(p.ID); st.State != "applying" {
		t.Errorf("%s: %s", st.State, st.Reason)
	}
	r.holds(r.transcripts[0], "newer\n")
	r.w.jobs.Set(jobs.Switch, false)
	r.h.Advance(time.Minute)
	if st := r.stateOf(p.ID); st.State != "applied" {
		t.Errorf("after it %s: %s", st.State, st.Reason)
	}
}

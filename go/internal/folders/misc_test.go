package folders_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nestbox/internal/core"
	"nestbox/internal/folders"
	"nestbox/internal/fsx"
	"nestbox/internal/ipc"
	"nestbox/internal/store"
)

func TestTheEntryHasItsWorkingFolderBesideTheDataAndEachServiceGetsItsFolderAndRole(t *testing.T) {
	w := newWorld(t)
	lay := w.h.Layout
	note, err := os.ReadFile(filepath.Join(lay.Entry, "CLAUDE.md"))
	if err != nil || !strings.Contains(string(note), "host entry") {
		t.Fatalf("CLAUDE.md: %q, %v", note, err)
	}
	if filepath.Dir(lay.Entry) != filepath.Dir(lay.Data) || strings.HasPrefix(lay.Entry, lay.Data+"/") {
		t.Fatalf("the entry folder %s is not beside the data location %s", lay.Entry, lay.Data)
	}
	os.WriteFile(filepath.Join(lay.Entry, "CLAUDE.md"), []byte("mine"), 0o600)
	w.h.Restart()
	if b, _ := os.ReadFile(filepath.Join(lay.Entry, "CLAUDE.md")); string(b) != "mine" {
		t.Fatal("a CLAUDE.md that was there was overwritten")
	}
	dir := w.dir("web")
	web := w.add(dir, "")
	entry, _ := w.keeperSpec("entry")
	spec, _ := w.keeperSpec(web)
	if entry.Cwd != lay.Entry || spec.Cwd != dir {
		t.Fatalf("working folders: entry %q, web %q", entry.Cwd, spec.Cwd)
	}
	// The entry runs from the start and is always enabled.
	if !w.running("entry") {
		t.Fatal("the entry does not run")
	}
	// A folder the list does not know has no spec of the module's.
	if specs, missing := w.h.W.Specs(); len(specs) != 2 || len(missing) != 0 {
		t.Fatalf("specs %d missing %v", len(specs), missing)
	}
}

func TestARenamedHostKeepsItsEarlierNamesAndTheStatusKeepsTheNameInUseUntilTheNextStart(t *testing.T) {
	w := newWorld(t)
	names := func() map[string]bool {
		out := map[string]bool{}
		w.c.Tx(func(tx *store.Tx) error {
			rows, err := tx.Query(`SELECT name, current FROM folders_host_names`)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var n string
				var cur int
				rows.Scan(&n, &cur)
				out[n] = cur == 1
			}
			return rows.Err()
		})
		return out
	}
	if got := names(); len(got) != 1 {
		t.Fatalf("names %v", got)
	}
	var first string
	for n := range names() {
		first = n
	}
	os.MkdirAll(filepath.Dir(w.h.Layout.HostSettings()), 0o700)
	if err := os.WriteFile(w.h.Layout.HostSettings(), []byte("schema = 2\nhost_name = \"studio\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := w.c.SettingsFiles().Reload(); err != nil {
		t.Fatal(err)
	}
	w.h.Settle()
	got := names()
	if len(got) != 2 || !got["studio"] || got[first] {
		t.Fatalf("names %v (first %q)", got, first)
	}
	// The warden names the host in its addresses as it did at its start;
	// the status shows that name, not the setting just edited.
	if got := w.c.Status().Host["host"].Value; got != w.c.Host() || got == "studio" {
		t.Fatalf("host %v, in use %q", got, w.c.Host())
	}
	// A name that is not valid is not taken up.
	os.WriteFile(w.h.Layout.HostSettings(), []byte("schema = 2\nhost_name = \"Not Valid\"\n"), 0o600)
	if _, err := w.c.SettingsFiles().Reload(); err == nil {
		t.Fatal("an invalid host name was read")
	}
}

func TestTrustRefusedOnceIsWrittenAgainAndTwiceNeedsAPerson(t *testing.T) {
	w := newWorld(t)
	dir := w.dir("web")
	web := w.add(dir, "")
	w.writeGlobal("{}") // Claude Code dropped the key
	w.c.Notify(core.NotifyTrustRefused, web)
	w.h.Settle()
	if !trustedIn(w.readGlobal(), dir) {
		t.Fatal("the trust was not written again")
	}
	if len(w.h.EventsOf("folder_needs_action")) != 0 {
		t.Fatal("an event after the first refusal")
	}
	w.c.Notify(core.NotifyTrustRefused, web)
	w.h.Settle()
	evs := w.h.EventsOf("folder_needs_action")
	if len(evs) != 1 || evs[0].Folder != web {
		t.Fatalf("events %+v", evs)
	}
	_, _, holds := w.h.Keeper.State()
	if len(holds) != 1 || holds[0].Reason != "trust_refused" {
		t.Fatalf("holds %v", holds)
	}
	// Disabling and enabling the folder tries its service again.
	w.do(folders.KindState, folders.StateContent{Folder: web, State: "disabled", Now: true})
	w.do(folders.KindState, folders.StateContent{Folder: web, State: "enabled"})
	if _, _, holds := w.h.Keeper.State(); len(holds) != 0 || !w.running(web) {
		t.Fatalf("holds %v, running %v", holds, w.running(web))
	}
	if evs := w.h.EventsOf("folder_needs_action"); evs[0].State == "open" {
		t.Fatal("the event stays open")
	}
}

// The host entry's service too: its trust, which install wrote, is
// written again after a first untrusted exit, and only a second one, the
// trust being in place, is a refusal that needs a person. The first is not
// logged as a refusal.
func TestTheEntrysTrustRefusedOnceIsWrittenAgainAndTwiceNeedsAPerson(t *testing.T) {
	w := newWorld(t)
	w.writeGlobal("{}")
	w.c.Notify(core.NotifyTrustRefused, core.EntryFolder)
	w.h.Settle()
	key, err := fsx.TrustKey(w.h.Layout.Entry)
	if err != nil {
		t.Fatal(err)
	}
	if !trustedIn(w.readGlobal(), key) {
		t.Fatalf("the entry's trust was not written again: %s", w.readGlobal())
	}
	if len(w.h.EventsOf("folder_needs_action")) != 0 || len(w.h.Logs.Find("", "folders.trust_refused", "", "")) != 0 {
		t.Fatal("the first untrusted exit counted as a refusal")
	}
	w.c.Notify(core.NotifyTrustRefused, core.EntryFolder)
	w.h.Settle()
	evs := w.h.EventsOf("folder_needs_action")
	if len(evs) != 1 || evs[0].Folder != core.EntryFolder {
		t.Fatalf("events %+v", evs)
	}
	if len(w.h.Logs.Find("", "folders.trust_refused", "", "")) != 1 {
		t.Fatal("the refusal is not logged")
	}
}

func TestARestartAskedForOnAFolderHeldForARefusedTrustReleasesItForOneStartAndARefusalHoldsItAgain(t *testing.T) {
	w := newWorld(t)
	dir := w.dir("web")
	web := w.add(dir, "")
	w.writeGlobal("{}")
	w.c.Notify(core.NotifyTrustRefused, web)
	w.h.Settle()
	w.c.Notify(core.NotifyTrustRefused, web)
	w.h.Settle()
	if _, _, holds := w.h.Keeper.State(); len(holds) != 1 {
		t.Fatalf("holds %v", holds)
	}
	// The user accepted the trust question since; a restart is asked for.
	w.c.Notify(core.NotifyRestartHeld, web)
	w.h.Settle()
	if _, _, holds := w.h.Keeper.State(); len(holds) != 0 || !w.running(web) {
		t.Fatalf("holds %v, running %v", holds, w.running(web))
	}
	if evs := w.h.EventsOf("folder_needs_action"); evs[0].State == "open" {
		t.Fatal("the event stays open")
	}
	// Refused again: held again at once, without another rewrite.
	w.c.Notify(core.NotifyTrustRefused, web)
	w.h.Settle()
	if _, _, holds := w.h.Keeper.State(); len(holds) != 1 {
		t.Fatalf("not held again: %v", holds)
	}
}

func TestAWardenRestartedInTheMiddleOfAnAddFinishesItWithoutRepeatingSteps(t *testing.T) {
	w := newWorld(t)
	dir := w.dir("web")
	p, _ := w.propose(folders.KindAdd, folders.AddContent{Path: dir})
	w.writeGlobal("not json")
	w.confirm(p)
	if w.state(p.ID) != "applying" {
		t.Fatalf("state %s", w.state(p.ID))
	}
	w.writeGlobal("{}")
	w.h.Restart()
	if w.state(p.ID) != "applied" || !trustedIn(w.readGlobal(), dir) {
		t.Fatalf("state %s, trust %s", w.state(p.ID), w.readGlobal())
	}
	if n := strings.Count(w.foldersToml(), "\n[[folder]]\n"); n != 1 {
		t.Fatalf("%d entries", n)
	}
	for _, s := range w.h.Keeper.Services() {
		if s.Name == "web" && s.State != ipc.StateRunning {
			t.Fatalf("service %+v", s)
		}
	}
}

func TestADirectlyEditedListIsReadAtStartAndAnUnreadableOneKeepsTheWardenUp(t *testing.T) {
	w := newWorld(t)
	dir := w.dir("hand")
	toml := "schema = 2\n\n[[folder]]\nshort = \"hand\"\npath = \"" + dir + "\"\n\n[[folder]]\nshort = \"off\"\npath = \"" +
		w.dir("off") + "\"\nstate = \"disabled\"\n"
	os.MkdirAll(filepath.Dir(w.h.Layout.FolderSettings()), 0o700)
	os.WriteFile(w.h.Layout.FolderSettings(), []byte(toml), 0o600)
	w.h.Restart()
	if !w.running("hand") || w.running("off") || len(w.disabled()) != 1 {
		t.Fatalf("hand %v off %v disabled %v", w.running("hand"), w.running("off"), w.disabled())
	}
	// Listed by hand, the names are recorded as used: a later add never reuses them.
	if s := w.add(w.dir("x", "hand"), ""); s != "hand-2" {
		t.Fatalf("short %q", s)
	}
	// A state changed in the file by a confirmed direct edit reaches the service.
	os.WriteFile(w.h.Layout.FolderSettings(), []byte(strings.Replace(toml, "short = \"hand\"", "short = \"hand\"\nstate = \"disabled\"", 1)), 0o600)
	if _, err := w.c.SettingsFiles().Reload(); err != nil {
		t.Fatal(err)
	}
	w.h.Settle()
	if w.running("hand") || len(w.disabled()) != 2 {
		t.Fatalf("hand %v disabled %v", w.running("hand"), w.disabled())
	}
	os.WriteFile(w.h.Layout.FolderSettings(), []byte("not = [toml"), 0o600)
	w.h.Restart()
	if !w.running("entry") {
		t.Fatal("the entry does not run with an unreadable list")
	}
}

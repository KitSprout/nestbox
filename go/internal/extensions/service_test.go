package extensions_test

import (
	"cmp"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/records"
	"nestbox/internal/core/services"
	"nestbox/internal/coretest"
	"nestbox/internal/coretest/extdir"
	"nestbox/internal/decl"
	"nestbox/internal/extensions"
	"nestbox/internal/extensions/listing"
	"nestbox/internal/extform"
	"nestbox/internal/ipc"
	"nestbox/internal/manifest"
	"nestbox/internal/store"
)

// world gives the folders' services an environment, as the modules that
// build their launch specs do.
type world struct {
	*coretest.Harness
	t *testing.T
	c core.Core
	// plugin is a variable of the inherited environment; "" while that is not
	// read.
	plugin string
	path   string // PATH, where it is not /bin
	claude string // the Claude Code of the folders' services; "" for none
	// stopped says that chat's service did not run when the warden was cut off.
	stopped bool
	mod     *extensions.Module
	// takes is how long workers take, by their names.
	takes   map[string]time.Duration
	read    int  // how many lines for its program were looked at
	through *int // the changes are cut off once so many of their workers are through; nil: never
}

func (w *world) Name() string         { return "world" }
func (w *world) Declare(d *decl.Decl) {}
func (w *world) Start(c core.Core) error {
	w.c = c
	if w.plugin != "" {
		w.environ()
	}
	c.Contribute(core.FolderReader(func(*store.Tx) (records.FolderRecords, error) {
		return records.FolderRecords{Known: []records.KnownFolder{{Short: "docs", Path: "/x/docs"}}}, nil
	}))
	c.Contribute(core.SpecPart(func(folder string, d *core.SpecDraft) {
		if folder != "docs" { // which has no launch spec
			d.Exe, d.Cwd = w.claude, "/x/"+folder
		}
	}))
	return nil
}

// environ gives the environment that services inherit, as a read of the login
// shell does.
func (w *world) environ() {
	w.c.Publish(facts.SetEnviron([]string{"PATH=" + cmp.Or(w.path, "/bin"), "HOME=/home/you", "PLUGIN=" + w.plugin}))
	w.c.Services().InvalidateSpecs()
}

func newWorld(t *testing.T) *world {
	t.Helper()
	w := &world{t: t, plugin: "1.0.0", claude: "/opt/claude"}
	w.mod = extensions.New()
	w.Harness = coretest.New(t, coretest.Options{Folders: []string{"web"}, WorkerTakes: func(name string) time.Duration { return w.takes[name] }}, w, w.mod)
	w.Settle()
	return w
}

const name = "pinger"

var service = ipc.Extension(name)

// add installs the extension pinger, with a background service, from a
// folder, as the command line does, and tells the warden.
func (w *world) add(rec extform.Record) {
	w.t.Helper()
	dir := filepath.Join(w.Layout.Home, "pinger")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, manifest.File), []byte(extdir.Head("pinger", "1.0.0", "b")+`,
		"settings": [{"key": "server", "ask": "Server", "default": "one"}],
		"service": {"run": ["sh", "./run.sh", "--quiet"]}}`), 0o600); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "run.sh"), []byte("sleep 1000\n"), 0o700); err != nil {
		w.t.Fatal(err)
	}
	rec.Source = extform.Source{Kind: extform.FromFolder, Address: dir}
	if err := coretest.SaveExtension(w.Layout, "pinger", rec); err != nil {
		w.t.Fatal(err)
	}
	w.changed()
}

// rests stops all that runs of the extension, as a change of its data does, and says
// whether it was stopped.
func (w *world) rests(name string) (stopped bool) {
	w.t.Helper()
	w.mod.StopService(name, func(err error) { stopped = err == nil })
	w.Settle()
	return stopped
}

func (w *world) changed() {
	core.Extensions(w.c).Changed("pinger")
	w.Settle()
}

func (w *world) listed() extform.Listed {
	w.t.Helper()
	var l extform.Listing
	w.Decode(w.Call(coretest.Terminal(), true, extform.OpList, extform.ListArgs{Extension: "pinger"}), &l)
	if len(l.Rows) != 1 {
		w.t.Fatalf("pinger is not listed: %+v", l)
	}
	return l.Rows[0]
}

// lines are what the last run of its service that ended by itself printed.
func (w *world) lines() []string {
	return extensions.Lines(services.LastRun(w.Layout.ServiceLog(service.Parts()), 1000))
}

func TestABackgroundServiceRunsUnderTheKeeperApartFromTheFolders(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.add(extform.Record{ServiceAsked: true})
	specs, disabled, _ := w.Keeper.State()
	spec, ok := specs[service]
	if !ok || len(disabled) > 0 {
		t.Fatalf("the keeper holds %v, disabled %v", specs, disabled)
	}
	dir := filepath.Join(w.Layout.Home, "pinger")
	if spec.Exe != "/bin/sh" || !slices.Equal(spec.Args, []string{filepath.Join(dir, "run.sh"), "--quiet"}) ||
		spec.Cwd != w.Layout.ExtensionData("pinger") {
		t.Errorf("the spec runs %s %v in %s", spec.Exe, spec.Args, spec.Cwd)
	}
	for _, want := range []string{"NESTBOX_EXT_NAME=pinger", "NESTBOX_EXT_CALLER=nestbox", "NESTBOX_EXT_SET_SERVER=one",
		"HOME=/home/you", "PATH=" + filepath.Dir(w.Layout.Bin()) + ":/bin"} {
		if !slices.Contains(spec.Env, want) {
			t.Errorf("the environment has no %s: %v", want, spec.Env)
		}
	}
	if _, err := os.Stat(w.Layout.ExtensionData("pinger")); err != nil {
		t.Errorf("its data folder: %v", err)
	}
	// What goes by folder does not see it.
	f := w.c.Facts()
	if _, ok := f.Service(ipc.Folder(name)); ok || slices.Contains(f.Folders(), name) {
		t.Error("the extension's service is among the folders' services")
	}
	if _, ok := f.Spec(ipc.Folder(name)); ok {
		t.Error("the extension's spec is among the folders' specs")
	}
	if sp, ok := f.Service(ipc.Extension(name)); !ok || sp.State != ipc.StateRunning {
		t.Errorf("its own record holds %+v", sp)
	}
	if _, ok := f.Spec(ipc.Extension(name)); !ok {
		t.Error("its own record holds no spec")
	}
	got, _ := w.W.Specs()
	for _, s := range got {
		if s.Service == service {
			t.Error("the folders' specs hold the extension's")
		}
	}
	if s := w.listed().Service; s == nil || s.State != ipc.StateRunning || s.Since == nil || s.LastEnd != nil {
		t.Errorf("the list shows %+v", s)
	}
}

func TestABackgroundServiceThatKeepsEndingIsAProblemUntilARunLasts(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.add(extform.Record{ServiceAsked: true})
	for i := range listing.ServiceEnds {
		w.Keeper.OutputOf(service, "connecting\n", "refused: bad token\n")
		w.Keeper.ExitOf(service, 2)
		w.Settle()
		if state := w.listed().State; i < listing.ServiceEnds-1 && state != "ok" {
			t.Fatalf("after %d ends the state is %s", i+1, state)
		}
	}
	e := w.listed()
	if e.State != "problem" || !strings.Contains(e.Reason, "keeps ending: refused: bad token") {
		t.Fatalf("the state is %s: %s", e.State, e.Reason)
	}
	end := e.Service.LastEnd
	if end == nil || end.ExitCode == nil || *end.ExitCode != 2 || !slices.Equal(w.lines(), []string{"connecting", "refused: bad token"}) {
		t.Fatalf("the last end is %+v", end)
	}
	if e.Service.State != ipc.StateRunning {
		t.Errorf("SERVICE says %s", e.Service.State)
	}
	// The record outlives the keeper's buffer.
	w.RestartKeeper()
	w.Settle()
	if e := w.listed(); e.Service.LastEnd == nil || len(w.lines()) != 2 {
		t.Errorf("after a restart of the keeper the last end is %+v", e.Service.LastEnd)
	}
	w.Advance(10 * time.Minute)
	if e := w.listed(); e.State != "ok" || e.Service.LastEnd == nil {
		t.Errorf("after a run that lasted the state is %s: %s, its last end %+v", e.State, e.Reason, e.Service.LastEnd)
	}
}

func TestABackgroundServiceTurnedOffStaysStoppedUntilTurnedOn(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.add(extform.Record{ServiceAsked: true, ServiceOff: true})
	if _, disabled, holds := w.Keeper.State(); len(disabled) > 0 || !slices.Equal(holds, heldAs("off")) {
		t.Fatalf("the keeper's holds are %v, its disabled services %v", holds, disabled)
	}
	if w.Keeper.PIDOf(service) != 0 {
		t.Fatal("a service turned off runs")
	}
	w.RestartKeeper()
	w.Settle()
	if w.Keeper.PIDOf(service) != 0 || w.listed().Service.State != ipc.HoldOff {
		t.Fatalf("after a restart of the keeper it runs, or shows %s", w.listed().Service.State)
	}
	w.add(extform.Record{ServiceAsked: true})
	if w.Keeper.PIDOf(service) == 0 || w.listed().Service.State != ipc.StateRunning {
		t.Fatal("turned on, it does not run")
	}
	if _, _, holds := w.Keeper.State(); len(holds) > 0 {
		t.Errorf("turned on, it is held: %v", holds)
	}
}

// heldAs is what the keeper is told of the extension's service held for why.
func heldAs(why string) []ipc.Hold {
	return []ipc.Hold{{Service: service, Module: extensions.Name, Reason: why}}
}

// away saves the extension's record as the command line does while no warden
// runs, and starts the warden again.
func (w *world) away(rec extform.Record) {
	w.t.Helper()
	rec.Source = extform.Source{Kind: extform.FromFolder, Address: filepath.Join(w.Layout.Home, "pinger")}
	if err := coretest.SaveExtension(w.Layout, "pinger", rec); err != nil {
		w.t.Fatal(err)
	}
	w.Restart()
	w.Settle()
}

// Turned off, or on again, while no warden runs: the next one holds the service
// and stops it, or lets it go.
func TestAServiceTurnedOffWhileTheWardenWasAwayIsHeldAndStopped(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.add(extform.Record{ServiceAsked: true})
	w.away(extform.Record{ServiceAsked: true, ServiceOff: true})
	if _, _, holds := w.Keeper.State(); !slices.Equal(holds, heldAs("off")) || w.Keeper.PIDOf(service) != 0 {
		t.Errorf("turned off it runs as %d, held %v", w.Keeper.PIDOf(service), holds)
	}
	w.away(extform.Record{ServiceAsked: true})
	if _, _, holds := w.Keeper.State(); len(holds) > 0 || w.Keeper.PIDOf(service) == 0 {
		t.Errorf("turned on it runs as %d, held %v", w.Keeper.PIDOf(service), holds)
	}
}

// The warden can end between the hold and the stop: the service runs on, held,
// and is stopped once the next warden hears of it.
func TestAHeldServiceThatRunsIsStopped(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.add(extform.Record{ServiceAsked: true, ServiceOff: true})
	sent := len(w.Keeper.Sent(ipc.TypeStop))
	w.Keeper.Report(ipc.ServiceProc{Service: service, State: ipc.StateRunning, PID: 71})
	w.Settle()
	stops := w.Keeper.Sent(ipc.TypeStop)[sent:]
	if len(stops) != 1 || stops[0].Service != service || stops[0].Mode != ipc.StopGraceful {
		t.Errorf("stopped by %+v", stops)
	}
}

// A service turned off is stopped and nothing else, however long it takes to end:
// a restart asked for meanwhile would start it again.
func TestAServiceTurnedOffIsNotAskedToRestartWhileItStops(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.add(extform.Record{ServiceAsked: true})
	w.Keeper.Lingers = true
	w.add(extform.Record{ServiceAsked: true, ServiceOff: true})
	w.changed()
	if n := len(w.Keeper.Sent(ipc.TypeRestart)); n != 0 {
		t.Errorf("%d restarts were asked for", n)
	}
	w.Keeper.EndStopped()
	w.Settle()
	if w.Keeper.PIDOf(service) != 0 {
		t.Error("it runs again")
	}
}

// A stop that the keeper did not take is sent again.
func TestARefusedStopOfAHeldServiceIsSentAgain(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.add(extform.Record{ServiceAsked: true})
	w.Keeper.Refusals = map[string]*ipc.Message{ipc.TypeStop: {Code: "busy", Error: "not now"}}
	w.add(extform.Record{ServiceAsked: true, ServiceOff: true})
	if w.Keeper.PIDOf(service) == 0 {
		t.Fatal("it was stopped all the same")
	}
	w.Keeper.Refusals = nil
	w.Advance(time.Minute)
	if w.Keeper.PIDOf(service) != 0 {
		t.Error("it runs on, held")
	}
}

// The author changes the manifest in place to one that asks for what this nestbox does
// not run yet: the service that runs is stopped and stays so until the manifest is one
// that it runs whole.
func TestAServiceOfAnExtensionThatIsNotRunYetIsStoppedAndHeld(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.add(extform.Record{ServiceAsked: true})
	if w.Keeper.PIDOf(service) == 0 {
		t.Fatal("it does not run")
	}
	file := filepath.Join(w.Layout.Home, "pinger", manifest.File)
	was, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	write := func(text string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		w.Restart()
		w.Settle()
	}
	stopped := func(when string) {
		t.Helper()
		if _, _, holds := w.Keeper.State(); w.Keeper.PIDOf(service) != 0 || !slices.Equal(holds, heldAs("not_run")) {
			t.Errorf("%s it runs as %d, held %v", when, w.Keeper.PIDOf(service), holds)
		}
	}
	// Another manifest of interface 2 that cannot be used, or of a number that is
	// not served, is the same; and a change of the extension stops it, too.
	for _, other := range []string{`"interface": 2, "zebra": 1`, `"interface": 2, "messages": {"send": "s"}, "fetch": {"timing": {"every": "1h"}, "run": ["sh"]}`, `"interface": 3`} {
		if err := os.WriteFile(file, []byte(strings.Replace(string(was), extdir.Interface, other, 1)), 0o600); err != nil {
			t.Fatal(err)
		}
		w.changed()
		stopped("changed to " + other)
		write(string(was))
		if w.Keeper.PIDOf(service) == 0 {
			t.Fatal("back on interface 1 it does not run")
		}
	}
	write(strings.Replace(string(was), extdir.Interface, `"interface": 2, "messages": {"send": "s"}, "fetch": {"timing": {"every": "1h"}, "run": ["sh"]}`, 1))
	stopped("asking for messages on interface 2")
	if e := w.listed(); e.State != "problem" || e.Reason != "it asks for fetch, which this version of nestbox does not run yet" {
		t.Errorf("it is listed as %s: %s", e.State, e.Reason)
	}
	write("{")
	stopped("with a manifest that does not read after that")
	write(string(was))
	if _, _, holds := w.Keeper.State(); len(holds) > 0 || w.Keeper.PIDOf(service) == 0 {
		t.Errorf("back on interface 1 it runs as %d, held %v", w.Keeper.PIDOf(service), holds)
	}
}

// What the extension's folder holds is not known while its manifest does not
// read: a service held stays held. With the extension the hold goes.
func TestAHoldOnAServiceEndsByTheUsersChoiceOrWithTheExtension(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.add(extform.Record{})
	if _, _, holds := w.Keeper.State(); !slices.Equal(holds, heldAs("not_allowed")) {
		t.Fatalf("not allowed yet it is held as %v", holds)
	}
	file := filepath.Join(w.Layout.Home, "pinger", manifest.File)
	if err := os.WriteFile(file, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	w.changed()
	w.Restart()
	w.Settle()
	if _, _, holds := w.Keeper.State(); !slices.Equal(holds, heldAs("not_allowed")) || w.Keeper.PIDOf(service) != 0 {
		t.Errorf("with a manifest that does not read it runs as %d, held %v", w.Keeper.PIDOf(service), holds)
	}
	w.add(extform.Record{ServiceAsked: true, ServiceOff: true})
	if _, _, holds := w.Keeper.State(); !slices.Equal(holds, heldAs("off")) {
		t.Errorf("turned off it is held as %v", holds)
	}
	// Turned on again: the record says so, whether or not the folder reads.
	if err := os.WriteFile(file, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	w.away(extform.Record{ServiceAsked: true})
	if _, _, holds := w.Keeper.State(); len(holds) > 0 || w.Keeper.PIDOf(service) == 0 {
		t.Errorf("turned on with a manifest that does not read it runs as %d, held %v", w.Keeper.PIDOf(service), holds)
	}
	w.add(extform.Record{ServiceAsked: true, ServiceOff: true})
	if err := os.WriteFile(w.Layout.ExtensionRecord("pinger"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	w.Restart()
	w.Settle()
	if _, _, holds := w.Keeper.State(); !slices.Equal(holds, heldAs("off")) || w.Keeper.PIDOf(service) != 0 {
		t.Errorf("with a record that does not read it runs as %d, held %v", w.Keeper.PIDOf(service), holds)
	}
	if err := coretest.RemoveExtension(w.Layout, "pinger"); err != nil {
		t.Fatal(err)
	}
	w.Restart()
	w.Settle()
	if n := len(w.W.Holds(service)); n != 0 {
		t.Errorf("%d holds are left of a removed extension", n)
	}
}

func TestSavingRestartsTheServiceAndRemovalStopsIt(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.add(extform.Record{ServiceAsked: true})
	pid := w.Keeper.PIDOf(service)
	w.changed() // saved with nothing changed
	if got := w.Keeper.PIDOf(service); got == 0 || got == pid {
		t.Fatalf("saving left the service at pid %d (was %d)", got, pid)
	}
	if err := coretest.RemoveExtension(w.Layout, "pinger"); err != nil {
		t.Fatal(err)
	}
	w.changed()
	if specs, _, _ := w.Keeper.State(); w.Keeper.PIDOf(service) != 0 || specs[service].Exe != "" {
		t.Fatalf("after its removal the keeper holds %v and runs pid %d", specs, w.Keeper.PIDOf(service))
	}
}

func TestAnUpdateStopsTheServiceUntilItsEnd(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.add(extform.Record{ServiceAsked: true})
	if r := w.rests("pinger"); !r || w.Keeper.PIDOf(service) != 0 {
		t.Fatalf("the stop was answered %v; pid %d", r, w.Keeper.PIDOf(service))
	}
	w.Settle()
	if w.Keeper.PIDOf(service) != 0 {
		t.Fatal("the stopped service started again before the update's end")
	}
	w.changed() // the update's end
	if w.Keeper.PIDOf(service) == 0 {
		t.Fatal("the service did not start after the update")
	}
	if !w.rests("other") {
		t.Error("a stop of an extension without a service was not answered")
	}
}

func TestTheLastLinesOfARunningService(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.add(extform.Record{ServiceAsked: true})
	w.Keeper.OutputOf(service, "one\ntwo\nthree\nfour\nfive\nsix\n", "")
	var got extform.ServiceLines
	w.Decode(w.Call(coretest.Other(), false, extform.OpServiceLines, extform.ServiceArgs{Extension: "pinger"}), &got)
	if !slices.Equal(got.Lines, []string{"two", "three", "four", "five", "six"}) {
		t.Errorf("the last lines are %v", got.Lines)
	}
}

func TestAChangeOfTheFoldersEnvironmentRestartsNoService(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.add(extform.Record{ServiceAsked: true})
	pid := w.Keeper.PIDOf(service)
	// A new nestbox version: the entry's service starts again with a new
	// environment.
	w.plugin = "1.0.1"
	w.environ()
	w.SetEnabled("entry", false)
	w.Settle()
	w.SetEnabled("entry", true)
	w.Settle()
	if sp, _ := w.c.Facts().Spec(ipc.Folder("entry")); !slices.Contains(sp.Env, "PLUGIN=1.0.1") {
		t.Fatalf("the entry's spec did not change: %v", sp.Env)
	}
	core.Extensions(w.c).Changed("other") // another extension was set
	w.Settle()
	w.Restart() // and the warden was updated
	w.Settle()
	if got := w.Keeper.PIDOf(service); got != pid {
		t.Fatalf("the service was restarted: pid %d, was %d", got, pid)
	}
	// Its own change takes the new environment.
	w.changed()
	if spec, _, _ := w.Keeper.State(); !slices.Contains(spec[service].Env, "PLUGIN=1.0.1") || w.Keeper.PIDOf(service) == pid {
		t.Errorf("saved, it runs pid %d with %v", w.Keeper.PIDOf(service), spec[service].Env)
	}
}

func TestAChangeMadeWhileTheWardenWasAwayIsTakenAtItsStart(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.add(extform.Record{ServiceAsked: true})
	pid := w.Keeper.PIDOf(service)
	rec := extform.Record{Source: extform.Source{Kind: extform.FromFolder, Address: filepath.Join(w.Layout.Home, "pinger")},
		Settings: map[string]string{"server": "two"}, ServiceAsked: true}
	if err := coretest.SaveExtension(w.Layout, "pinger", rec); err != nil {
		t.Fatal(err)
	}
	w.Restart()
	w.Settle()
	if spec, _, _ := w.Keeper.State(); !slices.Contains(spec[service].Env, "NESTBOX_EXT_SET_SERVER=two") || w.Keeper.PIDOf(service) == pid {
		t.Errorf("after the warden's start it runs pid %d with %v", w.Keeper.PIDOf(service), spec[service].Env)
	}
}

func TestAServiceStoppedForAnUpdateStartsAgainWithTheNextWarden(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.add(extform.Record{ServiceAsked: true})
	w.rests("pinger")
	w.Advance(time.Hour)
	if w.Keeper.PIDOf(service) != 0 {
		t.Fatal("it started during the update")
	}
	w.Restart() // which ended before the update moved anything
	w.Settle()
	if w.Keeper.PIDOf(service) == 0 {
		t.Fatal("it stays stopped after an update that was cut off")
	}
}

func TestAServiceItsFolderGainedRunsOnlyOnceAllowed(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	// Added from its folder without a service, by this version or an earlier
	// one that knew none; the folder gained it since.
	w.add(extform.Record{})
	if w.Keeper.PIDOf(service) != 0 {
		t.Fatal("a service not allowed runs")
	}
	e := w.listed()
	if e.Service == nil || e.Service.State != ipc.StateHeld {
		t.Fatalf("the list shows %+v", e.Service)
	}
	if e.State != "ok" || e.Service.Reason != "not_allowed" {
		t.Fatalf("the state is %s: %s", e.State, e.Reason)
	}
	// Allowed in its menu.
	w.add(extform.Record{ServiceAsked: true})
	if w.Keeper.PIDOf(service) == 0 || w.listed().State != "ok" {
		t.Fatalf("allowed, it does not run: %+v", w.listed())
	}
}

func TestAServiceThatCannotBeStartedSaysSoNotWhatAnEarlierRunPrinted(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.add(extform.Record{ServiceAsked: true})
	// A run that printed and ended, then starts the system refused: no run
	// of their own, so the keeper's output is the earlier run's.
	w.Keeper.OutputOf(service, "connecting\n", "refused: bad token\n")
	restarts := 0
	exited := func(code int) {
		restarts++
		w.Keeper.Report(ipc.ServiceProc{Service: service, State: ipc.StateExited, ExitCode: &code, Restarts: restarts})
		w.Settle()
	}
	exited(2)
	if e := w.listed(); e.Service.State != ipc.StateExited || e.Service.Reason != "exit 2" {
		t.Errorf("after a run that ended the service's reason is %q", e.Service.Reason)
	}
	for range listing.ServiceEnds {
		exited(ipc.ExitStartRefused)
	}
	if e := w.listed(); e.Service.Reason != "start_refused" {
		t.Errorf("after a refused start the service's reason is %q", e.Service.Reason)
	}
	e := w.listed()
	if end := e.Service.LastEnd; end == nil || !end.Refused() {
		t.Fatalf("the last end is %+v", end)
	}
	if e.State != "problem" || !strings.HasSuffix(e.Reason, "keeps ending: its program could not be started") {
		t.Errorf("the state is %s: %s", e.State, e.Reason)
	}
}

func TestAChangedExtensionClearsTheProblemOfItsServiceAtOnce(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.add(extform.Record{ServiceAsked: true})
	for range listing.ServiceEnds {
		w.Keeper.OutputOf(service, "", "refused: bad token\n")
		w.Keeper.ExitOf(service, 2)
		w.Settle()
	}
	if e := w.listed(); e.State != "problem" {
		t.Fatalf("the state is %s", e.State)
	}
	w.add(extform.Record{ServiceAsked: true, Settings: map[string]string{"server": "two"}}) // its cause repaired
	if e := w.listed(); e.State != "ok" || e.Service.LastEnd == nil {
		t.Errorf("after the change the state is %s: %s, its last end %+v", e.State, e.Reason, e.Service.LastEnd)
	}
}

// An extension with a listed folder's name: turned off, stopped for an update or
// ended by itself, its service is dealt with and the folder's left alone.
func TestAnExtensionWithAFoldersNameLeavesTheFolderAlone(t *testing.T) {
	t.Parallel()
	w := &world{t: t, plugin: "1.0.0", claude: "/opt/claude"}
	w.Harness = coretest.New(t, coretest.Options{Folders: []string{"web", name}}, w, extensions.New())
	w.Settle()
	w.add(extform.Record{ServiceAsked: true})
	folder, ext := w.Keeper.PID(name), w.Keeper.PIDOf(service)
	if folder == 0 || ext == 0 || folder == ext {
		t.Fatalf("the folder runs as %d, the extension as %d", folder, ext)
	}
	w.Keeper.ExitOf(service, 1)
	w.Settle()
	if n := w.listed().Service; n.LastEnd == nil || w.Keeper.PIDOf(service) == ext {
		t.Errorf("the extension's end is not noted: %+v", n)
	}
	w.add(extform.Record{ServiceAsked: true, ServiceOff: true})
	if _, _, holds := w.Keeper.State(); !slices.Equal(holds, heldAs("off")) || w.Keeper.PIDOf(service) != 0 {
		t.Errorf("held are %+v", holds)
	}
	if n := len(w.W.Holds(ipc.Folder(name))); n != 0 {
		t.Errorf("the folder has %d holds", n)
	}
	if got := w.Keeper.PID(name); got != folder {
		t.Errorf("the folder's service was %d and is %d", folder, got)
	}
}

// Its program is not there yet: the service says that it waits for the extension,
// and starts once the program is, though nobody tells.
func TestAServiceWhoseProgramIsNotFoundStartsOnceItIs(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.path = filepath.Join(w.Layout.Home, "tools")
	w.environ()
	w.add(extform.Record{ServiceAsked: true})
	if s := w.listed().Service; w.Keeper.PIDOf(service) != 0 || s.State != ipc.StateStarting || s.Reason != "waiting_preparation" {
		t.Fatalf("it runs as %d and shows %+v", w.Keeper.PIDOf(service), s)
	}
	if err := os.MkdirAll(w.path, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/bin/sh", filepath.Join(w.path, "sh")); err != nil {
		t.Fatal(err)
	}
	w.Advance(31 * time.Second)
	if s := w.listed().Service; w.Keeper.PIDOf(service) == 0 || s.State != ipc.StateRunning || s.Reason != "" {
		t.Errorf("it runs as %d and shows %+v", w.Keeper.PIDOf(service), s)
	}
}

// What a running service is to be next cannot be built: it runs on with what it
// has, and is replaced once it can be.
func TestARunningServiceRunsOnWhileItsChangeCannotBeTaken(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.add(extform.Record{ServiceAsked: true})
	pid := w.Keeper.PIDOf(service)
	w.path = filepath.Join(w.Layout.Home, "none")
	w.environ()
	w.add(extform.Record{ServiceAsked: true, Settings: map[string]string{"server": "two"}})
	if got := w.Keeper.PIDOf(service); got != pid || w.listed().Service.Reason != "" {
		t.Fatalf("it runs as %d, was %d, and shows %+v", got, pid, w.listed().Service)
	}
	w.path = ""
	w.c.Publish(facts.SetEnviron([]string{"PATH=/bin"}))
	w.Advance(31 * time.Second)
	if spec, _, _ := w.Keeper.State(); !slices.Contains(spec[service].Env, "NESTBOX_EXT_SET_SERVER=two") || w.Keeper.PIDOf(service) == pid {
		t.Errorf("it runs as %d with %v", w.Keeper.PIDOf(service), spec[service].Env)
	}
}

// A record that changed without a change of the spec is noted as taken: the
// environment that changes later is no reason to replace the service.
func TestARecordChangedInWhatItsServiceDoesNotSeeLeavesNothingBehind(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.add(extform.Record{ServiceAsked: true})
	pid := w.Keeper.PIDOf(service)
	w.away(extform.Record{ServiceAsked: true, Allowed: map[string]extform.Allowed{"x": {All: true}}})
	if got := w.Keeper.PIDOf(service); got != pid {
		t.Fatalf("it was restarted: %d, was %d", got, pid)
	}
	w.Keeper.ExitOf(service, 1)
	w.Settle()
	w.recorded("it ended after a change that started nothing", 1, 1)
	pid = w.Keeper.PIDOf(service)
	w.plugin = "2.0.0"
	w.environ()
	w.Restart()
	w.Advance(5 * time.Minute)
	if got := w.Keeper.PIDOf(service); got != pid {
		t.Errorf("the environment restarted it: %d, was %d", got, pid)
	}
}

// After the host or the keeper started again nothing of the service runs that
// could be disturbed: it starts with the environment of now.
func TestAKeeperThatJustStartedStartsAServiceWithTheEnvironmentOfNow(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.add(extform.Record{ServiceAsked: true})
	w.plugin = "2.0.0"
	starts := len(w.Keeper.Sent(ipc.TypeRestart))
	w.RestartKeeper()
	w.Settle()
	if spec, _, _ := w.Keeper.State(); !slices.Contains(spec[service].Env, "PLUGIN=2.0.0") || w.Keeper.PIDOf(service) == 0 ||
		len(w.Keeper.Sent(ipc.TypeRestart)) != starts {
		t.Errorf("it runs as %d with %v", w.Keeper.PIDOf(service), spec[service].Env)
	}
}

// The folder gained a service while its manifest did not read: read again for the
// launch spec, the service is held first, as the user has not allowed it.
func TestAServiceGainedWhileTheManifestDidNotReadIsNotRunUnasked(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.add(extform.Record{ServiceAsked: true})
	file := filepath.Join(w.Layout.Home, "pinger", manifest.File)
	with, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	write := func(text string) {
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	without := extdir.Head("pinger", "1.0.0", "b") + `,
		"commands": [{"name": "list", "kind": "query", "brief": "b", "run": ["sh", "./run.sh"]}]}`
	write(without)
	w.away(extform.Record{})
	write("{")
	w.Restart()
	w.Settle()
	write(string(with))
	w.Advance(5 * time.Minute)
	if _, _, holds := w.Keeper.State(); w.Keeper.PIDOf(service) != 0 || !slices.Equal(holds, heldAs("not_allowed")) || w.listed().Service.State != ipc.StateHeld {
		t.Fatalf("it runs as %d, held %v", w.Keeper.PIDOf(service), holds)
	}
	// Nor does one that is gone again stay behind.
	write(without)
	w.changed()
	if _, _, holds := w.Keeper.State(); len(holds) != 0 {
		t.Errorf("held %v", holds)
	}
}

// Stopped for an update, or turned on again with other settings, while its program
// is not found: it says so and is not started as it was before.
func TestAStoppedServiceIsNotStartedAsItWasWhileItsChangeCannotBeTaken(t *testing.T) {
	t.Parallel()
	for name, stop := range map[string]func(w *world){
		"an update": func(w *world) {
			w.rests("pinger")
		},
		"turned off": func(w *world) { w.add(extform.Record{ServiceAsked: true, ServiceOff: true}) },
	} {
		w := newWorld(t)
		w.add(extform.Record{ServiceAsked: true})
		stop(w)
		w.path = filepath.Join(w.Layout.Home, "none")
		w.environ()
		w.add(extform.Record{ServiceAsked: true, Settings: map[string]string{"server": "two"}})
		w.Advance(time.Hour)
		if s := w.listed().Service; w.Keeper.PIDOf(service) != 0 || s.State != ipc.StateStarting || s.Reason != "waiting_preparation" {
			t.Fatalf("%s: it runs as %d and shows %+v", name, w.Keeper.PIDOf(service), s)
		}
		w.path = ""
		w.environ()
		w.Settle()
		if spec, _, _ := w.Keeper.State(); w.Keeper.PIDOf(service) == 0 || !slices.Contains(spec[service].Env, "NESTBOX_EXT_SET_SERVER=two") {
			t.Errorf("%s: it runs as %d with %v", name, w.Keeper.PIDOf(service), spec[service].Env)
		}
	}
}

// recorded holds the record of pinger's service to its figures.
func (w *world) recorded(when string, restarts, short int) {
	w.t.Helper()
	r, ok := w.c.Services().Record(service)
	if !ok || r.Restarts != restarts || r.ShortEnds != short {
		w.t.Fatalf("%s: restarts %d, short runs in a row %d; want %d and %d", when, r.Restarts, r.ShortEnds, restarts, short)
	}
}

// Each way in which the user has the service start begins its record anew, and no
// other start does.
func TestTheUsersChangeOfAnExtensionBeginsItsServicesRecordAnew(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.add(extform.Record{ServiceAsked: true})
	w.recorded("added", 0, 0)
	ends := func() {
		w.Keeper.ExitOf(service, 1)
		w.Keeper.ExitOf(service, 1)
		w.Settle()
		w.recorded("it ended by itself", 2, 2)
	}
	ends()
	w.changed()
	w.recorded("saved with nothing changed", 0, 0)
	ends()
	w.add(extform.Record{ServiceAsked: true, Settings: map[string]string{"server": "two"}})
	w.recorded("set", 0, 0)
	ends()
	w.add(extform.Record{ServiceAsked: true, ServiceOff: true})
	w.add(extform.Record{ServiceAsked: true})
	w.recorded("turned off and on", 0, 0)
	ends()
	w.rests(name)
	w.changed()
	w.recorded("updated", 0, 0)
	ends()
	w.away(extform.Record{ServiceAsked: true, Settings: map[string]string{"server": "three"}})
	w.recorded("set while no warden ran", 0, 0)
	ends()
	w.away(extform.Record{ServiceAsked: true, ServiceOff: true, Settings: map[string]string{"server": "three"}})
	w.away(extform.Record{ServiceAsked: true, Settings: map[string]string{"server": "three"}})
	w.recorded("turned off and on while no warden ran", 0, 0)

	ends()
	w.Restart()
	w.Settle()
	w.recorded("another warden", 2, 2)
	w.rests(name)
	w.Restart()
	w.Settle()
	w.recorded("an update that never ended: nestbox stopped it", 2, 2)
	w.RestartKeeper()
	w.Settle()
	w.recorded("another keeper", 2, 2)
}

func TestAnExtensionAddedAgainHasARecordOfItsOwn(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.add(extform.Record{ServiceAsked: true})
	w.Keeper.ExitOf(service, 1)
	w.Settle()
	w.recorded("it ended", 1, 1)
	w.Keeper.Lingers = true
	if err := coretest.RemoveExtension(w.Layout, name); err != nil {
		t.Fatal(err)
	}
	w.changed()
	if r, ok := w.c.Services().Record(service); ok {
		t.Fatalf("a removed extension's service has the record %+v", r)
	}
	w.add(extform.Record{ServiceAsked: true})
	w.Keeper.EndStopped()
	w.Settle()
	w.recorded("added again while the one before was ending", 0, 0)
}

// Nothing of an extension is known whose record does not read, a background service
// neither, unless something else tells of one: what runs goes on.
func TestAnExtensionWhoseRecordDoesNotReadHasAServiceOnlyWhereSomethingTellsOfOne(t *testing.T) {
	t.Parallel()
	cut := func(w *world, name string) {
		t.Helper()
		if err := coretest.ChangeExtension(w.Layout, name, func(r *extform.Row) { *r = extform.Row{Unread: "its record x cannot be read"} }); err != nil {
			t.Fatal(err)
		}
		core.Extensions(w.c).Changed(name)
		w.Settle()
	}
	w := newWorld(t)
	cut(w, "torn")
	if all := w.c.Services().All(); slices.Contains(all, ipc.Extension("torn")) {
		t.Errorf("one that never had a service: %v", all)
	}
	w.add(extform.Record{ServiceAsked: true})
	pid := w.Keeper.PIDOf(service)
	if pid == 0 {
		t.Fatal("the service does not run")
	}
	cut(w, name)
	check := func(when string) {
		t.Helper()
		specs, _, _ := w.Keeper.State()
		if _, held := specs[service]; !held || w.Keeper.PIDOf(service) != pid || !slices.Contains(w.c.Services().All(), service) {
			t.Errorf("%s the service that ran is gone: %v, process %d, before %d", when, w.c.Services().All(), w.Keeper.PIDOf(service), pid)
		}
		if _, held := specs[ipc.Extension("torn")]; held || slices.Contains(w.c.Services().All(), ipc.Extension("torn")) {
			t.Errorf("%s the other has one", when)
		}
	}
	check("at once")
	w.Restart()
	w.environ()
	w.Settle()
	check("with the next warden")
}

// The same of one whose manifest does not read: it is given no service that nothing tells
// of, and one that it had, or that its manifest asks for in vain, stays.
func TestAnExtensionWhoseManifestDoesNotReadHasAServiceOnlyWhereSomethingTellsOfOne(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	lists := func(name string) bool { return slices.Contains(w.c.Services().All(), ipc.Extension(name)) }
	dir := t.TempDir()
	write := func(text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, manifest.File), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		core.Extensions(w.c).Changed("plain")
		w.Settle()
	}
	write(extdir.Head("plain", "1.0.0", "b") + `, "commands": [{"name": "go", "kind": "query", "brief": "b", "run": ["sh"]}]}`)
	rec := extform.Record{Source: extform.Source{Kind: extform.FromFolder, Address: dir}}
	if err := coretest.SaveExtension(w.Layout, "plain", rec); err != nil {
		t.Fatal(err)
	}
	for what, text := range map[string]string{"a broken one": "{", "one for a later nestbox": `{"interface": 99, "name": "plain"}`} {
		if write(text); lists("plain") {
			t.Errorf("%s: it has a service: %v", what, w.c.Services().All())
		}
	}
	w.add(extform.Record{ServiceAsked: true})
	pid, file := w.Keeper.PIDOf(service), filepath.Join(w.Layout.Home, "pinger", manifest.File)
	whole, err := os.ReadFile(file)
	if err != nil || pid == 0 {
		t.Fatal(pid, err)
	}
	for what, text := range map[string]string{"while its manifest is broken": "{", "once it is mended": string(whole)} {
		if err := os.WriteFile(file, []byte("{"), 0o600); err != nil {
			t.Fatal(err)
		}
		w.Advance(time.Minute)
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		core.Extensions(w.c).Fresh("", func() {})
		w.Advance(5 * time.Minute)
		if !lists(name) || w.Keeper.PIDOf(service) != pid {
			t.Errorf("%s the service does not run on: %v, process %d, before %d", what, w.c.Services().All(), w.Keeper.PIDOf(service), pid)
		}
	}
}

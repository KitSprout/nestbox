package integration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/app"
	"nestbox/internal/clock"
	"nestbox/internal/coretest"
	"nestbox/internal/coretest/formone"
	"nestbox/internal/extform"
	"nestbox/internal/fakeclaude"
	"nestbox/internal/fsx"
	"nestbox/internal/keeper/statefile"
	"nestbox/internal/layout"
	setuprecords "nestbox/internal/setup/records"
	"nestbox/internal/setup/socket"
	"nestbox/internal/store"
	"nestbox/internal/switchlog"
)

// How a host is staged for a switch of versions. The version before is the
// tests' own build under an earlier number, which reads form 2 as this program
// does; the data of form 1 is planted where the scenario is about its
// conversion. On such data the warden of the version before manages nothing, as
// any warden on data it does not read, and the keeper goes on with the services
// of its stored state. The switch itself begins as the version before begins it:
// with a journal that nobody drives yet, handed to the keeper by its warden or
// found by it at its start.

// switchKeeperScale leaves a new version's warden 18 s for its hello, which it says within
// one here and has taken nearly five for on a slow machine. The wait for a first service is
// 18 s too, by switchWardenScale, and that for the warden's state 27 s.
const (
	switchKeeperScale = "0.3"
	switchWardenScale = "0.1"
)

// older is a host on which nestbox install of the version before has run, with
// the system service manager's stand-in, its entry and the folders asked for
// online.
type older struct {
	*host
	sys              *sysManager
	records, session string
	at               string         // the file that steers the steps of a switch
	before           string         // the program of the version before
	pids             map[string]int // the services by folder, as they ran at the last look
	seen             map[int]bool   // every service started until then
	folders          []string
}

const hostSettings = "schema = 2\n# my host\nhost_name = \"studio\"   # as on the door\nlimits.disk_free_pct = \"off\"\n\n[usage]\ninterval = \"20m\" # seldom\n"

func newOlder(t *testing.T, folders ...string) *older {
	t.Helper()
	return olderOf(t, versioned[oldVersion], nil, folders...)
}

// olderOf is newOlder with before as the program of the version before. plant, when
// set, changes the stored data of install, which nothing has read yet.
func olderOf(t *testing.T, before string, plant func(o *older), folders ...string) *older {
	t.Helper()
	m, records, exe := claudeFiles(t, fakeclaude.Control{Service: fakeclaude.Service{Register: true}})
	o := &older{host: m, records: records, session: filepath.Join(m.home, "session"), at: filepath.Join(m.home, "at"),
		before: before, folders: folders}
	m.extraEnv = []string{"NESTBOX_TEST_KEEPER_TIMER_SCALE=" + switchKeeperScale, "NESTBOX_TEST_WARDEN_TIMER_SCALE=" + switchWardenScale,
		"NESTBOX_TEST_SWITCH_AT=" + o.at}
	// A command waits its own time, no twentieth: of the last words of a warden that a switch
	// ends, which name what it interrupts, that left 50 ms.
	m.cmdEnv = []string{"NESTBOX_TEST_SWITCH_AT=" + o.at, "NESTBOX_TEST_APPLY_FOLLOW_SCALE=1"}
	m.termDelay = "0.1"
	bin := m.data("bin", "nestbox")
	steer(t, m, records, fakeclaude.Control{Service: fakeclaude.Service{Register: true, Session: &fakeclaude.Session{Dir: o.session,
		Command: []string{bin, "mcp"}, Env: m.p.env(m.home), IDs: true, Hooks: true}}})
	o.sys = newSysManager(t, m)
	lay := m.p.layout(m.home)
	if err := os.MkdirAll(filepath.Dir(lay.HostSettings()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(lay.HostSettings(), []byte(hostSettings), 0o600); err != nil {
		t.Fatal(err)
	}
	// Claude Code as install verified it: the step that fetches it is done.
	db, err := store.Open(lay, store.Options{Reader: store.Form, Version: "planted", SettingsMayPrecede: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(setuprecords.Module()); err != nil {
		t.Fatal(err)
	}
	if err := db.Tx(context.Background(), func(tx *store.Tx) error {
		_, err := tx.Exec(`INSERT INTO setup_steps (name, value, at) VALUES ('claude', 'done', 0)`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	db.Close()
	under.plantVerifiedClaude(t, m.home, exe)
	o.refusable(t, exe)
	if plant != nil {
		plant(o)
	}
	m.p = program{exe: bin}
	if r := o.version(oldVersion).command("install"); r.code != 0 {
		t.Fatalf("installing the version before: %s\n%s", r, m.systemServiceOutput())
	}
	m.waitEntryOnline("online", isOnline)
	if len(folders) > 0 {
		folderServices(t, m, records, folders...)
	}
	o.look()
	return o
}

// unhurried has no wait of the keepers that start from now on end by itself, for a scenario
// that holds one of their programs still until it has done something: a warden that says no
// hello, or a service that does not stop, would else be given up where the scenario is slow.
// Services that such a keeper starts together would come minutes apart, so usualPace follows
// before the start that the host is to go on with.
func (o *older) unhurried() { o.keeperScale("100") }

func (o *older) usualPace() { o.keeperScale(switchKeeperScale) }

func (o *older) keeperScale(scale string) {
	o.extraEnv = append(o.extraEnv, "NESTBOX_TEST_KEEPER_TIMER_SCALE="+scale) // the last one counts
}

// refusable puts a Claude Code in place that ends at once when it is started
// with the plugin of the new version and the file refuse is there: a version of
// nestbox on which no service comes online. While the file of startHold is there it does
// not get that far.
func (o *older) refusable(t *testing.T, exe string) {
	t.Helper()
	script := fmt.Sprintf("#!/bin/sh\ncase \"$1 $CLAUDE_CODE_PLUGIN_DIRS\" in remote-control*/%s/*) while [ -e '%s' ]; do sleep 0.05; done; if [ -e '%s' ]; then echo 'it does not start with this plugin'; exit 1; fi ;; esac\nexec '%s' \"$@\"\n",
		newVersion, o.startHold(), o.refuse(), exe)
	f, err := filepath.Glob(o.data("versions", "claude", "*", "claude"))
	if err != nil || len(f) != 1 {
		t.Fatalf("Claude Code: %v %v", f, err)
	}
	if err := os.WriteFile(f[0], []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
}

func (o *older) refuse() string { return filepath.Join(o.home, "refuse") }

func (o *older) startHold() string { return filepath.Join(o.home, "start-hold") }

// holdStart has the services of the new version not start until letStart. The start of a
// version that an update converted the data for lasts until a first service is online, and so
// until the scenario cuts it off, however late it comes to that; no longer than the wait for
// that service. Any other start ends with the warden's hello.
func (o *older) holdStart() { o.touch(o.startHold()) }

func (o *older) letStart() {
	o.t.Helper()
	if err := os.Remove(o.startHold()); err != nil {
		o.t.Fatal(err)
	}
}

// cutAtStart waits until the new version starts, its warden with it, and has cut end it.
func (o *older) cutAtStart(id string, cut func()) {
	o.t.Helper()
	o.waitStage(id, switchlog.StageStart)
	if !eventually(func() bool { return o.wardenPID() != 0 }) {
		o.t.Fatalf("no warden of the new version\n%s", o.logLines("switch.", "keeper."))
	}
	cut()
	o.letStart()
	if j := o.journal(); j.ID != id || j.Stage != switchlog.StageStart || j.Result != nil {
		o.t.Fatalf("cut off elsewhere than at the start: %+v", j)
	}
}

// version is the same host for commands of the numbered build v, run from the
// file it was downloaded to.
func (o *older) version(v string) *host {
	exe := versioned[v]
	if v == oldVersion {
		exe = o.before
	}
	c := &host{t: o.t, p: program{exe: exe}, home: o.home, cmdEnv: o.cmdEnv, termDelay: o.termDelay, termEnv: []string{"COLUMNS=200"}}
	return c
}

// folderOf is the short name of the folder whose service r is.
func (o *older) folderOf(r fakeclaude.Record) string {
	if name := filepath.Base(r.Cwd); slices.Contains(o.folders, name) {
		return name
	}
	return "entry"
}

// running are the live services by their folders.
func (o *older) running() map[string]fakeclaude.Record {
	out := map[string]fakeclaude.Record{}
	for _, r := range o.services(o.records) {
		if alive(r.PID) {
			out[o.folderOf(r)] = r
		}
	}
	return out
}

func (o *older) look() {
	o.pids, o.seen = map[string]int{}, map[int]bool{}
	for _, r := range o.services(o.records) {
		o.seen[r.PID] = true
	}
	for f, r := range o.running() {
		o.pids[f] = r.PID
	}
}

// sameServices fails when a service of the last look has ended.
func (o *older) sameServices(when string) {
	o.t.Helper()
	for f, pid := range o.pids {
		if !alive(pid) {
			o.t.Fatalf("%s: the service of %s ended\n%s", when, f, o.logLines("switch.", "keeper.", "service."))
		}
	}
}

// startedOnceOn waits until every folder is online in the status and runs the
// plugin of version v, and fails unless each was started once since the last
// look: one outage. It looks again.
func (o *older) startedOnceOn(v string) {
	o.t.Helper()
	o.onlineOn(v)
	runs := map[string][]string{}
	for _, r := range o.services(o.records) {
		if !o.seen[r.PID] {
			runs[o.folderOf(r)] = append(runs[o.folderOf(r)], pluginOf(r))
		}
	}
	for f := range o.pids {
		if !slices.Equal(runs[f], []string{v}) {
			o.t.Errorf("the service of %s was started with %q, want once with %s\n%s", f, runs[f], v, o.logLines("switch.", "keeper.", "service.start", "nestbox."))
		}
	}
	o.look()
}

// onlineOn waits until every folder is online and its service runs the plugin
// of version v, with bin/nestbox naming v.
func (o *older) onlineOn(v string) {
	o.t.Helper()
	why := ""
	if !within(onlinePatience, func() bool {
		if l, _ := os.Readlink(o.data("bin", "nestbox")); l != o.data("versions", "nestbox", v, "nestbox") {
			why = "bin/nestbox names " + l
			return false
		}
		doc, r, ok := o.statusJSON()
		if !ok || path(doc, "nestbox", "version") != v {
			why = fmt.Sprintf("status: %v %s", path(doc, "nestbox", "version"), r.stderr)
			return false
		}
		now := o.running()
		for _, f := range append([]string{"entry"}, o.folders...) {
			if s := folderStatus(doc, f); s == nil || !isOnline(s) || pluginOf(now[f]) != v {
				why = fmt.Sprintf("%s is %v with the plugin of %q", f, s, pluginOf(now[f]))
				return false
			}
		}
		return true
	}) {
		o.t.Fatalf("not every service came online on %s: %s\n%s", v, why, o.logLines("switch.", "keeper.", "service.start", "nestbox."))
	}
}

// plantFormOne brings the stored data back to form 1, and the keeper's state to
// the file of that version. No warden runs.
func (o *older) plantFormOne() {
	o.t.Helper()
	lay := o.p.layout(o.home)
	// That version kept what it knew of an extension in a file of its folder.
	for _, name := range coretest.ExtensionNames(lay) {
		row, _ := coretest.ExtensionRow(lay, name)
		b, err := json.Marshal(struct {
			V int `json:"v"`
			extform.Record
		}{1, row.Record})
		if err := errors.Join(err, os.MkdirAll(lay.Extension(name), 0o700), os.WriteFile(lay.ExtensionRecord(name), b, 0o600)); err != nil {
			o.t.Fatal(err)
		}
	}
	formone.Rewrite(o.t, lay, realClock, app.Declarations())
	st, err := statefile.Read(lay)
	if err != nil {
		o.t.Fatal(err)
	}
	// That version names the entry and the folders by one text and has no other
	// service.
	specs, off, holds, services := []map[string]any{}, []string{}, []map[string]string{}, map[string]statefile.ProcRef{}
	for _, sp := range st.Desired.Specs {
		if short, ok := sp.Folder(); ok {
			b, err := json.Marshal(sp)
			spec := map[string]any{}
			if err := errors.Join(err, json.Unmarshal(b, &spec)); err != nil {
				o.t.Fatal(err)
			}
			delete(spec, "kind")
			delete(spec, "name")
			spec["folder"] = short
			specs = append(specs, spec)
		}
	}
	for _, svc := range st.Desired.Disabled {
		if short, ok := svc.Folder(); ok {
			off = append(off, short)
		}
	}
	for _, h := range st.Desired.Holds {
		if short, ok := h.Folder(); ok {
			holds = append(holds, map[string]string{"folder": short, "module": h.Module, "reason": h.Reason})
		}
	}
	for svc, r := range st.Services {
		if short, ok := svc.Folder(); ok {
			services[short] = r
		}
	}
	b, err := json.Marshal(map[string]any{"schema": 1, "desired": map[string]any{"specs": specs, "disabled": off, "holds": holds},
		"warden": st.Warden, "services": services, "pending_records": st.PendingRecords})
	if err != nil {
		o.t.Fatal(err)
	}
	if err := os.WriteFile(lay.KeeperState(), b, 0o600); err != nil {
		o.t.Fatal(err)
	}
}

// stored are the files of the stored data that a switch saves, with their modes:
// what a return has to give back byte for byte.
func (o *older) stored() map[string]string {
	o.t.Helper()
	return storedIn(o.t, o.p.layout(o.home).Data)
}

func storedIn(t *testing.T, data string) map[string]string {
	t.Helper()
	out := map[string]string{}
	lay := layout.Layout{Data: data}
	for _, dir := range []string{"config", "state", "extensions"} {
		err := filepath.WalkDir(filepath.Join(lay.Data, dir), func(at string, e fs.DirEntry, err error) error {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(lay.Data, at)
			if e.IsDir() {
				if at == lay.DBBackups() || strings.Count(rel, "/") == 2 && e.Name() != "confirmed" && dir == "extensions" {
					return fs.SkipDir
				}
				return nil
			}
			if name := e.Name(); strings.HasPrefix(name, "switch") || name == "lock" || name == ".lock" || strings.HasSuffix(name, "-shm") ||
				e.Type()&fs.ModeSymlink != 0 {
				return nil
			}
			if strings.HasPrefix(at, lay.DB()+".open") {
				return nil // of a warden that looks at the database right now
			}
			b, err := os.ReadFile(at)
			if strings.HasSuffix(at, "-wal") && (errors.Is(err, fs.ErrNotExist) || len(b) == 0) {
				return nil // the same, which holds nothing
			}
			if err != nil {
				return err
			}
			fi, err := e.Info()
			if err != nil {
				return err
			}
			out[rel] = fmt.Sprintf("%04o %s", fi.Mode().Perm(), b)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return out
}

// asBefore fails unless the stored data is what want holds.
func (o *older) asBefore(when string, want map[string]string) {
	o.t.Helper()
	o.sameData(when, want, o.stored())
	if sets, _ := filepath.Glob(o.data("state", "backups", "set-*")); len(sets) != 0 {
		o.t.Fatalf("%s: sets left: %q\n%s", when, sets, o.logLines("switch.", "keeper."))
	}
}

// sameData fails unless got is the stored data of want.
func (o *older) sameData(when string, want, got map[string]string) {
	o.t.Helper()
	for p, was := range want {
		if now, ok := got[p]; !ok {
			o.t.Errorf("%s: %s is gone", when, p)
		} else if now != was {
			o.t.Errorf("%s: %s is not as before (%d bytes, %d before)", when, p, len(now), len(was))
		}
	}
	for p := range got {
		if _, ok := want[p]; !ok {
			o.t.Errorf("%s: %s is new", when, p)
		}
	}
	if o.t.Failed() {
		o.t.Fatalf("the switch:\n%s", o.logLines("switch.", "keeper."))
	}
}

// prepare places the new version and writes the journal of a switch to it that
// nobody drives, as the version before writes it.
func (o *older) prepare(change func(*switchlog.Journal)) *switchlog.Journal {
	o.t.Helper()
	lay := o.p.layout(o.home)
	// Under this lock, as install and an update do it, the running warden's sweep
	// does not take the version away before the journal names it.
	release, err := fsx.LockWithin(context.Background(), realClock, lay.NestboxVersionsLock(), patience)
	if err != nil {
		o.t.Fatal(err)
	}
	defer release()
	if _, err := os.Stat(lay.NestboxExe(newVersion)); err != nil {
		if err := os.MkdirAll(lay.NestboxDir(newVersion), 0o755); err != nil {
			o.t.Fatal(err)
		}
		placeProgram(o.t, versioned[newVersion], lay.NestboxExe(newVersion))
	}
	now := realClock.Now()
	// The id of a switch has whole seconds; two of one scenario never share one.
	if j := o.journal(); j != nil && j.ID == switchlog.NewID(now, newVersion) {
		_ = clock.Sleep(context.Background(), realClock, time.Second)
		now = realClock.Now()
	}
	j := &switchlog.Journal{ID: switchlog.NewID(now, newVersion), Caller: switchlog.CallerUpdate, Kind: switchlog.KindConversion,
		From: oldVersion, To: newVersion, OnFailure: switchlog.OnFailureReturn, Set: switchlog.NewSet(now, oldVersion),
		AskedBy: &switchlog.Asker{Type: switchlog.AskedByTerminal}}
	j.Begin(switchlog.StageBackup, now)
	if change != nil {
		change(j)
	}
	o.writeJournal(j)
	return j
}

func (o *older) writeJournal(j *switchlog.Journal) {
	o.t.Helper()
	if err := switchlog.Write(o.p.layout(o.home).SwitchJournal(), j); err != nil {
		o.t.Fatal(err)
	}
}

func (o *older) journal() *switchlog.Journal {
	o.t.Helper()
	j, err := switchlog.Read(o.p.layout(o.home).SwitchJournal())
	if err != nil {
		o.t.Fatal(err)
	}
	return j
}

// handOver has the running warden hand the journal's switch to its keeper.
func (o *older) handOver() {
	o.t.Helper()
	lay := o.p.layout(o.home)
	req, err := api.NewRequest("switch_begin", "test", map[string]string{"journal": lay.SwitchJournal()})
	if err != nil {
		o.t.Fatal(err)
	}
	req.TTY = true
	// Told to wait, it asks again as install does: right after another switch the
	// warden hears only with the keeper's next answer that it is over.
	var r api.Response
	eventually(func() bool {
		r, err = socket.New(lay, realClock).Call(context.Background(), req)
		return err != nil || r.WaitingFor == ""
	})
	if err != nil || !r.OK || r.WaitingFor != "" {
		o.t.Fatalf("the switch was not taken: %+v %v\n%s", r, err, o.logLines("switch."))
	}
}

// waitResult waits until the switch id has ended.
func (o *older) waitResult(id string) switchlog.Result {
	o.t.Helper()
	var j *switchlog.Journal
	if !eventually(func() bool { j = o.journal(); return j != nil && j.ID == id && j.Result != nil }) {
		o.t.Fatalf("the switch %s did not end: %+v\n%s\n%s", id, j, o.logLines("switch.", "keeper.", "nestbox."), o.systemServiceOutput())
	}
	return *j.Result
}

func (o *older) wantResult(id, outcome, stage, code string) switchlog.Result {
	o.t.Helper()
	r := o.waitResult(id)
	if r.Outcome != outcome || r.Stage != stage || r.Code != code {
		o.t.Fatalf("the switch ended %+v, want %s at %s (%q)\n%s", r, outcome, stage, code, o.logLines("switch.", "keeper."))
	}
	return r
}

// waitStage looks closely until the journal has the stage, and fails when the
// switch has ended before.
func (o *older) waitStage(id, stage string) {
	o.t.Helper()
	deadline := realClock.Now().Add(patience)
	for {
		j := o.journal()
		if j != nil && j.ID == id && j.Stage == stage && j.Result == nil {
			return
		}
		if j != nil && j.ID == id && j.Result != nil || realClock.Now().After(deadline) {
			o.t.Fatalf("the switch was never seen at %s: %+v\n%s", stage, j, o.logLines("switch.", "keeper."))
		}
		_ = clock.Sleep(context.Background(), realClock, 2*time.Millisecond)
	}
}

// waitStarts waits until the new version starts, for a scenario that ends the keeper then and
// wants the switch to be done all the same: it may have ended by itself before.
func (o *older) waitStarts(id string) {
	o.t.Helper()
	if !eventually(func() bool {
		j := o.journal()
		return j != nil && j.ID == id && (j.Stage == switchlog.StageStart || j.Result != nil)
	}) {
		o.t.Fatalf("the new version does not start: %+v\n%s", o.journal(), o.logLines("switch.", "keeper."))
	}
}

// steerSwitch has the steps of a switch hold or fail at a point; "" for neither.
func (o *older) steerSwitch(line string) {
	o.t.Helper()
	_ = os.Remove(o.at + ".here")
	tmp := o.at + ".new"
	if err := os.WriteFile(tmp, []byte(line+"\n"), 0o600); err != nil {
		o.t.Fatal(err)
	}
	if err := os.Rename(tmp, o.at); err != nil {
		o.t.Fatal(err)
	}
}

// waitHeld waits until a step holds where steerSwitch said, and returns the
// process id of its command.
func (o *older) waitHeld() int {
	o.t.Helper()
	if !eventually(func() bool { _, err := os.Stat(o.at + ".here"); return err == nil }) {
		o.t.Fatalf("no step holds: %+v\n%s", o.journal(), o.logLines("switch.", "keeper."))
	}
	pid := o.stepPID()
	if pid == 0 {
		o.t.Fatal("no process of nestbox switch")
	}
	return pid
}

// stepPID is the process of nestbox switch on this host, 0 when none runs.
func (o *older) stepPID() int {
	o.adopt()
	for _, p := range o.group() {
		if a := processArgs(p.PID); len(a) > 2 && a[1] == "switch" {
			return p.PID
		}
	}
	return 0
}

// waitLocked waits until a step has begun, which takes the lock first.
func (o *older) waitLocked() {
	o.t.Helper()
	if !eventually(func() bool {
		release, err := fsx.TryLock(o.p.layout(o.home).SwitchLock())
		if err == nil {
			release()
		}
		return errors.Is(err, fsx.ErrLocked)
	}) {
		o.t.Fatalf("no step began: %+v\n%s", o.journal(), o.logLines("switch.", "keeper."))
	}
}

func killed(pid int) { _ = syscall.Kill(pid, syscall.SIGKILL) }

package resources_test

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"nestbox/internal/clocktest"
	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/opened"
	"nestbox/internal/core/statusdoc"
	"nestbox/internal/coretest"
	"nestbox/internal/coretest/extdir"
	"nestbox/internal/decl"
	"nestbox/internal/extform"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/manifest"
	"nestbox/internal/proc"
	"nestbox/internal/resources"
	"nestbox/internal/settings"
	"nestbox/internal/sysinfo"
)

const mb = 1 << 20

// probe stands beside the module under test: it reads the settings files at
// start (the core does not yet), can read them again, listens to the sweep
// notification and reads the status.
type probe struct {
	c      core.Core
	spec   func(lay layout.Layout, folder string, d *core.SpecDraft)
	sweeps []core.Sweep
}

func (*probe) Name() string       { return "probe" }
func (*probe) Declare(*decl.Decl) {}
func (p *probe) Start(c core.Core) error {
	p.c = c
	if p.spec != nil {
		c.Contribute(core.SpecPart(func(folder string, d *core.SpecDraft) { p.spec(c.Layout(), folder, d) }))
	}
	if _, err := c.SettingsFiles().Reload(); err != nil {
		return err
	}
	c.On(core.OnNotify(core.NotifySweep, core.Report, func(d any) { p.sweeps = append(p.sweeps, d.(core.Sweep)) }))
	return nil
}

type rig struct {
	t     *testing.T
	h     *coretest.Harness
	p     *probe
	sys   *sysinfo.Fixed
	procs *coretest.FakeProc
	mod   *resources.Module
}

type rigOpts struct {
	limits  string // the lines of [limits]
	extra   string // more text for host.toml
	folders []string
	takes   func(worker string) time.Duration
	before  func(lay layout.Layout)
	logs    resources.Logs
	keeper  int // the keeper's pid
	spec    func(lay layout.Layout, folder string, d *core.SpecDraft)
}

func writeSettings(t testing.TB, lay layout.Layout, o rigOpts) {
	t.Helper()
	text := string(settings.NewFile(settings.HostFile))
	if o.limits != "" {
		text += "[limits]\n" + o.limits + "\n"
	}
	text += o.extra
	if err := os.MkdirAll(filepath.Dir(lay.HostSettings()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(lay.HostSettings(), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func newRig(t *testing.T, o rigOpts) *rig {
	t.Helper()
	r := &rig{t: t, p: &probe{spec: o.spec}, sys: &sysinfo.Fixed{}, procs: coretest.NewFakeProc()}
	r.sys.SetDisk(sysinfo.Disk{Total: 100 << 30, Free: 50 << 30})
	r.sys.SetMemory(sysinfo.Memory{Total: 16 << 30, Available: 8 << 30})
	opts := []resources.Option{resources.WithSysinfo(r.sys), resources.WithProc(r.procs)}
	if o.logs.Sink != nil || o.logs.Levels != nil {
		opts = append(opts, resources.WithLogs(o.logs))
	}
	r.mod = resources.New(opts...)
	r.h = coretest.New(t, coretest.Options{Folders: o.folders, KeeperPID: o.keeper, WorkerTakes: o.takes, Before: func(lay layout.Layout) {
		writeSettings(t, lay, o)
		if o.before != nil {
			o.before(lay)
		}
	}}, r.p, r.mod)
	return r
}

// jump moves the clock by d in one step, so the timers run once (one recheck
// and one sweep) however long the step: the harness runs each due timer and
// its worker one by one, which a day of minutes would make slow.
func (r *rig) jump(d time.Duration) {
	r.t.Helper()
	r.h.Settle()
	r.h.Clock.Advance(d)
	r.h.Settle()
	r.h.Advance(time.Minute)
}

// reload writes the settings files again and has the warden read them.
func (r *rig) reload(o rigOpts) {
	r.t.Helper()
	writeSettings(r.t, r.h.Layout, o)
	if _, err := r.p.c.SettingsFiles().Reload(); err != nil {
		r.t.Fatal(err)
	}
	r.h.Settle()
}

// file writes a file of size bytes whose time is age before the harness
// clock.
func file(t testing.TB, now time.Time, path string, size int, age time.Duration) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, make([]byte, size), 0o600); err != nil {
		t.Fatal(err)
	}
	mod := now.Add(-age)
	if err := os.Chtimes(path, mod, mod); err != nil {
		t.Fatal(err)
	}
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func (r *rig) openOf(code string) int {
	n := 0
	for _, e := range r.h.EventsOf(code) {
		if e.State == "open" {
			n++
		}
	}
	return n
}

func (r *rig) status() *statusdoc.Doc { return r.p.c.Status() }

// lchtimes sets the time of a symbolic link itself.
func lchtimes(path string, t time.Time) error {
	ts := unix.NsecToTimespec(t.UnixNano())
	return unix.UtimesNanoAt(unix.AT_FDCWD, path, []unix.Timespec{ts, ts}, unix.AT_SYMLINK_NOFOLLOW)
}

// Scenarios.

func TestLogsPastTheTotalCapAreDeletedOldestFirstAndTheCapIsToldOnce(t *testing.T) {
	var logs string
	var old, mid, newest, hooks string
	r := newRig(t, rigOpts{limits: `log_total_mb = 1
log_total_partition_pct = "off"
log_retention = "off"
log_file_mb = "off"`, before: func(lay layout.Layout) {
		logs = lay.Logs()
		old = filepath.Join(logs, "services", "folder", "web", "session-1.jsonl")
		mid = filepath.Join(logs, "services", "folder", "web", "session-2.jsonl")
		newest = filepath.Join(logs, "services", "folder", "docs", "debug-3.log")
		hooks = filepath.Join(logs, "hooks", "hooks-20261130.jsonl")
		now := coretest.Start
		file(t, now, old, 400<<10, 5*time.Hour)
		file(t, now, mid, 400<<10, 3*time.Hour)
		file(t, now, hooks, 400<<10, 2*time.Hour)
		file(t, now, newest, 400<<10, 2*time.Minute)
	}})
	// 1.6 MB against a cap of 1 MB: the two oldest go, whatever the channel.
	if exists(old) || exists(mid) {
		t.Errorf("the oldest files are still there: %v %v", exists(old), exists(mid))
	}
	if !exists(hooks) || !exists(newest) {
		t.Errorf("a newer file went: %v %v", exists(hooks), exists(newest))
	}
	if n := len(r.h.EventsOf("log_cap_reached")); n != 1 {
		t.Fatalf("%d log_cap_reached events", n)
	}
	// The cap is reached again later: no second event inside a day.
	file(t, r.h.Clock.Now(), filepath.Join(logs, "services", "folder", "web", "debug.log"), 900<<10, 0)
	r.jump(2 * time.Hour)
	if exists(hooks) {
		t.Error("the second overflow was not trimmed")
	}
	if n := len(r.h.EventsOf("log_cap_reached")); n != 1 {
		t.Errorf("%d events after a second overflow within a day, want 1", n)
	}
	// After the interval it is told again, as a record of its own.
	file(t, r.h.Clock.Now(), filepath.Join(logs, "services", "folder", "web", "debug-4.log"), 1100<<10, 0)
	r.jump(25 * time.Hour)
	evs := r.h.EventsOf("log_cap_reached")
	if len(evs) != 2 || evs[1].Started.Sub(evs[0].Started) < 24*time.Hour {
		t.Errorf("a day later: %+v, want a second record", evs)
	}
}

func TestTheTotalCapOfThePartitionShareAppliesWhenItIsTheSmaller(t *testing.T) {
	var a, b string
	r := newRig(t, rigOpts{limits: `log_total_mb = 500
log_total_partition_pct = 10
log_retention = "off"`, before: func(lay layout.Layout) {
		a = filepath.Join(lay.Logs(), "services", "folder", "a", "service.log")
		b = filepath.Join(lay.Logs(), "services", "folder", "b", "service.log")
		file(t, coretest.Start, a, 600<<10, 4*time.Hour)
		file(t, coretest.Start, b, 600<<10, 3*time.Hour)
	}})
	// The disk is 100 GB in the fixed reading; shrink it and sweep again.
	r.sys.SetDisk(sysinfo.Disk{Total: 10 * mb, Free: 8 * mb}) // 10 percent of 10 MB is 1 MB
	r.jump(time.Hour)
	if exists(a) || !exists(b) {
		t.Errorf("a %v b %v: the share of the partition did not cap", exists(a), exists(b))
	}
}

func TestLogFilesPastTheRetentionAreDeletedWithClosedEventsAndRejectedFiles(t *testing.T) {
	var oldLog, newLog, oldRejected, newRejected string
	r := newRig(t, rigOpts{limits: `log_retention = "48h"`, before: func(lay layout.Layout) {
		oldLog = filepath.Join(lay.Logs(), "hooks", "hooks-20261128.jsonl")
		newLog = filepath.Join(lay.Logs(), "hooks", "hooks-20261201.jsonl")
		oldRejected = filepath.Join(lay.Rejected(), "machine-1.toml")
		newRejected = filepath.Join(lay.Rejected(), "machine-2.toml")
		file(t, coretest.Start, oldLog, 100, 72*time.Hour)
		file(t, coretest.Start, newLog, 100, time.Hour)
		file(t, coretest.Start, oldRejected, 100, 72*time.Hour)
		file(t, coretest.Start, newRejected, 100, time.Hour)
	}})
	if exists(oldLog) || exists(oldRejected) {
		t.Errorf("past the retention and kept: log %v rejected %v", exists(oldLog), exists(oldRejected))
	}
	if !exists(newLog) || !exists(newRejected) {
		t.Errorf("inside the retention and deleted: log %v rejected %v", exists(newLog), exists(newRejected))
	}
	// A closed event past the retention goes with them; an open one never.
	r.sys.SetDisk(sysinfo.Disk{Total: 100 << 30, Free: 1 << 30}) // 1 percent: disk_low opens
	r.h.Advance(time.Minute)
	r.sys.SetDisk(sysinfo.Disk{Total: 100 << 30, Free: 50 << 30}) // and closes
	r.h.Advance(time.Minute)
	r.sys.SetDisk(sysinfo.Disk{Total: 100 << 30, Free: 1 << 30}) // a second matter, still open
	r.h.Advance(time.Minute)
	if n := len(r.h.EventsOf("disk_low")); n != 2 {
		t.Fatalf("%d disk_low events before the sweep, want 2", n)
	}
	r.jump(60 * time.Hour)
	if last := r.p.sweeps[len(r.p.sweeps)-1]; last.LogRetention != 48*time.Hour {
		t.Errorf("the sweep told the others a retention of %v", last.LogRetention)
	}
	events := r.h.EventsOf("disk_low")
	if len(events) != 1 || events[0].State != "open" {
		t.Fatalf("after the retention: %+v, want the open one only", events)
	}
}

// lastSweep is the record of the newest sweep.
func (r *rig) lastSweep() logx.Record {
	r.t.Helper()
	recs := slices.DeleteFunc(r.h.Logs.Find("resources", "resources.sweep", "", ""),
		func(rec logx.Record) bool { return rec.Msg != "the sweep ran" })
	if len(recs) == 0 {
		r.t.Fatal("no sweep was recorded")
	}
	return recs[len(recs)-1]
}

func TestTheHourlySweepRecordsWhatNestboxItselfTakes(t *testing.T) {
	const keeper = 4242
	r := newRig(t, rigOpts{keeper: keeper, limits: `log_retention = "off"`, before: func(lay layout.Layout) {
		file(t, coretest.Start, filepath.Join(lay.Logs(), "services", "folder", "web", "service.log"), 3000, time.Hour)
	}})
	r.sys.SetResident(map[int]int64{os.Getpid(): 31 * mb, keeper: 25 * mb, 7: mb})
	r.jump(time.Hour)
	rec := r.lastSweep()
	for name, want := range map[string]string{"warden_rss_bytes": "32505856", "keeper_rss_bytes": "26214400", "logs_bytes": "3000"} {
		if got := rec.Attr(name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	if fi, err := os.Stat(r.h.Layout.DB()); err != nil || rec.Attr("db_bytes") != fmt.Sprint(fi.Size()) {
		t.Errorf("db_bytes = %q, the file %v %v", rec.Attr("db_bytes"), fi, err)
	}
	for _, name := range []string{"warden_cpu_ms", "warden_goroutines", "warden_files"} {
		if n, err := strconv.Atoi(rec.Attr(name)); err != nil || n < 1 {
			t.Errorf("%s = %q", name, rec.Attr(name))
		}
	}
}

func TestAFigureOfNestboxThatCannotBeReadIsLeftOut(t *testing.T) {
	r := newRig(t, rigOpts{limits: `log_retention = "off"`})         // no keeper
	r.sys.SetResident(map[int]int64{0: 5 * mb, os.Getpid() + 1: mb}) // neither is this process
	r.jump(time.Hour)
	rec := r.lastSweep()
	for _, name := range []string{"warden_rss_bytes", "keeper_rss_bytes"} {
		if got := rec.Attr(name); got != "" {
			t.Errorf("%s = %q, want none", name, got)
		}
	}
}

func TestACapTurnedOffTakesNoEffect(t *testing.T) {
	var logs []string
	r := newRig(t, rigOpts{limits: `log_file_mb = "off"
log_retention = "off"
log_total_mb = "off"
log_total_partition_pct = "off"
disk_free_pct = "off"
memory_free_pct = "off"`, before: func(lay layout.Layout) {
		for i, age := range []time.Duration{9000 * time.Hour, 5000 * time.Hour, time.Hour} {
			p := filepath.Join(lay.Logs(), "services", "folder", "web", "session-"+string(rune('a'+i))+".jsonl")
			logs = append(logs, p)
			file(t, coretest.Start, p, 3*mb, age)
		}
	}})
	r.sys.SetDisk(sysinfo.Disk{Total: 100 << 30, Free: 1 << 30})
	r.sys.SetMemory(sysinfo.Memory{Total: 16 << 30, Available: 1 << 30})
	r.jump(2 * time.Hour)
	for _, p := range logs {
		if fi, err := os.Stat(p); err != nil || fi.Size() != 3*mb {
			t.Errorf("%s: %v %v", p, fi, err)
		}
	}
	if rotated, _ := filepath.Glob(filepath.Join(r.h.Layout.Logs(), "services", "folder", "web", "*-2*")); len(rotated) != 0 {
		t.Errorf("rotated with the size cap off: %v", rotated)
	}
	for _, code := range []string{"disk_low", "memory_low", "log_cap_reached"} {
		if n := len(r.h.EventsOf(code)); n != 0 {
			t.Errorf("%d %s events with the cap off", n, code)
		}
	}
	// The sweep still tells the others the retention is off.
	if len(r.p.sweeps) == 0 || r.p.sweeps[len(r.p.sweeps)-1].LogRetention != 0 {
		t.Errorf("sweeps told: %+v", r.p.sweeps)
	}
}

func TestAFileOverTheSizeIsRotatedOnceAndItsCopyIsLeftAlone(t *testing.T) {
	var path string
	r := newRig(t, rigOpts{limits: `log_file_mb = 1
log_total_mb = "off"
log_total_partition_pct = "off"`, before: func(lay layout.Layout) {
		path = filepath.Join(lay.Logs(), "services", "folder", "web", "debug.log")
		file(t, coretest.Start, path, 3*mb, 0)
	}})
	copies, _ := filepath.Glob(filepath.Join(filepath.Dir(path), "debug-*.log"))
	if fi, err := os.Stat(path); err != nil || fi.Size() != 0 || len(copies) != 1 {
		t.Fatalf("after the sweep: %v %v copies %v", fi, err, copies)
	}
	r.jump(3 * time.Hour)
	again, _ := filepath.Glob(filepath.Join(filepath.Dir(path), "debug-*.log"))
	if len(again) != 1 {
		t.Errorf("a rotated copy was rotated again: %v", again)
	}
}

func TestAServiceLogInUseIsEmptiedAtTheCapNotDeleted(t *testing.T) {
	var path, other string
	newRig(t, rigOpts{limits: `log_total_mb = 1
log_file_mb = "off"
log_total_partition_pct = "off"`, before: func(lay layout.Layout) {
		path = filepath.Join(lay.Logs(), "services", "folder", "web", "debug.log")
		other = filepath.Join(lay.Logs(), "hooks", "tools-20261130.jsonl")
		file(t, coretest.Start, path, 2*mb, time.Minute)
		file(t, coretest.Start, other, 100<<10, 5*time.Hour)
	}})
	if fi, err := os.Stat(path); err != nil || fi.Size() != 0 {
		t.Errorf("the log in use: %v %v", fi, err)
	}
	if exists(other) {
		t.Error("the deletable file stayed while an open one was emptied")
	}
}

// The logs that a version before 0.5.0 left stay where they are and go by the same
// rules as the new ones, together with them, until nothing is left there.
func TestTheOlderServiceLogsAreSweptWithTheNewOnesUntilNothingIsLeft(t *testing.T) {
	var past, oldest, older, newer, linked, mine string
	r := newRig(t, rigOpts{limits: `log_total_mb = 1
log_file_mb = "off"
log_total_partition_pct = "off"
log_retention = "48h"`, before: func(lay layout.Layout) {
		past = filepath.Join(lay.OlderServiceLogs("gone"), "service.log")
		oldest = filepath.Join(lay.ServiceLogs("extension", "notes"), "service.log")
		older = filepath.Join(lay.OlderServiceLogs("web"), "debug-1.log")
		newer = filepath.Join(lay.ServiceLogs("folder", "web"), "service.log")
		file(t, coretest.Start, past, 100, 49*time.Hour)
		file(t, coretest.Start, oldest, 400<<10, 5*time.Hour)
		file(t, coretest.Start, older, 400<<10, 4*time.Hour)
		file(t, coretest.Start, newer, 400<<10, 3*time.Hour)
		user := t.TempDir()
		mine = filepath.Join(user, "mine.log")
		file(t, coretest.Start, mine, 100, 9000*time.Hour)
		linked = filepath.Join(lay.OlderServiceLogs("docs"), "elsewhere")
		if err := os.MkdirAll(filepath.Dir(linked), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(user, linked); err != nil {
			t.Fatal(err)
		}
	}})
	lay := r.h.Layout
	if exists(filepath.Dir(past)) || exists(oldest) {
		t.Errorf("past the retention %v, the oldest of both places over the cap %v", exists(filepath.Dir(past)), exists(oldest))
	}
	if !exists(older) || !exists(newer) || !exists(linked) || !exists(mine) {
		t.Errorf("gone: older %v newer %v, the link %v, what it leads to %v", !exists(older), !exists(newer), !exists(linked), !exists(mine))
	}
	if err := os.Remove(linked); err != nil {
		t.Fatal(err)
	}
	r.jump(45 * time.Hour)
	if exists(older) || !exists(lay.OlderServiceLogs("")) && !exists(newer) {
		t.Errorf("the older log %v, the newer %v", exists(older), exists(newer))
	}
	if exists(lay.OlderServiceLogs("")) {
		t.Error("the older place is still there with nothing in it")
	}
	if !exists(lay.ServiceLogs("", "")) {
		t.Error("the place of the logs is gone")
	}
}

// The debug log of a service that runs is held open wherever its launch spec has it,
// and before the keeper has said what runs, at both places.
func TestTheDebugLogOfARunningServiceStaysAtTheOlderPlaceToo(t *testing.T) {
	var held, left string
	r := newRig(t, rigOpts{folders: []string{"web"}, limits: `log_retention = "48h"`, before: func(lay layout.Layout) {
		held, left = lay.OlderServiceDebugLog("web"), lay.ServiceDebugLog("folder", "web")
		file(t, coretest.Start, held, 100, 9000*time.Hour)
		file(t, coretest.Start, left, 100, 9000*time.Hour)
	}, spec: func(lay layout.Layout, folder string, d *core.SpecDraft) {
		d.Exe, d.Cwd = "/c/claude", "/srv/"+folder
		d.Args = []string{"--debug-file", lay.OlderServiceDebugLog(folder)}
	}})
	if !exists(held) || !exists(left) {
		t.Fatalf("at the start: %v, %v", exists(held), exists(left))
	}
	r.jump(time.Hour)
	if !exists(held) || exists(left) {
		t.Errorf("the log in use is there: %v; the one nobody writes to: %v", exists(held), exists(left))
	}
}

// A session that nestbox opened keeps its debug log open, however long it is quiet.
func TestTheDebugLogOfASessionThatNestboxOpenedStaysWhileItRuns(t *testing.T) {
	r := newRig(t, rigOpts{folders: []string{"web"}, limits: `log_retention = "48h"`})
	runs, gone := r.h.Layout.SessionDebugLog("folder", "web", 3), r.h.Layout.SessionDebugLog("folder", "web", 2)
	core.Opened(r.p.c).Known(opened.Session{ID: "b1", Folder: "web", Seq: 3, PID: 70, Start: coretest.Start})
	for _, p := range []string{runs, gone} {
		file(t, coretest.Start, p, 100, 9000*time.Hour)
	}
	r.jump(time.Hour)
	if !exists(runs) || exists(gone) {
		t.Errorf("of one that runs it is there: %v, of one that is gone: %v", exists(runs), exists(gone))
	}
}

// A folder that is turned off is in no report of the keeper's: its logs go by the
// retention like any other.
func TestTheLogsOfAFolderThatIsTurnedOffGoByTheRetention(t *testing.T) {
	var logs []string
	r := newRig(t, rigOpts{folders: []string{"web"}, limits: `log_retention = "48h"`, before: func(lay layout.Layout) {
		logs = []string{lay.OlderServiceDebugLog("web"), lay.ServiceDebugLog("folder", "web")}
		for _, p := range logs {
			file(t, coretest.Start, p, 100, 9000*time.Hour)
		}
	}})
	r.p.c.Publish(facts.SetEnabled("web", false))
	r.h.RestartKeeper()
	r.jump(time.Hour)
	for _, p := range logs {
		if exists(p) {
			t.Errorf("%s is still there", p)
		}
	}
}

// At the total cap the log of what a service's runs printed goes like any file that
// nobody keeps open; it is not emptied.
func TestTheLogOfAServicesRunsIsDeletedAtTheCapNotEmptied(t *testing.T) {
	var log, newer string
	newRig(t, rigOpts{limits: `log_total_mb = 1
log_file_mb = "off"
log_total_partition_pct = "off"`, before: func(lay layout.Layout) {
		log, newer = lay.ServiceLog("extension", "notes"), filepath.Join(lay.ServiceLogs("folder", "web"), "debug-1.log")
		file(t, coretest.Start, log, 900<<10, 2*time.Minute)
		file(t, coretest.Start, newer, 900<<10, time.Minute)
	}})
	if fi, err := os.Stat(newer); exists(log) || err != nil || fi.Size() == 0 {
		t.Errorf("the log is there: %v; the newer file: %v, %v", exists(log), fi, err)
	}
}

// Logs that lie elsewhere by a link are left alone, their empty folders too.
func TestNoFolderIsDeletedThroughALinkOfTheLogs(t *testing.T) {
	away := t.TempDir()
	newRig(t, rigOpts{before: func(lay layout.Layout) {
		if err := errors.Join(os.MkdirAll(filepath.Join(away, "nests", "web"), 0o700), os.MkdirAll(lay.Data, 0o700),
			os.RemoveAll(lay.Logs()), os.Symlink(away, lay.Logs())); err != nil {
			t.Fatal(err)
		}
	}})
	if !exists(filepath.Join(away, "nests", "web")) {
		t.Error("a folder was deleted where the link leads")
	}
}

// The size of the setting holds for a service's log as it is written.
func TestAServicesLogIsRotatedAtTheSizeOfTheSetting(t *testing.T) {
	r := newRig(t, rigOpts{folders: []string{"web"}, limits: `log_file_mb = 1`, spec: func(_ layout.Layout, folder string, d *core.SpecDraft) {
		d.Exe, d.Cwd = "/c/claude", "/srv/"+folder
	}})
	log := r.h.Layout.ServiceLog("folder", "web")
	file(t, r.h.Clock.Now(), log, mb-10, 0)
	r.h.Keeper.Exit("web", 1)
	r.h.Settle()
	copies, _ := filepath.Glob(filepath.Join(filepath.Dir(log), "service-*.log"))
	if fi, err := os.Stat(log); err != nil || fi.Size() > 1000 || len(copies) != 1 {
		t.Errorf("the log %v, %v; copies %v", fi, err, copies)
	}
}

func TestOnlyTheTemporaryEntriesAreDeletedAndNeverWhatALinkPointsTo(t *testing.T) {
	var oldTmp, newTmp, busyTmp, link, userFile, record, version, logLink, nestFile string
	newRig(t, rigOpts{limits: `log_retention = "48h"`, before: func(lay layout.Layout) {
		now := coretest.Start
		oldTmp = filepath.Join(lay.Tmp(), "download-1")
		newTmp = filepath.Join(lay.Tmp(), "download-2")
		file(t, now, filepath.Join(oldTmp, "part"), 100, 3*time.Hour)
		if err := os.Chtimes(oldTmp, now.Add(-3*time.Hour), now.Add(-3*time.Hour)); err != nil {
			t.Fatal(err)
		}
		file(t, now, newTmp, 100, 5*time.Minute)
		// A folder whose own time is old but that has a file written inside
		// lately is still in use.
		busyTmp = filepath.Join(lay.Tmp(), "download-3")
		file(t, now, filepath.Join(busyTmp, "part"), 100, 10*time.Minute)
		if err := os.Chtimes(busyTmp, now.Add(-5*time.Hour), now.Add(-5*time.Hour)); err != nil {
			t.Fatal(err)
		}
		user := t.TempDir()
		userFile = filepath.Join(user, "notes.txt")
		file(t, now, userFile, 100, 9000*time.Hour)
		link = filepath.Join(lay.Tmp(), "link-to-notes")
		if err := os.Symlink(userFile, link); err != nil {
			t.Fatal(err)
		}
		old := now.Add(-4 * time.Hour)
		_ = lchtimes(link, old)
		record = filepath.Join(lay.ConfigDir, "projects", "web", "session.jsonl")
		file(t, now, record, 100, 9000*time.Hour)
		version = filepath.Join(lay.ClaudeVersions(), "2.0.1", "claude")
		file(t, now, version, 100, 9000*time.Hour)
		logLink = filepath.Join(lay.Logs(), "services", "folder", "web", "debug.log")
		if err := os.MkdirAll(filepath.Dir(logLink), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(userFile, logLink); err != nil {
			t.Fatal(err)
		}
		_ = lchtimes(logLink, old)
		nestFile = filepath.Join(lay.ServiceFiles(ipc.Folder("web").Parts()), "settings.json")
		file(t, now, nestFile, 100, 9000*time.Hour)
	}})
	if exists(oldTmp) || exists(link) {
		t.Errorf("old temporary entries stayed: %v %v", exists(oldTmp), exists(link))
	}
	if !exists(newTmp) || !exists(busyTmp) {
		t.Errorf("a young temporary entry was deleted: %v %v", exists(newTmp), exists(busyTmp))
	}
	for name, p := range map[string]string{"the user's file": userFile, "a session record": record,
		"a version": version, "a file under the nest folder": nestFile} {
		if !exists(p) {
			t.Errorf("%s was deleted", name)
		}
	}
	if !exists(logLink) {
		t.Error("a link among the logs was followed or removed")
	}
}

// Disk and memory.

func TestFreeDiskBelowTheLimitOpensOneEventBeforeItRunsOutAndClosesItWhenAbove(t *testing.T) {
	r := newRig(t, rigOpts{})
	r.sys.SetDisk(sysinfo.Disk{Total: 100 << 30, Free: 8 << 30}) // 8 percent, limit 10
	r.h.Advance(time.Minute)
	evs := r.h.EventsOf("disk_low")
	if len(evs) != 1 || evs[0].State != "open" || evs[0].Fields["limit_pct"] != "10" {
		t.Fatalf("events %+v", evs)
	}
	r.h.Advance(10 * time.Minute)
	if n := len(r.h.EventsOf("disk_low")); n != 1 {
		t.Fatalf("%d events after more readings, want one", n)
	}
	r.sys.SetDisk(sysinfo.Disk{Total: 100 << 30, Free: 12 << 30})
	r.h.Advance(time.Minute)
	if r.openOf("disk_low") != 0 {
		t.Fatal("the event stayed open above the limit")
	}
}

func TestAnAcknowledgedDiskEventHoldsItsMatterUntilTheDiskIsAboveTheLimit(t *testing.T) {
	r := newRig(t, rigOpts{})
	r.sys.SetDisk(sysinfo.Disk{Total: 100 << 30, Free: 5 << 30})
	r.h.Advance(time.Minute)
	ev := r.h.EventsOf("disk_low")[0]
	if err := r.p.c.Events().Ack(t.Context(), ev.ID, "terminal"); err != nil {
		t.Fatal(err)
	}
	r.h.Advance(5 * time.Minute)
	if n := len(r.h.EventsOf("disk_low")); n != 1 {
		t.Fatalf("%d events: an acknowledged matter opened again", n)
	}
	r.sys.SetDisk(sysinfo.Disk{Total: 100 << 30, Free: 30 << 30})
	r.h.Advance(time.Minute)
	r.sys.SetDisk(sysinfo.Disk{Total: 100 << 30, Free: 4 << 30})
	r.h.Advance(time.Minute)
	if n := len(r.h.EventsOf("disk_low")); n != 2 {
		t.Fatalf("%d events: the held matter was not released when the cause went", n)
	}
}

func TestMemoryBelowTheLimitOpensTheEventOnlyAfterTheWindow(t *testing.T) {
	r := newRig(t, rigOpts{})
	r.sys.SetMemory(sysinfo.Memory{Total: 16 << 30, Available: 1 << 30}) // a sixteenth of it
	r.h.Advance(3 * time.Minute)
	if len(r.h.EventsOf("memory_low")) != 0 {
		t.Fatal("the event opened inside the window")
	}
	// A recovery inside the window starts it over.
	r.sys.SetMemory(sysinfo.Memory{Total: 16 << 30, Available: 8 << 30})
	r.h.Advance(time.Minute)
	r.sys.SetMemory(sysinfo.Memory{Total: 16 << 30, Available: 1 << 30})
	r.h.Advance(4 * time.Minute)
	if len(r.h.EventsOf("memory_low")) != 0 {
		t.Fatal("the window was not started again after a recovery")
	}
	r.h.Advance(2 * time.Minute)
	if r.openOf("memory_low") != 1 {
		t.Fatalf("events %+v", r.h.EventsOf("memory_low"))
	}
	r.h.Advance(20 * time.Minute)
	if n := len(r.h.EventsOf("memory_low")); n != 1 {
		t.Fatalf("%d events", n)
	}
	r.sys.SetMemory(sysinfo.Memory{Total: 16 << 30, Available: 8 << 30})
	r.h.Advance(time.Minute)
	if r.openOf("memory_low") != 0 {
		t.Fatal("the event stayed open")
	}
}

func TestTheOpenDiskAndMemoryEventsSurviveAWardenRestartAndCloseAfterIt(t *testing.T) {
	r := newRig(t, rigOpts{limits: `memory_free_window = "off"`})
	r.sys.SetDisk(sysinfo.Disk{Total: 100 << 30, Free: 2 << 30})
	r.sys.SetMemory(sysinfo.Memory{Total: 16 << 30, Available: 1 << 30})
	r.h.Advance(time.Minute)
	if r.openOf("disk_low") != 1 || r.openOf("memory_low") != 1 {
		t.Fatal("the events did not open")
	}
	r.h.Restart()
	r.h.Advance(5 * time.Minute)
	if len(r.h.EventsOf("disk_low")) != 1 || len(r.h.EventsOf("memory_low")) != 1 {
		t.Fatalf("a restart opened new events: %d %d", len(r.h.EventsOf("disk_low")), len(r.h.EventsOf("memory_low")))
	}
	r.sys.SetDisk(sysinfo.Disk{Total: 100 << 30, Free: 50 << 30})
	r.sys.SetMemory(sysinfo.Memory{Total: 16 << 30, Available: 8 << 30})
	r.h.Advance(time.Minute)
	if r.openOf("disk_low") != 0 || r.openOf("memory_low") != 0 {
		t.Fatal("after a restart the events did not close when the cause was gone")
	}
}

func TestADiskThatCannotBeReadOpensNothingAndIsLoggedOnce(t *testing.T) {
	r := newRig(t, rigOpts{})
	r.sys.SetErr(os.ErrPermission)
	r.h.Advance(10 * time.Minute)
	if len(r.h.EventsOf("disk_low"))+len(r.h.EventsOf("memory_low")) != 0 {
		t.Fatal("an event opened on no reading")
	}
	if n := len(r.h.Logs.Find("resources", "resources.observe", "host_unreadable", "")); n != 1 {
		t.Fatalf("%d records of the failure, want one", n)
	}
}

func TestDriveNearlyFullOpensTheEventAndTrimsTheLogsAtOnce(t *testing.T) {
	var big, small string
	r := newRig(t, rigOpts{limits: `log_total_mb = 1
log_file_mb = "off"
log_total_partition_pct = "off"`, before: func(lay layout.Layout) {
		big = filepath.Join(lay.Logs(), "services", "folder", "web", "session-1.jsonl")
		small = filepath.Join(lay.Logs(), "hooks", "hooks-20261201.jsonl")
		file(t, coretest.Start, big, 600<<10, 3*time.Hour)
		file(t, coretest.Start, small, 100<<10, time.Hour)
	}})
	// Within the cap at start. Logs then grow past it and the disk is 3 percent free.
	file(t, r.h.Clock.Now(), filepath.Join(r.h.Layout.Logs(), "services", "folder", "web", "session-2.jsonl"), 600<<10, 0)
	r.sys.SetDisk(sysinfo.Disk{Total: 100 << 30, Free: 3 << 30})
	r.h.Advance(time.Minute) // a minute, not the hour: the low reading sweeps by itself
	if r.openOf("disk_low") != 1 {
		t.Fatal("no disk_low")
	}
	// It is the host's, with the figure and the time, in the log as in the event.
	e, l := r.h.EventsOf("disk_low")[0], r.h.Logs.Find("resources", "resources.disk", "", "")
	if e.Folder != "" || e.Fields["free_pct"] != "3.0" || !e.Started.Equal(r.h.Clock.Now()) {
		t.Errorf("the event: %+v", e)
	}
	if len(l) != 1 || l[0].Attr("free_pct") != "3" || !l[0].T.Equal(e.Started) {
		t.Errorf("the log: %+v", l)
	}
	if exists(big) {
		t.Error("the oldest log was not trimmed by the cap when the disk ran low")
	}
	// Nothing was written to the disk to get here: the figures were injected.
}

// The size of an extension's service is its log alone, and one that was not started
// yet takes no memory.
func TestTheLogOfAnExtensionsServiceIsMeasuredWithoutItsData(t *testing.T) {
	r := newRig(t, rigOpts{before: func(lay layout.Layout) {
		dir := filepath.Join(lay.Home, "notes")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, manifest.File), []byte(extdir.Head("notes", "1.0.0", "b")+`, "service": {"run": ["sh"]}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := coretest.SaveExtension(lay, "notes", extform.Record{ServiceAsked: true, Source: extform.Source{Kind: extform.FromFolder, Address: dir}}); err != nil {
			t.Fatal(err)
		}
		file(t, coretest.Start, lay.ServiceLog("extension", "notes"), 2*mb, 0)
		file(t, coretest.Start, filepath.Join(lay.ExtensionData("notes"), "large"), 9*mb, 0)
	}})
	r.h.RunExtension("notes")
	r.h.Advance(time.Minute)
	if f := r.status().Services[ipc.Extension("notes")]; f["logs_mb"].Value != int64(2) {
		t.Errorf("its log has %v MB", f["logs_mb"].Value)
	}
	// The list of the extensions has the same figure.
	var logs *int64
	core.Extensions(r.p.c).Listed("notes", func(rows []extform.Listed, err error) {
		if err == nil && len(rows) == 1 && rows[0].Service != nil {
			logs = rows[0].Service.LogsMB
		}
	})
	r.h.Settle()
	if logs == nil || *logs != 2 {
		t.Errorf("the list has %v", logs)
	}
}

// Per-folder figures.

func TestEachFoldersMemoryAndLogUseAreInTheStatus(t *testing.T) {
	r := newRig(t, rigOpts{folders: []string{"web", "docs", "idle"}, before: func(lay layout.Layout) {
		file(t, coretest.Start, filepath.Join(lay.ServiceLogs("folder", "web"), "debug.log"), 2*mb, 0)
		file(t, coretest.Start, lay.OlderServiceDebugLog("web"), mb, 0)
		file(t, coretest.Start, filepath.Join(lay.ServiceLogs("folder", "docs"), "debug.log"), mb/2, 0)
		file(t, coretest.Start, filepath.Join(lay.ServiceFiles(ipc.Folder("docs").Parts()), "settings.json"), mb/2, 0)
	}, limits: `log_file_mb = "off"`})
	r.procs.Add(
		proc.Info{PID: 100, PPID: 1, PGID: 100}, proc.Info{PID: 101, PPID: 100, PGID: 100},
		proc.Info{PID: 200, PPID: 1, PGID: 200}, proc.Info{PID: 300, PPID: 1, PGID: 300})
	r.sys.SetResident(map[int]int64{100: 300 * mb, 101: 50 * mb, 200: 120 * mb, 300: 999 * mb})
	r.h.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("web"), State: ipc.StateRunning, PID: 100, PGID: 100})
	r.h.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("docs"), State: ipc.StateRunning, PID: 200, PGID: 200})
	r.h.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("idle"), State: ipc.StateStopped})
	r.h.Advance(time.Minute)
	doc := r.status()
	want := map[string][2]any{"web": {int64(350), int64(3)}, "docs": {int64(120), int64(1)}, "idle": {int64(0), int64(0)}}
	for folder, w := range want {
		f := doc.Folders[folder]
		if f["memory_mb"].Value != w[0] || f["logs_mb"].Value != w[1] {
			t.Errorf("%s: memory %v logs %v, want %v and %v", folder, f["memory_mb"].Value, f["logs_mb"].Value, w[0], w[1])
		}
		if f["memory_mb"].Source == "" || f["logs_mb"].At.IsZero() {
			t.Errorf("%s: a figure with no source or time", folder)
		}
	}
}

func TestAFigureThatCannotBeReadIsUnknownNeverAGuess(t *testing.T) {
	r := newRig(t, rigOpts{folders: []string{"web", "fresh"}})
	r.h.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("web"), State: ipc.StateRunning, PID: 100, PGID: 100})
	r.h.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("fresh"), State: ipc.StateStarting, PID: 400, PGID: 400})
	r.procs.Add(proc.Info{PID: 100, PPID: 1, PGID: 100})
	r.sys.SetErr(os.ErrPermission)
	r.h.Advance(time.Minute)
	doc := r.status()
	for _, folder := range []string{"web", "fresh"} {
		if v := doc.Folders[folder]["memory_mb"]; v.Value != nil || !v.Unread {
			t.Errorf("%s memory %+v, want unread", folder, v)
		}
	}
}

func TestTheSizeOfClaudeCodesOwnFilesOutsideTheDataLocationIsShownAndLeftAlone(t *testing.T) {
	var child, spawn string
	r := newRig(t, rigOpts{limits: `log_retention = "48h"`, before: func(lay layout.Layout) {
		child = filepath.Join(lay.ConfigDir, "child-logs", "c1", "copy.jsonl")
		spawn = filepath.Join(lay.ConfigDir, "bridge-spawn", "s1", "work")
		file(t, coretest.Start, child, 2*mb, 9000*time.Hour)
		file(t, coretest.Start, spawn, mb, 9000*time.Hour)
	}})
	got, ok := r.status().Host["resources.claude_logs_outside"]
	if !ok {
		t.Fatal("no claude_logs_outside")
	}
	v := got.Value.(map[string]any)
	if v["bytes"] != int64(3*mb) || v["path"] != r.h.Layout.ConfigDir {
		t.Errorf("claude_logs_outside %v", v)
	}
	if !exists(child) || !exists(spawn) {
		t.Error("a file outside the data location was deleted")
	}
}

// The size of Claude Code's files outside carries the cap nestbox's own logs
// have as set, which the full status measures them against; none when off.
func TestTheFilesOutsideCarryTheLogTotalCapAsSet(t *testing.T) {
	for limits, want := range map[string]any{`log_retention = "48h"`: 500, "log_total_mb = 800": 800, `log_total_mb = "off"`: nil} {
		r := newRig(t, rigOpts{limits: limits})
		got, ok := r.status().Host["resources.claude_logs_outside"]
		if !ok {
			t.Fatalf("%s: no claude_logs_outside", limits)
		}
		if v := got.Value.(map[string]any); v["limit_mb"] != want {
			t.Errorf("%s: limit_mb %v, want %v", limits, v["limit_mb"], want)
		}
	}
}

// The debug switch, and the log file's settings.

func TestTheDebugSwitchTurnsDebugOnForATimeAndEndsByItself(t *testing.T) {
	levels := logx.NewLevels()
	r := newRig(t, rigOpts{logs: resources.Logs{Levels: levels}})
	now := r.h.Clock.Now()
	if levels.Debug(now, "online", "") {
		t.Fatal("debug was on")
	}
	resp := r.h.Call(coretest.Terminal(), false, resources.OpLogs, resources.DebugArgs{Selector: "online", For: "10m"})
	if resp.Error != nil {
		t.Fatalf("%+v", resp.Error)
	}
	if !levels.Debug(r.h.Clock.Now(), "online", "") || levels.Debug(r.h.Clock.Now(), "hook", "") {
		t.Fatal("the switch did not select its component only")
	}
	b, err := os.ReadFile(r.h.Layout.LogDebug())
	if err != nil {
		t.Fatal(err)
	}
	sel, err := logx.DecodeSwitch(b)
	if err != nil || len(sel) != 1 || sel[0].Selector != "online" || !sel[0].Until.Equal(now.Add(10*time.Minute)) {
		t.Fatalf("the file holds %v %v", sel, err)
	}
	last, ok := r.h.Keeper.Last(ipc.TypeLogDebug)
	if !ok || len(last.Debug) != 1 {
		t.Fatalf("the keeper was told %+v", last)
	}
	// It survives a restart, and ends at its time.
	r.h.Restart()
	if !levels.Debug(r.h.Clock.Now(), "online", "") {
		t.Fatal("the switch was lost at a restart")
	}
	r.h.Advance(11 * time.Minute)
	if levels.Debug(r.h.Clock.Now(), "online", "") {
		t.Fatal("the switch did not end")
	}
	b, _ = os.ReadFile(r.h.Layout.LogDebug())
	if sel, _ := logx.DecodeSwitch(b); len(sel) != 0 {
		t.Fatalf("the file still holds %v", sel)
	}
	last, _ = r.h.Keeper.Last(ipc.TypeLogDebug)
	if len(last.Debug) != 0 {
		t.Fatalf("the keeper was not told it ended: %+v", last)
	}
}

// A command a session's shell runs (a caller of the class other) turns the
// switch on at once: it is a query, no change is proposed and nothing waits for
// a confirmation.
func TestTheDebugSwitchFromASessionsCommandNeedsNoConfirmation(t *testing.T) {
	levels := logx.NewLevels()
	r := newRig(t, rigOpts{logs: resources.Logs{Levels: levels}})
	resp := r.h.Call(coretest.Other(), false, resources.OpLogs, resources.DebugArgs{Selector: "online", For: "10m"})
	if resp.Error != nil || !resp.OK {
		t.Fatalf("%+v", resp)
	}
	if !levels.Debug(r.h.Clock.Now(), "online", "") {
		t.Fatal("the switch is not on")
	}
	if recs, err := r.p.c.Changes().Records(); err != nil || len(recs) != 0 {
		t.Fatalf("the switch recorded changes: %+v, %v", recs, err)
	}
}

func TestTheDebugSwitchRefusesABadSelectorAndABadTime(t *testing.T) {
	r := newRig(t, rigOpts{})
	for _, a := range []resources.DebugArgs{{Selector: "Not A Component", For: "5m"}, {Selector: "online", For: "soon"},
		{Selector: "online", For: "-5m"}, {Selector: "folder:", For: "5m"}} {
		if resp := r.h.Call(coretest.Terminal(), false, resources.OpLogs, a); resp.Error == nil {
			t.Errorf("%+v was taken", a)
		}
	}
	if exists(r.h.Layout.LogDebug()) {
		t.Error("a refused switch wrote the file")
	}
}

func TestTheSettingsSetTheLogFilesSizeAndTheDebugSelectors(t *testing.T) {
	clk := r0Clock()
	dir := t.TempDir()
	sink, err := logx.OpenFile(filepath.Join(dir, "warden.jsonl"), clk, 10*mb)
	if err != nil {
		t.Fatal(err)
	}
	defer sink.Close()
	levels := logx.NewLevels()
	r := newRig(t, rigOpts{limits: `log_file_mb = 1`, extra: "[log]\ndebug = [\"online\", \"folder:web\"]\n",
		logs: resources.Logs{Sink: sink, Levels: levels}})
	now := r.h.Clock.Now()
	if !levels.Debug(now, "online", "") || !levels.Debug(now, "x", "web") || levels.Debug(now, "hook", "") {
		t.Error("the log.debug selectors are not in effect")
	}
	write := func() {
		log := logx.New(sink, clk, levels, "core")
		for range 30 {
			log.Info("fill", "A record to fill the file.", "pad", strings.Repeat("x", 100<<10))
		}
	}
	write() // 3 MB of records against 1 MB
	if copies, _ := filepath.Glob(filepath.Join(dir, "warden-*.jsonl")); len(copies) == 0 {
		t.Fatal("the file was not rotated at the size of the setting")
	}
	r.reload(rigOpts{limits: `log_file_mb = "off"`, extra: "[log]\ndebug = []\n"})
	if levels.Debug(now, "online", "") {
		t.Error("the selectors of a changed setting stayed")
	}
	before, _ := filepath.Glob(filepath.Join(dir, "warden-*.jsonl"))
	write()
	after, _ := filepath.Glob(filepath.Join(dir, "warden-*.jsonl"))
	if len(after) != len(before) {
		t.Errorf("rotated with the size cap off: %d copies became %d", len(before), len(after))
	}
}

func TestFileBytesAndDebugSelectorsReadTheKeys(t *testing.T) {
	var keys []decl.Key
	for _, d := range core.Decls(resources.New()) {
		keys = append(keys, d.Keys()...)
	}
	reg, err := settings.NewRegistry(keys...)
	if err != nil {
		t.Fatal(err)
	}
	set, _ := reg.Parse(nil)
	if resources.FileBytes(set) != 10*mb || len(resources.DebugSelectors(set)) != 0 {
		t.Errorf("defaults: %d %v", resources.FileBytes(set), resources.DebugSelectors(set))
	}
	set, rep := reg.Parse(map[settings.File][]byte{settings.HostFile: []byte(
		string(settings.NewFile(settings.HostFile)) + "[limits]\nlog_file_mb = \"off\"\n[log]\ndebug = [\"*\"]\n")})
	if set == nil {
		t.Fatal(rep.Problems)
	}
	if resources.FileBytes(set) != 0 || len(resources.DebugSelectors(set)) != 1 {
		t.Errorf("set: %d %v", resources.FileBytes(set), resources.DebugSelectors(set))
	}
}

func TestEveryDefaultOfTheLimitsIsTheReferencesAndEveryCapAcceptsOff(t *testing.T) {
	var keys []decl.Key
	for _, d := range core.Decls(resources.New()) {
		keys = append(keys, d.Keys()...)
	}
	want := map[string]bool{"limits.log_file_mb": true, "limits.log_retention": true, "limits.log_total_mb": true,
		"limits.log_total_partition_pct": true, "limits.disk_free_pct": true, "limits.memory_free_pct": true,
		"limits.memory_free_window": true}
	for _, k := range keys {
		if want[k.Name()] {
			delete(want, k.Name())
			if !k.OffAllowed() {
				t.Errorf("%s does not take off", k.Name())
			}
		}
	}
	if len(want) != 0 {
		t.Errorf("not declared: %v", want)
	}
}

func r0Clock() *clocktest.Fake { return clocktest.New(coretest.Start) }

func TestAKeeperThatSaysHelloIsToldTheDebugSelectorsInEffect(t *testing.T) {
	r := newRig(t, rigOpts{extra: "[log]\ndebug = [\"online\"]\n"})
	r.h.Restart()
	last, ok := r.h.Keeper.Last(ipc.TypeLogDebug)
	if !ok || len(last.Debug) != 1 || last.Debug[0].Selector != "online" || !last.Debug[0].Until.IsZero() {
		t.Fatalf("the keeper was told %+v", last)
	}
}

func TestAChangedLogSizeReachesTheKeeperWithTheDebugSelectors(t *testing.T) {
	r := newRig(t, rigOpts{limits: `log_file_mb = 1`})
	r.reload(rigOpts{limits: `log_file_mb = 2`, extra: "[log]\ndebug = [\"online\"]\n"})
	last, ok := r.h.Keeper.Last(ipc.TypeLogDebug)
	if !ok || last.LogFileBytes == nil || *last.LogFileBytes != 2<<20 || len(last.Debug) != 1 {
		t.Fatalf("the keeper was told %+v", last)
	}
}

func TestAQuietRunningServicesDebugLogIsEmptiedAtTheCapNotDeleted(t *testing.T) {
	r := newRig(t, rigOpts{folders: []string{"web"}, limits: `log_total_mb = 1
log_file_mb = "off"
log_total_partition_pct = "off"`})
	path := filepath.Join(r.h.Layout.Logs(), "services", "folder", "web", "debug.log")
	other := filepath.Join(r.h.Layout.Logs(), "hooks", "tools-20261130.jsonl")
	file(t, r.h.Clock.Now(), path, 2*mb, 5*time.Hour)
	file(t, r.h.Clock.Now(), other, 100<<10, 6*time.Hour)
	r.h.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("web"), State: ipc.StateRunning, PID: 4242})
	r.jump(3 * time.Hour)
	if fi, err := os.Stat(path); err != nil || fi.Size() != 0 {
		t.Errorf("the debug log of a running service that was quiet for hours: %v %v", fi, err)
	}
	if exists(other) {
		t.Error("the deletable file stayed")
	}
}

func TestTheSweepLeavesTheWardensAndKeepersOwnLogsToTheirWriters(t *testing.T) {
	var warden, keeper, other string
	newRig(t, rigOpts{limits: `log_file_mb = 1
log_total_mb = "off"
log_total_partition_pct = "off"`, before: func(lay layout.Layout) {
		warden, keeper = lay.WardenLog(), lay.KeeperLog()
		other = filepath.Join(lay.Logs(), "hooks", "tools-20261130.jsonl")
		file(t, coretest.Start, warden, 3*mb, 0)
		file(t, coretest.Start, keeper, 3*mb, 0)
		file(t, coretest.Start, other, 3*mb, 0)
	}})
	for _, p := range []string{warden, keeper} {
		if fi, err := os.Stat(p); err != nil || fi.Size() != 3*mb {
			t.Errorf("%s was rotated or emptied by the sweep: %v %v", filepath.Base(p), fi, err)
		}
		if copies, _ := filepath.Glob(strings.TrimSuffix(p, ".jsonl") + "-*.jsonl"); len(copies) != 0 {
			t.Errorf("copies of %s: %v", filepath.Base(p), copies)
		}
	}
	if fi, err := os.Stat(other); err != nil || fi.Size() != 0 {
		t.Errorf("another file over the size was not rotated: %v %v", fi, err)
	}
}

// What the conversions did stays, however old and however full the logs are:
// its writer keeps it short.
func TestTheSweepLeavesTheLogOfTheSwitches(t *testing.T) {
	var switches, other string
	newRig(t, rigOpts{limits: `log_file_mb = 1
log_total_mb = 1
log_retention = "24h"`, before: func(lay layout.Layout) {
		switches, other = lay.SwitchLog(), filepath.Join(lay.Logs(), "install.jsonl")
		file(t, coretest.Start, switches, 3*mb, 100*24*time.Hour)
		file(t, coretest.Start, other, 3*mb, 100*24*time.Hour)
	}})
	if fi, err := os.Stat(switches); err != nil || fi.Size() != 3*mb {
		t.Errorf("the sweep touched it: %v %v", fi, err)
	}
	if copies, _ := filepath.Glob(strings.TrimSuffix(switches, ".jsonl") + "-*.jsonl"); len(copies) != 0 {
		t.Errorf("copies %v", copies)
	}
	if fi, err := os.Stat(other); err == nil && fi.Size() != 0 {
		t.Error("an old log of another kind stayed whole")
	}
}

// Before the first reading nothing is known, which is not that it could not be read.
func TestWhatWasNotMeasuredYetIsNoneAndNotUnread(t *testing.T) {
	r := newRig(t, rigOpts{folders: []string{"web"}, takes: func(string) time.Duration { return time.Second }})
	look := func(when string, measured bool) {
		t.Helper()
		doc := r.status()
		for name, v := range map[string]statusdoc.Value{"memory_mb": doc.Folders["web"]["memory_mb"], "logs_mb": doc.Folders["web"]["logs_mb"],
			"claude_logs_outside": doc.Host["resources.claude_logs_outside"]} {
			if (v.Value != nil) != measured || v.Unread || v.Source == "" {
				t.Errorf("%s: %s %+v", when, name, v)
			}
		}
	}
	look("before a reading", false)
	r.h.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("web"), State: ipc.StateStopped})
	r.h.Advance(2 * time.Minute)
	look("after it", true)
}

func TestAFolderOfClaudeCodesFilesThatCannotBeReadIsNamed(t *testing.T) {
	r := newRig(t, rigOpts{before: func(lay layout.Layout) {
		if err := errors.Join(os.RemoveAll(lay.ConfigDir), os.MkdirAll(filepath.Dir(lay.ConfigDir), 0o700), os.WriteFile(lay.ConfigDir, nil, 0o600)); err != nil {
			t.Fatal(err)
		}
	}})
	if v := r.status().Host["resources.claude_logs_outside"]; v.Value != nil || !v.Unread {
		t.Errorf("%+v", v)
	}
}

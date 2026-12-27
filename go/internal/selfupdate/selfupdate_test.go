package selfupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/whenidle"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/extension"
	"nestbox/internal/fakerelease"
	"nestbox/internal/fsx"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/settings"
	"nestbox/internal/store"
	"nestbox/internal/sysinfo"
)

// world stands in for the modules that own the busy fact and read the
// settings files.
type world struct {
	c        core.Core
	update   string                     // lines of the host file's [update] table
	restarts []string                   // the restarts carried out: folder and reason
	plugin   func(layout.Layout) string // the plugin folder the folder's spec names, if any
	missing  string                     // why no launch spec can be built
	wanted   *core.ClaudeWanted         // the Claude Code asked for last
}

// haveClaude makes v the Claude Code that services are started with, and
// tells the one who asked for it.
func (w *world) haveClaude(v string) {
	w.c.Publish(facts.SetClaudeInUse(v))
	if d := w.wanted; d != nil {
		w.wanted = nil
		d.Done("")
	}
}

func (*world) Name() string       { return "world" }
func (*world) Declare(*decl.Decl) {}
func (w *world) Start(c core.Core) error {
	w.c = c
	if w.plugin != nil {
		dir := w.plugin(c.Layout())
		c.Contribute(core.SpecPart(func(_ string, d *core.SpecDraft) {
			d.Exe = "/c/claude"
			d.Env = append(d.Env, "CLAUDE_CODE_PLUGIN_DIRS="+dir)
		}))
	}
	if w.missing != "" || w.plugin != nil {
		c.Contribute(core.SpecPart(func(_ string, d *core.SpecDraft) { d.Exe, d.Missing = "/c/claude", w.missing }))
	}
	c.On(core.OnNotify(whenidle.NotifyRestart, core.Observe, func(d any) {
		r := d.(whenidle.Restarting)
		w.restarts = append(w.restarts, r.Folder+" "+r.Reason)
	}))
	c.On(core.OnNotify(core.NotifyClaudeWanted, core.Act, func(d any) {
		x := d.(core.ClaudeWanted)
		if w.wanted = &x; x.Minimum == "" {
			w.wanted = nil
		}
	}))
	c.Contribute(core.SessionReader(func(*store.Tx) ([]core.SessionRecord, error) {
		return []core.SessionRecord{{ID: "cse_1", LocalID: "6f0c1f0e-6f5b-4a57-9d0e-2f1f5d1c7a10", Address: "box/a/2", Folder: "a"}}, nil
	}))
	c.Publish(facts.SetClaudeInUse("2.1.300"))
	for _, f := range c.Facts().Folders() {
		c.Publish(facts.SetBusy(facts.BusySessions, f, false))
	}
	if w.update != "" {
		w.set(w.update)
	}
	return nil
}

func (w *world) set(lines string) {
	reg, err := settings.NewRegistry(keyMode, coredecl.KeyCheckInterval, coredecl.KeyCheckFailedAfter, coredecl.KeyRestart)
	if err != nil {
		panic(err)
	}
	set, rep := reg.Parse(map[settings.File][]byte{settings.HostFile: []byte(string(settings.NewFile(settings.HostFile)) + "[update]\n" + lines)})
	if set == nil {
		panic(fmt.Sprint(rep.Problems))
	}
	w.c.SettingsFiles().Replace(set)
}

type env struct {
	*coretest.Harness
	m    *Module
	w    *world
	site *fakerelease.NestboxSite
	disk *sysinfo.Fixed
}

type setup struct {
	version string
	update  string
	before  func(*fakerelease.NestboxSite)
	env     layout.Env
	plugin  func(layout.Layout) string
	folders []string
	laptop  bool   // the host's clock is one whose host can sleep
	missing string // why no launch spec can be built
	silent  bool   // the keeper has not said hello
}

// script is a stand-in executable of a version; fakeReadExe reads it.
func script(v string) []byte { return []byte("#!/bin/sh\necho nestbox " + v + "\n") }

// ownWords are the first words of the stand-in's commands.
var ownWords = []string{"status", "notes"}

func fakeReadExe(_ context.Context, _ clock.Clock, exe string) (exeSays, error) {
	b, err := os.ReadFile(exe)
	if err != nil {
		return exeSays{}, err
	}
	v, ok := strings.CutPrefix(string(b), "#!/bin/sh\necho nestbox ")
	if !ok {
		return exeSays{}, fmt.Errorf("%s is no stand-in", exe)
	}
	return exeSays{Version: strings.TrimSpace(v), Words: ownWords}, nil
}

func newEnv(t *testing.T, s setup) *env {
	t.Helper()
	if s.version == "" {
		s.version = "1.0.0"
	}
	site := fakerelease.NewNestbox(t)
	if s.before != nil {
		s.before(site)
	}
	m := New(WithSite(site.URL, fakerelease.NestboxRepo, site.Pub, site.Client()))
	m.readExe = fakeReadExe
	// Run on the real clock, as runTarget is.
	m.checked = func(ctx context.Context, _ clock.Clock, exe, dir string) ([]string, error) {
		return checkedBy(ctx, clock.Real(), exe, dir)
	}
	disk := &sysinfo.Fixed{}
	disk.SetDisk(sysinfo.Disk{Total: 1 << 40, Free: 1 << 39})
	m.sys = disk
	w := &world{update: s.update, plugin: s.plugin, missing: s.missing}
	folders := s.folders
	if folders == nil {
		folders = []string{"a"}
	}
	h := coretest.New(t, coretest.Options{Version: s.version, Folders: folders, Env: s.env, HostClock: s.laptop, NoKeeper: s.silent}, w, m)
	if h.Keeper != nil {
		h.Keeper.TrialEnds = func(k ipc.KeeperTrial) bool {
			l, err := os.Readlink(h.Layout.Bin())
			return err == nil && k.Stable && l == h.Layout.NestboxExe(k.Version)
		}
	}
	return &env{Harness: h, m: m, w: w, site: site, disk: disk}
}

func shaOf(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

func (e *env) upgrades(typ string) []ipc.Message { return e.Keeper.Sent(typ) }

func (e *env) open(code string) int {
	n := 0
	for _, ev := range e.Events(false) {
		if ev.Code == code {
			n++
		}
	}
	return n
}

func (e *env) nestboxUpdate() map[string]any {
	u, _ := e.w.c.Status().Host["nestbox_update"].Value.(map[string]any)
	return u
}

func (e *env) updateNow() {
	e.T.Helper()
	r := e.Call(coretest.Terminal(), true, coredecl.OpUpdateNw, struct{}{})
	if !r.OK {
		e.T.Fatalf("update now: %+v", r.Error)
	}
	e.Settle()
}

func TestTheAutoModePlacesAVerifiedNewerVersionAndAsksForTheWardenTrial(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{before: func(s *fakerelease.NestboxSite) { s.Publish("1.1.0", script("1.1.0")) }})
	exe := e.Layout.NestboxExe("1.1.0")
	got, err := os.ReadFile(exe)
	if err != nil || string(got) != string(script("1.1.0")) {
		t.Fatalf("placed %q, %v", got, err)
	}
	up := e.upgrades(ipc.TypeUpgradeWarden)
	if len(up) != 1 || up[0].Exe != exe || up[0].Version != "1.1.0" {
		t.Fatalf("upgrade_warden %+v", up)
	}
	if v := e.m.vers["1.1.0"]; v == nil || v.SHA != shaOf(script("1.1.0")) || v.State != statePlaced {
		t.Fatalf("record %+v", v)
	}
	if u := e.nestboxUpdate(); u["mode"] != "auto" || u["last_outcome"] != outcomeNew || u["check_warning"] != false {
		t.Fatalf("nestbox_update %+v", u)
	}
	entries, _ := os.ReadDir(e.Layout.NestboxVersions())
	for _, x := range entries {
		if strings.HasPrefix(x.Name(), ".") {
			t.Fatalf("left %s", x.Name())
		}
	}
}

func TestAnOlderOrEqualReleaseChangesNothing(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{before: func(s *fakerelease.NestboxSite) { s.Publish("1.0.0", script("1.0.0")) }})
	if len(e.upgrades(ipc.TypeUpgradeWarden)) != 0 || e.nestboxUpdate()["last_outcome"] != outcomeCurrent {
		t.Fatalf("outcome %+v", e.nestboxUpdate())
	}
}

func TestTheOffModeChecksNothingAndUpdateNowStillUpdates(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{update: "nestbox = \"off\"\ncheck_interval = \"1h\"\n",
		before: func(s *fakerelease.NestboxSite) { s.Publish("1.1.0", script("1.1.0")) }})
	e.Advance(5 * time.Hour)
	if e.site.Hits("1.1.0", "SHA256SUMS") != 0 || len(e.upgrades(ipc.TypeUpgradeWarden)) != 0 {
		t.Fatal("off mode checked")
	}
	e.updateNow()
	if len(e.upgrades(ipc.TypeUpgradeWarden)) != 1 || e.m.st.Forced != "1.1.0" {
		t.Fatalf("update now: %d upgrades, forced %q", len(e.upgrades(ipc.TypeUpgradeWarden)), e.m.st.Forced)
	}
	if e.nestboxUpdate()["mode"] != "off" {
		t.Fatal("the mode changed")
	}
}

func TestARefusedReleaseIsRecordedOncePerReleaseAndNothingOpens(t *testing.T) {
	t.Parallel()
	unsigned := func(s *fakerelease.NestboxSite, v string) {
		exe := script(v)
		s.PublishAssets(v, map[string][]byte{fakerelease.Asset(): exe, "SHA256SUMS": fakerelease.Sums(map[string][]byte{fakerelease.Asset(): exe}),
			"SHA256SUMS.sig": []byte("ed25519 0000000000000000 AAAA\n")})
	}
	e := newEnv(t, setup{update: "check_interval = \"1h\"\n", before: func(s *fakerelease.NestboxSite) { unsigned(s, "1.1.0") }})
	ev := e.EventsOf("nestbox_update_refused")
	if len(ev) != 1 || len(e.upgrades(ipc.TypeUpgradeWarden)) != 0 {
		t.Fatalf("events %+v", ev)
	}
	if ev[0].Kind != events.Record || ev[0].State == events.Open || e.open("nestbox_update_refused") != 0 {
		t.Fatalf("a refusal is a record that never opens: %+v", ev[0])
	}
	if _, err := os.Stat(e.Layout.NestboxDir("1.1.0")); !os.IsNotExist(err) {
		t.Fatal("a refused version was placed")
	}
	e.Advance(2 * time.Hour)
	if n := len(e.EventsOf("nestbox_update_refused")); n != 1 {
		t.Fatalf("after the same release offered again: %d records", n)
	}
	unsigned(e.site, "1.2.0")
	e.Advance(time.Hour)
	if n := len(e.EventsOf("nestbox_update_refused")); n != 2 || e.open("nestbox_update_refused") != 0 {
		t.Fatalf("a later refused release: %d records, %d open", n, e.open("nestbox_update_refused"))
	}
}

func TestFailingChecksPastTheLimitOpenOneEventAndASuccessClosesIt(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{update: "check_interval = \"1h\"\ncheck_failed_after = \"3h\"\n"})
	e.offline()
	e.Advance(4 * time.Hour)
	if e.open("nestbox_check_failed") != 1 || e.nestboxUpdate()["check_warning"] != true {
		t.Fatalf("open %d, status %+v", e.open("nestbox_check_failed"), e.nestboxUpdate())
	}
	if e.nestboxUpdate()["last_outcome"] != outcomeFailed || e.nestboxUpdate()["last_check_at"] == "" {
		t.Fatalf("status %+v", e.nestboxUpdate())
	}
	site := fakerelease.NewNestbox(t)
	e.m.src = nil
	e.m.site.APIBase = site.URL
	e.m.site.DownloadBase = site.URL
	e.m.site.Keys = nil
	e.m.site.Clock, e.m.site.Log = e.m.c.Clock(), e.m.c.Log()
	e.m.src = mustSource(t, e.m.site)
	e.Advance(time.Hour)
	if e.open("nestbox_check_failed") != 0 || e.nestboxUpdate()["check_warning"] != false {
		t.Fatalf("after a success: open %d", e.open("nestbox_check_failed"))
	}
}

func TestARolledBackVersionLeavesAnEventAndIsNeverTriedAgain(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{update: "check_interval = \"1h\"\n", before: func(s *fakerelease.NestboxSite) { s.Publish("1.1.0", script("1.1.0")) }})
	e.Keeper.Records(ipc.Record{At: e.Clock.Now(), Kind: ipc.RecordRolledBack, Version: "1.1.0",
		Detail: "warden 1.1.0 -> 1.0.0: no hello within 60s in 3 starts"})
	e.Restart()
	if len(e.EventsOf("nestbox_rolled_back")) != 1 {
		t.Fatalf("rolled back events %+v", e.EventsOf("nestbox_rolled_back"))
	}
	e.Advance(3 * time.Hour)
	if n := len(e.upgrades(ipc.TypeUpgradeWarden)); n != 1 {
		t.Fatalf("the bad version was asked for %d times", n)
	}
	if e.nestboxUpdate()["last_outcome"] != outcomeBad {
		t.Fatalf("status %+v", e.nestboxUpdate())
	}
}

func TestUpdateNowTriesARolledBackVersionOnceMoreAndAsksTheKeeperToForgetItsBadList(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{update: "check_interval = \"1h\"\n", before: func(s *fakerelease.NestboxSite) { s.Publish("1.1.0", script("1.1.0")) }})
	e.Keeper.Records(ipc.Record{At: e.Clock.Now(), Kind: ipc.RecordRolledBack, Version: "1.1.0", Detail: "no hello"})
	e.Restart()
	e.Advance(3 * time.Hour)
	if n := len(e.upgrades(ipc.TypeUpgradeWarden)); n != 1 {
		t.Fatalf("asked %d times by itself", n)
	}
	e.updateNow()
	e.Settle()
	up := e.upgrades(ipc.TypeUpgradeWarden)
	if len(up) != 2 || !up[1].Retry || up[1].Version != "1.1.0" || up[0].Retry {
		t.Fatalf("upgrade_warden %+v", up)
	}
}

// health sends a health reply as the keeper gives it.
func (e *env) health(keeperV, knownGood string, trial *ipc.KeeperTrial) {
	e.Keeper.Version, e.Keeper.KnownGood, e.Keeper.Trial = keeperV, knownGood, trial
	e.W.KeeperMessage(ipc.Message{V: ipc.ProtocolVersion, Type: ipc.TypeHealthReply, Version: keeperV,
		KnownGoodWarden: knownGood, KeeperTrial: trial, Services: e.Keeper.Services()})
	e.Settle()
}

func TestARefusedWardenFileNamesItsCheckAndALaterAcceptedFileClosesIt(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{version: "1.1.0"})
	e.Keeper.Records(ipc.Record{At: e.Clock.Now(), Kind: ipc.RecordWardenFileRefused, Version: "1.1.0",
		Detail: "writable: /x/versions/nestbox/1.1.0/nestbox is writable by group or others"})
	e.Restart()
	ev := e.EventsOf("warden_file_refused")
	if len(ev) != 1 || ev[0].Fields["check"] != "writable" {
		t.Fatalf("events %+v", ev)
	}
	e.health("1.0.0", "1.1.0", nil)
	if e.open("warden_file_refused") != 0 {
		t.Fatal("still open after the file was accepted")
	}
}

func TestTheKeeperTrialWaitsForEveryFolderIdleAndBinMovesOnlyOnceStable(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{version: "1.1.0"})
	if err := os.MkdirAll(filepath.Dir(e.Layout.Bin()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(e.Layout.NestboxExe("1.0.0"), e.Layout.Bin()); err != nil {
		t.Fatal(err)
	}
	e.w.c.Publish(facts.SetBusy(facts.BusySessions, "a", true))
	e.health("1.0.0", "1.0.0", nil) // the new warden is not known-good yet
	if len(e.upgrades(ipc.TypeUpgradeKeeper)) != 0 {
		t.Fatal("asked before the warden was known-good")
	}
	e.health("1.0.0", "1.1.0", nil)
	if len(e.upgrades(ipc.TypeUpgradeKeeper)) != 0 {
		t.Fatal("asked while a folder is busy")
	}
	e.Advance(keeperUpdateDelayedAfter)
	if e.open("keeper_update_delayed") != 1 {
		t.Fatalf("after a long wait: %d open", e.open("keeper_update_delayed"))
	}
	e.w.c.Publish(facts.SetBusy(facts.BusySessions, "a", false))
	e.Settle()
	up := e.upgrades(ipc.TypeUpgradeKeeper)
	if len(up) != 1 || up[0].Exe != e.Layout.NestboxExe("1.1.0") {
		t.Fatalf("upgrade_keeper %+v", up)
	}
	e.health("1.1.0", "1.1.0", &ipc.KeeperTrial{Version: "1.1.0", Attempts: 1})
	if l, _ := os.Readlink(e.Layout.Bin()); l != e.Layout.NestboxExe("1.0.0") {
		t.Fatalf("bin moved before the trial was stable: %s", l)
	}
	e.health("1.1.0", "1.1.0", &ipc.KeeperTrial{Version: "1.1.0", Attempts: 1, Stable: true})
	if l, _ := os.Readlink(e.Layout.Bin()); l != e.Layout.NestboxExe("1.1.0") {
		t.Fatalf("bin %s", l)
	}
	if e.open("keeper_update_delayed") != 0 || e.m.st.PreviousBin != "1.0.0" {
		t.Fatalf("delayed open %d, previous %q", e.open("keeper_update_delayed"), e.m.st.PreviousBin)
	}
}

func TestServicesStartedBeforeTheUpdateRestartOntoTheNewPluginOnlyWhenIdle(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{version: "1.1.0"})
	e.m.st.UpdatedAt = e.Clock.Now().Add(time.Second) // the running service predates the update
	e.m.st.PrevWarden = "1.0.0"
	e.w.c.Publish(facts.SetBusy(facts.BusySessions, "a", true))
	pid := 77
	e.Keeper.Report(ipc.ServiceProc{Folder: "a", State: ipc.StateRunning, PID: pid, PGID: pid, Start: e.Clock.Now()})
	e.health("1.0.0", "1.0.0", nil)
	waits := e.W.Waits("a")
	if len(e.w.restarts) != 0 {
		t.Fatal("restarted while busy")
	}
	if len(waits) != 1 || waits[0].Kind != whenidle.Restart || waits[0].Reason != reasonUpdate {
		t.Fatalf("waits %+v", waits)
	}
	if !e.m.oldPluginInUse() {
		t.Fatal("the old plugin is not seen in use")
	}
	e.w.c.Publish(facts.SetBusy(facts.BusySessions, "a", false))
	e.Settle()
	if len(e.W.Waits("a")) != 0 || len(e.w.restarts) != 1 || e.w.restarts[0] != "a "+reasonUpdate {
		t.Fatalf("the idle service was not restarted: waits %+v restarts %q", e.W.Waits("a"), e.w.restarts)
	}
}

// staleServices reports services started before the update for the folders.
func (e *env) staleServices(pids map[string]int) {
	e.m.st.UpdatedAt = e.Clock.Now().Add(time.Second)
	e.m.st.PrevWarden = "1.0.0"
	names := make([]string, 0, len(pids))
	for f := range pids {
		names = append(names, f)
	}
	sort.Strings(names)
	for _, f := range names {
		pid := pids[f]
		e.Keeper.Report(ipc.ServiceProc{Folder: f, State: ipc.StateRunning, PID: pid, PGID: pid, Start: e.Clock.Now()})
		e.w.c.Publish(facts.SetOnline(f, facts.Verdict{State: "online"}))
	}
}

func TestWithRestartNowBusyServicesRestartOneAtATimeTheEntryLast(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{version: "1.1.0", update: "restart = \"now\"\n", folders: []string{"a", "b"}})
	for _, f := range []string{"a", "b", core.EntryFolder} {
		e.w.c.Publish(facts.SetBusy(facts.BusySessions, f, true))
	}
	e.staleServices(map[string]int{"a": 71, "b": 72, core.EntryFolder: 73})
	e.health("1.0.0", "1.0.0", nil)
	if len(e.w.restarts) != 1 || e.w.restarts[0] != "a "+reasonUpdate {
		t.Fatalf("restarts %q", e.w.restarts)
	}
	// Its new process is online: the next folder follows, the entry last.
	e.Keeper.Report(ipc.ServiceProc{Folder: "a", State: ipc.StateRunning, PID: 81, PGID: 81, Start: e.Clock.Now().Add(time.Minute)})
	e.Settle()
	if len(e.w.restarts) != 2 || e.w.restarts[1] != "b "+reasonUpdate {
		t.Fatalf("restarts %q", e.w.restarts)
	}
	e.Keeper.Report(ipc.ServiceProc{Folder: "b", State: ipc.StateRunning, PID: 82, PGID: 82, Start: e.Clock.Now().Add(time.Minute)})
	e.Settle()
	if len(e.w.restarts) != 3 || e.w.restarts[2] != core.EntryFolder+" "+reasonUpdate {
		t.Fatalf("restarts %q", e.w.restarts)
	}
}

func TestWithRestartNowAFolderThatDoesNotComeBackDoesNotStopTheOthersForever(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{version: "1.1.0", update: "restart = \"now\"\n", folders: []string{"a", "b"}})
	e.staleServices(map[string]int{"a": 71, "b": 72})
	e.health("1.0.0", "1.0.0", nil)
	n := len(e.w.restarts)
	if n != 1 {
		t.Fatalf("restarts %q", e.w.restarts)
	}
	e.Advance(restartWait)
	if len(e.w.restarts) != 2 {
		t.Fatalf("restarts %q", e.w.restarts)
	}
}

// Claude Code refuses a folder for some minutes after its service changed
// whether it starts with a session: longer than the wait for any other cause.
func TestWithRestartNowTheNextFolderWaitsWhileClaudeCodeRefusesTheOneBefore(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{version: "1.1.0", update: "restart = \"now\"\n", folders: []string{"a", "b"}})
	e.staleServices(map[string]int{"a": 71, "b": 72})
	e.health("1.0.0", "1.0.0", nil)
	e.w.c.Publish(facts.SetOnline("a", facts.Verdict{State: "starting", Reason: facts.ReasonAlreadyServed}))
	e.Advance(2 * restartWait)
	if len(e.w.restarts) != 1 {
		t.Fatalf("restarts %q", e.w.restarts)
	}
	e.w.c.Publish(facts.SetOnline("a", facts.Verdict{State: "down", Reason: "exit 1"}))
	e.Settle()
	if len(e.w.restarts) != 2 {
		t.Fatalf("restarts %q", e.w.restarts)
	}
}

// A service restarted before its launch spec can be built would start the
// way it did under the version before, and not be restarted again.
func TestAServiceIsRestartedForAnUpdateOnlyOnceItsLaunchSpecCanBeBuilt(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"now", "idle"} {
		e := newEnv(t, setup{version: "1.1.0", update: "restart = \"" + mode + "\"\n", folders: []string{"a"}, missing: "not read yet"})
		e.staleServices(map[string]int{"a": 71})
		e.health("1.0.0", "1.0.0", nil)
		if len(e.w.restarts) != 0 {
			t.Fatalf("%s: restarts %q", mode, e.w.restarts)
		}
		e.w.missing = ""
		e.Advance(specLook)
		if len(e.w.restarts) != 1 {
			t.Fatalf("%s: restarts %q once it can be built", mode, e.w.restarts)
		}
	}
	// One that cannot be built at all does not keep the update from going on.
	e := newEnv(t, setup{version: "1.1.0", update: "restart = \"now\"\n", folders: []string{"a"}, missing: "never"})
	e.staleServices(map[string]int{"a": 71})
	e.health("1.0.0", "1.0.0", nil)
	e.Advance(specWait + specLook)
	if len(e.w.restarts) != 1 {
		t.Fatalf("restarts %q", e.w.restarts)
	}
}

func TestWithRestartIdleBusyServicesWaitAndTheModeChangeToNowRestartsThem(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{version: "1.1.0", update: "restart = \"idle\"\n"})
	e.w.c.Publish(facts.SetBusy(facts.BusySessions, "a", true))
	e.staleServices(map[string]int{"a": 71})
	e.health("1.0.0", "1.0.0", nil)
	if len(e.w.restarts) != 0 || len(e.W.Waits("a")) != 1 {
		t.Fatalf("restarts %q waits %+v", e.w.restarts, e.W.Waits("a"))
	}
	e.w.set("restart = \"now\"\n")
	e.Settle()
	if len(e.w.restarts) != 1 || len(e.W.Waits("a")) != 0 {
		t.Fatalf("restarts %q waits %+v", e.w.restarts, e.W.Waits("a"))
	}
}

func TestWithRestartNowNoServiceRestartsWhileAJobThatARestartWouldCutIsUnderWay(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{version: "1.1.0", update: "restart = \"now\"\n"})
	e.w.c.Publish(facts.SetBusy(facts.BusySessions, "a", true))
	e.w.c.Publish(facts.SetRestartBlock("backup", true))
	e.staleServices(map[string]int{"a": 71})
	e.health("1.0.0", "1.0.0", nil)
	if len(e.w.restarts) != 0 {
		t.Fatalf("restarted during the job: %q", e.w.restarts)
	}
	e.w.c.Publish(facts.SetRestartBlock("backup", false))
	e.Settle()
	if len(e.w.restarts) != 1 {
		t.Fatalf("restarts %q", e.w.restarts)
	}
}

func TestWithRestartNowTheKeeperUpdateDoesNotWaitForEveryFolderToBeIdle(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{version: "1.1.0", update: "restart = \"now\"\n"})
	if err := os.MkdirAll(filepath.Dir(e.Layout.Bin()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(e.Layout.NestboxExe("1.0.0"), e.Layout.Bin()); err != nil {
		t.Fatal(err)
	}
	e.w.c.Publish(facts.SetBusy(facts.BusySessions, "a", true))
	e.health("1.0.0", "1.1.0", nil)
	if len(e.upgrades(ipc.TypeUpgradeKeeper)) != 1 {
		t.Fatalf("upgrade_keeper %+v", e.upgrades(ipc.TypeUpgradeKeeper))
	}
}

func TestADamagedRunningExecutableIsFetchedAgainAndUsedOnceItsSHA256Matches(t *testing.T) {
	t.Parallel()
	good := script("1.0.0")
	e := newEnv(t, setup{before: func(s *fakerelease.NestboxSite) { s.Publish("1.0.0", good) }})
	exe := e.Layout.NestboxExe("1.0.0")
	if err := os.MkdirAll(filepath.Dir(exe), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, good, 0o755); err != nil {
		t.Fatal(err)
	}
	e.Advance(repairCheckInterval) // first sight records the SHA-256
	if v := e.m.vers["1.0.0"]; v == nil || v.SHA != shaOf(good) {
		t.Fatalf("record %+v", v)
	}
	if err := os.WriteFile(exe, []byte("broken"), 0o755); err != nil {
		t.Fatal(err)
	}
	e.Advance(repairCheckInterval)
	if b, _ := os.ReadFile(exe); string(b) != string(good) || e.open("nestbox_damaged") != 0 {
		t.Fatalf("after repair %q, damaged open %d", b, e.open("nestbox_damaged"))
	}
	if err := os.Chmod(exe, 0o644); err != nil {
		t.Fatal(err)
	}
	e.Advance(repairCheckInterval)
	if fi, _ := os.Stat(exe); fi.Mode().Perm() != 0o755 {
		t.Fatalf("mode %v", fi.Mode())
	}
	e.site.SetAsset("1.0.0", fakerelease.Asset(), []byte("other"))
	os.Remove(exe)
	e.Advance(repairCheckInterval)
	if e.open("nestbox_damaged") != 1 {
		t.Fatal("an unrepaired executable opened no event")
	}
	if _, err := os.Stat(exe); !os.IsNotExist(err) {
		t.Fatal("other bytes were placed")
	}
	e.site.SetAsset("1.0.0", fakerelease.Asset(), good)
	e.Advance(repairRetryAfter)
	if e.open("nestbox_damaged") != 0 {
		t.Fatal("still damaged after the retry")
	}
}

func TestAnotherBuildInstalledAsTheSameVersionIsNotDamaged(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	exe, sum := e.Layout.NestboxExe("1.0.0"), e.Layout.NestboxInstalledSum("1.0.0")
	write := func(path string, b []byte) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, b, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	first, second := []byte("build 1"), []byte("build 2")
	write(exe, first)
	e.Advance(repairCheckInterval) // first sight records the SHA-256
	write(exe, second)
	e.Advance(repairCheckInterval)
	if e.open("nestbox_damaged") != 1 {
		t.Fatal("other bytes that install did not place opened no event")
	}
	write(sum, []byte(shaOf(second)))
	e.Advance(repairCheckInterval)
	if v := e.m.vers["1.0.0"]; v == nil || v.SHA != shaOf(second) || e.open("nestbox_damaged") != 0 {
		t.Fatalf("after install placed them: record %+v, damaged open %d", v, e.open("nestbox_damaged"))
	}
	write(exe, []byte("broken"))
	e.Advance(repairCheckInterval)
	if e.open("nestbox_damaged") != 1 {
		t.Fatal("a damaged executable that install placed opened no event")
	}
}

func TestTheSweepDeletesOnlyVersionsNothingNeeds(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{version: "1.1.0"})
	for _, v := range []string{"0.8.0", "0.9.0", "1.0.0", "1.1.0", "1.2.0", "notaversion"} {
		if err := os.MkdirAll(e.Layout.NestboxDir(v), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	e.m.st.PreviousBin = "0.9.0"
	e.m.vers["1.2.0"] = &version{State: statePlaced}
	e.Keeper.Version = "1.0.0"
	e.Keeper.Hello()
	e.Settle()
	e.w.c.Notify(core.NotifySweep, nil)
	e.Settle()
	for v, want := range map[string]bool{"0.8.0": false, "0.9.0": true, "1.0.0": true, "1.1.0": true, "1.2.0": true, "notaversion": true} {
		_, err := os.Stat(e.Layout.NestboxDir(v))
		if (err == nil) != want {
			t.Errorf("%s kept %v, want %v", v, err == nil, want)
		}
	}
}

// Install, in its own process, writes versions/nestbox/<new>/ and moves the
// bin link to it under the lock of the versions folder: a sweep meanwhile
// deletes nothing, and the next one reads the link anew.
func TestTheSweepLeavesTheVersionsAloneWhileAnInstallPlacesOne(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{version: "1.1.0"})
	if err := os.MkdirAll(e.Layout.NestboxDir("1.3.0"), 0o755); err != nil {
		t.Fatal(err)
	}
	release, err := fsx.TryLock(e.Layout.NestboxVersionsLock())
	if err != nil {
		t.Fatal(err)
	}
	e.w.c.Notify(core.NotifySweep, nil)
	e.Settle()
	if _, err := os.Stat(e.Layout.NestboxDir("1.3.0")); err != nil {
		t.Fatal("the sweep deleted the version an install is placing")
	}
	// The install moves the link and lets go of the lock.
	if err := os.Remove(e.Layout.Bin()); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(e.Layout.Bin()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(e.Layout.NestboxExe("1.3.0"), e.Layout.Bin()); err != nil {
		t.Fatal(err)
	}
	release()
	e.w.c.Notify(core.NotifySweep, nil)
	e.Settle()
	if _, err := os.Stat(e.Layout.NestboxDir("1.3.0")); err != nil {
		t.Fatal("the sweep deleted the version the bin link names")
	}
}

func TestTheSweepKeepsTheVersionWhosePluginARunningServiceUses(t *testing.T) {
	t.Parallel()
	// The folder stayed busy through two updates: its service still runs the
	// plugin of 0.7.0 while the warden runs 1.1.0 and the previous was 1.0.0.
	e := newEnv(t, setup{version: "1.1.0", plugin: func(l layout.Layout) string { return l.NestboxPlugin("0.7.0") }})
	for _, v := range []string{"0.7.0", "0.8.0"} {
		if err := os.MkdirAll(e.Layout.NestboxDir(v), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	e.m.st.PrevWarden = "1.0.0"
	e.Keeper.Version = "1.1.0"
	e.Keeper.Hello()
	e.Settle()
	if sp, ok := e.w.c.Facts().Spec("a"); !ok || len(sp.Env) == 0 {
		t.Fatalf("no spec held: %+v", sp)
	}
	e.w.c.Notify(core.NotifySweep, nil)
	e.Settle()
	if _, err := os.Stat(e.Layout.NestboxDir("0.7.0")); err != nil {
		t.Fatal("the version a running service's plugin comes from was deleted")
	}
	if _, err := os.Stat(e.Layout.NestboxDir("0.8.0")); err == nil {
		t.Fatal("an unneeded version was kept")
	}
}

func TestInTheHomeAssistantAddOnThePlatformUpdatesAndNestboxChecksNothing(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{env: layout.HAAddon, before: func(s *fakerelease.NestboxSite) { s.Publish("1.1.0", script("1.1.0")) }})
	if _, err := os.Stat(e.Layout.NestboxExe("1.1.0")); err == nil {
		t.Fatal("a version was placed inside the add-on")
	}
	r := e.Call(coretest.Terminal(), true, coredecl.OpUpdateNw, struct{}{})
	e.Settle()
	if _, err := os.Stat(e.Layout.NestboxExe("1.1.0")); err == nil || !strings.Contains(string(r.Data), "platform") {
		t.Fatalf("update now inside the add-on: %s", r.Data)
	}
	if len(e.upgrades(ipc.TypeUpgradeWarden)) != 0 {
		t.Fatal("a warden trial was asked inside the add-on")
	}
}

func TestADamagedEventLeftByAnEarlierWardenClosesOnceTheVersionIsSound(t *testing.T) {
	t.Parallel()
	good := script("1.0.0")
	e := newEnv(t, setup{})
	exe := e.Layout.NestboxExe("1.0.0")
	if err := os.MkdirAll(filepath.Dir(exe), 0o755); err != nil {
		t.Fatal(err)
	}
	// An earlier warden opened the event; this one finds the file sound.
	e.w.c.Emit(codeDamaged, events.Occurrence{Key: "1.0.0", What: "damaged"})
	if err := os.WriteFile(exe, good, 0o755); err != nil {
		t.Fatal(err)
	}
	e.Restart()
	e.Advance(repairCheckInterval)
	if e.open("nestbox_damaged") != 0 {
		t.Fatal("the event of a sound version stays open after a warden restart")
	}
}

func TestADamagedEventOfAVersionNoLongerReliedOnCloses(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	exe := e.Layout.NestboxExe("1.0.0")
	if err := os.MkdirAll(filepath.Dir(exe), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, script("1.0.0"), 0o755); err != nil {
		t.Fatal(err)
	}
	e.w.c.Emit(codeDamaged, events.Occurrence{Key: "0.9.0", What: "damaged"})
	e.Advance(repairCheckInterval)
	if e.open("nestbox_damaged") != 0 {
		t.Fatal("the event of a version nothing relies on stays open")
	}
}

func TestASlowFirstRunOfANewReleaseIsRetriedNotRefused(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{version: "1.0.0", before: func(s *fakerelease.NestboxSite) { s.Publish("1.1.0", script("1.1.0")) }})
	// newEnv's first check already ran with the stand-in reader; start over
	// with a reader that times out once.
	e.m.vers = map[string]*version{}
	os.RemoveAll(e.Layout.NestboxDir("1.1.0"))
	slow := true
	e.m.readExe = func(ctx context.Context, clk clock.Clock, exe string) (exeSays, error) {
		if slow {
			slow = false
			return exeSays{}, fmt.Errorf("%s version: %w", exe, context.DeadlineExceeded)
		}
		return fakeReadExe(ctx, clk, exe)
	}
	e.updateNow()
	if e.open("nestbox_update_refused") != 0 || e.m.vers["1.1.0"] != nil && e.m.vers["1.1.0"].State == stateRefused {
		t.Fatal("a slow first run refused the release")
	}
	e.updateNow()
	if _, err := os.Stat(e.Layout.NestboxExe("1.1.0")); err != nil {
		t.Fatal("the retry did not place the release")
	}
}

func TestAnExecutableAlreadyInPlaceIsKeptOnlyWhenItMatchesTheSignedLine(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{version: "1.0.0", update: "nestbox = \"off\"\n",
		before: func(s *fakerelease.NestboxSite) { s.Publish("1.1.0", script("1.1.0")) }})
	exe := e.Layout.NestboxExe("1.1.0")
	if err := os.MkdirAll(filepath.Dir(exe), 0o755); err != nil {
		t.Fatal(err)
	}
	// Says the right version, but is not the signed file.
	if err := os.WriteFile(exe, append(script("1.1.0"), '\n'), 0o755); err != nil {
		t.Fatal(err)
	}
	e.updateNow()
	if b, _ := os.ReadFile(exe); string(b) != string(script("1.1.0")) {
		t.Fatalf("the unsigned file was kept: %q", b)
	}
	if v := e.m.vers["1.1.0"]; v == nil || v.SHA != shaOf(script("1.1.0")) {
		t.Fatalf("record %+v", v)
	}
}

func TestAFolderWhoseHookProgramStopsRunningStartsARepairCheck(t *testing.T) {
	t.Parallel()
	good := script("1.0.0")
	e := newEnv(t, setup{before: func(s *fakerelease.NestboxSite) { s.Publish("1.0.0", good) }})
	exe := e.Layout.NestboxExe("1.0.0")
	if err := os.MkdirAll(filepath.Dir(exe), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, good, 0o755); err != nil {
		t.Fatal(err)
	}
	e.Advance(repairCheckInterval) // the SHA-256 is recorded
	if err := os.WriteFile(exe, []byte("broken"), 0o755); err != nil {
		t.Fatal(err)
	}
	e.w.c.Publish(facts.SetPluginHealthy("a", false))
	e.Settle()
	if b, _ := os.ReadFile(exe); string(b) != string(good) {
		t.Fatal("no repair followed the failed hook self-test")
	}
}

func TestWithoutABuiltInKeyUpdateNowSaysChecksAreOff(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	e.m.src = nil
	r := e.Call(coretest.Terminal(), true, coredecl.OpUpdateNw, struct{}{})
	if !strings.Contains(string(r.Data), "no release key") {
		t.Fatalf("answer %s", r.Data)
	}
}

func TestTheKeeperUpdateWaitsForAJobThatARestartWouldCutEvenWhenEveryFolderIsIdle(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{version: "1.1.0"})
	if err := os.MkdirAll(filepath.Dir(e.Layout.Bin()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(e.Layout.NestboxExe("1.0.0"), e.Layout.Bin()); err != nil {
		t.Fatal(err)
	}
	e.w.c.Publish(facts.SetRestartBlock("login", true))
	e.health("1.0.0", "1.1.0", nil)
	if len(e.upgrades(ipc.TypeUpgradeKeeper)) != 0 {
		t.Fatal("asked during a login renewal")
	}
	e.w.c.Publish(facts.SetRestartBlock("login", false))
	e.Settle()
	if len(e.upgrades(ipc.TypeUpgradeKeeper)) != 1 {
		t.Fatalf("upgrade_keeper %+v", e.upgrades(ipc.TypeUpgradeKeeper))
	}
}

func TestAWardenTrialTheKeeperRefusedIsAskedAgainAfterTheRetryInterval(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{before: func(s *fakerelease.NestboxSite) { s.Publish("1.0.0", script("1.0.0")) }})
	e.Keeper.Refuse = "the keeper is stopping"
	e.site.Publish("1.1.0", script("1.1.0"))
	e.updateNow()
	if n := len(e.upgrades(ipc.TypeUpgradeWarden)); n != 1 {
		t.Fatalf("first ask: %d", n)
	}
	e.Keeper.Refuse = ""
	e.Advance(releaseCheckRetry + time.Minute)
	if n := len(e.upgrades(ipc.TypeUpgradeWarden)); n != 2 {
		t.Fatalf("after the retry interval: %d asks", n)
	}
}

// The warden of 1.1.0 runs and is known-good, but the keeper's trial of 1.1.0
// failed and the version is bad: nothing asks for it by itself. Update now
// finds 1.1.0, which is the running warden's own version, and asks the keeper
// once more with retry, so the keeper forgets its bad list.
func TestUpdateNowRetriesAKeeperVersionThatFailedItsTrial(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{version: "1.1.0", update: "check_interval = \"1h\"\n",
		before: func(s *fakerelease.NestboxSite) { s.Publish("1.1.0", script("1.1.0")) }})
	e.Keeper.Records(ipc.Record{At: e.Clock.Now(), Kind: ipc.RecordRolledBack, Version: "1.1.0", Detail: "no health"})
	e.Restart()
	e.health("1.0.0", "1.1.0", nil)
	e.Advance(3 * time.Hour)
	if n := len(e.upgrades(ipc.TypeUpgradeKeeper)); n != 0 {
		t.Fatalf("the bad keeper version was asked for %d times by itself", n)
	}
	e.updateNow()
	e.Settle()
	up := e.upgrades(ipc.TypeUpgradeKeeper)
	if len(up) != 1 || !up[0].Retry || up[0].Version != "1.1.0" {
		t.Fatalf("upgrade_keeper %+v", up)
	}
}

func TestANewVersionWithACommandNamedAsAnExtensionWaitsUntilTheExtensionIsRenamed(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	if err := extension.Save(e.Layout, "notes", extension.Record{}); err != nil {
		t.Fatal(err)
	}
	e.site.Publish("1.1.0", script("1.1.0"))
	e.updateNow()
	e.Settle()
	if len(e.upgrades(ipc.TypeUpgradeWarden)) != 0 || e.open("extension_name_clash") != 1 || e.nestboxUpdate()["last_outcome"] != outcomeClash {
		t.Fatalf("with a clash: %d upgrades, %d open, %+v", len(e.upgrades(ipc.TypeUpgradeWarden)), e.open("extension_name_clash"), e.nestboxUpdate())
	}
	if err := extension.Remove(e.Layout, "notes"); err != nil {
		t.Fatal(err)
	}
	e.updateNow()
	e.Settle()
	if len(e.upgrades(ipc.TypeUpgradeWarden)) != 1 || e.open("extension_name_clash") != 0 {
		t.Fatalf("after the removal: %d upgrades, %d open", len(e.upgrades(ipc.TypeUpgradeWarden)), e.open("extension_name_clash"))
	}
}

func TestANewVersionThatDoesNotSayItsCommandsIsTakenAsHavingNone(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	if err := extension.Save(e.Layout, "notes", extension.Record{}); err != nil {
		t.Fatal(err)
	}
	e.site.Publish("1.1.0", script("1.1.0"))
	e.updateRun(coredecl.UpdateArgs{NoTrial: true})
	e.Settle()
	if e.open("extension_name_clash") != 1 || e.m.optsFor("1.1.0").NoTrial {
		t.Fatalf("with a clash: %d open, %+v", e.open("extension_name_clash"), e.m.optsFor("1.1.0"))
	}
	e.m.readExe = func(ctx context.Context, clk clock.Clock, exe string) (exeSays, error) {
		says, err := fakeReadExe(ctx, clk, exe)
		return exeSays{Version: says.Version}, err
	}
	e.updateNow()
	e.Settle()
	if len(e.upgrades(ipc.TypeUpgradeWarden)) != 1 || e.open("extension_name_clash") != 0 || e.nestboxUpdate()["last_outcome"] != outcomeNew {
		t.Fatalf("without its commands: %d upgrades, %d open, %+v", len(e.upgrades(ipc.TypeUpgradeWarden)), e.open("extension_name_clash"), e.nestboxUpdate())
	}
}

// What a new executable says of itself is read by one run of version --json.
func TestWhatANewExecutableSaysOfItselfDecides(t *testing.T) {
	t.Parallel()
	in := checkIn{clk: clock.Real(), readExe: readExe}
	for _, c := range []struct {
		name, body string
		words      []string
		other, bad bool // it named another version; another failure
	}{
		{"its version and commands", `echo "$*" >>"$0.runs"; echo '{"version":"1.1.0","switching_to":"1.3.0","words":["status","up"]}'`, []string{"status", "up"}, false, false},
		{"no commands", `echo '{"version":"1.1.0","test":false}'`, nil, false, false},
		{"another version", `echo '{"version":"1.2.0"}'`, nil, true, false},
		{"its version for a person", `echo nestbox 1.1.0`, nil, true, false},
		{"a failed run", `exit 3`, nil, false, true},
	} {
		exe := filepath.Join(t.TempDir(), "nestbox")
		if err := os.WriteFile(exe, []byte("#!/bin/sh\n"+c.body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		says, err := runsAs(t.Context(), in, exe, "1.1.0")
		if errors.Is(err, errOtherVersion) != c.other || (err != nil) != (c.other || c.bad) || err == nil && !slices.Equal(says.Words, c.words) {
			t.Errorf("%s: %+v, %v", c.name, says, err)
		}
		if b, err := os.ReadFile(exe + ".runs"); err == nil && string(b) != "version --json\n" {
			t.Errorf("%s: run as %q", c.name, b)
		}
	}
}

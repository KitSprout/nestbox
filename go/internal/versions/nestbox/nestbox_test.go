package nestbox

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/clock"
	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/jobs"
	"nestbox/internal/core/opened"
	"nestbox/internal/core/records"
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
	"nestbox/internal/switchlog"
	"nestbox/internal/sysinfo"
	"nestbox/internal/versions/items"
	"nestbox/internal/versions/kept"
)

// world stands in for the modules that own the busy fact and read the
// settings files.
type world struct {
	jobs     coretest.Jobs // those of the other modules
	jobsTold int           // how often jobs were told to have changed
	c        core.Core
	update   string            // lines of the host file's [update] table
	restarts []string          // the restarts carried out: folder and reason
	plugin   string            // the nestbox version whose plugin the launch specs name, if any
	missing  map[string]string // why a folder's launch spec cannot be built
	busy     bool              // the folders are busy at the warden's start
	were     []string          // the folders whose services were online when the switch began
	sessions []string          // the folders with an open session
	held     []string          // the folders held at the warden's start
	gone     []string          // the folders whose path is not there
	claude   string            // the Claude Code that services are started with
	wanted   *wanted           // the Claude Code asked for last
}

// wanted is a request for a Claude Code.
type wanted struct {
	Minimum string
	By      *switchlog.Asker
	Begin   func()
	Done    func(why string)
}

// Want and WantNone make the world the part that keeps Claude Code's versions.
func (w *world) Want(minimum string, by *switchlog.Asker, begin func(), done func(why string)) {
	w.wanted = &wanted{minimum, by, begin, done}
}
func (w *world) WantNone() { w.wanted = nil }

// alone is the module of the versions with this part of it only.
type alone struct {
	*Part
	claude ClaudeVersions
}

func (alone) Name() string { return items.Module }
func (a alone) Declare(d *decl.Decl) {
	items.Declare(d)
	a.Part.Declare(d)
}
func (a alone) Start(c core.Core) error {
	c.On(core.OnNotify(core.NotifySweep, core.Act, func(any) {
		if s, now := a.Shelf(); now {
			kept.Sweep(c, s)
		}
	}))
	c.Contribute(core.RestartsAfterJobs()) // as the other part does
	return a.Part.Start(c, items.Of(items.Nestbox, c.Log()), a.claude)
}

// haveClaude makes v the Claude Code that services are started with, and
// tells the one who asked for it.
func (w *world) haveClaude(v string) {
	w.claude = v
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
	_ = w.jobs.Start(c)
	c.On(core.OnNotify(jobs.Notify, core.Observe, func(any) { w.jobsTold++ }))
	if w.plugin != "" {
		c.Contribute(core.SpecPart(func(folder string, d *core.SpecDraft) {
			d.Exe, d.Missing = "/c/claude", w.missing[folder]
			d.Env = append(d.Env, "CLAUDE_CODE_PLUGIN_DIRS="+c.Layout().NestboxPlugin(w.plugin))
		}))
	}
	c.On(core.OnNotify(whenidle.NotifyRestart, core.Observe, func(d any) {
		r := d.(whenidle.Restarting)
		w.restarts = append(w.restarts, r.Service.Name+" "+r.Reason)
	}))
	for _, f := range c.Facts().Folders() {
		c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder(f), w.busy))
	}
	for _, f := range w.sessions {
		c.Publish(facts.SetSession("cse_"+f, &facts.Session{ID: "cse_" + f, Folder: f}))
	}
	for _, f := range w.held {
		c.Services().Hold(ipc.Folder(f), "test")
	}
	for _, f := range w.gone {
		c.Publish(facts.SetPathPresent(f, false))
	}
	c.Contribute(core.OnlineReader(func() []string { return w.were }))
	w.wanted = nil
	c.Contribute(core.SessionReader(func(*store.Tx) ([]records.SessionRecord, error) {
		return []records.SessionRecord{{ID: "cse_1", LocalID: "6f0c1f0e-6f5b-4a57-9d0e-2f1f5d1c7a10", Address: "box/a/2", Folder: "a"}}, nil
	}))
	c.Publish(facts.SetClaudeInUse(w.claude))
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
	m    *Part
	w    *world
	site *fakerelease.NestboxSite
	disk *sysinfo.Fixed
	// other holds the servers of setup.other.
	other *coretest.FakeHolder
}

type setup struct {
	version string
	update  string
	before  func(*fakerelease.NestboxSite)
	env     layout.Env
	plugin  string // the version whose plugin the services start with
	folders []string
	laptop  bool // the host's clock is one whose host can sleep
	journal *switchlog.Journal
	were    []string // online, with an open session, when the switch began
	held    []string // held at the warden's start
	off     []string // turned off
	gone    []string // without their path
	missing string   // the folder whose launch spec cannot be built
	silent  bool     // the keeper has not said hello
	other   []string // whose server another than the keeper holds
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
	m.readExe, m.checked = fakeReadExe, checkTarget
	disk := &sysinfo.Fixed{}
	disk.SetDisk(sysinfo.Disk{Total: 1 << 40, Free: 1 << 39})
	m.sys = disk
	w := &world{claude: "2.1.300", update: s.update, plugin: s.plugin, missing: map[string]string{}, were: s.were, sessions: s.were, held: s.held, gone: s.gone}
	if s.missing != "" {
		w.missing[s.missing] = "the login shell is not read yet"
	}
	folders := s.folders
	if folders == nil {
		folders = []string{"a"}
	}
	var other *coretest.FakeHolder
	if s.other != nil {
		other = coretest.NewFakeHolder(t, s.other...)
	}
	h := coretest.New(t, coretest.Options{Holder: other, Version: s.version, Folders: folders, Disabled: s.off, Env: s.env, HostClock: s.laptop, NoKeeper: s.silent,
		Before: func(lay layout.Layout) {
			if s.journal != nil {
				coretest.PlantJournal(t, lay, s.journal)
			}
		}}, w, alone{m, w})
	if h.Keeper != nil {
		h.Keeper.TrialEnds = func(k ipc.KeeperTrial) bool {
			l, err := os.Readlink(h.Layout.Bin())
			return err == nil && k.Stable && l == h.Layout.NestboxExe(k.Version)
		}
	}
	return &env{Harness: h, m: m, w: w, site: site, disk: disk, other: other}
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
	if v := e.m.vers["1.1.0"]; v == nil || v.SHA != shaOf(script("1.1.0")) || v.State != items.Verified {
		t.Fatalf("record %+v", v)
	}
	if u := e.nestboxUpdate(); u["mode"] != "auto" || u["last_outcome"] != api.OutcomeNewVersion || u["check_warning"] != false {
		t.Fatalf("nestbox_update %+v", u)
	}
	entries, _ := os.ReadDir(e.Layout.NestboxVersions())
	for _, x := range entries {
		if strings.HasPrefix(x.Name(), placing) {
			t.Fatalf("left %s", x.Name())
		}
	}
}

func TestAnOlderOrEqualReleaseChangesNothing(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{before: func(s *fakerelease.NestboxSite) { s.Publish("1.0.0", script("1.0.0")) }})
	if len(e.upgrades(ipc.TypeUpgradeWarden)) != 0 || e.nestboxUpdate()["last_outcome"] != api.OutcomeUpToDate {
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
	if len(e.upgrades(ipc.TypeUpgradeWarden)) != 1 || e.m.st.Forced != "1.1.0" || e.m.st.By == nil || e.m.st.By.Type != switchlog.AskedByTerminal {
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
	if e.nestboxUpdate()["last_outcome"] != api.OutcomeCheckFailed || e.nestboxUpdate()["last_check_at"] == "" {
		t.Fatalf("status %+v", e.nestboxUpdate())
	}
	e.siteAt(fakerelease.NewNestbox(t).URL)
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
	if e.nestboxUpdate()["last_outcome"] != api.OutcomeBad {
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
	e.w.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder("a"), true))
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
	e.w.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder("a"), false))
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

// updated is a host just updated from 1.0.0 to 1.1.0: every folder's service,
// online, still runs the plugin of 1.0.0, and the launch specs name the new
// one. The module looks at them at the next change.
func updated(t *testing.T, s setup) *env {
	t.Helper()
	s.version, s.plugin = "1.1.0", "1.0.0"
	e := newEnv(t, s)
	for _, f := range e.w.c.Facts().Folders() {
		e.w.c.Publish(facts.SetOnline(ipc.Folder(f), facts.Verdict{State: "online"}))
	}
	e.Settle()
	if len(e.w.restarts) != 0 {
		t.Fatalf("restarted with no new launch spec: %q", e.w.restarts)
	}
	e.w.plugin = "1.1.0"
	return e
}

// runs is the nestbox version whose plugin the folder's service runs, by the
// spec the keeper started it with.
func (e *env) runs(folder string) string {
	e.T.Helper()
	specs, _, _ := e.Keeper.State()
	for _, s := range e.Keeper.Services() {
		if s.Name == folder && s.State == ipc.StateRunning && s.SpecID == specs[ipc.Folder(folder)].SpecID {
			return pluginVersion(e.Layout.NestboxVersions(), specs[ipc.Folder(folder)].Env)
		}
	}
	return ""
}

func (e *env) busy(on bool, folders ...string) {
	for _, f := range folders {
		e.w.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder(f), on))
	}
	e.Settle()
}

func (e *env) wantRestarts(when string, folders ...string) {
	e.T.Helper()
	var want []string
	for _, f := range folders {
		want = append(want, f+" "+reasonUpdate)
	}
	if !slices.Equal(e.w.restarts, want) {
		e.T.Fatalf("%s: restarts %q, want %q", when, e.w.restarts, want)
	}
}

func TestServicesOnTheEarlierPluginRestartOntoTheNewOneOnlyWhenIdle(t *testing.T) {
	t.Parallel()
	e := updated(t, setup{})
	e.busy(true, "a")
	e.health("1.0.0", "1.0.0", nil)
	e.wantRestarts("while a is busy", core.EntryFolder)
	if w := e.W.Waits(ipc.Folder("a")); len(w) != 1 || w[0].Kind != whenidle.Restart || w[0].Reason != reasonUpdate {
		t.Fatalf("waits %+v", w)
	}
	e.busy(false, "a")
	e.wantRestarts("once a is idle", core.EntryFolder, "a")
	if len(e.W.Waits(ipc.Folder("a"))) != 0 || e.runs("a") != "1.1.0" || e.runs(core.EntryFolder) != "1.1.0" {
		t.Fatalf("a runs %q, the entry %q, waits %+v", e.runs("a"), e.runs(core.EntryFolder), e.W.Waits(ipc.Folder("a")))
	}
}

// What counts is the version a service runs, not when it started: one that
// started again after the update, still the way it did before, is restarted.
func TestAServiceThatStartedAfterTheUpdateOnTheEarlierPluginIsRestartedToo(t *testing.T) {
	t.Parallel()
	e := updated(t, setup{})
	e.m.st.UpdatedAt = e.Clock.Now().Add(-time.Hour)
	e.Keeper.Exit("a", 1)
	e.Settle()
	e.health("1.1.0", "1.1.0", nil)
	if e.runs("a") != "1.1.0" || e.runs(core.EntryFolder) != "1.1.0" {
		t.Fatalf("a runs %q, the entry %q", e.runs("a"), e.runs(core.EntryFolder))
	}
}

func TestAServiceOnTheRunningVersionsPluginIsNotRestartedForAnUpdate(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{version: "1.1.0", plugin: "1.1.0", update: "restart = \"now\"\n"})
	e.m.st.UpdatedAt = e.Clock.Now().Add(time.Hour)
	e.health("1.0.0", "1.0.0", nil)
	e.wantRestarts("nothing is behind")
}

func TestWithRestartNowBusyServicesRestartOneAtATimeTheEntryLast(t *testing.T) {
	t.Parallel()
	e := updated(t, setup{update: "restart = \"now\"\n", folders: []string{"a", "b"}})
	for _, f := range []string{"a", "b", core.EntryFolder} {
		e.w.c.Publish(facts.SetOnline(ipc.Folder(f), facts.Verdict{State: "starting"}))
	}
	e.busy(true, "a", "b", core.EntryFolder)
	e.health("1.0.0", "1.0.0", nil)
	e.wantRestarts("at first", "a")
	// Its new process is online: the next folder follows, the entry last.
	e.w.c.Publish(facts.SetOnline(ipc.Folder("a"), facts.Verdict{State: "online"}))
	e.Settle()
	e.wantRestarts("with a back", "a", "b")
	e.w.c.Publish(facts.SetOnline(ipc.Folder("b"), facts.Verdict{State: "online"}))
	e.Settle()
	e.wantRestarts("with b back", "a", "b", core.EntryFolder)
}

func TestWithRestartNowAFolderThatDoesNotComeBackDoesNotStopTheOthersForever(t *testing.T) {
	t.Parallel()
	e := updated(t, setup{update: "restart = \"now\"\n", folders: []string{"a", "b"}})
	e.w.c.Publish(facts.SetOnline(ipc.Folder("a"), facts.Verdict{State: "starting"}))
	e.health("1.0.0", "1.0.0", nil)
	e.wantRestarts("at first", "a")
	e.Advance(api.OnlineWait)
	e.wantRestarts("after the wait", "a", "b", core.EntryFolder)
}

// Claude Code refuses a folder for some minutes after its service changed
// whether it starts with a session: longer than the wait for any other cause.
func TestWithRestartNowTheNextFolderWaitsWhileClaudeCodeRefusesTheOneBefore(t *testing.T) {
	t.Parallel()
	e := updated(t, setup{update: "restart = \"now\"\n", folders: []string{"a", "b"}})
	e.w.c.Publish(facts.SetOnline(ipc.Folder("a"), facts.Verdict{State: "starting", Reason: facts.ReasonAlreadyServed}))
	e.health("1.0.0", "1.0.0", nil)
	e.Advance(2 * api.OnlineWait)
	e.wantRestarts("while a is refused", "a")
	e.w.c.Publish(facts.SetOnline(ipc.Folder("a"), facts.Verdict{State: "down", Reason: "exit 1"}))
	e.Settle()
	e.wantRestarts("once it is not", "a", "b", core.EntryFolder)
}

// A service restarted before its launch spec can be built would start the
// way it did under the version before: it is restarted once that can be,
// however long it takes.
func TestAServiceIsRestartedForAnUpdateOnlyOnceItsLaunchSpecCanBeBuilt(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"now", "idle"} {
		for _, wait := range []time.Duration{0, specWait + time.Hour} {
			e := updated(t, setup{update: "restart = \"" + mode + "\"\n"})
			e.w.missing["a"], e.w.missing[core.EntryFolder] = "not read yet", "not read yet"
			e.health("1.0.0", "1.0.0", nil)
			e.Advance(wait)
			e.wantRestarts(mode + ", while it cannot be built")
			clear(e.w.missing)
			e.Advance(specLookLater)
			if e.runs("a") != "1.1.0" || e.runs(core.EntryFolder) != "1.1.0" || len(e.w.restarts) != 2 {
				t.Fatalf("%s: a runs %q, the entry %q, restarts %q", mode, e.runs("a"), e.runs(core.EntryFolder), e.w.restarts)
			}
		}
	}
}

func TestAFolderWhoseLaunchSpecCannotBeBuiltDoesNotKeepTheOthersOnTheEarlierPlugin(t *testing.T) {
	t.Parallel()
	e := updated(t, setup{update: "restart = \"now\"\n", folders: []string{"a", "b"}})
	e.w.missing["a"] = "never"
	e.health("1.0.0", "1.0.0", nil)
	e.Advance(specWait + specLook)
	e.wantRestarts("with a held up", "b", core.EntryFolder)
}

func TestWithRestartIdleBusyServicesWaitAndTheModeChangeToNowRestartsThem(t *testing.T) {
	t.Parallel()
	e := updated(t, setup{update: "restart = \"idle\"\n"})
	e.busy(true, "a", core.EntryFolder)
	e.health("1.0.0", "1.0.0", nil)
	if len(e.w.restarts) != 0 || len(e.W.Waits(ipc.Folder("a"))) != 1 {
		t.Fatalf("restarts %q waits %+v", e.w.restarts, e.W.Waits(ipc.Folder("a")))
	}
	e.w.set("restart = \"now\"\n")
	e.Settle()
	e.wantRestarts("with now", "a", core.EntryFolder)
	if len(e.W.Waits(ipc.Folder("a"))) != 0 {
		t.Fatalf("waits %+v", e.W.Waits(ipc.Folder("a")))
	}
}

func TestWithRestartNowNoServiceRestartsWhileAJobThatARestartWouldCutIsUnderWay(t *testing.T) {
	t.Parallel()
	e := updated(t, setup{update: "restart = \"now\"\n"})
	e.w.jobs.Set("backup", true)
	e.busy(true, "a", core.EntryFolder)
	e.health("1.0.0", "1.0.0", nil)
	e.wantRestarts("during the job")
	e.w.jobs.Set("backup", false)
	e.Settle()
	e.wantRestarts("after it", "a", core.EntryFolder)
}

// The restart that waits for a busy folder is not needed any more once its
// service came onto the new version another way.
func TestARestartThatWaitsForTheUpdateGoesOnceTheServiceRunsTheNewVersion(t *testing.T) {
	t.Parallel()
	e := updated(t, setup{})
	e.busy(true, "a", core.EntryFolder)
	if len(e.W.Waits(ipc.Folder("a"))) != 1 {
		t.Fatalf("waits %+v", e.W.Waits(ipc.Folder("a")))
	}
	e.w.busy = true
	e.RestartKeeper()
	pid := e.Keeper.PID("a")
	if e.runs("a") != "1.1.0" || len(e.W.Waits(ipc.Folder("a"))) != 0 {
		t.Fatalf("a runs %q, waits %+v", e.runs("a"), e.W.Waits(ipc.Folder("a")))
	}
	e.busy(false, "a", core.EntryFolder)
	if e.Keeper.PID("a") != pid {
		t.Fatal("a was restarted again though it runs the new version")
	}
}

// A hold keeps a service that runs from being restarted, with restart now
// too: it is once the hold ends.
func TestWithRestartNowAHeldServiceIsRestartedOnceItsHoldEnds(t *testing.T) {
	t.Parallel()
	e := updated(t, setup{update: "restart = \"now\"\n"})
	e.w.c.Services().Hold(ipc.Folder("a"), "test")
	e.Settle()
	e.health("1.1.0", "1.1.0", nil)
	e.busy(false, "a")
	e.wantRestarts("while a is held", core.EntryFolder)
	e.w.c.Services().Release(ipc.Folder("a"), "test")
	e.Settle()
	if e.runs("a") != "1.1.0" {
		t.Fatalf("a runs %q after its hold", e.runs("a"))
	}
}

// While a service of the earlier version ends, the keeper already holds its
// new spec: the version whose plugin it still uses is kept.
func TestTheSweepKeepsTheEarlierVersionUntilTheServiceOnItHasEnded(t *testing.T) {
	t.Parallel()
	e := updated(t, setup{update: "restart = \"now\"\n"})
	if err := os.MkdirAll(e.Layout.NestboxDir("1.0.0"), 0o755); err != nil {
		t.Fatal(err)
	}
	kept := func(goes string) bool {
		e.sweep(goes)
		_, err := os.Stat(e.Layout.NestboxDir("1.0.0"))
		return err == nil
	}
	e.Keeper.Lingers = true
	e.health("1.1.0", "1.1.0", nil)
	e.Advance(api.OnlineWait) // the entry's turn comes too
	if !kept("") {
		t.Fatal("deleted while services still use it")
	}
	if v := e.w.c.Status().Folders["a"]["other_nestbox_version"].Value; v != "1.0.0" {
		t.Fatalf("the status names %v", v)
	}
	e.Restart() // the new warden cannot know what the ending ones run
	if !kept("") {
		t.Fatal("deleted while services still use it, after the warden's restart")
	}
	e.Keeper.EndStopped()
	e.Settle()
	if kept("1.0.0") {
		t.Fatal("kept though nothing uses it")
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
	e.w.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder("a"), true))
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
	e.Advance(coredecl.RepairCheckInterval) // first sight records the SHA-256
	if v := e.m.vers["1.0.0"]; v == nil || v.SHA != shaOf(good) {
		t.Fatalf("record %+v", v)
	}
	if err := os.WriteFile(exe, []byte("broken"), 0o755); err != nil {
		t.Fatal(err)
	}
	e.Advance(coredecl.RepairCheckInterval)
	if b, _ := os.ReadFile(exe); string(b) != string(good) || e.open("nestbox_damaged") != 0 {
		t.Fatalf("after repair %q, damaged open %d", b, e.open("nestbox_damaged"))
	}
	if err := os.Chmod(exe, 0o644); err != nil {
		t.Fatal(err)
	}
	e.Advance(coredecl.RepairCheckInterval)
	if fi, _ := os.Stat(exe); fi.Mode().Perm() != 0o755 {
		t.Fatalf("mode %v", fi.Mode())
	}
	e.site.SetAsset("1.0.0", fakerelease.Asset(), []byte("other"))
	os.Remove(exe)
	e.Advance(coredecl.RepairCheckInterval)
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
	e.Advance(coredecl.RepairCheckInterval) // first sight records the SHA-256
	write(exe, second)
	e.Advance(coredecl.RepairCheckInterval)
	if e.open("nestbox_damaged") != 1 {
		t.Fatal("other bytes that install did not place opened no event")
	}
	write(sum, []byte(shaOf(second)))
	e.Advance(coredecl.RepairCheckInterval)
	if v := e.m.vers["1.0.0"]; v == nil || v.SHA != shaOf(second) || e.open("nestbox_damaged") != 0 {
		t.Fatalf("after install placed them: record %+v, damaged open %d", v, e.open("nestbox_damaged"))
	}
	write(exe, []byte("broken"))
	e.Advance(coredecl.RepairCheckInterval)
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
	e.m.vers["1.2.0"] = &items.Item{State: items.Verified}
	e.Keeper.Version = "1.0.0"
	e.Keeper.Hello()
	e.Settle()
	// A session that nestbox opened has loaded the plugin of the version that did.
	if err := os.MkdirAll(e.Layout.NestboxDir("0.8.5"), 0o755); err != nil {
		t.Fatal(err)
	}
	core.Opened(e.w.c).Known(opened.Session{ID: "b1", PID: 70, Start: e.Clock.Now(), Nestbox: "0.8.5"})
	e.sweep("0.8.0")
	for v, want := range map[string]bool{"0.8.0": false, "0.8.5": true, "0.9.0": true, "1.0.0": true, "1.1.0": true, "1.2.0": true, "notaversion": true} {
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
	e := newEnv(t, setup{version: "1.1.0", plugin: "0.7.0"})
	for _, v := range []string{"0.7.0", "0.8.0"} {
		if err := os.MkdirAll(e.Layout.NestboxDir(v), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	e.Keeper.Version = "1.1.0"
	e.Keeper.Hello()
	e.Settle()
	if sp, ok := e.w.c.Facts().Spec(ipc.Folder("a")); !ok || len(sp.Env) == 0 {
		t.Fatalf("no spec held: %+v", sp)
	}
	e.sweep("0.8.0")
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
	e.Advance(coredecl.RepairCheckInterval)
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
	e.Advance(coredecl.RepairCheckInterval)
	if e.open("nestbox_damaged") != 0 {
		t.Fatal("the event of a version nothing relies on stays open")
	}
}

func TestASlowFirstRunOfANewReleaseIsRetriedNotRefused(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{version: "1.0.0", before: func(s *fakerelease.NestboxSite) { s.Publish("1.1.0", script("1.1.0")) }})
	// newEnv's first check already ran with the stand-in reader; start over
	// with a reader that times out once.
	e.m.vers = map[string]*items.Item{}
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
	if e.open("nestbox_update_refused") != 0 || e.m.vers["1.1.0"] != nil && e.m.vers["1.1.0"].State == items.Refused {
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
	e.Advance(coredecl.RepairCheckInterval) // the SHA-256 is recorded
	if err := os.WriteFile(exe, []byte("broken"), 0o755); err != nil {
		t.Fatal(err)
	}
	e.w.c.Publish(facts.SetPluginHealthy(ipc.Folder("a"), false))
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
	e.w.jobs.Set("login_renewal", true)
	e.health("1.0.0", "1.1.0", nil)
	if len(e.upgrades(ipc.TypeUpgradeKeeper)) != 0 {
		t.Fatal("asked during a login renewal")
	}
	e.w.jobs.Set("login_renewal", false)
	e.Settle()
	if len(e.upgrades(ipc.TypeUpgradeKeeper)) != 1 {
		t.Fatalf("upgrade_keeper %+v", e.upgrades(ipc.TypeUpgradeKeeper))
	}
}

func TestAWardenTrialTheKeeperRefusedIsAskedAgainAfterTheRetryInterval(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{before: func(s *fakerelease.NestboxSite) { s.Publish("1.0.0", script("1.0.0")) }})
	e.Keeper.Refuse = &ipc.Message{Code: ipc.CodeShuttingDown, Error: "the keeper is stopping"}
	e.site.Publish("1.1.0", script("1.1.0"))
	e.updateNow()
	if n := len(e.upgrades(ipc.TypeUpgradeWarden)); n != 1 {
		t.Fatalf("first ask: %d", n)
	}
	e.Keeper.Refuse = nil
	e.Advance(coredecl.ReleaseCheckRetry + time.Minute)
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
	if err := e.install("notes", extension.Record{}); err != nil {
		t.Fatal(err)
	}
	e.site.Publish("1.1.0", script("1.1.0"))
	e.updateNow()
	e.Settle()
	if len(e.upgrades(ipc.TypeUpgradeWarden)) != 0 || e.open("nestbox_update_waiting") != 1 || e.nestboxUpdate()["last_outcome"] != api.OutcomeWaiting {
		t.Fatalf("with a clash: %d upgrades, %d open, %+v", len(e.upgrades(ipc.TypeUpgradeWarden)), e.open("nestbox_update_waiting"), e.nestboxUpdate())
	}
	if err := coretest.RemoveExtension(e.Layout, "notes"); err != nil {
		t.Fatal(err)
	}
	core.Extensions(e.m.c).Changed("notes")
	if e.Settle(); e.open("nestbox_update_waiting") != 0 {
		t.Fatal("the notice stays without the extension")
	}
	e.updateNow()
	e.Settle()
	if len(e.upgrades(ipc.TypeUpgradeWarden)) != 1 || e.open("nestbox_update_waiting") != 0 {
		t.Fatalf("after the removal: %d upgrades, %d open", len(e.upgrades(ipc.TypeUpgradeWarden)), e.open("nestbox_update_waiting"))
	}
}

// The notice says what to do, and goes when nestbox is no longer to look for its updates.
func TestTheNoticeOfAVersionThatWaitsForAnExtensionsName(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	if err := e.install("notes", extension.Record{}); err != nil {
		t.Fatal(err)
	}
	e.site.Publish("1.1.0", script("1.1.0"))
	e.updateNow()
	e.Settle()
	open := slices.DeleteFunc(e.Events(false), func(ev events.Event) bool { return ev.Code != "nestbox_update_waiting" })
	if len(open) != 1 || open[0].Brief != "1.1.0 waits for notes" || open[0].Text() != "nestbox 1.1.0 is available and has a command of its own named notes, which an installed extension is named: "+
		"for each, run 'nestbox extensions remove <name>', then add it again with --as <another name>." {
		t.Fatalf("%+v", open)
	}
	e.Restart()
	if e.Settle(); e.open("nestbox_update_waiting") != 1 {
		t.Fatal("closed by a restart")
	}
	e.w.set("nestbox = \"off\"\n")
	if e.Settle(); e.open("nestbox_update_waiting") != 0 {
		t.Error("open with the updates turned off")
	}
}

func TestANewVersionThatDoesNotSayItsCommandsIsTakenAsHavingNone(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	if err := e.install("notes", extension.Record{}); err != nil {
		t.Fatal(err)
	}
	e.site.Publish("1.1.0", script("1.1.0"))
	e.updateRun(coredecl.UpdateArgs{NoTrial: true})
	e.Settle()
	if e.open("nestbox_update_waiting") != 1 || e.m.optsFor("1.1.0").NoTrial {
		t.Fatalf("with a clash: %d open, %+v", e.open("nestbox_update_waiting"), e.m.optsFor("1.1.0"))
	}
	e.m.readExe = func(ctx context.Context, clk clock.Clock, exe string) (exeSays, error) {
		says, err := fakeReadExe(ctx, clk, exe)
		return exeSays{Version: says.Version}, err
	}
	e.updateNow()
	e.Settle()
	if len(e.upgrades(ipc.TypeUpgradeWarden)) != 1 || e.open("nestbox_update_waiting") != 0 || e.nestboxUpdate()["last_outcome"] != api.OutcomeNewVersion {
		t.Fatalf("without its commands: %d upgrades, %d open, %+v", len(e.upgrades(ipc.TypeUpgradeWarden)), e.open("nestbox_update_waiting"), e.nestboxUpdate())
	}
}

// What a new executable says of itself is read by one run of version --json.
//
//gate:slow the system looks at each new file at its first start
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

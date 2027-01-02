package nestbox

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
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
	"nestbox/internal/fakerelease"
	"nestbox/internal/fsx"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/placing"
	"nestbox/internal/settings"
	"nestbox/internal/store"
	"nestbox/internal/switchlog"
	"nestbox/internal/sysinfo"
	"nestbox/internal/versions/asked"
	"nestbox/internal/versions/items"
	"nestbox/internal/versions/kept"
)

// world stands in for the modules that own the busy fact and read the
// settings files.
type world struct {
	judges   bool          // a service that is restarted is no longer online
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
	why      string            // why no Claude Code is new enough
	judging  bool              // a service is being judged on another Claude Code
	judged   func()            // called once none is any more
	cut      []string          // the folders whose turn that Claude Code interrupted
	// comes is a Claude Code that comes along, lent the folder that tries it, and verdict
	// what was said of it last; shows and known are what the sessions there show, takes the
	// folders that its rollout restarts. old says that the one before cannot run.
	comes, lent, verdict, shows string
	known, old, fetching        bool
	takes                       []string
	coming                      func() bool
	checking                    bool   // Claude Code is being checked
	unread                      bool   // the login shell\'s environment is not read yet
	claudeOff                   bool   // its updates are off
	brings                      string // one may come, and what is said of it
	looks                       int    // how often its check was made sooner
}

// The world is the part that keeps Claude Code's versions.
func (w *world) TakeNewer(*switchlog.Asker) bool { return false }
func (w *world) WhyNot(string) string            { return w.why }
func (w *world) Brings(minimum string) (comes, soon bool, why string) {
	if w.brings != "" {
		return false, true, w.brings
	}
	switch {
	case w.comes != "" && !below(w.comes, minimum):
		return true, false, ""
	case w.claudeOff || w.checking || w.fetching:
		return false, !w.claudeOff, ""
	}
	return false, false, w.why
}
func (w *world) LookSooner()                       { w.looks++ }
func (w *world) WayBack() bool                     { return !w.old }
func (w *world) Online(folder string, passed bool) { w.lent, w.verdict = "", "online in "+folder }
func (w *world) Beside(coming func() bool)         { w.coming = coming }
func (w *world) Wake()                             {}
func (w *world) Fetching() bool                    { return w.fetching }
func (w *world) Comes() *switchlog.Claude {
	if w.comes == "" {
		return nil
	}
	return &switchlog.Claude{From: "2.1.350", To: w.comes}
}
func (w *world) Tries() bool { return w.comes != "" && w.lent == "" && w.verdict == "" }
func (w *world) Lend(folder string) bool {
	if !w.Tries() {
		return false
	}
	w.lent = folder
	return true
}
func (w *world) Lent() string                { return w.lent }
func (w *world) Shown(string) (string, bool) { return w.shows, w.known }
func (w *world) Passed(folder string)        { w.lent, w.verdict = "", "passed in "+folder }
func (w *world) SetAside(folder, state, reason string, _ bool) {
	w.lent, w.verdict = "", state+" in "+folder+": "+reason
}
func (w *world) Again(string, string) bool      { return w.TakeBack() }
func (w *world) Tried() (folder, reason string) { return "", "" }
func (w *world) TakeBack() bool                 { w.lent, w.verdict = "", "taken back"; return !w.old }
func (w *world) Takes(folder string) bool       { return slices.Contains(w.takes, folder) }

func (w *world) Interrupted() []string  { return w.cut }
func (w *world) Judging() bool          { return w.judging }
func (w *world) WhenJudged(then func()) { w.judged = then }

func (w *world) Checking() bool { return w.checking }

func (w *world) Stuck() string { return "" }

// alone is the module of the versions with this part of it only.
type alone struct {
	*Part
	claude ClaudeVersions
}

func (alone) Name() string { return items.Module }
func (a alone) Declare(d *decl.Decl) {
	d.Op(decl.Op{Name: asked.OpUpdate, Kind: decl.Action, Unattended: true, Args: struct{}{}, Reply: asked.Program{}, Doc: "Update."})
	d.Tool(decl.Tool{Name: asked.ToolUpdate, Op: asked.OpUpdate, Alone: "the module has it", Confirm: decl.NoConfirm, Group: "update", Description: "Update.", Schema: json.RawMessage(`{"type":"object","properties":{}}`)})
	d.Noun("update", "Updating.")
	items.Declare(d)
	a.Part.Declare(d)
}
func (a alone) Start(c core.Core) error {
	c.On(core.OnNotify(core.NotifySweep, core.Act, func(any) {
		if s, now := a.Shelf(); now {
			kept.Sweep(c, s)
		}
	}))
	c.Handle(asked.OpUpdate, func(call *core.Call) {
		p := a.Update(asked.By(c, call))
		call.Reply(answered{p.Text, p.Checking, p.Reason})
	})
	c.Contribute(core.RestartsAfterJobs()) // as the other part does
	return a.Part.Start(c, items.Of(items.Nestbox, c.Log()), a.claude)
}

// claudeIs ends the fetch of the Claude Code that an update waits for: v comes along, or, with
// "", none does for the reason why.
func (e *env) claudeIs(v, why string) {
	e.T.Helper()
	e.w.fetching, e.w.comes, e.w.why = false, v, why
	e.w.judged()
	e.Settle()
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
		if w.judges {
			c.Publish(facts.SetOnline(r.Service, facts.Verdict{State: "starting"}))
		}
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
	c.Contribute(core.SessionReader(func(*store.Tx) ([]records.SessionRecord, error) {
		return []records.SessionRecord{{ID: "cse_1", LocalID: "6f0c1f0e-6f5b-4a57-9d0e-2f1f5d1c7a10", Address: "box/a/2", Folder: "a"}}, nil
	}))
	c.Publish(facts.SetClaudeInUse(w.claude))
	if !w.unread {
		c.Publish(facts.SetEnviron([]string{"PATH=" + loginPath}))
	}
	if w.update != "" {
		w.set(w.update)
	}
	return nil
}

func (w *world) set(lines string) {
	reg, err := settings.NewRegistry(keyMode, coredecl.KeyCheckInterval, coredecl.KeyCheckFailedAfter, coredecl.KeyRestart, coredecl.KeyIdleLimit)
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

// loginPath is the PATH of the login shell.
const loginPath = "/usr/bin:/bin:/login/bin"

// script is a stand-in executable of a version; fakeReadExe reads it.
func script(v string) []byte { return []byte("#!/bin/sh\necho nestbox " + v + "\n") }

// ownWords are the first words of the stand-in's commands.
var ownWords = []string{"status", "notes"}

func fakeReadExe(_ context.Context, _ clock.Clock, exe string) (placing.Says, error) {
	b, err := os.ReadFile(exe)
	if err != nil {
		return placing.Says{}, err
	}
	v, ok := strings.CutPrefix(string(b), "#!/bin/sh\necho nestbox ")
	if !ok {
		return placing.Says{}, fmt.Errorf("%s is no stand-in", exe)
	}
	return placing.Says{Version: strings.TrimSpace(v), Words: ownWords}, nil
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
	v := e.m.Versions()
	st := map[string]any{"mode": v.Mode, "last_outcome": v.Outcome, "last_reason": v.Reason, "last_found": e.m.standing().Version, "last_check_at": v.LastCheckAt,
		"check_warning": e.m.checkWarning(), "other_version_in": e.m.behind(), "switching_to": "", "switching_done_at": ""}
	if v.Switch != nil {
		st["switching_to"], st["switching_done_at"] = v.Switch.To, v.Switch.EndsAt
	}
	return st
}

func (e *env) updateNow() {
	e.T.Helper()
	r := e.Call(coretest.Terminal(), true, asked.OpUpdate, struct{}{})
	if !r.OK {
		e.T.Fatalf("update now: %+v", r.Error)
	}
	e.Settle()
}

func TestTheAutoModePlacesAVerifiedNewerVersionAndHandsItToTheKeeper(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{before: func(s *fakerelease.NestboxSite) { s.Publish("1.1.0", script("1.1.0")) }})
	exe := e.Layout.NestboxExe("1.1.0")
	got, err := os.ReadFile(exe)
	if err != nil || string(got) != string(script("1.1.0")) {
		t.Fatalf("placed %q, %v", got, err)
	}
	up := e.handed()
	if len(up) != 1 || up[0].From != "1.0.0" || up[0].To != "1.1.0" || up[0].Stage != switchlog.StageWarden || up[0].Driver != nil || up[0].AskedBy != nil {
		t.Fatalf("handed over %+v", up)
	}
	if v := e.m.vers["1.1.0"]; v == nil || v.SHA != shaOf(script("1.1.0")) || v.State != items.Trial {
		t.Fatalf("record %+v", v)
	}
	if u := e.nestboxUpdate(); u["mode"] != "auto" || u["last_outcome"] != api.OutcomeSwitching || u["switching_to"] != "1.1.0" || u["check_warning"] != false {
		t.Fatalf("nestbox_update %+v", u)
	}
	entries, _ := os.ReadDir(e.Layout.NestboxVersions())
	for _, x := range entries {
		if strings.HasPrefix(x.Name(), placing.Unfinished) {
			t.Fatalf("left %s", x.Name())
		}
	}
}

func TestAnOlderOrEqualReleaseChangesNothing(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{before: func(s *fakerelease.NestboxSite) { s.Publish("1.0.0", script("1.0.0")) }})
	if len(e.tried()) != 0 || e.nestboxUpdate()["last_outcome"] != api.OutcomeUpToDate {
		t.Fatalf("outcome %+v", e.nestboxUpdate())
	}
}

func TestTheOffModeChecksNothingAndUpdateNowStillUpdates(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{update: "nestbox = \"off\"\ncheck_interval = \"1h\"\n",
		before: func(s *fakerelease.NestboxSite) { s.Publish("1.1.0", script("1.1.0")) }})
	e.Advance(5 * time.Hour)
	if e.site.Hits("1.1.0", "SHA256SUMS") != 0 || len(e.tried()) != 0 {
		t.Fatal("off mode checked")
	}
	e.updateNow()
	if up := e.handed(); len(up) != 1 || up[0].AskedBy == nil || up[0].AskedBy.Type != switchlog.AskedByTerminal {
		t.Fatalf("update now: %+v", up)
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
	if len(ev) != 1 || len(e.tried()) != 0 {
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
	e.returned()
	if len(e.EventsOf("nestbox_rolled_back")) != 1 {
		t.Fatalf("rolled back events %+v", e.EventsOf("nestbox_rolled_back"))
	}
	e.Advance(3 * time.Hour)
	if n := len(e.tried()); n != 1 {
		t.Fatalf("the bad version was asked for %d times", n)
	}
	if e.nestboxUpdate()["last_outcome"] != api.OutcomeBad {
		t.Fatalf("status %+v", e.nestboxUpdate())
	}
}

func TestUpdateNowTriesARolledBackVersionOnceMore(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{update: "check_interval = \"1h\"\n", before: func(s *fakerelease.NestboxSite) { s.Publish("1.1.0", script("1.1.0")) }})
	e.returned()
	e.Advance(3 * time.Hour)
	if n := len(e.tried()); n != 1 {
		t.Fatalf("asked %d times by itself", n)
	}
	e.updateNow()
	e.Settle()
	if up := e.handed(); len(up) != 2 || up[1].To != "1.1.0" || up[1].AskedBy == nil {
		t.Fatalf("handed over %+v", up)
	}
}

// health sends a health reply as the keeper gives it.
func (e *env) health(keeperV, knownGood string) {
	e.Keeper.Version, e.Keeper.KnownGood = keeperV, knownGood
	e.W.KeeperMessage(ipc.Message{V: ipc.ProtocolVersion, Type: ipc.TypeHealthReply, Version: keeperV,
		KnownGoodWarden: knownGood, Services: e.Keeper.Services()})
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
	e.health("1.0.0", "1.1.0")
	if e.open("warden_file_refused") != 0 {
		t.Fatal("still open after the file was accepted")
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
		if s.were == nil || slices.Contains(s.were, f) {
			e.w.c.Publish(facts.SetOnline(ipc.Folder(f), facts.Verdict{State: "online"}))
		}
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
	e.health("1.0.0", "1.0.0")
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
	e.health("1.1.0", "1.1.0")
	if e.runs("a") != "1.1.0" || e.runs(core.EntryFolder) != "1.1.0" {
		t.Fatalf("a runs %q, the entry %q", e.runs("a"), e.runs(core.EntryFolder))
	}
}

func TestAServiceOnTheRunningVersionsPluginIsNotRestartedForAnUpdate(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{version: "1.1.0", plugin: "1.1.0", update: "restart = \"now\"\n"})
	e.m.st.UpdatedAt = e.Clock.Now().Add(time.Hour)
	e.health("1.0.0", "1.0.0")
	e.wantRestarts("nothing is behind")
}

func TestWithRestartNowBusyServicesRestartOneAtATimeTheEntryLast(t *testing.T) {
	t.Parallel()
	e := updated(t, setup{update: "restart = \"now\"\n", folders: []string{"a", "b"}})
	for _, f := range []string{"a", "b", core.EntryFolder} {
		e.w.c.Publish(facts.SetOnline(ipc.Folder(f), facts.Verdict{State: "starting"}))
	}
	e.busy(true, "a", "b", core.EntryFolder)
	e.health("1.0.0", "1.0.0")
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
	e.health("1.0.0", "1.0.0")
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
	e.health("1.0.0", "1.0.0")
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
			e.health("1.0.0", "1.0.0")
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
	e.health("1.0.0", "1.0.0")
	e.Advance(specWait + specLook)
	e.wantRestarts("with a held up", "b", core.EntryFolder)
}

func TestWithRestartIdleBusyServicesWaitAndTheModeChangeToNowRestartsThem(t *testing.T) {
	t.Parallel()
	e := updated(t, setup{update: "restart = \"idle\"\n"})
	e.busy(true, "a", core.EntryFolder)
	e.health("1.0.0", "1.0.0")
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
	e.health("1.0.0", "1.0.0")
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
	e.health("1.1.0", "1.1.0")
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
	e.health("1.1.0", "1.1.0")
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
	r := e.Call(coretest.Terminal(), true, asked.OpUpdate, struct{}{})
	e.Settle()
	if _, err := os.Stat(e.Layout.NestboxExe("1.1.0")); err == nil || !strings.Contains(string(r.Data), "platform") {
		t.Fatalf("update now inside the add-on: %s", r.Data)
	}
	if len(e.tried()) != 0 {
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
	e := newEnv(t, setup{version: "1.0.0", update: "nestbox = \"off\"\n", before: func(s *fakerelease.NestboxSite) { s.Publish("1.1.0", script("1.1.0")) }})
	slow := true
	e.m.readExe = func(ctx context.Context, clk clock.Clock, exe string) (placing.Says, error) {
		if slow {
			slow = false
			return placing.Says{}, fmt.Errorf("%s version: %w", exe, context.DeadlineExceeded)
		}
		return fakeReadExe(ctx, clk, exe)
	}
	e.updateNow()
	if e.open("nestbox_update_refused") != 0 || e.m.vers["1.1.0"] != nil && e.m.vers["1.1.0"].State == items.Refused {
		t.Fatal("a slow first run refused the release")
	}
	e.updateNow()
	if len(e.tried()) != 1 {
		t.Fatalf("the second time: %+v", e.progress())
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
	r := e.Call(coretest.Terminal(), true, asked.OpUpdate, struct{}{})
	if !strings.Contains(string(r.Data), "no release key") {
		t.Fatalf("answer %s", r.Data)
	}
}

func TestAWardenTrialTheKeeperRefusedIsAskedAgainAfterTheRetryInterval(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{before: func(s *fakerelease.NestboxSite) { s.Publish("1.0.0", script("1.0.0")) }})
	e.Keeper.Refuse = &ipc.Message{Code: switchlog.CodeNotRecorded, Error: "the keeper is stopping"}
	e.site.Publish("1.1.0", script("1.1.0"))
	e.checkNow()
	if n := len(e.tried()); n != 1 {
		t.Fatalf("first ask: %d", n)
	}
	e.Keeper.Refuse = nil
	e.Advance(coredecl.ReleaseCheckRetry + time.Minute)
	if n := len(e.tried()); n != 2 {
		t.Fatalf("after the retry interval: %d asks", n)
	}
}

func TestANewVersionWithACommandNamedAsAnExtensionWaitsUntilTheExtensionIsRenamed(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	e.installExtension("notes", "1.0.0", 2)
	e.site.Publish("1.1.0", script("1.1.0"))
	e.checkNow()
	e.Settle()
	if len(e.tried()) != 0 || e.open("nestbox_update_waiting") != 1 || e.nestboxUpdate()["last_outcome"] != api.OutcomeWaiting {
		t.Fatalf("with a clash: %d upgrades, %d open, %+v", len(e.tried()), e.open("nestbox_update_waiting"), e.nestboxUpdate())
	}
	if err := coretest.RemoveExtension(e.Layout, "notes"); err != nil {
		t.Fatal(err)
	}
	core.Extensions(e.m.c).Changed("notes")
	if e.Settle(); e.open("nestbox_update_waiting") != 0 {
		t.Fatal("the notice stays without the extension")
	}
	e.checkNow()
	e.Settle()
	if len(e.tried()) != 1 || e.open("nestbox_update_waiting") != 0 {
		t.Fatalf("after the removal: %d upgrades, %d open", len(e.tried()), e.open("nestbox_update_waiting"))
	}
}

// The notice says what to do, and goes when nestbox is no longer to look for its updates.
func TestTheNoticeOfAVersionThatWaitsForAnExtensionsName(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	e.installExtension("notes", "1.0.0", 2)
	e.site.Publish("1.1.0", script("1.1.0"))
	e.checkNow()
	e.Settle()
	open := slices.DeleteFunc(e.Events(false), func(ev events.Event) bool { return ev.Code != "nestbox_update_waiting" })
	if len(open) != 1 || open[0].Brief != "1.1.0 waits for notes" || open[0].Text() != "nestbox 1.1.0 is available, but it has commands with the same name as these extensions (notes): "+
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
	e.installExtension("notes", "1.0.0", 2)
	e.site.Publish("1.1.0", script("1.1.0"))
	e.checkNow()
	e.Settle()
	if e.open("nestbox_update_waiting") != 1 {
		t.Fatalf("with a clash: %d open", e.open("nestbox_update_waiting"))
	}
	e.m.readExe = func(ctx context.Context, clk clock.Clock, exe string) (placing.Says, error) {
		says, err := fakeReadExe(ctx, clk, exe)
		return placing.Says{Version: says.Version}, err
	}
	e.checkNow()
	e.Settle()
	if len(e.tried()) != 1 || e.open("nestbox_update_waiting") != 0 || e.nestboxUpdate()["last_outcome"] != api.OutcomeSwitching {
		t.Fatalf("without its commands: %d upgrades, %d open, %+v", len(e.tried()), e.open("nestbox_update_waiting"), e.nestboxUpdate())
	}
}

// answered is what the update that was asked for answers.
type answered struct {
	Text     string `json:"text"`
	Checking bool   `json:"checking"`
	Reason   string `json:"reason"`
}

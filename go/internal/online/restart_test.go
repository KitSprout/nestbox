package online

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/jobs"
	"nestbox/internal/core/whenidle"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/ipc"
)

// restartOrder lists the folders the warden sent a restart for, in order.
func (f *fixture) restartOrder() []string {
	var out []string
	for _, m := range f.h.Keeper.Sent(ipc.TypeRestart) {
		out = append(out, m.Name)
	}
	return out
}

func TestRestartAllEndsTheWardenWithEveryServiceRunningAndTheSuccessorRestartsThemWhenIdle(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.online("a")
	f.online(core.EntryFolder)
	pids := map[string]int{"a": f.service("a").PID, core.EntryFolder: f.service(core.EntryFolder).PID}
	f.w.busy("a")
	var r RestartReply
	f.h.Decode(f.h.Call(coretest.Terminal(), true, OpRestart, RestartArgs{All: true}), &r)
	if !r.All || r.Folders != 2 || !f.h.W.Exiting() {
		t.Fatalf("reply %+v, exiting %v", r, f.h.W.Exiting())
	}
	f.h.Settle()
	if len(f.restartOrder()) != 0 {
		t.Fatalf("a service restarted before the warden: %v", f.restartOrder())
	}
	for _, folder := range []string{"a", core.EntryFolder} {
		if len(f.h.W.Waits(ipc.Folder(folder))) != 1 {
			t.Fatalf("%s: waits %+v", folder, f.h.W.Waits(ipc.Folder(folder)))
		}
	}
	f.h.Restart()
	f.w.idle(core.EntryFolder)
	f.h.Settle()
	if got := f.restartOrder(); !slices.Equal(got, []string{core.EntryFolder}) {
		t.Fatalf("the idle folder restarts, the busy one waits: %v", got)
	}
	f.w.idle("a")
	f.h.Settle()
	if f.service("a").PID == pids["a"] || len(f.h.W.Waits(ipc.Folder("a"))) != 0 {
		t.Fatalf("a: pid %d, waits %+v", f.service("a").PID, f.h.W.Waits(ipc.Folder("a")))
	}
	if lr := f.m.state("a").lastRestart; lr.Reason != restartRequested || lr.By != "terminal" {
		t.Fatalf("last restart %+v", lr)
	}
}

func TestRestartAllNowRestartsEveryFolderAtOnceInTheNewWardenTheAskingFolderLast(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.online("a")
	f.online(core.EntryFolder)
	f.w.busy("a")
	f.w.busy(core.EntryFolder)
	r := f.h.Tool("a", "c1", ToolRestart, RestartArgs{Folder: "all", Now: true})
	if !r.OK {
		t.Fatalf("tool %+v", r)
	}
	var text string
	f.h.Decode(r, &text)
	if !strings.Contains(text, " are restarting.") || !f.h.W.Exiting() {
		t.Fatalf("reply %q", text)
	}
	if len(f.restartOrder()) != 0 {
		t.Fatalf("restarted before the warden ended: %v", f.restartOrder())
	}
	f.h.Restart()
	f.h.Advance(signalInterval)
	if got := f.restartOrder(); !slices.Equal(got, []string{core.EntryFolder, "a"}) {
		t.Fatalf("restarts %v, want the entry then the asking session's folder", got)
	}
	if lr := f.m.state("a").lastRestart; lr.By != "session c1 in a" {
		t.Fatalf("last restart %+v", lr)
	}
}

func TestRestartAllLeavesADisabledFolderAlone(t *testing.T) {
	t.Parallel()
	w := &world{}
	n := &netState{}
	m := New(noProcesses(), WithProbe(n.probe))
	sw := &switcher{enabled: map[string]bool{core.EntryFolder: true, "a": true, "b": true}}
	h := coretest.New(t, coretest.Options{}, w, sw, m)
	w.idle(core.EntryFolder, "a", "b")
	h.Settle()
	sw.set("b", false)
	h.Settle()
	var r RestartReply
	h.Decode(h.Call(coretest.Terminal(), true, OpRestart, RestartArgs{All: true, Now: true}), &r)
	if r.Folders != 2 {
		t.Fatalf("reply %+v", r)
	}
	if len(h.W.Waits(ipc.Folder("b"))) != 0 {
		t.Fatalf("the disabled folder has a waiting restart: %+v", h.W.Waits(ipc.Folder("b")))
	}
}

func TestARestartOnAFolderHeldForARemoteControlRefusalTriesOneStartAndAFailedOneHoldsItAgain(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	for f.service("a").State == ipc.StateRunning {
		f.h.Keeper.Output("a", "Error: Remote Control isn't enabled for this account\n", "")
		f.h.Keeper.Exit("a", 1)
		f.h.Settle()
	}
	f.wantState("a", StateNeedsAction, reasonRCDisabled)
	// A restart asked for long before the next trial start is due.
	f.h.Advance(time.Second)
	if r := f.h.Call(coretest.Terminal(), true, OpRestart, RestartArgs{Folder: "a"}); !r.OK {
		t.Fatalf("restart %+v", r)
	}
	f.h.Settle()
	if f.service("a").State != ipc.StateRunning || len(f.h.W.Holds(ipc.Folder("a"))) != 0 {
		t.Fatalf("no trial start: service %+v holds %+v", f.service("a"), f.h.W.Holds(ipc.Folder("a")))
	}
	if n := len(f.sentFor(ipc.TypeRestart, "a")); n != 0 {
		t.Fatalf("a restart was sent on top of the one start: %d", n)
	}
	if len(f.w.restartHeld) != 1 {
		t.Fatalf("the other holders were not told: %v", f.w.restartHeld)
	}
	// Refused again: held again.
	f.h.Keeper.Output("a", "Error: Remote Control isn't enabled for this account\n", "")
	f.h.Keeper.Exit("a", 1)
	f.h.Settle()
	f.wantState("a", StateNeedsAction, reasonRCDisabled)
	if len(f.h.W.Holds(ipc.Folder("a"))) == 0 {
		t.Fatal("not held again")
	}
}

func TestARestartOnAFolderHeldByAVariableThatIsStillSetKeepsTheHold(t *testing.T) {
	t.Parallel()
	w := &world{env: []string{"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1"}}
	f := newFixture(t, w)
	os.MkdirAll(filepath.Dir(f.h.Layout.ServiceDebugLog("folder", "a")), 0o700)
	os.WriteFile(f.h.Layout.ServiceDebugLog("folder", "a"), []byte(stamp(coretest.Start, "DEBUG", "starting")), 0o600)
	f.h.Advance(api.OnlineWait + signalInterval)
	f.wantState("a", StateNeedsAction, reasonRCEnv)
	var r RestartReply
	f.h.Decode(f.h.Call(coretest.Terminal(), true, OpRestart, RestartArgs{Folder: "a", Now: true}), &r)
	f.h.Settle()
	if len(f.h.W.Holds(ipc.Folder("a"))) == 0 {
		t.Fatal("the hold ended while the cause is still there")
	}
	if !r.Waiting && len(f.h.W.Waits(ipc.Folder("a"))) == 0 {
		t.Fatalf("the restart does not wait for the hold: reply %+v", r)
	}
}

func TestStaleHeartbeatsAreLoggedOnceWhenTheyBeginAndOnceWhenTheyAreBack(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.online("a")
	s := f.m.state("a")
	lines := func() int { return len(f.h.Logs.Find("", "online.heartbeat", "", "")) }
	beat := f.h.Clock.Now()
	f.m.noteHeartbeat("a", s, debugSignals{Readable: true, Owing: true, LastHeartbeat: beat})
	if lines() != 0 {
		t.Fatalf("a fresh heartbeat logged: %d", lines())
	}
	// An idle session's heartbeats come about five minutes apart.
	f.h.Clock.Advance(failureLineWindow + 3*time.Minute)
	f.m.noteHeartbeat("a", s, debugSignals{Readable: true, Owing: true, LastHeartbeat: beat})
	if lines() != 0 {
		t.Fatalf("an idle session's usual gap logged: %d", lines())
	}
	f.h.Clock.Advance(staleLogAfter)
	for i := 0; i < 3; i++ {
		f.m.noteHeartbeat("a", s, debugSignals{Readable: true, Owing: true, LastHeartbeat: beat})
	}
	if lines() != 1 {
		t.Fatalf("stale, looked at three times: %d lines", lines())
	}
	f.m.noteHeartbeat("a", s, debugSignals{Readable: false})
	if lines() != 1 {
		t.Fatal("an unreadable log changed the stretch")
	}
	fresh := f.h.Clock.Now()
	for i := 0; i < 3; i++ {
		f.m.noteHeartbeat("a", s, debugSignals{Readable: true, Owing: true, LastHeartbeat: fresh})
	}
	if lines() != 2 {
		t.Fatalf("back, looked at three times: %d lines", lines())
	}
}

func TestAStretchOfStaleHeartbeatsEndsQuietlyWhenNoSessionOwesOneAnyMore(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.online("a")
	s := f.m.state("a")
	f.m.noteHeartbeat("a", s, debugSignals{Readable: true, Owing: true})
	f.m.noteHeartbeat("a", s, debugSignals{Readable: true, Owing: false})
	f.m.noteHeartbeat("a", s, debugSignals{Readable: true, Owing: true})
	if n := len(f.h.Logs.Find("", "online.heartbeat", "", "")); n != 2 {
		t.Fatalf("%d lines: the stretch should end with no line and a new one begin", n)
	}
}

func TestARestartAtOnceThatCarriesOutAWaitingOneLogsEveryReason(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.online("a")
	f.w.busy("a")
	f.w.c.Services().WhenIdle(ipc.Folder("a"), whenidle.Action{Kind: whenidle.Restart, Reason: "nestbox_update"})
	f.h.Call(coretest.Terminal(), true, OpRestart, RestartArgs{Folder: "a", Now: true})
	var got string
	for _, r := range f.h.Logs.Find("", "online.restart", "", "") {
		if r.Msg == "one restart carries out several" {
			for _, at := range r.Attrs {
				if at.Key == "reasons" {
					got = at.Value.String()
				}
			}
		}
	}
	if !strings.Contains(got, "online:requested") || !strings.Contains(got, "world:nestbox_update") {
		t.Fatalf("log %q", got)
	}
}

func TestTheRestartToolDeclaresAll(t *testing.T) {
	t.Parallel()
	d := decl.New(Name)
	New().Declare(d)
	for _, x := range d.Tools() {
		if x.Name == ToolRestart {
			if !strings.Contains(string(x.Schema), `"all"`) {
				t.Fatalf("schema %s", x.Schema)
			}
			return
		}
	}
	t.Fatal("no restart tool")
}

func TestRestartAllNowLeavesAHeldFolderWaitingForItsHold(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.online("a")
	f.w.c.Services().Hold(ipc.Folder("a"), reasonClaudeUnavailable)
	f.h.Settle()
	if r := f.h.Call(coretest.Terminal(), true, OpRestart, RestartArgs{All: true, Now: true}); !r.OK {
		t.Fatalf("restart %+v", r)
	}
	f.h.Restart()
	f.h.Advance(signalInterval)
	if got := f.sentFor(ipc.TypeRestart, "a"); len(got) != 0 {
		t.Fatalf("a held folder was restarted: %v", got)
	}
	if len(f.h.W.Waits(ipc.Folder("a"))) == 0 {
		t.Fatal("the held folder's restart no longer waits")
	}
}

func TestRestartAllSaysThatItEndsALoginRenewalOrBackupUnderWay(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.online("a")
	var r RestartReply
	f.h.Decode(f.h.Call(coretest.Terminal(), true, OpRestart, RestartArgs{All: true}), &r)
	if strings.Contains(r.Text(), "login renewal") {
		t.Fatalf("said so with nothing under way: %q", r.Text())
	}
	// The answer names what a person sees, the services, and no internal
	// part such as the warden.
	if strings.Contains(r.Text(), "warden") || r.Text() != "1 folder will restart when idle.\n" && r.Text() != "2 folders will restart when idle.\n" {
		t.Errorf("the answer: %q", r.Text())
	}
	g := newFixture(t, nil)
	g.online("a")
	g.w.jobs.Set("usage_read", true)
	g.h.Settle()
	g.h.Decode(g.h.Call(coretest.Terminal(), true, OpRestart, RestartArgs{All: true}), &r)
	if r.EndsJob {
		t.Error("a usage reading is said to end as well")
	}
	g = newFixture(t, nil)
	g.online("a")
	g.w.jobs.Set("login_renewal", true)
	g.h.Settle()
	g.h.Decode(g.h.Call(coretest.Terminal(), true, OpRestart, RestartArgs{All: true}), &r)
	if !strings.Contains(r.Text(), "login renewal") || !strings.Contains(r.Text(), "backup") {
		t.Fatalf("the answer does not say it: %q", r.Text())
	}
}

// Each way to ask for a restart begins the service's record anew, whatever it waits
// for; a restart that nestbox orders by itself is one more in it.
func TestARestartOnRequestBeginsTheServicesRecordAnew(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.online("a")
	restarts := func(when string, want int) {
		t.Helper()
		if r, ok := f.w.c.Services().Record(ipc.Folder("a")); !ok || r.Restarts != want {
			t.Fatalf("%s: %d restarts, want %d", when, r.Restarts, want)
		}
	}
	crash := func() {
		t.Helper()
		f.h.Keeper.Exit("a", 1)
		f.h.Settle()
		restarts("a crash", 1)
		f.online("a")
	}
	ask := func(r api.Response) {
		t.Helper()
		if !r.OK {
			t.Fatalf("%+v", r.Error)
		}
		f.h.Settle()
	}
	restarts("the first run", 0)
	crash()
	ask(f.h.Call(coretest.Terminal(), true, OpRestart, RestartArgs{Folder: "a", Now: true}))
	restarts("asked for at a terminal", 0)
	f.online("a")
	crash()
	f.w.idle("a")
	ask(f.h.Tool(core.EntryFolder, "s1", ToolRestart, RestartArgs{Folder: "a"}))
	restarts("asked for in a session", 0)
	f.online("a")
	crash()
	ask(f.h.Call(coretest.Terminal(), true, OpRestart, RestartArgs{All: true, Now: true}))
	restarts("asked for, not carried out yet", 1)
	f.h.Restart()
	f.h.Advance(signalInterval)
	restarts("every folder's", 0)
	f.online("a")

	// What nestbox or the computer brings about leaves the figure.
	crash()
	f.w.idle("a")
	f.m.order("a", restartOffline, false, nil)
	f.h.Settle()
	restarts("a folder that was offline", 1)
	f.online("a")
	f.h.RestartKeeper()
	restarts("the system started again", 1)
}

// A folder held for a cause that shows only by starting gets one start for the
// restart that was asked for: that start is the restart.
func TestARestartOnRequestOfAHeldFolderBeginsTheServicesRecordAnew(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	for f.service("a").State == ipc.StateRunning {
		f.h.Keeper.Output("a", "Error: Remote Control isn't enabled for this account\n", "")
		f.h.Keeper.Exit("a", 1)
		f.h.Settle()
	}
	was, _ := f.w.c.Services().Record(ipc.Folder("a"))
	if r := f.h.Call(coretest.Terminal(), true, OpRestart, RestartArgs{Folder: "a"}); !r.OK {
		t.Fatalf("%+v", r.Error)
	}
	f.h.Settle()
	r, _ := f.w.c.Services().Record(ipc.Folder("a"))
	if f.service("a").State != ipc.StateRunning || was.ShortEnds == 0 || r.Restarts != 0 || r.ShortEnds != 0 {
		t.Fatalf("held %+v, restarted %+v", was, r)
	}
}

func TestARestartThatWaitsForASessionThatIsNotListedSaysSo(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.online("a")
	f.w.busy("a")
	ask := func(args RestartArgs) string {
		t.Helper()
		var r RestartReply
		f.h.Decode(f.h.Call(coretest.Terminal(), true, OpRestart, args), &r)
		return r.Text()
	}
	const waits = "a restarts once it is idle.\n"
	if got := ask(RestartArgs{Folder: "a"}); got != waits {
		t.Errorf("for one that is listed: %q", got)
	}
	f.w.c.Publish(facts.SetBusyUnshown("a", true))
	const says = "a is busy with a session of another account, which is not listed. To restart it now and interrupt that session: nestbox restart a --now\n"
	if got := ask(RestartArgs{Folder: "a"}); got != waits+says {
		t.Errorf("for one that is not: %q", got)
	}
	if got := ask(RestartArgs{All: true}); got != "2 folders will restart when idle.\n"+says {
		t.Errorf("every folder: %q", got)
	}
	const several = "a and b are busy with sessions of another account, which are not listed. To restart every folder now, which interrupts what runs there: nestbox restart --all --now\n"
	if got := (RestartReply{All: true, Folders: 3, Unshown: []string{"a", "b"}}).Text(); got != "3 folders will restart when idle.\n"+several {
		t.Errorf("several: %q", got)
	}
}

func TestARestartAtOnceSaysNothingOfASessionThatIsNotListed(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.online("a")
	f.w.busy("a")
	f.w.c.Publish(facts.SetBusyUnshown("a", true))
	var r RestartReply
	f.h.Decode(f.h.Call(coretest.Terminal(), true, OpRestart, RestartArgs{Folder: "a", Now: true}), &r)
	if r.Text() != "a is restarting.\n" {
		t.Errorf("%q", r.Text())
	}
}

// A restart of one folder's service ends no job, so it waits for none; what waits for the
// folder is not told of one either.
func TestARestartOfOneFolderWaitsForNoJob(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.online("a")
	f.w.jobs.Set(jobs.LoginRenewal, true)
	f.w.jobs.Set(jobs.Backup, true)
	f.h.Settle()
	pid := func() int {
		s, _ := f.w.c.Facts().Service(ipc.Folder("a"))
		return s.PID
	}
	for _, now := range []bool{true, false} {
		before := pid()
		var r RestartReply
		f.h.Decode(f.h.Call(coretest.Terminal(), true, OpRestart, RestartArgs{Folder: "a", Now: now}), &r)
		f.h.Settle()
		if pid() == before || r.EndsJob || r.Waiting {
			t.Errorf("now %v: %+v, the process %d is still there", now, r, before)
		}
		f.online("a")
	}
}

// A restart at once is said to be one, also where what the service starts with is read again
// first: it is carried out after that, idle or not.
func TestARestartAtOnceIsNotSaidToWaitForIdle(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.online("a")
	f.w.busy("a")
	var read func()
	f.w.c.Contribute(core.StartInput(func(done func()) bool { read = done; return true }))
	ask := func(now bool) (r RestartReply) {
		t.Helper()
		f.h.Decode(f.h.Call(coretest.Terminal(), true, OpRestart, RestartArgs{Folder: "a", Now: now}), &r)
		return r
	}
	if r := ask(false); !r.Waiting || r.Text() != "a restarts once it is idle.\n" {
		t.Errorf("once it is idle: %+v", r)
	}
	pid := f.service("a").PID
	if r := ask(true); r.Waiting || r.Text() != "a is restarting.\n" {
		t.Errorf("at once: %+v", r)
	}
	if read == nil {
		t.Fatal("nothing was read first")
	}
	read()
	f.h.Settle()
	if f.service("a").PID == pid {
		t.Error("it did not restart")
	}
}

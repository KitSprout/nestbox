package sessions_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/sessions"
	"nestbox/internal/switchlog"
)

// Records of a transcript copy, as a real service writes them.
const (
	recUser   = `{"type":"user","message":{"role":"user","content":"hi"}}`
	recResult = `{"type":"result","subtype":"success"}`
	recInit   = `{"type":"system","subtype":"init"}`
	recMode   = `{"type":"system","subtype":"status","status":null,"permissionMode":"acceptEdits"}`
	recAnswer = `{"type":"assistant","message":{"role":"assistant"}}`
	recThinks = `{"type":"system","subtype":"thinking_tokens"}`
	recStart  = `{"type":"system","subtype":"hook_response","hook_name":"SessionStart:startup"}`
)

// writeCopy writes a session's transcript copy beside web's service
// debug log.
func (w *world) writeCopy(id string, recs ...string) {
	w.t.Helper()
	dir := w.Layout.ServiceLogs("folder", "web")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		w.t.Fatal(err)
	}
	body := strings.Join(recs, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(dir, "bridge-transcript-"+id+".jsonl"), []byte(body), 0o600); err != nil {
		w.t.Fatal(err)
	}
}

// serviceLog appends stamped lines to web's service debug log, stamped at the
// warden's clock.
func (w *world) serviceLog(msgs ...string) {
	w.t.Helper()
	w.appendLog(w.Layout.ServiceDebugLog("folder", "web"), msgs...)
}

func (w *world) appendLog(path string, msgs ...string) {
	w.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		w.t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		w.t.Fatal(err)
	}
	defer f.Close()
	for _, m := range msgs {
		f.WriteString(w.Clock.Now().UTC().Format("2006-01-02T15:04:05.000Z") + " " + m + "\n")
	}
}

func TestATurnIsIdleOnceItsTranscriptCopyShowsItsEndWithoutWaitingForTheFallback(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	w.sessionProc(700, "cse_a", coretest.Start)
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "hello"})
	w.writeCopy("cse_a", recStart, recUser, recResult)
	w.Signal("web", "cse_a", "Stop", map[string]any{"background_tasks": []any{}})
	w.Advance(time.Second)
	if w.busy("web") {
		t.Fatal("a turn whose transcript copy shows its end still keeps the folder busy")
	}
}

func TestATurnWhoseTranscriptCopyShowsNoEndStaysBusyUntilTheCopyShowsIt(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	w.sessionProc(700, "cse_a", coretest.Start)
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "hello"})
	w.writeCopy("cse_a", recStart, recUser)
	w.Signal("web", "cse_a", "Stop", map[string]any{"background_tasks": []any{}})
	w.Advance(12 * time.Second)
	if !w.busy("web") {
		t.Fatal("idle although the transcript copy shows the turn still running")
	}
	w.writeCopy("cse_a", recStart, recUser, recResult)
	w.Advance(6 * time.Second)
	if w.busy("web") {
		t.Fatal("still busy after the transcript copy showed the turn's end")
	}
}

func TestAnInterruptedTurnWithNoStopEndsWhenItsTranscriptCopyShowsItsEnd(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	w.sessionProc(700, "cse_a", coretest.Start)
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "hello"})
	w.writeCopy("cse_a", recStart, recUser, recResult)
	w.Advance(5 * time.Second)
	if !w.busy("web") {
		t.Fatal("a turn still sending signals was ended by its copy")
	}
	w.Advance(10 * time.Second)
	if w.busy("web") {
		t.Fatal("an interrupted turn whose copy shows its end keeps its folder busy")
	}
}

// Claude Code writes an init record when the mode of a session is switched in the app,
// without a turn.
func TestASwitchOfTheModeAfterATurnKeepsNoFolderBusy(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	w.sessionProc(700, "cse_a", coretest.Start)
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "hello"})
	w.writeCopy("cse_a", recStart, recInit, recUser, recAnswer, recResult)
	w.Signal("web", "cse_a", "Stop", map[string]any{"background_tasks": []any{}})
	w.Advance(12 * time.Second)
	if w.busy("web") {
		t.Fatal("busy after the turn's end")
	}
	w.writeCopy("cse_a", recStart, recInit, recUser, recAnswer, recResult, recMode, recInit)
	w.Advance(30 * time.Second)
	if w.busy("web") {
		t.Fatal("a switch of the mode counts as a turn")
	}
	w.writeCopy("cse_a", recStart, recInit, recUser, recAnswer, recResult, recMode, recInit, recThinks)
	w.Advance(12 * time.Second)
	if !w.busy("web") {
		t.Fatal("a turn that the copy shows at work leaves its folder idle")
	}
}

// A session begins a turn by itself, and Claude's first output takes long: the copy has
// the end of the turn before and an init record alone.
func TestATurnThatTheSessionBeganIsNotEndedByTheTurnBefore(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	w.sessionProc(700, "cse_a", coretest.Start)
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "hello"})
	w.writeCopy("cse_a", recStart, recInit, recUser, recAnswer, recResult)
	w.Signal("web", "cse_a", "Stop", map[string]any{"background_tasks": []any{}})
	w.Advance(12 * time.Second)
	w.writeCopy("cse_a", recStart, recInit, recUser, recAnswer, recResult, recInit)
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "<task-notification>done</task-notification>"})
	w.Advance(30 * time.Second)
	if !w.busy("web") {
		t.Fatal("a turn under way was ended by the record of the one before")
	}
	w.writeCopy("cse_a", recStart, recInit, recUser, recAnswer, recResult, recInit, recAnswer, recResult)
	w.Advance(12 * time.Second)
	if w.busy("web") {
		t.Fatal("busy after that turn's end")
	}
}

func TestAProcessWithNoSignalsKeepsItsFolderBusyUnlessItsTranscriptCopyShowsNoTurn(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	w.sessionProc(700, "cse_q", coretest.Start)
	w.writeCopy("cse_q", recStart, recUser)
	w.Advance(20 * time.Second)
	if !w.busy("web") {
		t.Fatal("an old process with no signals and a turn running in its copy leaves its folder idle")
	}
	w.writeCopy("cse_q", recStart, recUser, recResult)
	w.Advance(6 * time.Second)
	if w.busy("web") {
		t.Fatal("an old process with no signals whose copy shows no turn keeps its folder busy")
	}
}

func TestATranscriptCopyOlderThanItsProcessIsNotRead(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	w.sessionProc(700, "cse_q", coretest.Start)
	w.writeCopy("cse_q", recStart, recUser, recResult)
	old := coretest.Start.Add(-time.Minute) // written before the process started
	if err := os.Chtimes(filepath.Join(w.Layout.ServiceLogs("folder", "web"), "bridge-transcript-cse_q.jsonl"), old, old); err != nil {
		t.Fatal(err)
	}
	w.Advance(20 * time.Second)
	if !w.busy("web") {
		t.Fatal("an earlier process's copy decided a newer process's activity")
	}
}

func TestASessionWhoseProcessEndedIsArchivedWhenItsDebugLogSaysSo(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	w.sessionProc(700, "cse_a", coretest.Start)
	w.sessionProc(701, "cse_b", coretest.Start)
	w.Signal("web", "cse_a", "SessionStart", nil)
	w.Signal("web", "cse_b", "SessionStart", nil)
	w.Advance(5 * time.Second)
	w.appendLog(filepath.Join(w.Layout.ServiceLogs("folder", "web"), "debug-cse_a.log"),
		"[DEBUG] [print.ts] end_session received, reason=archived")
	w.proc.Remove(700)
	w.proc.Remove(701)
	w.Advance(5 * time.Second)
	got := map[string]string{}
	for _, e := range w.list(true) {
		got[e.ID] = e.State
	}
	if got["cse_a"] != "archived" || got["cse_b"] != "active" {
		t.Fatalf("states %v: want cse_a archived, cse_b active (a process end alone is no archive)", got)
	}
}

// The service's debug log is read where the launch spec it runs with has it, and at
// the new place once it runs with another.
func TestTheServicesDebugLogIsReadWhereItsLaunchSpecHasIt(t *testing.T) {
	w := newWorld(t, "2.1.350", nil)
	spec := func(log string) {
		w.v.log = log
		w.c.Services().InvalidateSpecs()
		w.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("web"), State: ipc.StateStopped})
		w.Settle()
		w.serviceUp()
	}
	older := w.Layout.OlderServiceDebugLog("web")
	spec(older)
	w.appendLog(older, "[ERROR] [bridge:work] At capacity (1/1), cannot spawn new session")
	w.Advance(30 * time.Second)
	if n := len(w.EventsOf("session_open_failed")); n != 1 {
		t.Fatalf("%d events of a line at the older place", n)
	}
	spec("")
	w.serviceLog("[ERROR] Bridge session failed: working folder not found")
	w.Advance(30 * time.Second)
	if n := len(w.EventsOf("session_open_failed")); n != 2 {
		t.Fatalf("%d events after a line at the new place", n)
	}
}

// A log that says a session was not archived is believed, whatever its transcript copy
// says and whichever place has no log of it.
func TestASessionItsLogCallsNotArchivedIsNotArchivedByItsCopy(t *testing.T) {
	for name, older := range map[string]bool{"the new place": false, "the older place": true} {
		w := newWorld(t, "2.1.350", nil)
		w.sessionProc(700, "cse_a", coretest.Start)
		w.Signal("web", "cse_a", "SessionStart", nil)
		w.Advance(5 * time.Second)
		dir := w.Layout.ServiceLogs("folder", "web")
		if older {
			dir = w.Layout.OlderServiceLogs("web")
		}
		w.appendLog(filepath.Join(dir, "debug-cse_a.log"), "[DEBUG] "+"[print.ts] stale 'archived' end_session ignored")
		w.writeCopy("cse_a", `{"type":"control_request","request":{"subtype":"end_session","reason":"archived"}}`)
		w.proc.Remove(700)
		w.Advance(5 * time.Second)
		if e := w.entry("cse_a"); e.State != "active" {
			t.Errorf("%s: state %q", name, e.State)
		}
	}
}

// The files of a session that an earlier version's service held stay where that
// version had them: it is archived by them after an update too.
func TestASessionOfBeforeAnUpdateIsArchivedByItsLogAtTheOlderPlace(t *testing.T) {
	w := newWorld(t, "2.1.350", nil)
	w.sessionProc(700, "cse_a", coretest.Start)
	w.Signal("web", "cse_a", "SessionStart", nil)
	w.Advance(5 * time.Second)
	w.appendLog(filepath.Join(w.Layout.OlderServiceLogs("web"), "debug-cse_a.log"),
		"[DEBUG] [print.ts] end_session received, reason=archived")
	w.proc.Remove(700)
	w.Advance(5 * time.Second)
	if e := w.entry("cse_a"); e.State != "archived" {
		t.Fatalf("state %q", e.State)
	}
}

// A session that was opened beside the service takes no place in it.
func TestAFullServiceNamesNoSessionThatWasOpenedBesideIt(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.358", nil)
	w.sessionProc(700, "cse_a", coretest.Start)
	w.Signal("web", "cse_a", "SessionStart", nil)
	w.opens(ownID, 900, "the build")
	w.Advance(3 * time.Minute)
	for id, want := range map[string]string{"cse_a": "idle", ownID: "idle"} {
		if e := w.entry(id); e.Activity != want {
			t.Fatalf("%s is %q", id, e.Activity)
		}
	}
	w.serviceLog("[ERROR] [bridge:work] At capacity (1/1), cannot spawn new session")
	w.Advance(5 * time.Second)
	if evs := w.EventsOf("session_open_failed"); len(evs) != 1 || evs[0].Text() != "Service full, a new session could not open: close idle sessions, such as web/1." {
		t.Fatalf("events %+v", evs)
	}
}

func TestAFullServiceRaisesOneEventNamingTheIdleSessionsThatANewSessionCloses(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	w.sessionProc(700, "cse_a", coretest.Start)
	w.Signal("web", "cse_a", "SessionStart", nil)
	w.serviceLog("[ERROR] [bridge:work] At capacity (1/1), cannot spawn new session")
	w.Advance(5 * time.Second)
	w.serviceLog("[ERROR] [bridge:work] At capacity (1/1), cannot spawn new session")
	w.Advance(5 * time.Second)
	evs := w.EventsOf("session_open_failed")
	if len(evs) != 1 || evs[0].Folder != "web" || evs[0].Key != "at_capacity" ||
		evs[0].Text() != "Service full, a new session could not open: close idle sessions, such as web/1." {
		t.Fatalf("events %+v: want one at_capacity event naming the idle session", evs)
	}
	if len(w.list(false)) != 1 {
		t.Fatal("a session was closed")
	}
	w.Signal("web", "cse_b", "SessionStart", nil)
	if evs := w.EventsOf("session_open_failed"); evs[0].State == events.Open {
		t.Fatal("the event stays open after a new session opened")
	}
}

func TestAProcessExitOfARegisteredSessionCountsOnlyAtTheCrashLimit(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	for i := 0; i < 3; i++ {
		w.sessionProc(700, "cse_a", coretest.Start)
		w.Signal("web", "cse_a", "SessionStart", nil)
		w.Advance(5 * time.Second)
		w.proc.Remove(700)
		w.serviceLog(`[ERROR] "Error: Bridge session failed: Process exited with error\n at x"`)
		w.Advance(5 * time.Second)
		if n := len(w.EventsOf("session_open_failed")); (i < 2 && n != 0) || (i == 2 && n != 1) {
			t.Fatalf("after death %d: %d events", i+1, n)
		}
	}
	w.serviceLog("[ERROR] Bridge session failed: working folder not found")
	w.Advance(5 * time.Second)
	if evs := w.EventsOf("session_open_failed"); len(evs) != 1 || evs[0].Key != "cannot_start" {
		t.Fatalf("events %+v: want the one cannot_start event, updated", evs)
	}
}

// watcher stands in for a module that listens to the processes notice.
type watcher struct {
	got []sessions.ProcessesNotice
	ran []string // the folders whose hooks run by signals that nobody may take yet
}

func (*watcher) Name() string         { return "watcher" }
func (*watcher) Declare(d *decl.Decl) {}
func (w *watcher) Start(c core.Core) error {
	c.On(core.OnNotify(sessions.NotifyProcesses, core.Observe, func(d any) {
		if n, ok := d.(sessions.ProcessesNotice); ok {
			w.got = append(w.got, n)
		}
	}))
	c.On(core.OnNotify(core.NotifyHooksRan, core.Observe, func(d any) {
		if r, ok := d.(core.HooksRan); ok {
			w.ran = append(w.ran, r.Folder)
		}
	}))
	return nil
}

func TestAnotherModuleLearnsAServicesSessionProcessesIncludingOnesThatSentNoSignal(t *testing.T) {
	t.Parallel()
	p := coretest.NewFakeProc()
	wa := &watcher{}
	h := coretest.New(t, coretest.Options{Folders: []string{"web"}}, wa, sessions.New(sessions.WithProc(p)))
	w := &world{Harness: h, t: t, proc: p}
	w.serviceUp()
	w.sessionProc(700, "cse_a", coretest.Start)
	w.Advance(20 * time.Second)
	last := wa.got[len(wa.got)-1]
	if last.Folder != "web" || len(last.Running) != 1 || len(last.Unsignalled) != 1 || last.Unsignalled[0] != "cse_a" {
		t.Fatalf("notices %+v: want web with cse_a running and unsignalled", wa.got)
	}
	n := len(wa.got)
	w.Advance(10 * time.Second)
	if len(wa.got) != n {
		t.Fatal("the notice is sent again with nothing changed")
	}
}

// An archive from the app writes the archive line, then runs the
// session's SessionEnd hook (reason other), then ends its process: the
// SessionEnd ends the session first, and the archive line read once its
// process is gone makes it archived. A session ended by a service's stop
// (no archive line) stays ended.
func TestASessionArchivedFromTheAppIsArchivedThoughItsSessionEndCameFirst(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	w.sessionProc(700, "cse_a", coretest.Start)
	w.sessionProc(701, "cse_b", coretest.Start)
	w.Signal("web", "cse_a", "SessionStart", nil)
	w.Signal("web", "cse_b", "SessionStart", nil)
	w.Advance(5 * time.Second)
	w.appendLog(filepath.Join(w.Layout.ServiceLogs("folder", "web"), "debug-cse_a.log"),
		"[DEBUG] [print.ts] end_session received, reason=archived")
	w.Signal("web", "cse_a", "SessionEnd", map[string]string{"reason": "other"})
	w.Signal("web", "cse_b", "SessionEnd", map[string]string{"reason": "other"})
	w.proc.Remove(700)
	w.proc.Remove(701)
	w.Advance(5 * time.Second)
	got := map[string]string{}
	for _, e := range w.list(true) {
		got[e.ID] = e.State
	}
	if got["cse_a"] != "archived" || got["cse_b"] != "ended" {
		t.Fatalf("states %v: want cse_a archived, cse_b ended", got)
	}
}

// A session known from before that works a turn in a new process without a signal shows that
// its hooks do not run. A turn with its signal, one of the process before, a process that
// is a few seconds old and a transcript that cannot be read say nothing.
func TestATurnWithoutASignalInANewProcessIsTold(t *testing.T) {
	t.Parallel()
	restarted := coretest.Start.Add(time.Minute)
	for name, c := range map[string]struct {
		do   func(w *world, reply func(time.Duration))
		want bool
	}{
		"a turn without a signal": {func(_ *world, reply func(time.Duration)) { reply(5 * time.Second) }, true},
		"no turn":                 {func(*world, func(time.Duration)) {}, false},
		"a turn before":           {func(_ *world, reply func(time.Duration)) { reply(-5 * time.Second) }, false},
		"a turn with its signals": {func(w *world, reply func(time.Duration)) {
			w.Signal("web", "cse_a", "SessionStart", map[string]string{"source": "resume"})
			reply(5 * time.Second)
		}, false},
		"a transcript that cannot be read": {func(w *world, reply func(time.Duration)) {
			reply(5 * time.Second)
			if err := os.Remove(filepath.Join(w.Layout.Home, "t.jsonl")); err != nil {
				t.Error(err)
			}
		}, false},
	} {
		p, wa := coretest.NewFakeProc(), &watcher{}
		h := coretest.New(t, coretest.Options{Folders: []string{"web"}}, wa, sessions.New(sessions.WithProc(p)))
		w := &world{Harness: h, t: t, proc: p}
		w.serviceUp()
		tr := filepath.Join(h.Layout.Home, "t.jsonl")
		if err := os.WriteFile(tr, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		reply := func(after time.Duration) {
			appendLines(t, tr, `{"type":"assistant","timestamp":"`+restarted.Add(after).UTC().Format(time.RFC3339Nano)+
				`","message":{"model":"large","usage":{"input_tokens":1,"output_tokens":2}}}`)
		}
		w.sessionProc(700, "cse_a", coretest.Start)
		w.Signal("web", "cse_a", "SessionStart", map[string]string{"source": "startup", "transcript_path": tr})
		w.AdvanceTo(restarted)
		w.proc.Remove(700)
		w.sessionProc(701, "cse_a", restarted)
		w.Advance(6 * time.Second) // the transcript is looked at before the turn too
		c.do(w, reply)
		w.Advance(7 * time.Second)
		told := func() bool { return len(wa.got) > 0 && len(wa.got[len(wa.got)-1].Unsignalled) > 0 }
		if told() {
			t.Errorf("%s: told of a process of 13 seconds", name)
		}
		w.Advance(20 * time.Second)
		if told() != c.want {
			t.Errorf("%s: %+v", name, wa.got)
		}
		if c.want != w.W.Facts().Busy(ipc.Folder("web")) {
			t.Errorf("%s: busy %v", name, w.W.Facts().Busy(ipc.Folder("web")))
		}
		if c.want { // no signal says that the turn has ended, but its copy does
			w.writeCopy("cse_a", recUser, recResult)
			if w.Advance(10 * time.Second); w.W.Facts().Busy(ipc.Folder("web")) {
				t.Errorf("%s: still busy after the turn", name)
			}
		}
	}
}

// Signals of the new process that lie in the spool are read before anything is told.
func TestSignalsInTheSpoolSayThatTheHooksRun(t *testing.T) {
	t.Parallel()
	p, wa := coretest.NewFakeProc(), &watcher{}
	h := coretest.New(t, coretest.Options{Folders: []string{"web"}}, wa, sessions.New(sessions.WithProc(p)))
	w := &world{Harness: h, t: t, proc: p}
	w.serviceUp()
	tr := filepath.Join(h.Layout.Home, "t.jsonl")
	if err := os.WriteFile(tr, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	w.sessionProc(700, "cse_a", coretest.Start)
	w.Signal("web", "cse_a", "SessionStart", map[string]string{"source": "startup", "transcript_path": tr})
	restarted := coretest.Start.Add(61 * time.Second) // right after a read of the spool
	w.AdvanceTo(restarted)
	w.proc.Remove(700)
	w.sessionProc(701, "cse_a", restarted)
	writeSpool(t, h.Layout, "s1", "UserPromptSubmit", restarted.Add(2*time.Second), "cse_a", map[string]any{"prompt": "hello"})
	appendLines(t, tr, `{"type":"assistant","timestamp":"`+restarted.Add(5*time.Second).UTC().Format(time.RFC3339Nano)+
		`","message":{"model":"large","usage":{"input_tokens":1,"output_tokens":2}}}`)
	w.Advance(40 * time.Second)
	for _, n := range wa.got {
		if len(n.Unsignalled) > 0 {
			t.Errorf("told %+v", n)
		}
	}
}

// While a new version has not passed, nobody may take the signals in the spool. They show all
// the same whose hooks run, and only a session that has none there is told as one without.
func TestSignalsThatNobodyMayTakeYetSayWhoseHooksRun(t *testing.T) {
	t.Parallel()
	p, wa := coretest.NewFakeProc(), &watcher{}
	h := coretest.New(t, coretest.Options{Version: "2.0.0", Folders: []string{"web"}, Before: func(l layout.Layout) {
		j := &switchlog.Journal{ID: "sw-1", From: "1.0.0", To: "2.0.0", Kind: switchlog.KindConversion, Caller: switchlog.CallerUpdate, Driver: &switchlog.Driver{PID: 1}}
		j.Begin(switchlog.StageStart, coretest.Start)
		coretest.PlantJournal(t, l, j)
	}}, wa, sessions.New(sessions.WithProc(p)))
	w := &world{Harness: h, t: t, proc: p}
	w.serviceUp()
	w.sessionProc(700, "cse_a", coretest.Start)
	w.sessionProc(701, "cse_b", coretest.Start)
	writeSpool(t, h.Layout, "s1", "SessionStart", coretest.Start, "cse_a", map[string]any{"source": "startup"})
	w.Advance(time.Minute)
	if len(wa.ran) == 0 || wa.ran[0] != "web" {
		t.Errorf("told of the hooks of %q", wa.ran)
	}
	if files := spoolFiles(t, h.Layout); len(files) != 1 {
		t.Errorf("the spool holds %q", files)
	}
	if last := wa.got[len(wa.got)-1]; len(last.Unsignalled) != 1 || last.Unsignalled[0] != "cse_b" {
		t.Errorf("told %+v", last)
	}
}

// A session whose process is known to be gone is idle, whatever its transcript copy showed
// last: that was read at the Stop, some milliseconds before the turn's end stood in it, and
// nobody reads it again. While nothing tells of its process it goes on as before.
func TestASessionWithoutAProcessHoldsUpNoRestart(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	w.sessionProc(700, "cse_a", coretest.Start)
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "hello"})
	w.writeCopy("cse_a", recStart, recUser)
	w.Signal("web", "cse_a", "Stop", map[string]any{"background_tasks": []any{}})
	w.Advance(time.Second)
	if !w.busy("web") {
		t.Fatal("idle while it runs and its transcript copy shows the turn running")
	}
	w.proc.Remove(700)
	w.Advance(10 * time.Second)
	if w.busy("web") {
		t.Error("busy although its process is gone")
	}
	w.Restart()
	w.c = w.v.c
	w.Advance(20 * time.Second)
	if w.busy("web") {
		t.Error("busy after a restart of the warden, its process still gone")
	}
	w.sessionProc(701, "cse_a", w.Clock.Now())
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "and now?"})
	if !w.busy("web") {
		t.Error("idle although it is open again and at work")
	}
}

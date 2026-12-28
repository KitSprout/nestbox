package sessions_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"nestbox/internal/coretest"
	"nestbox/internal/ipc"
	"nestbox/internal/sessions"
)

// appendLogAt appends lines stamped at the given time.
func (w *world) appendLogAt(path string, at time.Time, msgs ...string) {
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
		f.WriteString(at.UTC().Format("2006-01-02T15:04:05.000Z") + " " + m + "\n")
	}
}

func (w *world) stateOf(id string) string {
	for _, e := range w.list(true) {
		if e.ID == id {
			return e.State
		}
	}
	return ""
}

func TestAStoppedTurnWhoseCopyNeverShowsItsEndCountsAsEndedAfterTheTurnTimeout(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	w.sessionProc(700, "cse_a", coretest.Start)
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "hello"})
	w.writeCopy("cse_a", recStart, recUser)
	w.Signal("web", "cse_a", "Stop", map[string]any{"background_tasks": []any{}})
	w.Advance(time.Minute)
	if !w.busy("web") {
		t.Fatal("idle before the turn timeout although the copy shows the turn running")
	}
	w.Advance(90 * time.Second)
	if w.busy("web") {
		t.Fatal("a turn with no signal for the turn timeout still keeps the folder busy")
	}
}

func TestServiceLogLinesFromBeforeTheServiceOrWardenStartedRaiseNoEvent(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	old := coretest.Start.Add(-48 * time.Hour)
	log := w.Layout.ServiceDebugLog("folder", "web")
	w.appendLogAt(log, old, "[ERROR] [bridge:work] At capacity (1/1), cannot spawn new session",
		`[ERROR] "Error: Bridge session failed: Process exited with error\n at x"`)
	w.Advance(20 * time.Second)
	if evs := w.EventsOf("session_open_failed"); len(evs) != 0 {
		t.Fatalf("events %+v: old lines raised events", evs)
	}
	w.serviceLog("[ERROR] [bridge:work] At capacity (1/1), cannot spawn new session")
	w.Advance(5 * time.Second)
	if evs := w.EventsOf("session_open_failed"); len(evs) != 1 {
		t.Fatalf("events %+v: want one event for the new line", evs)
	}
}

func TestAnArchivedPreCreatedSessionWhoseProcessLivesLessThanOneScanIsArchivedAndItsExitNotCounted(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	w.Advance(5 * time.Second)
	// The process registers and exits between two scans.
	w.Signal("web", "cse_a", "SessionStart", nil)
	w.appendLog(filepath.Join(w.Layout.ServiceLogs("folder", "web"), "debug-cse_a.log"),
		"[ERROR] CCRClient: Epoch mismatch (409, reason=session_not_active)")
	w.serviceLog(`[ERROR] "Error: Bridge session failed: Process exited with error\n at x"`)
	w.Advance(15 * time.Second)
	if evs := w.EventsOf("session_open_failed"); len(evs) != 0 {
		t.Fatalf("events %+v: an archived session's exit was counted", evs)
	}
	if s := w.stateOf("cse_a"); s != "archived" {
		t.Fatalf("state %q: want archived", s)
	}
}

func TestAShortLivedRegisteredSessionsExitIsItsDeathNotACannotStart(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	w.Advance(5 * time.Second)
	w.Signal("web", "cse_a", "SessionStart", nil)
	w.serviceLog(`[ERROR] "Error: Bridge session failed: Process exited with error\n at x"`)
	w.Advance(15 * time.Second)
	if evs := w.EventsOf("session_open_failed"); len(evs) != 0 {
		t.Fatalf("events %+v: a registered session's single death was counted", evs)
	}
	if s := w.stateOf("cse_a"); s != "active" {
		t.Fatalf("state %q: want active", s)
	}
}

func TestASessionIsArchivedFromItsTranscriptCopyWhenItHasNoDebugLog(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	w.sessionProc(700, "cse_a", coretest.Start)
	w.Signal("web", "cse_a", "SessionStart", nil)
	w.writeCopy("cse_a", recStart, `{"type":"control_request","request":{"subtype":"end_session","reason":"archived"}}`)
	w.Advance(5 * time.Second)
	w.proc.Remove(700)
	w.Advance(5 * time.Second)
	if s := w.stateOf("cse_a"); s != "archived" {
		t.Fatalf("state %q: want archived", s)
	}
}

func TestAProcessWithNoSignalsWhoseCopyIsEmptyOrOfAnUnknownFormatKeepsItsFolderBusy(t *testing.T) {
	t.Parallel()
	for name, recs := range map[string][]string{"empty": nil, "unknown": {`{"kind":"message","text":"hi"}`}} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, "2.1.350", nil)
			w.sessionProc(700, "cse_q", coretest.Start)
			w.writeCopy("cse_q", recs...)
			w.Advance(20 * time.Second)
			if !w.busy("web") {
				t.Fatal("a never-signalled process whose copy tells nothing leaves its folder idle")
			}
		})
	}
}

func TestAnInterruptedTurnIsIdleWithinTheIdleBoundOfItsLastSignal(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	w.sessionProc(700, "cse_a", coretest.Start)
	w.Advance(time.Second)
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "hello"})
	w.writeCopy("cse_a", recStart, recUser, recResult)
	w.Advance(10*time.Second + 500*time.Millisecond)
	if w.busy("web") {
		t.Fatal("an interrupted turn is still busy more than the idle bound after its last signal")
	}
}

func TestAnotherModuleLearnsThatAStoppedServiceHasNoSessionProcesses(t *testing.T) {
	t.Parallel()
	p := coretest.NewFakeProc()
	wa := &watcher{}
	h := coretest.New(t, coretest.Options{Folders: []string{"web"}}, wa, sessions.New(sessions.WithProc(p)))
	w := &world{Harness: h, t: t, proc: p}
	w.serviceUp()
	w.sessionProc(700, "cse_a", coretest.Start)
	w.Advance(5 * time.Second)
	w.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("web"), State: ipc.StateStopped})
	w.Settle()
	last := wa.got[len(wa.got)-1]
	if last.Folder != "web" || len(last.Running) != 0 || len(last.Unsignalled) != 0 {
		t.Fatalf("notices %+v: want a last notice for web with no processes", wa.got)
	}
}

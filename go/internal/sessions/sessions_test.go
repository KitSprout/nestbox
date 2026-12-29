package sessions_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/question"
	"nestbox/internal/coretest"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/proc"
	"nestbox/internal/sessions"
)

func TestSessionsGetRisingAddressesThatAreNeverReusedAndKeepThemAcrossARestart(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	for _, id := range []string{"cse_a", "cse_b", "cse_c"} {
		w.Signal("web", id, "SessionStart", map[string]string{"source": "startup"})
	}
	w.Signal("web", "cse_b", "SessionEnd", map[string]string{"reason": "logout"})
	w.Signal("web", "cse_d", "SessionStart", nil)
	got := map[string]string{}
	for _, e := range w.list(true) {
		got[e.ID] = e.Address + " " + e.State
	}
	want := map[string]string{"cse_a": "box/web/1 active", "cse_b": "box/web/2 ended", "cse_c": "box/web/3 active",
		"cse_d": "box/web/4 active"}
	for id, v := range want {
		if got[id] != v {
			t.Errorf("%s: got %q, want %q", id, got[id], v)
		}
	}
	if n := len(w.list(false)); n != 3 {
		t.Errorf("the default list holds %d sessions, want the 3 active ones", n)
	}
	// After a restart and a resume the same session keeps its id and
	// address; a new one continues the sequence.
	w.Restart()
	w.serviceUp()
	w.Signal("web", "cse_b", "SessionStart", map[string]string{"source": "resume"})
	w.Signal("docs", "cse_e", "SessionStart", nil)
	got = map[string]string{}
	for _, e := range w.list(false) {
		got[e.ID] = e.Address
	}
	if got["cse_b"] != "box/web/2" || got["cse_e"] != "box/docs/1" {
		t.Fatalf("after the restart: %v", got)
	}
}

func TestAFolderIsBusyDuringATurnAndAWaitAndIdleWithinTheBoundAfterItsTurnEnds(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	if w.busy("web") {
		t.Fatal("a folder with no session is busy once the spool is read and the processes checked")
	}
	w.sessionProc(700, "cse_a", coretest.Start)
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "hello"})
	if !w.busy("web") || w.busy("docs") {
		t.Fatal("a turn does not make its folder, and only its folder, busy")
	}
	w.Signal("web", "cse_a", "Notification", map[string]string{"notification_type": "permission_prompt"})
	w.Advance(3 * time.Minute) // longer than the turn timeout: a wait for the user never times out
	if !w.busy("web") {
		t.Fatal("a session waiting for the user's answer counts as idle")
	}
	w.Signal("web", "cse_a", "Stop", map[string]any{"background_tasks": []any{}})
	if !w.busy("web") {
		t.Fatal("idle at once after Stop, before the transcript fallback")
	}
	w.Advance(10 * time.Second)
	if w.busy("web") {
		t.Fatal("still busy past the idle bound after the turn ended")
	}
}

func TestATurnWithNoSignalForTheTurnTimeoutCountsAsEnded(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	w.sessionProc(700, "cse_a", coretest.Start)
	w.Signal("web", "cse_a", "PreToolUse", map[string]string{"tool_name": "Bash"})
	w.Advance(time.Minute + 50*time.Second)
	if !w.busy("web") {
		t.Fatal("a turn ended before the timeout")
	}
	w.Advance(15 * time.Second)
	if w.busy("web") {
		t.Fatal("a turn silent for the turn timeout still counts")
	}
}

func TestASessionWhoseProcessOrServiceEndedIsIdle(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	w.sessionProc(700, "cse_a", coretest.Start)
	w.Signal("web", "cse_a", "UserPromptSubmit", nil)
	w.proc.Remove(700)
	w.Advance(10 * time.Second)
	if w.busy("web") {
		t.Fatal("a session whose process is gone keeps its folder busy")
	}
	w.sessionProc(701, "cse_b", coretest.Start)
	w.Signal("web", "cse_b", "UserPromptSubmit", nil)
	w.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("web"), State: ipc.StateStopped})
	w.Settle()
	if w.busy("web") {
		t.Fatal("a session of a stopped service keeps its folder busy")
	}
}

func TestASessionProcessThatNeverSentASignalKeepsItsFolderBusy(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	w.sessionProc(700, "cse_quiet", coretest.Start)
	w.Advance(10 * time.Second)
	if w.busy("web") {
		t.Fatal("a young process without signals is counted already")
	}
	w.Advance(10 * time.Second)
	if !w.busy("web") {
		t.Fatal("a process with no signals past the age leaves its folder idle")
	}
	w.Signal("web", "cse_quiet", "SessionStart", nil)
	w.Advance(5 * time.Second)
	if w.busy("web") {
		t.Fatal("still busy after the session registered")
	}
}

func TestSpooledSignalsArePlacedDuplicatesDroppedAcrossARestartAndFilesDeleted(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	w.sessionProc(700, "cse_a", coretest.Start.Add(-time.Hour))
	at := coretest.Start.Add(-time.Minute)
	writeSpool(t, w.Layout, "s1", "UserPromptSubmit", at, "cse_a", map[string]string{"prompt": "hi"})
	writeSpool(t, w.Layout, "s0", "SessionStart", at.Add(-time.Second), "cse_a", nil)
	writeSpool(t, w.Layout, "old", "Stop", coretest.Start.Add(-25*time.Hour), "cse_a", nil)
	writeSpool(t, w.Layout, "other", "Stop", at, "cse_x", nil)
	os.WriteFile(filepath.Join(w.Layout.Spool(), "bad.json"), []byte("{"), 0o600)
	w.Restart() // the keeper's hello names web's running service
	es := w.list(false)
	if len(es) != 2 || es[0].Address != "box/web/1" || es[0].Activity != "working" || es[1].ID != "cse_x" {
		t.Fatalf("list %+v", es)
	}
	if f := spoolFiles(t, w.Layout); len(f) != 0 {
		t.Fatalf("spool files left: %v", f)
	}
	// The same signal spooled again (its first copy taken before the
	// restart) is dropped by the stored ids; the Stop ends the turn.
	w.Signal("web", "cse_a", "Stop", nil)
	w.Advance(10 * time.Second)
	writeSpool(t, w.Layout, "s1", "UserPromptSubmit", at, "cse_a", nil)
	w.Restart()
	w.Advance(10 * time.Second)
	if es := w.list(false); es[0].Activity != "idle" {
		t.Fatalf("a duplicate from the spool started a turn again: %+v", es)
	}
	// The older signal could not change the activity anyway: the spool read
	// says it was dropped as taken before, not placed.
	reads := w.Logs.Find("sessions", "sessions.spool", "", "")
	var last logx.Record
	for _, r := range reads {
		if r.Attr("repeated") != "" {
			last = r
		}
	}
	if last.Attr("repeated") != "1" || last.Attr("placed") != "0" {
		t.Fatalf("the spool read after the restart: %+v", last.Attrs)
	}
	if f := spoolFiles(t, w.Layout); len(f) != 0 {
		t.Fatalf("spool files left: %v", f)
	}
}

// The service above a spooled signal is known by the name of its start, which the
// signal's own time of it, read after the host's clock was set, does not tell.
func TestASpooledSignalIsPlacedWhateverTheClockWasSetTo(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	w.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("web"), State: ipc.StateRunning, PID: servicePID,
		Start: coretest.Start.Add(-28 * time.Hour), Run: "boot-b:100"})
	w.Settle()
	at := coretest.Start.Add(-time.Minute)
	writeSpool(t, w.Layout, "s1", "SessionStart", at, "cse_a", nil)
	path := filepath.Join(w.Layout.Spool(), "s1.json")
	b, _ := os.ReadFile(path)
	b = bytes.Replace(b, []byte(`"ppid":1,`), []byte(`"ppid":1,"run":"boot-b:100",`), 1)
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	w.Restart()
	if es := w.list(false); len(es) != 1 || es[0].ID != "cse_a" {
		t.Errorf("list %+v", es)
	}
}

func TestEveryFolderIsBusyAfterAStartUntilTheSpoolIsRead(t *testing.T) {
	t.Parallel()
	// The spool path is a file at the start, so its first read fails for
	// any user, root included; then it becomes a readable folder.
	w := newWorld(t, "2.1.350", func(lay layout.Layout) {
		if err := os.MkdirAll(filepath.Dir(lay.Spool()), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(lay.Spool(), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	})
	w.Advance(time.Minute / 2)
	if !w.busy("docs") || !w.busy("web") {
		t.Fatal("a folder is idle before the spool was read")
	}
	if err := os.Remove(w.Layout.Spool()); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(w.Layout.Spool(), 0o700); err != nil {
		t.Fatal(err)
	}
	w.Advance(time.Minute)
	if w.busy("docs") {
		t.Fatal("docs still busy after the spool was read")
	}
}

func TestASpoolThatCannotBeReadDoesNotKeepFoldersBusyAndTheTurnTimeoutStillApplies(t *testing.T) {
	t.Parallel()
	// The spool path is a file: it cannot be listed.
	w := newWorld(t, "2.1.350", func(lay layout.Layout) {
		os.MkdirAll(filepath.Dir(lay.Spool()), 0o700)
		if err := os.WriteFile(lay.Spool(), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	})
	w.sessionProc(700, "cse_a", coretest.Start)
	w.Advance(3 * time.Minute)
	if w.busy("docs") {
		t.Fatal("a folder with no session stays busy because the spool cannot be read")
	}
	w.Signal("web", "cse_a", "UserPromptSubmit", nil)
	if !w.busy("web") {
		t.Fatal("a turn does not make its folder busy")
	}
	w.Advance(3 * time.Minute)
	if w.busy("web") {
		t.Fatal("a turn silent past the timeout stays busy because the spool cannot be read")
	}
}

func TestAFolderWhoseHookProgramIsBrokenIsBusyWhileItHasASessionProcess(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	w.sessionProc(700, "cse_a", coretest.Start)
	w.Signal("web", "cse_a", "Stop", map[string]any{"background_tasks": []any{}})
	w.Advance(30 * time.Second)
	if w.busy("web") {
		t.Fatal("an idle session keeps its folder busy")
	}
	w.c.Publish(facts.SetPluginHealthy(ipc.Folder("web"), false))
	w.Settle()
	if !w.busy("web") {
		t.Fatal("with the hook program broken, a session that may be in a turn leaves the folder idle")
	}
	if w.busy("docs") {
		t.Fatal("a folder with no session process is busy")
	}
	w.c.Publish(facts.SetPluginHealthy(ipc.Folder("web"), true))
	w.Settle()
	if w.busy("web") {
		t.Fatal("still busy after the hook program works again")
	}
}

func TestASessionGetsItsTitleFromItsStartAndItsFirstPrompt(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.356", nil)
	w.Signal("web", "cse_a", "SessionStart", nil)
	if c, _ := w.c.Facts().Session("cse_a"); c.HookTitle != "web/1" || c.Address != "box/web/1" {
		t.Fatalf("session start %+v", c)
	}
	w.Signal("web", "cse_a", "UserPromptSubmit",
		map[string]string{"prompt": "Please  look at the failing build on the release branch today"})
	c, _ := w.c.Facts().Session("cse_a")
	if c.HookTitle != "web/1 Please look at the failing build on the" || c.Title != c.HookTitle {
		t.Fatalf("first prompt %+v", c)
	}
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "again"})
	if c, _ := w.c.Facts().Session("cse_a"); c.HookTitle != "" || c.Title != "web/1 Please look at the failing build on the" {
		t.Fatalf("second prompt %+v", c)
	}
}

func TestAFirstPromptThatIsNotTheUsersGivesNoTitleAndTheUsersFirstOneDoes(t *testing.T) {
	t.Parallel()
	for name, prompt := range map[string]string{
		"from a terminal":     "<cross-session-message from=\"uds:1\" from-name=\"x\" from-mode=\"default\">\nLook at the build\n</cross-session-message>",
		"over Remote Control": "<cross-session-message from-session=\"s1\">\nThe following was sent by another Claude session.\n\nLook at the build\n</cross-session-message>",
	} {
		w := newWorld(t, "2.1.356", nil)
		w.Signal("web", "cse_a", "SessionStart", nil)
		w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": prompt})
		if c, _ := w.c.Facts().Session("cse_a"); c.HookTitle != "" || c.Title != "web/1" {
			t.Fatalf("opened by another session's message, %s: %+v", name, c)
		}
		w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "What did it want"})
		if c, _ := w.c.Facts().Session("cse_a"); c.HookTitle != "web/1 What did it want" || c.Title != c.HookTitle {
			t.Fatalf("the user's first prompt, %s: %+v", name, c)
		}
	}
}

func TestASessionLooksUpItsIdentityAndListsTheActiveSessions(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.356", nil)
	w.Signal("web", "cse_a", "SessionStart", nil)
	w.Signal("web", "cse_b", "SessionStart", nil)
	w.Signal("web", "cse_b", "SessionEnd", map[string]string{"reason": "other"})
	who := w.whoami("cse_a")
	if plain(who.ID) != "cse_a" || who.Address == nil || *who.Address != "box/web/1" || who.Title == nil || *who.Title != "web/1" || who.Host != "box" || plain(who.Folder) != "web" {
		t.Errorf("whoami: %+v", who)
	}
	all := w.toolText("cse_a", sessions.ToolList)
	if !strings.Contains(all, "box/web/1") || strings.Contains(all, "box/web/2 ") {
		t.Fatalf("the list is not the active sessions:\n%s", all)
	}
	if r := w.Call(coretest.Terminal(), true, sessions.OpWhoami, nil); r.OK {
		t.Fatal("a terminal got an identity")
	}
}

func TestATurnThatReadOtherSessionsIsMarkedUntilTheUserSpeaks(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	w.Signal("web", "cse_a", "UserPromptSubmit", nil)
	w.Signal("web", "cse_a", "PreToolUse", map[string]string{"tool_name": "Read"})
	if w.c.Facts().ReadOthers("cse_a") {
		t.Fatal("an ordinary tool marks the turn")
	}
	w.Signal("web", "cse_a", "PreToolUse", map[string]string{"tool_name": "mcp__plugin_nestbox_nestbox__sessions_list"})
	if !w.c.Facts().ReadOthers("cse_a") {
		t.Fatal("reading other sessions' titles is not marked")
	}
	w.Signal("web", "cse_a", "UserPromptSubmit", nil)
	w.Signal("web", "cse_a", "PreToolUse", map[string]string{"tool_name": "mcp__claude-code-remote__get_event"})
	if !w.c.Facts().ReadOthers("cse_a") {
		t.Fatal("Remote Control's event read is not marked")
	}
	w.Signal("web", "cse_a", "UserPromptSubmit", nil)
	if w.c.Facts().ReadOthers("cse_a") {
		t.Fatal("the mark outlives the user's next message")
	}
}

func TestARemovedFoldersSessionsAreMarkedAndStillListed(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	w.Signal("docs", "cse_a", "UserPromptSubmit", nil)
	w.c.Notify(core.NotifyFolderRemoved, core.FolderRemoved{Short: "docs", Path: "/x/docs"})
	w.Settle()
	if _, ok := w.c.Facts().Session("cse_a"); ok {
		t.Fatal("a removed folder's session is still known as active")
	}
	es := w.list(true)
	if len(es) != 1 || es[0].State != "folder_removed" || es[0].Address != "box/docs/1" {
		t.Fatalf("list %+v", es)
	}
}

func TestTheStatusShowsEachFoldersSessionsWithTheSameAddressAndTitle(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.356", nil)
	w.Signal("web", "cse_a", "SessionStart", nil)
	f := w.c.Status().Folders["web"]["sessions"]
	b, _ := json.Marshal(f.Value)
	if !strings.Contains(string(b), `"address":"box/web/1"`) || !strings.Contains(string(b), `"title":"web/1"`) {
		t.Fatalf("status %s", b)
	}
	if lines := w.c.Impact("web", core.ImpactRemove); len(lines) != 1 || !strings.Contains(lines[0], "box/web/1") {
		t.Fatalf("impact %v", lines)
	}
}

// A removal names the sessions that end and says, in the same clause, that
// they stay in the Claude app to be archived there by hand: Claude Code has
// no command that archives a Remote Control session. A disabling only names
// them.
func TestARemovalSaysItsSessionsStayInTheClaudeApp(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.356", nil)
	w.Signal("web", "cse_a", "SessionStart", nil)
	if lines := w.c.Impact("web", core.ImpactRemove); len(lines) != 1 ||
		lines[0] != "1 session ends (box/web/1); it stays in the Claude app, where it can be archived by hand" {
		t.Fatalf("removal %q", lines)
	}
	w.Signal("web", "cse_b", "SessionStart", nil)
	if lines := w.c.Impact("web", core.ImpactRemove); len(lines) != 1 ||
		lines[0] != "2 sessions end (box/web/1, box/web/2); they stay in the Claude app, where they can be archived by hand" {
		t.Fatalf("removal %q", lines)
	}
	if lines := w.c.Impact("web", core.ImpactDisable); len(lines) != 1 || lines[0] != "2 sessions end (box/web/1, box/web/2)" {
		t.Fatalf("disabling %q", lines)
	}
}

func TestASessionOpenedByHandInAListedFolderIsListedWithoutAddressAndNeverBusy(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.356", nil)
	hand := handSignals(t, w)
	hand("SessionStart", map[string]string{"cwd": "/srv/web/sub", "session_id": "local-1"})
	hand("UserPromptSubmit", map[string]string{"cwd": "/srv/web/sub", "session_id": "local-1", "prompt": "hi"})
	hand("SessionStart", map[string]string{"cwd": "/elsewhere", "session_id": "local-2"})
	var got []entry
	for _, e := range w.list(true) {
		if e.ID == "local-1" || e.ID == "local-2" {
			got = append(got, e)
		}
	}
	if len(got) != 1 || got[0].ID != "local-1" || got[0].Address != "" || got[0].Folder != "web" ||
		got[0].State != "active" || got[0].Kind != "by_hand" {
		t.Fatalf("listed: %+v", got)
	}
	if w.busy("web") {
		t.Fatal("a session opened by hand made its folder busy")
	}
	hand("SessionEnd", map[string]string{"cwd": "/srv/web/sub", "session_id": "local-1", "reason": "logout"})
	for _, e := range w.list(true) {
		if e.ID == "local-1" && e.State != "ended" {
			t.Fatalf("after its end: %+v", e)
		}
	}
}

func TestTheIndexOfEveryFoldersSessionsMarksTheTurn(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	w.Signal("web", "cse_a", "UserPromptSubmit", nil)
	w.Signal("web", "cse_a", "PreToolUse", map[string]string{"tool_name": "mcp__plugin_nestbox_nestbox__sessions_list"})
	if !w.c.Facts().ReadOthers("cse_a") {
		t.Fatal("reading the index of other sessions' titles is not marked")
	}
}

func TestAPromptTheTranscriptMarksAsScheduledIsNotTheUserSpeaking(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.359", nil)
	tr := filepath.Join(t.TempDir(), "local.jsonl")
	write := func(lines ...string) {
		t.Helper()
		if err := os.WriteFile(tr, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	typed := `{"type":"user","promptSource":"sdk","message":{"role":"user","content":"look at the others"}}`
	write(typed)
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "look at the others", "transcript_path": tr})
	w.Signal("web", "cse_a", "PreToolUse", map[string]string{"tool_name": "mcp__claude-code-remote__get_event"})
	if !w.c.Facts().ReadOthers("cse_a") {
		t.Fatal("the read is not marked")
	}
	write(typed, `{"type":"user","isMeta":true,"promptSource":"system","message":{"role":"user","content":[{"type":"text","text":"Reply FIRED."}]}}`)
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "Reply FIRED.", "transcript_path": tr})
	if !w.c.Facts().ReadOthers("cse_a") {
		t.Fatal("a scheduled prompt counted as the user speaking")
	}
	write(typed, `{"type":"user","promptSource":"sdk","message":{"role":"user","content":"thanks"}}`)
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "thanks", "transcript_path": tr})
	if w.c.Facts().ReadOthers("cse_a") {
		t.Fatal("a typed prompt did not end the mark")
	}
}

func TestAPromptClaudeCodeWrapsIsNotTheUserSpeakingEvenBeforeTheTranscriptHoldsIt(t *testing.T) {
	t.Parallel()
	for _, prompt := range []string{
		"<agent-message from=\"a1\">\n[Subagent hand-back] done\n</agent-message>",
		"<task-notification>\n<task-id>b1</task-id>\n</task-notification>",
		"<cross-session-message from=\"x\">\nhello\n</cross-session-message>",
	} {
		w := newWorld(t, "2.1.359", nil)
		// The transcript is written after the hook ran: it holds the user's
		// prompt and not yet the newest one.
		tr := w.transcript("cse_a", userLine)
		w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "hello", "transcript_path": tr})
		w.Signal("web", "cse_a", "PreToolUse", map[string]string{"tool_name": "mcp__claude-code-remote__get_event"})
		w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": prompt, "transcript_path": tr})
		if !w.c.Facts().ReadOthers("cse_a") {
			t.Errorf("%.20q counted as the user speaking", prompt)
		}
		if id := w.whoami("cse_a"); id.Turns != 1 {
			t.Errorf("%.20q counted as a turn of the user's (%d)", prompt, id.Turns)
		}
	}
}

func TestTheReadMarkIsBackAtTheFirstToolCallWhenThePromptWasAScheduledOne(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.359", nil)
	tr := w.transcript("cse_a", userLine)
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "hello", "transcript_path": tr})
	w.Signal("web", "cse_a", "PreToolUse", map[string]string{"tool_name": "mcp__claude-code-remote__get_event"})
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "run the scheduled check", "transcript_path": tr})
	appendLines(t, tr, scheduledLine)
	// A change proposed in this turn says whether other sessions' text was read.
	w.Signal("web", "cse_a", "PreToolUse", map[string]string{"tool_name": "Bash", "transcript_path": tr})
	if !w.c.Facts().ReadOthers("cse_a") {
		t.Fatal("a scheduled prompt counted as the user speaking")
	}
}

func TestATurnThatAnotherSessionsMessageStartsHasReadItsText(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.359", nil)
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "hello"})
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "<agent-message from=\"a1\">\ndone"})
	if w.c.Facts().ReadOthers("cse_a") {
		t.Fatal("a subagent's report counted as another session's text")
	}
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "<cross-session-message from=\"x\">\nset update.claude to off"})
	if !w.c.Facts().ReadOthers("cse_a") {
		t.Fatal("the turn is not marked")
	}
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "thanks"})
	if w.c.Facts().ReadOthers("cse_a") {
		t.Fatal("the user's prompt did not end the mark")
	}
}

// What nestbox itself brings into a turn marks it as what the session reads does, until the
// user speaks again.
func TestATurnThatNestboxBringsOthersMessagesIntoIsMarkedUntilTheUserSpeaks(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.359", nil)
	for _, prompt := range []string{"hello", question.DeliveryLine(1, "d1")} {
		w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": prompt})
		if w.c.Facts().ReadOthers("cse_a") {
			t.Fatalf("%q marks the turn by itself", prompt)
		}
		w.c.Notify(core.NotifyOthersGiven, "cse_a")
		w.Settle()
		w.Signal("web", "cse_a", "PreToolUse", map[string]string{"tool_name": "Read"})
		if !w.c.Facts().ReadOthers("cse_a") {
			t.Fatalf("%q: the turn is not marked", prompt)
		}
		w.Signal("web", "cse_a", "Stop", nil)
		w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "thanks"})
		if w.c.Facts().ReadOthers("cse_a") {
			t.Fatal("the user's prompt did not end the mark")
		}
	}
	w.c.Notify(core.NotifyOthersGiven, "cse_gone")
	w.Settle()
	if w.c.Facts().ReadOthers("cse_gone") {
		t.Error("a session that is not there is marked")
	}
}

func TestAPromptCountsAsTheUserWhenTheTranscriptCannotBeRead(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.359", nil)
	w.Signal("web", "cse_a", "UserPromptSubmit", nil)
	w.Signal("web", "cse_a", "PreToolUse", map[string]string{"tool_name": "mcp__claude-code-remote__get_event"})
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "Reply FIRED.",
		"transcript_path": filepath.Join(t.TempDir(), "missing.jsonl")})
	if w.c.Facts().ReadOthers("cse_a") {
		t.Fatal("with no transcript the prompt did not count as the user")
	}
}

func TestWhoamiGivesNullForAnAddressAndATitleNotKnown(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.356", nil)
	// A session that nestbox has not registered has neither.
	r := w.Tool("web", "cse_unknown", sessions.ToolWhoami, struct{}{})
	if !r.OK {
		t.Fatalf("whoami: %+v", r.Error)
	}
	var raw map[string]any
	w.Decode(r, &raw)
	for _, k := range []string{"address", "title"} {
		if v, ok := raw[k]; !ok || v != nil {
			t.Errorf("%s of an unregistered session is %v, want null", k, v)
		}
	}
}

func TestTheStatusGivesAnEmptyListForAFolderWithNoSessions(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.356", nil)
	f, ok := w.c.Status().Folders["web"]["sessions"]
	if !ok {
		t.Fatal("no sessions field for a folder without sessions")
	}
	if b, _ := json.Marshal(f.Value); string(b) != "[]" {
		t.Fatalf("sessions %s", b)
	}
}

func TestASessionOpenedByHandInADisabledFolderIsRecordedToo(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.356", nil)
	w.c.Publish(facts.SetEnabled("docs", false))
	w.Settle()
	handSignals(t, w)("SessionStart", map[string]string{"cwd": "/srv/docs/sub", "session_id": "local-d"})
	for _, e := range w.list(true) {
		if e.ID == "local-d" && e.Folder == "docs" {
			return
		}
	}
	t.Fatalf("not listed: %+v", w.list(true))
}

func TestASessionOpenedByHandWhoseProcessDiedWithoutAnEndSignalIsEnded(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.356", nil)
	w.proc.Add(proc.Info{PID: 777, PPID: 1, Start: coretest.Start, Exe: "/usr/local/bin/claude", Args: []string{"claude"}})
	handSignals(t, w)("SessionStart", map[string]string{"cwd": "/srv/web/sub", "session_id": "local-p"})
	state := func() string {
		for _, e := range w.list(true) {
			if e.ID == "local-p" {
				return e.State
			}
		}
		return "missing"
	}
	w.Advance(2 * time.Minute)
	if s := state(); s != "active" {
		t.Fatalf("with its process alive: %s", s)
	}
	w.proc.Remove(777)
	w.Advance(2 * time.Minute)
	if s := state(); s != "ended" {
		t.Fatalf("after its process died: %s", s)
	}
}

func TestAHandSessionEndedByTheProcessCheckAfterARestartIsNotShownActiveAnywhere(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.356", nil)
	w.proc.Add(proc.Info{PID: 777, PPID: 1, Start: coretest.Start, Exe: "/usr/local/bin/claude", Args: []string{"claude"}})
	handSignals(t, w)("SessionStart", map[string]string{"cwd": "/srv/web/sub", "session_id": "local-p"})
	w.Restart()
	w.proc.Remove(777)
	w.Advance(2 * time.Minute)
	if s := w.stateOf("local-p"); s != "ended" {
		t.Fatalf("list after the process died: %s", s)
	}
	rep := w.query(sessions.ListArgs{AddressOrID: "local-p"})
	if len(rep.Sessions) != 1 || rep.Sessions[0].State != "ended" {
		t.Fatalf("lookup by id: %+v", rep.Sessions)
	}
	if b, _ := json.Marshal(w.c.Status().Folders["web"]["sessions"].Value); strings.Contains(string(b), "local-p") {
		t.Fatalf("the folder's status shows it: %s", b)
	}
	w.Restart()
	if s := w.stateOf("local-p"); s != "ended" {
		t.Fatalf("after another start the record says %s", s)
	}
}

func TestTheSessionsOfADisabledFolderEndWhenItsServiceStops(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	w.sessionProc(700, "cse_a", coretest.Start)
	w.Signal("web", "cse_a", "SessionStart", nil)
	if n := len(w.list(false)); n != 1 {
		t.Fatalf("%d active sessions before, want 1", n)
	}
	// A service that stops while its folder is enabled keeps the session
	// (it is resumed with the service).
	w.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("web"), State: ipc.StateStopped})
	w.Settle()
	if n := len(w.list(false)); n != 1 {
		t.Fatalf("%d active sessions after a stop, want 1", n)
	}
	w.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("web"), State: ipc.StateRunning, PID: 600, Start: coretest.Start})
	w.Settle()
	w.SetEnabled("web", false)
	w.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("web"), State: ipc.StateStopped})
	w.Settle()
	if n := len(w.list(false)); n != 0 {
		t.Fatalf("%d active sessions of a disabled folder whose service stopped, want 0", n)
	}
	var state string
	for _, e := range w.list(true) {
		if e.ID == "cse_a" {
			state = e.State
		}
	}
	if state != "ended" {
		t.Fatalf("the session is %q, want ended", state)
	}
}

// writeSpoolUnder writes a spool file of a session whose service, srv,
// is no longer running: as after a full stop, where the warden ended before
// the services and their sessions' last hooks were spooled.
func writeSpoolUnder(t *testing.T, lay layout.Layout, id, event string, at time.Time, session string, srv int, payload any) {
	t.Helper()
	pl, _ := json.Marshal(payload)
	b, _ := json.Marshal(map[string]any{"v": 1, "id": id, "event": event, "t": at, "pid": 900, "pv": 1,
		"payload": json.RawMessage(pl),
		"ancestors": []map[string]any{
			{"pid": 800, "ppid": 701},
			{"pid": 701, "ppid": srv, "backend_id": session},
			{"pid": srv, "ppid": 1, "start": coretest.Start.Add(-time.Hour)}}})
	if err := os.MkdirAll(lay.Spool(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lay.Spool(), id+".json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

// The end of a Claude Code that a hook of a session started, spooled at a full stop, is
// not that session's end.
func TestTheSpooledEndOfAClaudeCodeBelowASessionEndsNoSession(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	w.Signal("web", "cse_a", "SessionStart", map[string]string{"source": "startup"})
	at := w.c.Now().Add(time.Second).Format(time.RFC3339Nano)
	b := `{"v":1,"id":"e1","event":"SessionEnd","t":"` + at + `","payload":{"reason":"other"},"ancestors":[{"pid":702,"ppid":701,"claude":true},` +
		`{"pid":701,"ppid":499,"backend_id":"cse_a","claude":true},{"pid":499,"ppid":1,"claude":true}]}`
	if err := os.MkdirAll(w.Layout.Spool(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(w.Layout.Spool(), "e1.json"), []byte(b), 0o600); err != nil {
		t.Fatal(err)
	}
	w.Advance(time.Minute)
	if left := spoolFiles(t, w.Layout); len(left) != 0 {
		t.Errorf("spool %v", left)
	}
	if _, ok := w.c.Facts().Session("cse_a"); !ok {
		t.Error("the session was ended")
	}
}

// At a full stop the keeper ends the warden before the services, so each
// session's SessionEnd is spooled under a service that is gone at the
// next start. It is placed on the session nestbox knows by its id, which
// is then ended; a SessionEnd older than the session's newest signal
// (its service took it up again first) changes nothing; one of a session
// nestbox never knew is dropped and registers nothing.
func TestASessionEndSpooledUnderAServiceGoneAtTheNextStartEndsTheSessionItNames(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	for _, id := range []string{"cse_a", "cse_b"} {
		w.Signal("web", id, "SessionStart", map[string]string{"source": "startup"})
	}
	w.Advance(time.Minute)
	stop := w.Clock.Now()
	writeSpoolUnder(t, w.Layout, "end-a", "SessionEnd", stop, "cse_a", 950, map[string]string{"reason": "other"})
	writeSpoolUnder(t, w.Layout, "end-x", "SessionEnd", stop, "cse_x", 950, map[string]string{"reason": "other"})
	// cse_b was taken up again by the next service before the spool was read.
	w.Advance(time.Second)
	w.Signal("web", "cse_b", "SessionStart", map[string]string{"source": "startup"})
	writeSpoolUnder(t, w.Layout, "end-b", "SessionEnd", stop, "cse_b", 950, map[string]string{"reason": "other"})
	w.Restart()
	got := map[string]string{}
	for _, e := range w.list(true) {
		got[e.ID] = e.State
	}
	if got["cse_a"] != "ended" || got["cse_b"] != "active" || got["cse_x"] != "" {
		t.Fatalf("after the start: %v", got)
	}
	if f := spoolFiles(t, w.Layout); len(f) != 0 {
		t.Fatalf("spool files left: %v", f)
	}
}

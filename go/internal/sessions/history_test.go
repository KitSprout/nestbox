package sessions_test

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"nestbox/internal/clitest"
	"nestbox/internal/core"
	"nestbox/internal/coretest"
	"nestbox/internal/ipc"
	"nestbox/internal/sessions"
	"nestbox/internal/store"
)

// historySettings writes the host settings the world starts with and more
// lines, and has the warden read them.
func (w *world) historySettings(lines ...string) {
	w.t.Helper()
	text := "schema = 2\nsessions.turn_timeout = \"2m\"\n" + strings.Join(lines, "\n") + "\n"
	if err := os.WriteFile(w.Layout.HostSettings(), []byte(text), 0o600); err != nil {
		w.t.Fatal(err)
	}
	if _, err := w.c.SettingsFiles().Reload(); err != nil {
		w.t.Fatal(err)
	}
	w.c.Notify(core.NotifySettings, nil)
	w.Settle()
}

// history asks the sessions history as a terminal command does.
func (w *world) history(a sessions.HistoryArgs) sessions.HistoryReply {
	w.t.Helper()
	r := w.Call(coretest.Terminal(), true, sessions.OpHistory, a)
	if !r.OK {
		w.t.Fatalf("history %+v: %+v", a, r.Error)
	}
	var rep sessions.HistoryReply
	w.Decode(r, &rep)
	return rep
}

// rowsOf writes each record as id:state:turns, newest first.
func rowsOf(rs []sessions.HistoryRecord) string {
	var out []string
	for _, r := range rs {
		out = append(out, fmt.Sprintf("%s:%s:%d", r.ID, r.State, r.Turns))
	}
	return strings.Join(out, ",")
}

func TestTheHistoryWritesARowOnlyWhenASessionsFiguresChanged(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.336", nil)
	w.Signal("web", "cse_a", "SessionStart", nil)
	w.Advance(10 * time.Minute)
	rep := w.history(sessions.HistoryArgs{})
	if rowsOf(rep.Records) != "cse_a:active:0" || !rep.Recording.On || rep.Recording.Interval != "10m" ||
		rep.Recording.Retention != "2160h" || rep.Schema != 1 || rep.Host != "box" {
		t.Fatalf("first look: %+v", rep)
	}
	r := rep.Records[0]
	if r.Address == nil || *r.Address != "box/web/1" || r.Folder != "web" || r.Activity != "idle" || r.Context != nil {
		t.Fatalf("row %+v", r)
	}
	w.Advance(20 * time.Minute)
	if got := rowsOf(w.history(sessions.HistoryArgs{}).Records); got != "cse_a:active:0" {
		t.Fatalf("rows without a change: %s", got)
	}
	// A turn: the count changes, so the next look writes a row.
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "hello"})
	w.Advance(10 * time.Minute)
	if got := rowsOf(w.history(sessions.HistoryArgs{}).Records); got != "cse_a:active:1,cse_a:active:0" {
		t.Fatalf("rows after a turn: %s", got)
	}
	// A warden restart reads the last row back: nothing changed, no row.
	w.Restart()
	w.serviceUp()
	w.Advance(25 * time.Minute)
	if got := rowsOf(w.history(sessions.HistoryArgs{}).Records); got != "cse_a:active:1,cse_a:active:0" {
		t.Fatalf("rows after a restart: %s", got)
	}
}

func TestASessionThatLeavesActiveGetsOneLastRowWithItsState(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.336", nil)
	w.Signal("web", "cse_a", "SessionStart", nil)
	w.Signal("docs", "cse_d", "SessionStart", nil)
	w.Advance(10 * time.Minute)
	w.Signal("web", "cse_a", "SessionEnd", map[string]string{"reason": "other"})
	w.c.Notify(core.NotifyFolderRemoved, core.FolderRemoved{Short: "docs", Path: "/x/docs"})
	// A session that starts and ends between two looks gets its one row.
	w.Signal("web", "cse_s", "SessionStart", nil)
	w.Signal("web", "cse_s", "SessionEnd", map[string]string{"reason": "other"})
	w.Advance(10 * time.Minute)
	want := "cse_d:folder_removed:0,cse_a:ended:0,cse_s:ended:0,cse_d:active:0,cse_a:active:0"
	if got := rowsOf(w.history(sessions.HistoryArgs{}).Records); got != want {
		t.Fatalf("rows %s, want %s", got, want)
	}
	w.Advance(30 * time.Minute)
	if got := rowsOf(w.history(sessions.HistoryArgs{}).Records); got != want {
		t.Fatalf("rows after the last row %s, want %s", got, want)
	}
	if r := w.history(sessions.HistoryArgs{AddressOrID: "cse_a"}).Records[0]; r.Activity != "" || r.Context != nil {
		t.Fatalf("the last row %+v", r)
	}
}

// A session that left the live ones and whose record is gone has no state to
// write: it gets no last row, and nothing is asked of it at the looks after.
func TestASessionWhoseRecordIsGoneGetsNoLastRow(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.336", nil)
	w.Signal("web", "cse_a", "SessionStart", nil)
	w.Signal("docs", "cse_d", "SessionStart", nil)
	w.Advance(10 * time.Minute)
	w.Signal("web", "cse_a", "SessionEnd", map[string]string{"reason": "other"})
	if err := w.c.Tx(func(tx *store.Tx) error {
		_, err := tx.Exec(`DELETE FROM sessions WHERE id = ?`, "cse_a")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	w.Advance(10 * time.Minute)
	want := "cse_d:active:0,cse_a:active:0"
	if got := rowsOf(w.history(sessions.HistoryArgs{}).Records); got != want {
		t.Fatalf("rows %s, want %s", got, want)
	}
	w.Advance(30 * time.Minute)
	if got := rowsOf(w.history(sessions.HistoryArgs{}).Records); got != want {
		t.Fatalf("rows after more looks %s, want %s", got, want)
	}
}

func TestWithTheHistoryOffNoRowIsWrittenAndTheReplySaysSo(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.336", nil)
	w.historySettings(`sessions.history = false`)
	w.Signal("web", "cse_a", "SessionStart", nil)
	w.Advance(30 * time.Minute)
	if rep := w.history(sessions.HistoryArgs{}); len(rep.Records) != 0 || rep.Recording.On {
		t.Fatalf("history off: %+v", rep)
	}
	text, err := w.historyTool(sessions.HistoryArgs{})
	if err != nil || text != "Recording is off.\nNo sessions history matches.\n" {
		t.Fatalf("tool text (%v): %q", err, text)
	}
	// On again with a shorter interval: the next look comes after it.
	w.historySettings(`sessions.history_interval = "1m"`)
	w.Advance(time.Minute)
	if rep := w.history(sessions.HistoryArgs{}); rowsOf(rep.Records) != "cse_a:active:0" || rep.Recording.Interval != "1m" {
		t.Fatalf("history on: %+v", rep)
	}
}

func TestTheSweepDeletesHistoryRowsOlderThanTheRetention(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.336", nil)
	w.Signal("web", "cse_a", "SessionStart", nil)
	w.Advance(10 * time.Minute)
	first := w.Clock.Now()
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "hello"})
	w.Advance(10 * time.Minute)
	w.historySettings(`sessions.history_retention = "48h"`)
	w.c.Notify(core.NotifySweep, core.Sweep{At: first.Add(48*time.Hour + 5*time.Minute)})
	w.Settle()
	if got := rowsOf(w.history(sessions.HistoryArgs{}).Records); got != "cse_a:active:1" {
		t.Fatalf("after the sweep: %s", got)
	}
	w.historySettings(`sessions.history_retention = "off"`)
	w.c.Notify(core.NotifySweep, core.Sweep{At: first.Add(10000 * time.Hour)})
	w.Settle()
	if got := rowsOf(w.history(sessions.HistoryArgs{}).Records); got != "cse_a:active:1" {
		t.Fatalf("with the retention off: %s", got)
	}
}

// historyWorld has two sessions of web and one of docs with rows over
// three looks: cse_a with a turn at the second, cse_b ended at the third.
func historyWorld(t *testing.T) *world {
	t.Helper()
	w := newWorld(t, "2.1.336", nil)
	w.Signal("web", "cse_a", "SessionStart", nil)
	w.Signal("web", "cse_b", "SessionStart", nil)
	w.Signal("docs", "cse_d", "SessionStart", nil)
	w.Advance(10 * time.Minute)
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "hello"})
	w.Advance(10 * time.Minute)
	w.Signal("web", "cse_b", "SessionEnd", map[string]string{"reason": "other"})
	w.Advance(10 * time.Minute)
	return w
}

func TestTheHistoryFiltersBySessionFolderTimeAndLimit(t *testing.T) {
	t.Parallel()
	w := historyWorld(t)
	all := w.history(sessions.HistoryArgs{})
	if got := rowsOf(all.Records); got != "cse_b:ended:0,cse_a:active:1,cse_d:active:0,cse_a:active:0,cse_b:active:0" ||
		all.Total != 5 || all.Truncated {
		t.Fatalf("all rows: %s (%d)", got, all.Total)
	}
	for key, want := range map[string]string{"cse_a": "cse_a:active:1,cse_a:active:0",
		"box/web/2": "cse_b:ended:0,cse_b:active:0"} {
		if got := rowsOf(w.history(sessions.HistoryArgs{AddressOrID: key}).Records); got != want {
			t.Errorf("%s: %s, want %s", key, got, want)
		}
	}
	if got := rowsOf(w.history(sessions.HistoryArgs{Folder: "docs"}).Records); got != "cse_d:active:0" {
		t.Errorf("folder docs: %s", got)
	}
	if got := rowsOf(w.history(sessions.HistoryArgs{Since: "15m"}).Records); got != "cse_b:ended:0,cse_a:active:1" {
		t.Errorf("since 15m: %s", got)
	}
	if got := rowsOf(w.history(sessions.HistoryArgs{Until: "15m"}).Records); got != "cse_d:active:0,cse_a:active:0,cse_b:active:0" {
		t.Errorf("until 15m: %s", got)
	}
	cut := w.history(sessions.HistoryArgs{Limit: 2})
	if rowsOf(cut.Records) != "cse_b:ended:0,cse_a:active:1" || !cut.Truncated || cut.Total != 5 {
		t.Errorf("limit 2: %+v", cut)
	}
	r := w.Call(coretest.Terminal(), true, sessions.OpHistory, sessions.HistoryArgs{Since: "yesterday"})
	if r.OK || r.Error.Code != "bad_arguments" {
		t.Errorf("a bad time: %+v", r)
	}
	// A tool call is cut at the default and takes a limit from 1 to 500.
	text, err := w.historyTool(sessions.HistoryArgs{Limit: 1, Folder: "web"})
	if err != nil || !strings.HasPrefix(text, "Recording is on (every 10m, kept 2160h).\nREAD AT") ||
		!strings.Contains(text, "box/web/2") || !strings.HasSuffix(text, "... 3 more (raise limit, up to 500)\n") {
		t.Errorf("tool (%v):\n%s", err, text)
	}
	if _, err := w.historyTool(sessions.HistoryArgs{Limit: 501}); err == nil {
		t.Error("a tool's limit of 501 was taken")
	}
}

func (w *world) historyTool(a sessions.HistoryArgs) (string, error) {
	w.t.Helper()
	r := w.Tool("web", "cse_a", sessions.ToolHistory, a)
	if !r.OK {
		return "", fmt.Errorf("%s", r.Error.Message)
	}
	var s string
	w.Decode(r, &s)
	return s, nil
}

// The history's tool carries other sessions' titles: calling it marks the
// session as one that read other sessions, as the list tools do.
func TestCallingTheHistoryToolCountsAsReadingOtherSessions(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.336", nil)
	w.Signal("web", "cse_a", "SessionStart", nil)
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "hello"})
	if w.c.Facts().ReadOthers("cse_a") {
		t.Fatal("read others before any tool")
	}
	w.Signal("web", "cse_a", "PreToolUse", map[string]string{"tool_name": "mcp__plugin_nestbox_nestbox__sessions_history"})
	if !w.c.Facts().ReadOthers("cse_a") {
		t.Fatal("the history tool did not count as reading other sessions")
	}
}

// The history prints what its expected files hold at 80, 100 and 120
// columns: two sessions on the host studio with their rows over an hour,
// one with a context, its cache and its model, the title cut first where
// the window is narrow.
func TestTheSessionsHistoryPrintsItsExpectedTextAtThreeWidths(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 12, 16, 12, 30, 0, 0, time.UTC)
	v := &versions{v: map[string]string{core.EntryFolder: "2.1.345", "journal": "2.1.345"}}
	mods := []core.Module{v, sessions.New(sessions.WithProc(coretest.NewFakeProc()))}
	h := coretest.New(t, coretest.Options{Host: "studio", Folders: []string{"journal"}, Start: start}, mods...)
	for i, f := range []string{core.EntryFolder, "journal"} {
		h.Keeper.Report(ipc.ServiceProc{Folder: f, State: ipc.StateRunning, PID: 500 + i, Start: start.Add(-time.Hour)})
	}
	h.Settle()
	w := &world{Harness: h, t: t, c: v.c}
	h.Signal("journal", "cse_l", "SessionStart", nil)
	h.Signal(core.EntryFolder, "cse_e", "SessionStart", nil)
	h.Advance(10 * time.Minute)
	at := h.Clock.Now()
	tr := w.transcript("cse_e", userLine, cacheReply(at, 102000, 0, ""))
	h.Signal(core.EntryFolder, "cse_e", "UserPromptSubmit",
		map[string]string{"prompt": "review the release notes for the winter build", "transcript_path": tr})
	h.Signal(core.EntryFolder, "cse_e", "Stop", map[string]any{"background_tasks": []any{}})
	h.Advance(10 * time.Minute)
	// journal's model has no known window: its context is the tokens only.
	tr = w.transcript("cse_l", userLine, replyLine("claude-test-model", h.Clock.Now(), 1, 2000, 43000, ""))
	h.Signal("journal", "cse_l", "UserPromptSubmit", map[string]string{"prompt": "hello", "transcript_path": tr})
	h.Signal("journal", "cse_l", "Stop", map[string]any{"background_tasks": []any{}})
	h.Advance(10 * time.Minute)
	h.Signal("journal", "cse_l", "SessionEnd", map[string]string{"reason": "other"})
	h.Advance(10 * time.Minute)
	for _, width := range []int{80, 100, 120} {
		got := clitest.AtWidth(t, core.Decls(mods...), terminal{h}, width, "", "sessions", "history")
		clitest.Expected(t, fmt.Sprintf("sessions-history-%d.txt", width), got, nil)
	}
	// The tool's text carries the model too, after the state.
	r := h.Tool(core.EntryFolder, "cse_e", sessions.ToolHistory, sessions.HistoryArgs{Folder: core.EntryFolder})
	var text string
	if r.OK {
		h.Decode(r, &text)
	}
	if !strings.Contains(text, "STATE  MODEL  CONTEXT") || !strings.Contains(text, "  idle  claude-haiku-5-5  102k (25.5%)  50m  ") {
		t.Errorf("the tool's text (%+v):\n%s", r.Error, text)
	}
}

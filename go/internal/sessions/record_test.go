package sessions_test

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/clitest"
	"nestbox/internal/core"
	"nestbox/internal/coretest"
	"nestbox/internal/layout"
	"nestbox/internal/sessions"
	"nestbox/internal/sessions/history"
	"nestbox/internal/store"
)

// replyLine is one model reply of a Claude Code transcript.
func replyLine(model string, at time.Time, input, created, read int64, extra string) string {
	return fmt.Sprintf(`{"type":"assistant"%s,"timestamp":%q,"message":{"model":%q,"usage":{"input_tokens":%d,`+
		`"cache_creation_input_tokens":%d,"cache_read_input_tokens":%d,"output_tokens":5}}}`,
		extra, at.UTC().Format(time.RFC3339), model, input, created, read)
}

const (
	userLine      = `{"type":"user","message":{"role":"user","content":"hello"}}`
	scheduledLine = `{"type":"user","isMeta":true,"message":{"role":"user","content":"run the scheduled check"}}`
)

// transcript writes a Claude Code transcript and returns its path.
func (w *world) transcript(name string, lines ...string) string {
	w.t.Helper()
	p := filepath.Join(w.t.TempDir(), name+".jsonl")
	if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		w.t.Fatal(err)
	}
	return p
}

// identity is a session's answer about itself, with what its record holds besides.
type identity struct {
	sessions.Identity
	Context     *history.ContextUse `json:"-"` // as the list has it, which the answer agrees with
	Turns       int                 `json:"-"`
	FirstTurnAt *time.Time          `json:"-"`
}

func (w *world) whoami(session string) identity {
	w.t.Helper()
	r := w.Tool("web", session, sessions.ToolWhoami, struct{}{})
	if !r.OK {
		w.t.Fatalf("whoami: %+v", r.Error)
	}
	var id identity
	w.Decode(r, &id)
	err := w.c.Tx(func(tx *store.Tx) error {
		var track string
		err := tx.QueryRow(`SELECT track FROM sessions WHERE id = ?`, session).Scan(&track)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		var kept struct {
			Turns       int
			FirstTurnAt time.Time
		}
		if err := json.Unmarshal([]byte(track), &kept); err != nil {
			return err
		}
		if id.Turns = kept.Turns; !kept.FirstTurnAt.IsZero() {
			id.FirstTurnAt = &kept.FirstTurnAt
		}
		return nil
	})
	if err != nil {
		w.t.Fatal(err)
	}
	for _, e := range w.list(true) {
		if c := id.Identity.Context; e.ID == session && c != nil {
			if id.Context = e.Context; e.Context == nil || c.UsedTokens != e.Context.UsedTokens || plain(c.WindowTokens) != plain(e.Context.WindowTokens) || plain(c.Percent) != plain(e.Context.Percent) {
				w.t.Fatalf("whoami says %+v, the list %+v", c, e.Context)
			}
		}
	}
	return id
}

// A command that a session runs gets the same answer as the session's tool.
func TestACommandRunByASessionLearnsWhichSessionItIs(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	w.Signal("web", "cse_a", "SessionStart", map[string]string{"transcript_path": w.transcript("cse_a", userLine)})
	command := coretest.Other()
	command.RunFolder, command.RunSession = "web", "cse_a"
	var got sessions.Identity
	w.Decode(w.Call(command, false, sessions.OpWhoami, nil), &got)
	if want := w.whoami("cse_a"); plain(got.ID) != "cse_a" || plain(got.Folder) != "web" || got.Address == nil || *got.Address != *want.Address {
		t.Errorf("%+v, want %+v", got, want)
	}
	for _, c := range []core.Caller{coretest.Terminal(), coretest.Other()} {
		if r := w.Call(c, true, sessions.OpWhoami, nil); r.OK || r.Error.Code != api.CodeNotAllowed {
			t.Errorf("%s outside a session: %+v", c.Class, r)
		}
	}
}

func (w *world) entry(id string) entry {
	w.t.Helper()
	for _, e := range w.list(true) {
		if e.ID == id {
			return e
		}
	}
	w.t.Fatalf("no session %s listed", id)
	return entry{}
}

func TestASessionRecordKeepsItsStartItsFirstTurnAndItsTurnCountWithoutScheduledPrompts(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	tr := w.transcript("cse_a", userLine)
	w.Signal("web", "cse_a", "SessionStart", map[string]string{"transcript_path": tr})
	started := w.Clock.Now()
	w.Advance(time.Minute)
	first := w.Clock.Now()
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "hello", "transcript_path": tr})
	w.Signal("web", "cse_a", "Stop", map[string]any{"background_tasks": []any{}})
	w.Advance(time.Minute)
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "and again", "transcript_path": tr})
	w.Advance(time.Minute)
	// A scheduled prompt reaches the hook as a typed one; only its transcript record says otherwise.
	tr = w.transcript("cse_a", userLine, scheduledLine)
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "run the scheduled check", "transcript_path": tr})
	id := w.whoami("cse_a")
	if id.Turns != 2 {
		t.Errorf("turns = %d, want 2 (a scheduled prompt is no turn)", id.Turns)
	}
	if !id.StartedAt.Equal(started) {
		t.Errorf("started_at = %v, want %v", id.StartedAt, started)
	}
	if id.FirstTurnAt == nil || !id.FirstTurnAt.Equal(first) {
		t.Errorf("first_turn_at = %v, want %v", id.FirstTurnAt, first)
	}
	if e := w.entry("cse_a"); e.Turns != 2 || !e.StartedAt.Equal(started) {
		t.Errorf("the list shows %d turns from %v", e.Turns, e.StartedAt)
	}
}

func TestAScheduledPromptTheTranscriptShowsLateIsTakenBackAtTheTurnsEnd(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	tr := w.transcript("cse_a", userLine)
	stop := map[string]any{"background_tasks": []any{}, "transcript_path": tr}
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "hello", "transcript_path": tr})
	w.Signal("web", "cse_a", "Stop", stop)
	first := w.whoami("cse_a").FirstTurnAt
	w.Advance(time.Minute)
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "run the scheduled check", "transcript_path": tr})
	// Claude Code writes the prompt's record after the hook ran.
	appendLines(t, tr, scheduledLine)
	w.Signal("web", "cse_a", "Stop", stop)
	if id := w.whoami("cse_a"); id.Turns != 1 || id.FirstTurnAt == nil || !id.FirstTurnAt.Equal(*first) {
		t.Fatalf("%d turns, the first at %v", id.Turns, id.FirstTurnAt)
	}
	// One of the user's stays counted, and the first one's time with it.
	w.Advance(time.Minute)
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "and again", "transcript_path": tr})
	appendLines(t, tr, `{"type":"user","promptSource":"sdk","message":{"role":"user","content":"and again"}}`)
	w.Signal("web", "cse_a", "Stop", stop)
	if id := w.whoami("cse_a"); id.Turns != 2 {
		t.Fatalf("%d turns after a prompt of the user's", id.Turns)
	}
}

func TestAPromptIsJudgedByItsRecordHoweverMuchTheTurnWritesAfterIt(t *testing.T) {
	t.Parallel()
	for name, record := range map[string]string{
		"a scheduled prompt": scheduledLine,
		// A line a local program writes to the session: the hook gets the bare
		// text, the transcript holds it between words of Claude Code's own.
		"a local program's line": `{"type":"user","isMeta":true,"promptSource":"system","origin":{"kind":"peer"},"message":{"role":"user",` +
			`"content":"Another Claude session sent a message:\nrun the scheduled check\n\nThis came from another Claude session."}}`,
	} {
		w := newWorld(t, "2.1.350", nil)
		tr := w.transcript("cse_a", userLine, `{"type":"assistant"}`)
		w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "run the scheduled check", "transcript_path": tr})
		appendLines(t, tr, record, `{"type":"assistant","text":"`+strings.Repeat("x", 3<<20)+`"}`)
		w.Signal("web", "cse_a", "Stop", map[string]any{"background_tasks": []any{}, "transcript_path": tr})
		if id := w.whoami("cse_a"); id.Turns != 0 || id.FirstTurnAt != nil {
			t.Errorf("%s: %d turns, the first at %v", name, id.Turns, id.FirstTurnAt)
		}
	}
}

func TestAPromptOfTheUsersInTheWordsOfAnEarlierScheduledOneCounts(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	tr := w.transcript("cse_a", scheduledLine, `{"type":"assistant"}`)
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "run the scheduled check", "transcript_path": tr})
	appendLines(t, tr, `{"type":"user","promptSource":"sdk","message":{"role":"user","content":"run the scheduled check"}}`)
	w.Signal("web", "cse_a", "Stop", map[string]any{"background_tasks": []any{}, "transcript_path": tr})
	if id := w.whoami("cse_a"); id.Turns != 1 {
		t.Fatalf("%d turns", id.Turns)
	}
}

func TestAPromptTypedIntoAScheduledTurnIsTheOneThatCounts(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	tr := w.transcript("cse_a", `{"type":"system"}`)
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "run the scheduled check", "transcript_path": tr})
	w.Advance(time.Minute)
	typed := w.Clock.Now()
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "wait", "transcript_path": tr})
	appendLines(t, tr, scheduledLine)
	w.Signal("web", "cse_a", "Stop", map[string]any{"background_tasks": []any{}, "transcript_path": tr})
	if id := w.whoami("cse_a"); id.Turns != 1 || id.FirstTurnAt == nil || !id.FirstTurnAt.Equal(typed) {
		t.Fatalf("%d turns, the first at %v, want the typed one's %v", id.Turns, id.FirstTurnAt, typed)
	}
}

func TestAScheduledFirstPromptTakenBackLeavesNoFirstTurn(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	tr := w.transcript("cse_a", `{"type":"system"}`)
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "run the scheduled check", "transcript_path": tr})
	appendLines(t, tr, scheduledLine)
	w.Signal("web", "cse_a", "Stop", map[string]any{"background_tasks": []any{}, "transcript_path": tr})
	if id := w.whoami("cse_a"); id.Turns != 0 || id.FirstTurnAt != nil {
		t.Fatalf("%d turns, the first at %v", id.Turns, id.FirstTurnAt)
	}
}

func TestASessionWithNoTurnYetHasNoFirstTurnTime(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	w.Signal("web", "cse_a", "SessionStart", nil)
	if id := w.whoami("cse_a"); id.Turns != 0 || id.FirstTurnAt != nil {
		t.Fatalf("turns %d, first turn %v", id.Turns, id.FirstTurnAt)
	}
}

func TestTheEndTimeIsSetWhenASessionLeavesActiveAndClearedWhenItResumes(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	w.sessionProc(700, "cse_a", coretest.Start)
	w.Signal("web", "cse_a", "SessionStart", nil)
	started := w.entry("cse_a").StartedAt
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "one"})
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "two"})
	if e := w.entry("cse_a"); e.EndedAt != nil {
		t.Fatalf("an active session has an end time %v", e.EndedAt)
	}
	w.Advance(5 * time.Second)
	w.appendLog(filepath.Join(w.Layout.ServiceLogs("folder", "web"), "debug-cse_a.log"),
		"[DEBUG] [print.ts] end_session received, reason=archived")
	w.proc.Remove(700)
	w.Advance(5 * time.Second)
	archivedAt := w.Clock.Now()
	e := w.entry("cse_a")
	if e.State != "archived" || e.EndedAt == nil || e.EndedAt.Before(archivedAt.Add(-10*time.Second)) || e.EndedAt.After(archivedAt) {
		t.Fatalf("archived entry: state %q end %v (now %v)", e.State, e.EndedAt, archivedAt)
	}
	w.Advance(time.Hour)
	w.Signal("web", "cse_a", "SessionStart", map[string]string{"source": "resume"})
	e = w.entry("cse_a")
	if e.State != "active" || e.EndedAt != nil {
		t.Fatalf("resumed entry: state %q end %v", e.State, e.EndedAt)
	}
	if e.Turns != 2 || !e.StartedAt.Equal(started) {
		t.Fatalf("resume changed the record: %d turns, start %v (was %v)", e.Turns, e.StartedAt, started)
	}
	w.Advance(time.Minute)
	w.Signal("web", "cse_a", "SessionEnd", map[string]string{"reason": "logout"})
	if e = w.entry("cse_a"); e.State != "ended" || e.EndedAt == nil || !e.EndedAt.Equal(w.Clock.Now()) {
		t.Fatalf("ended entry: state %q end %v, want the time of the SessionEnd %v", e.State, e.EndedAt, w.Clock.Now())
	}
}

func TestARemovedFoldersSessionsGetAnEndTimeAndAnEndedOneKeepsItsOwn(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	w.Signal("docs", "cse_x", "SessionStart", nil)
	w.Signal("docs", "cse_y", "SessionStart", nil)
	w.Signal("docs", "cse_y", "SessionEnd", map[string]string{"reason": "logout"})
	endedAt := w.Clock.Now()
	w.Advance(time.Hour)
	w.c.Notify(core.NotifyFolderRemoved, core.FolderRemoved{Short: "docs", Path: "/x/docs"})
	w.Settle()
	x, y := w.entry("cse_x"), w.entry("cse_y")
	if x.State != "folder_removed" || x.EndedAt == nil || !x.EndedAt.Equal(w.Clock.Now()) {
		t.Errorf("an active session of a removed folder: state %q end %v", x.State, x.EndedAt)
	}
	if y.EndedAt == nil || !y.EndedAt.Equal(endedAt) {
		t.Errorf("an ended session's end time moved to %v, want %v", y.EndedAt, endedAt)
	}
}

func TestTheLatestContextIsReadWhenATurnEndsAndKeptAsItWasRead(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	w.sessionProc(700, "cse_a", coretest.Start)
	at := w.Clock.Now().Add(-time.Minute)
	tr := w.transcript("cse_a", userLine,
		replyLine("claude-opus-4-8", at.Add(-time.Hour), 1, 2, 3, ""),
		replyLine("claude-sonnet-4-6", at, 10, 2000, 30000, ""),
		replyLine("claude-haiku-4-5", at.Add(time.Second), 7, 7, 7, `,"isSidechain":true`))
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "hello", "transcript_path": tr})
	if e := w.entry("cse_a"); e.Context != nil || e.Model != "" {
		t.Fatalf("a context before any turn ended: %+v %q", e.Context, e.Model)
	}
	w.writeCopy("cse_a", recStart, recUser, recResult)
	w.Signal("web", "cse_a", "Stop", map[string]any{"background_tasks": []any{}})
	w.Advance(time.Second)
	e := w.entry("cse_a")
	if e.Context == nil || e.Context.UsedTokens != 32010 || !e.Context.ResponseAt.Equal(at) {
		t.Fatalf("stored context %+v, want 32010 tokens at %v (the sidechain reply does not count)", e.Context, at)
	}
	if e.Model != "claude-sonnet-4-6" {
		t.Fatalf("model %q, want the main-thread reply's", e.Model)
	}
	// The figure is stored raw: no window is resolved against it in the record.
	var raw map[string]any
	b, _ := json.Marshal(e)
	_ = json.Unmarshal(b, &raw)
	if _, has := raw["model"]; !has {
		t.Errorf("entry JSON lacks model: %s", b)
	}
}

func TestTheListHasATurnsContextAtItsStopBeforeTheCopyShowsItsEnd(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	w.sessionProc(700, "cse_a", coretest.Start)
	at := w.Clock.Now().Add(-time.Second)
	tr := w.transcript("cse_a", userLine, replyLine("claude-haiku-4-5", at, 10, 20, 30, ""))
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "hello", "transcript_path": tr})
	// The copy still shows the turn under way: its end record comes later.
	w.writeCopy("cse_a", recStart, recUser)
	w.Signal("web", "cse_a", "Stop", map[string]any{"background_tasks": []any{}})
	e := w.entry("cse_a")
	if e.Context == nil || e.Context.UsedTokens != 60 || e.Model != "claude-haiku-4-5" {
		t.Fatalf("right after the Stop the list has context %+v model %q, want 60 tokens of claude-haiku-4-5", e.Context, e.Model)
	}
}

func TestACompletedTurnsContextIsNotReadAgainOnEveryScan(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	w.sessionProc(700, "cse_a", coretest.Start)
	at := w.Clock.Now().Add(-time.Minute)
	tr := w.transcript("cse_a", userLine, replyLine("claude-opus-4-8", at, 1, 1, 1, ""))
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "hello", "transcript_path": tr})
	w.writeCopy("cse_a", recStart, recUser, recResult)
	w.Signal("web", "cse_a", "Stop", map[string]any{"background_tasks": []any{}})
	w.Advance(time.Second)
	if e := w.entry("cse_a"); e.Context == nil || e.Context.UsedTokens != 3 {
		t.Fatalf("context %+v", e.Context)
	}
	// The transcript grows after the turn was judged; the idle session's stored figure stays until its next turn ends.
	if err := os.WriteFile(tr, []byte(userLine+"\n"+replyLine("claude-opus-4-8", at.Add(time.Second), 50, 50, 50, "")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	w.Advance(30 * time.Second)
	if e := w.entry("cse_a"); e.Context.UsedTokens != 3 {
		t.Fatalf("an idle session's context was read again: %+v", e.Context)
	}
}

func TestWhoamiGivesTheSessionItsModelContextTranscriptPathAndTheHostsTime(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.356", nil)
	at := w.Clock.Now().Add(-time.Minute)
	tr := w.transcript("cse_a", userLine, replyLine("claude-opus-4-6-20260101", at, 100, 1000, 49000, ""))
	w.Signal("web", "cse_a", "SessionStart", map[string]string{"transcript_path": tr})
	id := w.whoami("cse_a")
	if id.Schema != sessions.IdentitySchema || id.Host != "box" || plain(id.ID) != "cse_a" || id.Address == nil || *id.Address != "box/web/1" || plain(id.Folder) != "web" || id.Title == nil || *id.Title != "web/1" {
		t.Errorf("identity %+v", id)
	}
	if id.Model == nil || *id.Model != "claude-opus-4-6-20260101" {
		t.Errorf("model %v", id.Model)
	}
	if id.TranscriptPath == nil || *id.TranscriptPath != tr {
		t.Errorf("transcript path %v, want %s", id.TranscriptPath, tr)
	}
	c := id.Context
	if c == nil || c.UsedTokens != 50100 || !c.ResponseAt.Equal(at) {
		t.Fatalf("context %+v", c)
	}
	if c.WindowTokens == nil || *c.WindowTokens != 200000 || c.Percent == nil || *c.Percent != 25.1 {
		t.Errorf("window %v percent %v, want the model's 200,000 and 25.1", c.WindowTokens, c.Percent)
	}
	if at, err := time.Parse(time.RFC3339, id.Now); err != nil || !at.Equal(w.Clock.Now().Truncate(time.Second)) || id.TimeZone == "" || id.NotRead == nil {
		t.Errorf("host time: now %q zone %q, not read %v", id.Now, id.TimeZone, id.NotRead)
	}
	// The read is kept in the record, so the list shows it afterwards.
	if e := w.entry("cse_a"); e.Context == nil || e.Context.UsedTokens != 50100 || e.Model != "claude-opus-4-6-20260101" {
		t.Errorf("the list after whoami: %+v %q", e.Context, e.Model)
	}
}

func TestWhoamiOfAnUnknownModelGivesNoWindowAndOfASessionWithoutAReplyNoContext(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.356", nil)
	tr := w.transcript("cse_a", userLine, replyLine("claude-unheard-9", w.Clock.Now(), 5, 5, 5, ""))
	w.Signal("web", "cse_a", "SessionStart", map[string]string{"transcript_path": tr})
	c := w.whoami("cse_a").Context
	if c == nil || c.UsedTokens != 15 || c.WindowTokens != nil || c.Percent != nil || c.WindowSource != "unknown" {
		t.Fatalf("context of an unknown model: %+v", c)
	}
	w.Signal("web", "cse_b", "SessionStart", map[string]string{"transcript_path": w.transcript("cse_b", userLine)})
	if id := w.whoami("cse_b"); id.Context != nil || id.Model != nil {
		t.Fatalf("a transcript with no model reply gave %+v %v", id.Context, id.Model)
	}
	w.Signal("web", "cse_c", "SessionStart", nil)
	if id := w.whoami("cse_c"); id.Context != nil || id.TranscriptPath != nil {
		t.Fatalf("a session with no transcript gave %+v %v", id.Context, id.TranscriptPath)
	}
}

func TestWhoamiFindsTheTranscriptUnderTheConfigFolderWhenNoSignalNamedIt(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.356", nil)
	w.Signal("web", "cse_a", "SessionStart", map[string]string{"session_id": "local-1"})
	dir := filepath.Join(w.Layout.ConfigDir, "projects", "-srv-web")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "local-1.jsonl")
	if err := os.WriteFile(p, []byte(replyLine("claude-opus-4-8", w.Clock.Now(), 1, 2, 3, "")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	id := w.whoami("cse_a")
	if id.TranscriptPath == nil || *id.TranscriptPath != p || id.Context == nil || id.Context.UsedTokens != 6 {
		t.Fatalf("transcript %v context %+v", id.TranscriptPath, id.Context)
	}
}

func TestEachFolderSessionInTheStatusCarriesItsLastSignalTime(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	w.Signal("web", "cse_a", "SessionStart", nil)
	w.Advance(time.Minute)
	w.Signal("web", "cse_a", "PreToolUse", map[string]string{"tool_name": "Bash"})
	last := w.Clock.Now()
	w.Advance(time.Minute)
	v := w.c.Status().Folders["web"]["sessions"]
	b, _ := json.Marshal(v.Value)
	var es []struct {
		ID           string    `json:"id"`
		LastSignalAt time.Time `json:"last_signal_at"`
	}
	if err := json.Unmarshal(b, &es); err != nil || len(es) != 1 || es[0].ID != "cse_a" || !es[0].LastSignalAt.Equal(last) {
		t.Fatalf("status sessions %s (%v), want last_signal_at %v", b, err, last)
	}
}

func TestAFoldersNewestSignalTimeIsReadableFromTheRecordsOfItsEndedSessions(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	w.Signal("web", "cse_a", "SessionStart", nil)
	w.Advance(time.Minute)
	w.Signal("web", "cse_b", "SessionStart", nil)
	w.Advance(time.Minute)
	w.Signal("web", "cse_a", "SessionEnd", map[string]string{"reason": "logout"})
	w.Advance(time.Minute)
	w.Signal("web", "cse_b", "SessionEnd", map[string]string{"reason": "logout"})
	endAt := w.Clock.Now()
	var got int64
	err := w.c.Tx(func(tx *store.Tx) error {
		return tx.QueryRow(`SELECT MAX(last_signal_at) FROM sessions WHERE folder = 'web'`).Scan(&got)
	})
	if err != nil || got != endAt.UnixMilli() {
		t.Fatalf("newest signal %d (%v), want %d: the time of the last session's SessionEnd", got, err, endAt.UnixMilli())
	}
}

func TestASessionOpenedByHandHasAnEndTimeAndItsLastSignalTimeButNoTurnsAndNoActivity(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.356", nil)
	hand := handSignals(t, w)
	base := map[string]string{"cwd": "/srv/web", "session_id": "local-1"}
	hand("SessionStart", base)
	w.Advance(time.Minute)
	hand("UserPromptSubmit", map[string]string{"cwd": "/srv/web", "session_id": "local-1", "prompt": "hi"})
	if e := w.entry("local-1"); e.State != "active" || e.Entry.Turns != nil || e.Entry.Activity != nil {
		t.Fatalf("in a turn: %+v", e)
	}
	last := w.Clock.Now()
	w.Advance(time.Minute)
	hand("SessionEnd", map[string]string{"cwd": "/srv/web", "session_id": "local-1", "reason": "logout"})
	e := w.entry("local-1")
	if e.Entry.Turns != nil || e.Entry.Activity != nil || e.EndedAt == nil || !e.EndedAt.Equal(w.Clock.Now()) {
		t.Fatalf("turns %v, activity %v, end %v", e.Entry.Turns, e.Entry.Activity, e.EndedAt)
	}
	if !e.LastSignalAt.Equal(w.Clock.Now()) || last.Equal(w.Clock.Now()) {
		t.Fatalf("last signal %v, want the end's %v", e.LastSignalAt, w.Clock.Now())
	}
}

func TestWhoamiShowsTheWindowFromTheServicesLaunchVariableAndTheListAgrees(t *testing.T) {
	t.Parallel()
	w := newWorldFull(t, "2.1.356", "", []string{"PATH=/bin", "CLAUDE_CODE_AUTO_COMPACT_WINDOW=300000"}, nil)
	tr := w.transcript("cse_a", userLine, replyLine("claude-opus-4-8", w.Clock.Now(), 10, 30000, 60000, ""))
	w.Signal("web", "cse_a", "SessionStart", map[string]string{"transcript_path": tr})
	c := w.whoami("cse_a").Context
	if c == nil || c.WindowTokens == nil || *c.WindowTokens != 300000 || c.WindowSource != "env" || *c.Percent != 30 {
		t.Fatalf("whoami context %+v", c)
	}
	if e := w.entry("cse_a"); e.Context == nil || e.Context.WindowSource != "env" || *e.Context.WindowTokens != 300000 {
		t.Errorf("list context %+v", e.Context)
	}
}

func TestWhoamiShowsTheWindowOfTheUserSettingsAndMarksARaisedOne(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.356", func(lay layout.Layout) {
		os.MkdirAll(filepath.Dir(lay.UserSettings()), 0o700)
		os.WriteFile(lay.UserSettings(), []byte(`{"modelSettings":{"claude-opus-4-8":{"autoCompactWindow":250000}}}`), 0o600)
	})
	tr := w.transcript("cse_a", userLine, replyLine("claude-opus-4-8", w.Clock.Now(), 10, 30000, 60000, ""))
	w.Signal("web", "cse_a", "SessionStart", map[string]string{"transcript_path": tr})
	c := w.whoami("cse_a").Context
	if c == nil || *c.WindowTokens != 250000 || c.WindowSource != "model_setting" || *c.Percent != 36 {
		t.Fatalf("settings window %+v", c)
	}
	tr = w.transcript("cse_b", userLine, replyLine("claude-opus-4-8", w.Clock.Now(), 10, 30000, 300000, ""))
	w.Signal("web", "cse_b", "SessionStart", map[string]string{"transcript_path": tr})
	c = w.whoami("cse_b").Context
	if c == nil || *c.WindowTokens != 1000000 || c.WindowSource != "raised" {
		t.Fatalf("raised window %+v", c)
	}
}

// cacheReply is a main-thread reply whose request wrote cache for one hour
// (hour), five minutes (min) or neither.
func cacheReply(at time.Time, hour, min int64, extra string) string {
	return fmt.Sprintf(`{"type":"assistant"%s,"timestamp":%q,"message":{"model":"claude-haiku-5-5","usage":{"input_tokens":1,`+
		`"cache_creation_input_tokens":%d,"cache_read_input_tokens":100,"cache_creation":{"ephemeral_1h_input_tokens":%d,`+
		`"ephemeral_5m_input_tokens":%d},"output_tokens":5}}}`, extra, at.UTC().Format(time.RFC3339), hour+min, hour, min)
}

func TestTheCacheEndIsTheLastRepliesTimeAndTheLifetimeItsNewestWriteUsed(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.365", nil)
	at := w.Clock.Now().Add(-time.Minute)
	tr := w.transcript("cse_a", userLine,
		cacheReply(at.Add(-2*time.Minute), 50, 0, ""),
		cacheReply(at, 0, 0, ""), // a pure read keeps the lifetime written before
		cacheReply(at.Add(time.Second), 0, 9, `,"isSidechain":true`))
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "hello", "transcript_path": tr})
	w.Signal("web", "cse_a", "Stop", map[string]any{"background_tasks": []any{}})
	e := w.entry("cse_a")
	if e.Context == nil || e.Context.CacheUntil == nil || !e.Context.CacheUntil.Equal(at.Add(time.Hour)) ||
		e.Context.CacheTTL == nil || *e.Context.CacheTTL != 3600 {
		t.Fatalf("context %+v, want the cache until an hour after %v", e.Context, at)
	}
	who := w.whoami("cse_a")
	if who.Context == nil || who.Context.CacheUntil == nil || !who.Context.CacheUntil.Equal(at.Add(time.Hour)) {
		t.Fatalf("whoami context %+v", who.Context)
	}
	// A turn that wrote five-minute cache only.
	if err := os.WriteFile(tr, []byte(userLine+"\n"+cacheReply(at.Add(time.Minute), 0, 30, "")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "again", "transcript_path": tr})
	w.Signal("web", "cse_a", "Stop", map[string]any{"background_tasks": []any{}})
	if e := w.entry("cse_a"); e.Context.CacheTTL == nil || *e.Context.CacheTTL != 300 {
		t.Fatalf("context %+v, want a five-minute lifetime", e.Context)
	}
	// No write in the read at all: the lifetime last seen stays.
	if err := os.WriteFile(tr, []byte(userLine+"\n"+cacheReply(at.Add(2*time.Minute), 0, 0, "")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "and again", "transcript_path": tr})
	w.Signal("web", "cse_a", "Stop", map[string]any{"background_tasks": []any{}})
	if e := w.entry("cse_a"); e.Context.CacheUntil == nil || !e.Context.CacheUntil.Equal(at.Add(7*time.Minute)) {
		t.Fatalf("context %+v, want the kept five minutes after the newest reply", e.Context)
	}
	// A session whose context is unknown has no cache end.
	w.Signal("web", "cse_b", "SessionStart", nil)
	if e := w.entry("cse_b"); e.Context != nil {
		t.Fatalf("context %+v of a session with no reply", e.Context)
	}
}

// A session whose cache lifetime was never read on this program (its figures
// were stored by an earlier one, or not at all) gets it from the list, which
// stores it; a session with no reply has none.
func TestTheListReadsTheCacheOfAnActiveSessionThatHasNoneStored(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.365", nil)
	now := w.Clock.Now()
	// Never read: no turn ended since the hooks named the transcript.
	trA := w.transcript("cse_a", userLine, cacheReply(now.Add(-time.Minute), 50, 0, ""))
	w.Signal("web", "cse_a", "SessionStart", map[string]string{"transcript_path": trA})
	// Stored without a lifetime, as by a program that read none: the read at
	// its Stop saw only the last reply; the write before it is there now,
	// and the warden starts again.
	old := now.Add(-time.Hour)
	trB := w.transcript("cse_b", userLine, cacheReply(old, 0, 0, ""))
	w.Signal("web", "cse_b", "UserPromptSubmit", map[string]string{"prompt": "hello", "transcript_path": trB})
	w.Signal("web", "cse_b", "Stop", map[string]any{"background_tasks": []any{}})
	if err := os.WriteFile(trB, []byte(userLine+"\n"+cacheReply(old.Add(-time.Minute), 0, 30, "")+"\n"+cacheReply(old, 0, 0, "")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	w.Restart()
	w.Signal("web", "cse_c", "SessionStart", nil)
	check := func(when string) {
		t.Helper()
		if e := w.entry("cse_a"); e.Context == nil || e.Context.CacheUntil == nil || !e.Context.CacheUntil.Equal(now.Add(59*time.Minute)) {
			t.Fatalf("%s: cse_a context %+v, want the cache until 59 minutes from now", when, e.Context)
		}
		if e := w.entry("cse_b"); e.Context == nil || e.Context.CacheTTL == nil || *e.Context.CacheTTL != 300 ||
			!e.Context.CacheUntil.Equal(old.Add(5*time.Minute)) {
			t.Fatalf("%s: cse_b context %+v, want five minutes after its last reply", when, e.Context)
		}
		if e := w.entry("cse_c"); e.Context != nil {
			t.Fatalf("%s: cse_c context %+v of a session with no reply", when, e.Context)
		}
	}
	check("first list")
	// Stored: the next list has them without the transcripts.
	for _, p := range []string{trA, trB} {
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
	}
	check("second list")
}

// The list shows the end of the prompt cache as the time left of its last write's
// lifetime, then cold; a reply that only read the cache begins that lifetime anew, and a
// session that ended has none.
func TestTheListShowsTheTimeLeftOfTheCacheThenCold(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.365", nil)
	turn := func(prompt, tr string) {
		w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": prompt, "transcript_path": tr})
		w.Signal("web", "cse_a", "Stop", map[string]any{"background_tasks": []any{}})
	}
	cache := func(want string, options ...string) {
		t.Helper()
		out := clitest.AtTime(t, core.Decls(w.v, sessions.New()), terminal{w.Harness}, w.Clock, append([]string{"sessions"}, options...)...)
		_, out, _ = strings.Cut(out, "\n")
		head, row, _ := strings.Cut(out, "\n")
		at := strings.Index(head, "CACHE")
		if at < 0 || len(row) <= at || strings.Fields(row[at:])[0] != want {
			t.Errorf("CACHE is not %q:\n%s", want, out)
		}
	}
	wrote := cacheReply(w.Clock.Now(), 50, 0, "")
	turn("hello", w.transcript("cse_a", userLine, wrote))
	w.Advance(8 * time.Minute)
	cache("52m")
	w.Advance(53 * time.Minute)
	cache("cold")
	turn("again", w.transcript("cse_a", userLine, wrote, userLine, cacheReply(w.Clock.Now(), 0, 0, "")))
	w.Advance(20 * time.Minute)
	cache("40m")
	w.Signal("web", "cse_a", "SessionEnd", map[string]string{"reason": "other"})
	cache("-", "--all")
	if e := w.entry("cse_a"); e.State != "ended" || e.Context == nil || e.Context.CacheUntil != nil || e.Context.CacheTTL != nil {
		t.Errorf("ended: %s, context %+v", e.State, e.Context)
	}
}

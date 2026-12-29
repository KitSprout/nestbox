package sessions_test

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/coretest"
	"nestbox/internal/sessions"
	"nestbox/internal/store"
)

// query asks the list or the search as a terminal command does.
func (w *world) query(a sessions.ListArgs) listing {
	w.t.Helper()
	r := w.Call(coretest.Terminal(), true, sessions.OpList, a)
	if !r.OK {
		w.t.Fatalf("query %+v: %+v", a, r.Error)
	}
	var rep listing
	w.Decode(r, &rep)
	return rep
}

// toolOf calls a session tool of the list or the search and returns its
// text, or the error.
func (w *world) toolOf(tool string, a sessions.ListArgs) (string, error) {
	w.t.Helper()
	r := w.Tool("web", "cse_a", tool, a)
	if !r.OK {
		return "", fmt.Errorf("%s", r.Error.Message)
	}
	var s string
	w.Decode(r, &s)
	return s, nil
}

func ids(es []entry) string {
	var out []string
	for _, e := range es {
		out = append(out, e.ID)
	}
	return strings.Join(out, ",")
}

// worldWithHistory has three sessions of web (cse_a active, cse_b ended
// an hour ago, cse_c active) and one of docs, whose folder is then removed.
func worldWithHistory(t *testing.T) *world {
	t.Helper()
	w := newWorld(t, "2.1.356", nil)
	w.Signal("docs", "cse_d", "SessionStart", nil)
	w.Advance(time.Hour)
	w.Signal("web", "cse_b", "SessionStart", nil)
	w.Signal("web", "cse_b", "SessionEnd", map[string]string{"reason": "other"})
	w.Advance(time.Hour)
	w.Signal("web", "cse_a", "SessionStart", nil)
	w.Signal("web", "cse_c", "SessionStart", nil)
	w.c.Notify(core.NotifyFolderRemoved, core.FolderRemoved{Short: "docs", Path: "/x/docs"})
	w.Settle()
	return w
}

func TestTheListGivesTheActiveSessionsOnlyAndAFolderFiltersThem(t *testing.T) {
	t.Parallel()
	w := worldWithHistory(t)
	rep := w.query(sessions.ListArgs{})
	if ids(rep.Sessions) != "cse_a,cse_c" || rep.Truncated || rep.Total != 2 || rep.Schema != 1 || rep.Host != "box" ||
		rep.ObservedAt.IsZero() {
		t.Fatalf("list %+v", rep)
	}
	if rep := w.query(sessions.ListArgs{Folder: "docs"}); len(rep.Sessions) != 0 {
		t.Fatalf("a removed folder's session is listed as active: %+v", rep.Sessions)
	}
	if rep := w.query(sessions.ListArgs{Folder: "web"}); ids(rep.Sessions) != "cse_a,cse_c" {
		t.Fatalf("folder web: %+v", rep.Sessions)
	}
	text, err := w.toolOf(sessions.ToolList, sessions.ListArgs{})
	if err != nil || !strings.Contains(text, "box/web/2") || !strings.Contains(text, "box/web/3") || strings.Contains(text, "box/web/1 ") {
		t.Fatalf("the tool's list (%v):\n%s", err, text)
	}
}

func TestTheListIsNeverTruncated(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.356", nil)
	w.Signal("web", "cse_a", "SessionStart", nil)
	for i := 0; i < 34; i++ {
		w.Signal("web", fmt.Sprintf("cse_x%02d", i), "SessionStart", nil)
	}
	if rep := w.query(sessions.ListArgs{}); len(rep.Sessions) != 35 || rep.Truncated {
		t.Fatalf("%d sessions, truncated %v", len(rep.Sessions), rep.Truncated)
	}
	text, err := w.toolOf(sessions.ToolList, sessions.ListArgs{})
	if err != nil || strings.Count(text, "\n") != 36 || strings.Contains(text, " more ") {
		t.Fatalf("the tool's list is cut (%v):\n%s", err, text)
	}
}

func TestAnAddressOrAnIDReturnsThatOneSessionAndNothingElseMatches(t *testing.T) {
	t.Parallel()
	w := worldWithHistory(t)
	for _, key := range []string{"box/web/2", "cse_a"} {
		if rep := w.query(sessions.ListArgs{AddressOrID: key}); ids(rep.Sessions) != "cse_a" {
			t.Errorf("%s: %+v", key, rep.Sessions)
		}
	}
	if rep := w.query(sessions.ListArgs{AddressOrID: "box/web/1"}); ids(rep.Sessions) != "cse_b" || rep.Sessions[0].State != "ended" {
		t.Errorf("an ended session by address: %+v", rep.Sessions)
	}
	r := w.Call(coretest.Terminal(), true, sessions.OpList, sessions.ListArgs{AddressOrID: "box/web/9"})
	if r.OK || r.Error.Code != "not_found" {
		t.Errorf("an unknown address: %+v", r)
	}
}

func TestAQueryOfOneSessionReadsItsTranscriptWhileTheListShowsTheStoredFigure(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.356", nil)
	at := w.Clock.Now()
	// The first reply wrote one-hour cache: with a lifetime stored, the list
	// does not read the transcript again.
	first := strings.Replace(replyLine("claude-opus-4-8", at, 10, 30000, 60000, ""), `"output_tokens"`,
		`"cache_creation":{"ephemeral_1h_input_tokens":30000,"ephemeral_5m_input_tokens":0},"output_tokens"`, 1)
	tr := w.transcript("cse_a", userLine, first)
	w.Signal("web", "cse_a", "SessionStart", map[string]string{"transcript_path": tr})
	w.whoami("cse_a") // the figure of the first reply is stored
	appendTo(t, tr, replyLine("claude-opus-4-8", at.Add(time.Minute), 10, 30000, 160000, ""))
	if c := w.entry("cse_a").Context; c == nil || c.UsedTokens != 90010 {
		t.Fatalf("the list read the transcript: %+v", c)
	}
	rep := w.query(sessions.ListArgs{AddressOrID: "cse_a"})
	if c := rep.Sessions[0].Context; c == nil || c.UsedTokens != 190010 {
		t.Fatalf("the one-session query shows %+v", c)
	}
	if c := w.query(sessions.ListArgs{}).Sessions[0].Context; c == nil || c.UsedTokens != 190010 {
		t.Fatalf("the figure read was not kept in the record: %+v", c)
	}
}

func TestTheSearchFindsEarlierSessionsOfEveryStateNewestFirstAndRemovedFoldersToo(t *testing.T) {
	t.Parallel()
	w := worldWithHistory(t)
	rep := w.query(sessions.ListArgs{All: true})
	if ids(rep.Sessions) != "cse_a,cse_c,cse_b,cse_d" {
		t.Fatalf("all: %s", ids(rep.Sessions))
	}
	states := map[string]string{}
	for _, e := range rep.Sessions {
		states[e.ID] = e.State
	}
	if states["cse_b"] != "ended" || states["cse_d"] != "folder_removed" || states["cse_a"] != "active" {
		t.Errorf("states %v", states)
	}
	if rep := w.query(sessions.ListArgs{State: []string{"ended", "folder_removed"}}); ids(rep.Sessions) != "cse_b,cse_d" {
		t.Errorf("by state: %s", ids(rep.Sessions))
	}
	if rep := w.query(sessions.ListArgs{State: []string{"active"}, Folder: "web"}); ids(rep.Sessions) != "cse_a,cse_c" {
		t.Errorf("by state and folder: %s", ids(rep.Sessions))
	}
	r := w.Call(coretest.Terminal(), true, sessions.OpList, sessions.ListArgs{State: []string{"gone"}})
	if r.OK || r.Error.Code != "bad_arguments" {
		t.Errorf("an unknown state: %+v", r)
	}
}

func TestTheSearchFiltersByTheTimeOfTheLastSignal(t *testing.T) {
	t.Parallel()
	w := worldWithHistory(t)
	// cse_d signalled two hours ago, cse_b an hour ago, cse_a and cse_c now.
	for since, want := range map[string]string{"30m": "cse_a,cse_c", "90m": "cse_a,cse_c,cse_b", "3h": "cse_a,cse_c,cse_b,cse_d"} {
		if rep := w.query(sessions.ListArgs{Since: since}); ids(rep.Sessions) != want {
			t.Errorf("since %s: %s, want %s", since, ids(rep.Sessions), want)
		}
	}
	until := w.Clock.Now().Add(-30 * time.Minute).Format(time.RFC3339)
	if rep := w.query(sessions.ListArgs{Until: until}); ids(rep.Sessions) != "cse_b,cse_d" {
		t.Errorf("until: %s", ids(rep.Sessions))
	}
	if rep := w.query(sessions.ListArgs{Since: "150m", Until: "90m"}); ids(rep.Sessions) != "cse_d" {
		t.Errorf("a range: %s", ids(rep.Sessions))
	}
	r := w.Call(coretest.Terminal(), true, sessions.OpList, sessions.ListArgs{Since: "lately"})
	if r.OK || r.Error.Code != "bad_arguments" {
		t.Errorf("a bad time: %+v", r)
	}
}

func TestTheSearchTakesTitleWordsFromTheRecordAndFromAnUntitledSessionsTranscript(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.356", nil)
	w.Signal("web", "cse_a", "SessionStart", nil) // title "web/1"
	tr := w.transcript("local-1", `{"type":"ai-title","aiTitle":"Fix the login page"}`, userLine,
		`{"type":"custom-title","customTitle":"Fix the Login page for Ünicode"}`)
	hand := handSignals(t, w)
	hand("SessionStart", map[string]string{"cwd": "/srv/web/sub", "session_id": "local-1", "transcript_path": tr})
	hand("SessionStart", map[string]string{"cwd": "/srv/web/sub", "session_id": "local-2",
		"transcript_path": w.transcript("local-2", `{"type":"ai-title","aiTitle":"Plan the release"}`)})
	if rep := w.query(sessions.ListArgs{Title: "LOGIN fix"}); ids(rep.Sessions) != "local-1" {
		t.Errorf("transcript title words: %s", ids(rep.Sessions))
	}
	if rep := w.query(sessions.ListArgs{Title: "ünicode"}); ids(rep.Sessions) != "local-1" || rep.Sessions[0].Title != "Fix the Login page for Ünicode" {
		t.Errorf("the custom title wins over the AI title: %+v", rep.Sessions)
	}
	if rep := w.query(sessions.ListArgs{Title: "web/1"}); ids(rep.Sessions) != "cse_a" {
		t.Errorf("record title words: %s", ids(rep.Sessions))
	}
	if rep := w.query(sessions.ListArgs{Title: "release login"}); len(rep.Sessions) != 0 {
		t.Errorf("all words must match: %s", ids(rep.Sessions))
	}
}

func TestASessionOpenedByHandIsListedWithTheTitleItsTranscriptsHeadGives(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.356", nil)
	tr := w.transcript("local-1", userLine, `{"type":"ai-title","aiTitle":"Fix the login page"}`)
	hand := handSignals(t, w)
	hand("SessionStart", map[string]string{"cwd": "/srv/web/sub", "session_id": "local-1", "transcript_path": tr})
	hand("SessionStart", map[string]string{"cwd": "/srv/web/sub", "session_id": "local-2"})
	rep := w.query(sessions.ListArgs{})
	got := map[string]entry{}
	for _, e := range rep.Sessions {
		got[e.ID] = e
	}
	if got["local-1"].Title != "Fix the login page" || got["local-1"].Address != "" || got["local-2"].Title != "" {
		t.Fatalf("hand-opened sessions: %+v", rep.Sessions)
	}
}

func TestTheSearchIsCutAtItsLimitAndTellsTheTotal(t *testing.T) {
	t.Parallel()
	w := worldWithHistory(t)
	text, err := w.toolOf(sessions.ToolList, sessions.ListArgs{All: true, Limit: 2})
	if err != nil || strings.Count(text, "\n") != 4 || !strings.Contains(text, "... 2 more (limit takes up to 500)") {
		t.Fatalf("limit 2 (%v):\n%s", err, text)
	}
	text, err = w.toolOf(sessions.ToolList, sessions.ListArgs{All: true, Limit: 4})
	if err != nil || strings.Contains(text, " more ") || strings.Count(text, "\n") != 5 {
		t.Fatalf("limit 4 (%v):\n%s", err, text)
	}
	text, err = w.toolOf(sessions.ToolList, sessions.ListArgs{All: true})
	if err != nil || strings.Contains(text, " more ") || !strings.Contains(text, "box/docs/1") || !strings.Contains(text, "folder_removed") {
		t.Fatalf("default limit (%v):\n%s", err, text)
	}
	text, err = w.toolOf(sessions.ToolList, sessions.ListArgs{Limit: 1})
	if err != nil || strings.Count(text, "\n") != 3 || !strings.Contains(text, "... 1 more ") {
		t.Fatalf("limit 1 of the active ones (%v):\n%s", err, text)
	}
	for _, limit := range []int{-1, 501} {
		for _, all := range []bool{true, false} {
			if _, err := w.toolOf(sessions.ToolList, sessions.ListArgs{All: all, Limit: limit}); err == nil {
				t.Errorf("limit %d was taken", limit)
			}
		}
	}
}

func TestTheSearchWithoutALimitGivesFiftyRowsAndAFullSetByTheLimit(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.356", nil)
	for i := 0; i < 53; i++ {
		w.Signal("web", fmt.Sprintf("cse_x%02d", i), "SessionStart", nil)
	}
	text, err := w.toolOf(sessions.ToolList, sessions.ListArgs{All: true})
	if err != nil || strings.Count(text, "\n") != 52 || !strings.Contains(text, "... 3 more (limit takes up to 500)") {
		t.Fatalf("default cut (%v):\n%s", err, text)
	}
	text, err = w.toolOf(sessions.ToolList, sessions.ListArgs{All: true, Limit: 100})
	if err != nil || strings.Count(text, "\n") != 54 {
		t.Fatalf("a larger limit (%v):\n%s", err, text)
	}
}

func TestTheListToolSearchesWithAFilterAloneAsTheCommandDoes(t *testing.T) {
	t.Parallel()
	w := worldWithHistory(t)
	text, _ := w.toolOf(sessions.ToolList, sessions.ListArgs{})
	if strings.Contains(text, "box/web/1 ") || !strings.Contains(text, "box/web/2") {
		t.Errorf("without a filter it gave more than the active ones:\n%s", text)
	}
	text, _ = w.toolOf(sessions.ToolList, sessions.ListArgs{All: true})
	if !strings.Contains(text, "box/web/1") {
		t.Errorf("with all it gave only the active ones:\n%s", text)
	}
}

// withHooks records the session id, opened by hand in folder while the plugin of
// such sessions had hooks, as the version of then left it.
func (w *world) withHooks(id, folder string) {
	w.t.Helper()
	if err := w.c.Tx(func(tx *store.Tx) error {
		_, err := tx.Exec(`INSERT OR IGNORE INTO sessions (id, local_id, folder, kind, state, activity, track, created, updated)
			VALUES (?, ?, ?, 'by_hand', 'active', 'idle', '{"Activity":"idle","HandPID":777}', ?, 1)`, id, id, folder, w.Clock.Now().UnixMilli())
		return err
	}); err != nil {
		w.t.Fatal(err)
	}
}

// handSignals sends signals as a session opened by hand does whose plugin had
// hooks; one in a folder of the list was recorded then.
func handSignals(t *testing.T, w *world) func(event string, payload map[string]string) {
	return func(event string, payload map[string]string) {
		t.Helper()
		if in, ok := strings.CutPrefix(payload["cwd"], "/srv/"); ok {
			folder, _, _ := strings.Cut(in, "/")
			w.withHooks(payload["session_id"], folder)
		}
		raw, _ := json.Marshal(payload)
		if r := w.Call(coretest.HandHookOf("pid:777", event), false, coredecl.OpSignal,
			coredecl.SignalArgs{Payload: raw}); !r.OK {
			t.Fatalf("%s: %+v", event, r.Error)
		}
		w.Settle()
	}
}

func appendTo(t *testing.T, path string, line string) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(b, []byte(line+"\n")...), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestAnUnknownValueInTheListIsNullNotLeftOut(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.356", nil)
	hand := handSignals(t, w)
	hand("SessionStart", map[string]string{"cwd": "/srv/web/sub", "session_id": "local-2"})
	rep := w.query(sessions.ListArgs{})
	b, err := json.Marshal(rep.Sessions[0])
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"address", "title", "model"} {
		if v, ok := m[k]; !ok || v != nil {
			t.Errorf("%s: %v present %v, want null", k, v, ok)
		}
	}
}

func TestASessionThatIsNoLongerActiveHasNoActivity(t *testing.T) {
	t.Parallel()
	w := worldWithHistory(t)
	for _, e := range w.query(sessions.ListArgs{All: true}).Sessions {
		if e.State != "active" && e.Activity != "" {
			t.Errorf("%s is %s and still has the activity %q", e.ID, e.State, e.Activity)
		}
	}
}

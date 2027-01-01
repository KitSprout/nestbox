package sessions_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"nestbox/internal/clitest"
	"nestbox/internal/core"
	"nestbox/internal/coretest"
	"nestbox/internal/ipc"
	"nestbox/internal/sessions"
)

// run is what the command prints for a person or a program.
func (w *world) run(args ...string) string {
	w.t.Helper()
	out := clitest.AtTerminal(w.t, core.Decls(w.v, sessions.New()), terminal{w.Harness}, "", args...)
	_, out, _ = strings.Cut(out, "\n")
	return out
}

// rowOf is the one row of an answer, its fields as they are written.
func rowOf(t *testing.T, answer string) map[string]json.RawMessage {
	t.Helper()
	var a struct{ Rows []map[string]json.RawMessage }
	if err := json.Unmarshal([]byte(answer), &a); err != nil || len(a.Rows) != 1 {
		t.Fatalf("%v: %s", err, answer)
	}
	return a.Rows[0]
}

// While its folder's service is not running a session does something nobody can tell,
// and the answer says so, where the history has it too.
func TestWithoutItsServiceWhatASessionDoesIsUnknown(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.345", nil)
	w.Signal("web", "cse_a", "SessionStart", nil)
	w.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("web"), State: ipc.StateStopped})
	w.Settle()
	r := rowOf(t, w.run("sessions", "--json"))
	if string(r["activity"]) != `"unknown"` || strings.Join(strings.Fields(string(r["not_read"])), "") != `["activity"]` {
		t.Errorf("activity %s, not read %s", r["activity"], r["not_read"])
	}
	if out := w.run("sessions"); !strings.Contains(out, "  unknown  ") {
		t.Errorf("the table:\n%s", out)
	}
	w.Advance(11 * time.Minute)
	if r = rowOf(t, w.run("sessions", "history", "--json")); string(r["activity"]) != `"unknown"` {
		t.Errorf("the history: activity %s", r["activity"])
	}
}

// One session that is asked for by its address or its id is given whole; the list has the
// fields of its level, and no text changes by it.
func TestOneSessionAskedForIsWhole(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.345", nil)
	tr := w.transcript("cse_a", userLine, replyLine("claude-opus-4-6", w.Clock.Now(), 1, 2000, 100200, ""))
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "hello", "transcript_path": tr})
	w.Signal("web", "cse_a", "Stop", map[string]any{"background_tasks": []any{}, "transcript_path": tr})
	verbose := []string{"kind", "ended_at", "turns"}
	inside := []string{"window_tokens", "window_source", "response_at", "cache_ttl_seconds"}
	for _, c := range []struct {
		args  []string
		whole bool
	}{{nil, false}, {[]string{"--folder", "web"}, false}, {[]string{"--verbose"}, true}, {[]string{"box/web/1"}, true}, {[]string{"cse_a"}, true}} {
		r := rowOf(t, w.run(append([]string{"sessions", "--json"}, c.args...)...))
		var context map[string]json.RawMessage
		if err := json.Unmarshal(r["context"], &context); err != nil {
			t.Fatal(err)
		}
		for _, name := range verbose {
			if _, there := r[name]; there != c.whole {
				t.Errorf("sessions %q: %s is there: %v", c.args, name, there)
			}
		}
		for _, name := range inside {
			if _, there := context[name]; there != c.whole {
				t.Errorf("sessions %q: context.%s is there: %v", c.args, name, there)
			}
		}
	}
	if list, one := w.run("sessions"), w.run("sessions", "box/web/1"); list != one {
		t.Errorf("the table of one session:\n%s\nof the list:\n%s", one, list)
	}
}

// The full text adds what tells two sessions opened by hand apart, which have no address,
// no activity and no turns.
func TestTheFullTextOfTheSessionsAddsItsColumns(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.345", nil)
	tr := w.transcript("cse_a", userLine, replyLine("claude-opus-4-6", w.Clock.Now(), 1, 2000, 100200, ""))
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "hello", "transcript_path": tr})
	w.Signal("web", "cse_a", "Stop", map[string]any{"background_tasks": []any{}, "transcript_path": tr})
	if r := w.open(900, coretest.Start, sessions.OpenedArgs{Dir: "/srv/docs", SessionID: "local-9"}); !r.OK {
		t.Fatalf("%+v", r.Error)
	}
	var tool string
	w.Decode(w.Tool("web", "cse_a", sessions.ToolList, map[string]any{"verbose": true}), &tool)
	cells := func(text string) [][]string {
		var out [][]string
		for _, l := range strings.Split(strings.TrimSpace(text), "\n") {
			out = append(out, strings.Split(l, "  "))
		}
		return out
	}
	const short = "ADDRESS  TITLE  STATE  CONTEXT  CACHE  LAST ACTIVE"
	if got := cells(w.run("sessions", "--plain")); strings.Join(got[0], "  ") != short || len(got) != 3 {
		t.Errorf("the short text: %q", got)
	}
	texts := map[string]string{"the command": w.run("sessions", "-v", "--plain"), "the tool": tool}
	for who, text := range texts {
		got := cells(text)
		if len(got) != 3 || strings.Join(got[0], "  ") != short+"  MODEL  TURNS  STARTED  FOLDER  ID" {
			t.Fatalf("%s:\n%s", who, text)
		}
		for _, r := range got[1:] {
			tail := strings.Join(r[6:], " ")
			switch r[0] {
			case "-":
				if r[2] != "-" || !strings.HasPrefix(tail, "- - ") || !strings.HasSuffix(tail, " docs local-9") {
					t.Errorf("%s, opened by hand: %q", who, r)
				}
			default:
				if r[2] != "idle" || !strings.HasPrefix(tail, "claude-opus-4-6 1 ") || !strings.HasSuffix(tail, " web cse_a") {
					t.Errorf("%s, of the service: %q", who, r)
				}
			}
		}
	}
	r := rowOf(t, w.run("sessions", "local-9", "--json"))
	if string(r["kind"]) != `"by_hand"` || string(r["activity"]) != "null" || string(r["turns"]) != "null" || string(r["address"]) != "null" || strings.TrimSpace(string(r["not_read"])) != "[]" {
		t.Errorf("opened by hand: %s", r)
	}
}

// A transcript that cannot be read is no session without a reply.
func TestATranscriptThatCannotBeReadIsNamed(t *testing.T) {
	t.Parallel()
	for _, readable := range []bool{true, false} {
		w := newWorld(t, "2.1.345", nil)
		path := t.TempDir() // a folder in the transcript's place reads as an error
		context, notRead := "unknown", `["model","context"]`
		if readable {
			path, context, notRead = w.transcript("cse_a", userLine), "-", `[]`
		}
		w.Signal("web", "cse_a", "SessionStart", map[string]string{"transcript_path": path})
		r := rowOf(t, w.run("sessions", "cse_a", "--json"))
		if got := strings.Join(strings.Fields(string(r["not_read"])), ""); got != notRead || string(r["context"]) != "null" {
			t.Errorf("readable %v: not_read %s, context %s", readable, got, r["context"])
		}
		cells := strings.Split(strings.Split(w.run("sessions", "cse_a", "-v", "--plain"), "\n")[1], "  ")
		if cells[3] != context || cells[6] != context {
			t.Errorf("readable %v: context and model read %q", readable, cells)
		}
	}
}

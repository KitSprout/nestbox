package fakeclaude

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"nestbox/internal/clock"
)

// lineSession is a session that takes lines, as the tests below drive it: its
// folder, the log of its hooks, and the answers its hook gives.
type lineSession struct {
	t       *testing.T
	exe     string
	env     []string
	cwd     string
	dir     string // its folder, where its files are
	home    string
	log     string // each hook call: its event and its input
	answers string // answers/<Event> is what that hook prints
	pid     int
}

// hookScript is a hook that logs its event and input and prints what the file
// answers/<Event> holds.
func hookScript(t *testing.T) (script, log, answers string) {
	t.Helper()
	root := t.TempDir()
	script, log, answers = filepath.Join(root, "hook.sh"), filepath.Join(root, "hooks.log"), filepath.Join(root, "answers")
	if err := os.Mkdir(answers, 0o700); err != nil {
		t.Fatal(err)
	}
	body := "#!/bin/sh\nin=$(cat)\necho \"$2 $in\" >> " + log + "\n[ -f " + answers + "/$2 ] && cat " + answers + "/$2\nexit 0\n"
	if err := os.WriteFile(script, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	return script, log, answers
}

// shortHome gives env a home whose path is short: a socket's path may hold 103
// characters on macOS, and the record's socket lies in the home. It is removed at
// the test's end.
func shortHome(t *testing.T, env []string) []string {
	t.Helper()
	if err := os.MkdirAll("/tmp/nb050", 0o755); err != nil {
		t.Fatal(err)
	}
	home, err := os.MkdirTemp("/tmp/nb050", "sl")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	out := slices.Clone(env)
	for i, e := range out {
		if strings.HasPrefix(e, "HOME=") {
			out[i] = "HOME=" + home
		}
	}
	return out
}

func homeOf(env []string) string {
	for _, e := range env {
		if v, ok := strings.CutPrefix(e, "HOME="); ok {
			return v
		}
	}
	return ""
}

// serviceLines is a session of a service that takes lines.
func serviceLines(t *testing.T, c Session) *lineSession {
	t.Helper()
	script, log, answers := hookScript(t)
	c.Dir, c.Command, c.IDs, c.Hooks, c.Lines = t.TempDir(), []string{script}, true, true, true
	exe, env := Setup(t, Control{Service: Service{Register: true, Session: &c}})
	env = shortHome(t, env)
	cwd := t.TempDir()
	cmd, stop := startService(t, exe, env, cwd, t.TempDir())
	t.Cleanup(stop)
	dir := filepath.Join(c.Dir, strconv.Itoa(cmd.Process.Pid))
	waitFor(t, filepath.Join(dir, "session-id"))
	return &lineSession{t: t, exe: exe, env: env, cwd: cwd, dir: dir, home: homeOf(env), log: log, answers: answers}
}

var shortID = regexp.MustCompile(`^[0-9a-f]{8}$`)

// backgroundLines opens a session with claude --bg and returns it with what the
// command printed.
func backgroundLines(t *testing.T, c Session, args ...string) (*lineSession, string) {
	t.Helper()
	script, log, answers := hookScript(t)
	c.Dir, c.Command, c.Hooks, c.Lines = t.TempDir(), []string{script}, true, true
	exe, env := Setup(t, Control{Background: &c})
	env = shortHome(t, env)
	cwd := t.TempDir()
	cmd := exec.Command(exe, append([]string{"--bg"}, args...)...)
	cmd.Env, cmd.Dir = env, cwd
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("claude --bg: %v", err)
	}
	said := strings.TrimSpace(string(out))
	job := said[strings.LastIndex(said, "\n")+1:]
	if !shortID.MatchString(job) {
		t.Fatalf("claude --bg printed %q, which ends with no short id", said)
	}
	s := &lineSession{t: t, exe: exe, env: env, cwd: cwd, dir: filepath.Join(c.Dir, "bg", job), home: homeOf(env), log: log, answers: answers}
	s.pid, _ = strconv.Atoi(string(waitFor(t, filepath.Join(s.dir, "ready"))))
	t.Cleanup(func() { _ = syscall.Kill(s.pid, syscall.SIGKILL) })
	return s, said
}

// record is Claude Code's record of the session's process.
func (s *lineSession) record() map[string]any {
	s.t.Helper()
	pid := s.pid
	if pid == 0 {
		var ps []string
		deadline := clock.Real().Now().Add(10 * time.Second)
		for len(ps) == 0 && clock.Real().Now().Before(deadline) {
			ps, _ = filepath.Glob(filepath.Join(s.home, ".claude", "sessions", "*.json"))
			_ = clock.Sleep(context.Background(), clock.Real(), 20*time.Millisecond)
		}
		if len(ps) != 1 {
			s.t.Fatalf("records of sessions: %v", ps)
		}
		pid, _ = strconv.Atoi(strings.TrimSuffix(filepath.Base(ps[0]), ".json"))
		s.pid = pid
	}
	var r map[string]any
	if err := json.Unmarshal(waitFor(s.t, filepath.Join(s.home, ".claude", "sessions", strconv.Itoa(pid)+".json")), &r); err != nil {
		s.t.Fatal(err)
	}
	return r
}

// waitStatus waits until the record says status.
func (s *lineSession) waitStatus(status string) {
	s.t.Helper()
	deadline := clock.Real().Now().Add(10 * time.Second)
	for {
		if s.record()["status"] == status {
			return
		}
		if !clock.Real().Now().Before(deadline) {
			s.t.Fatalf("the session never was %s: %v", status, s.record())
		}
		_ = clock.Sleep(context.Background(), clock.Real(), 20*time.Millisecond)
	}
}

// send writes a line to the session's socket.
func (s *lineSession) send(text string) {
	s.t.Helper()
	conn, err := net.Dial("unix", s.record()["messagingSocketPath"].(string))
	if err != nil {
		s.t.Fatal(err)
	}
	defer conn.Close()
	b, _ := json.Marshal(map[string]any{"type": "user", "message": map[string]string{"role": "user", "content": text}})
	if _, err := conn.Write(append(b, '\n')); err != nil {
		s.t.Fatal(err)
	}
}

func (s *lineSession) script(lines ...string) {
	s.t.Helper()
	if err := writeRequest(filepath.Join(s.dir, "turn"), []byte(strings.Join(lines, "\n")+"\n")); err != nil {
		s.t.Fatal(err)
	}
	// writeRequest names its file .in; a script is the file "turn".
}

func (s *lineSession) touch(name, text string) {
	s.t.Helper()
	p := filepath.Join(s.dir, name)
	if err := os.WriteFile(p+".tmp", []byte(text), 0o600); err != nil {
		s.t.Fatal(err)
	}
	if err := os.Rename(p+".tmp", p); err != nil {
		s.t.Fatal(err)
	}
}

func (s *lineSession) answer(event, out string) {
	s.t.Helper()
	if err := os.WriteFile(filepath.Join(s.answers, event), []byte(out), 0o600); err != nil {
		s.t.Fatal(err)
	}
}

// events are the events of the hook calls so far, in order, each with the
// prompt it was given where it was given one.
func (s *lineSession) events() []string {
	b, _ := os.ReadFile(s.log)
	var out []string
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		event, in, _ := strings.Cut(l, " ")
		var f struct {
			Prompt string `json:"prompt"`
		}
		_ = json.Unmarshal([]byte(in), &f)
		if event != "" {
			out = append(out, strings.TrimSpace(event+" "+f.Prompt))
		}
	}
	return out
}

// waitEvents waits until the hooks' events, from the first of a turn, are as want.
func (s *lineSession) waitEvents(want ...string) {
	s.t.Helper()
	deadline := clock.Real().Now().Add(10 * time.Second)
	for {
		got := s.events()
		if len(got) >= 1 && strings.Join(got[1:], "|") == strings.Join(want, "|") { // SessionStart first
			return
		}
		if !clock.Real().Now().Before(deadline) {
			s.t.Fatalf("the hooks ran as %q, want %q", got, want)
		}
		_ = clock.Sleep(context.Background(), clock.Real(), 20*time.Millisecond)
	}
}

func (s *lineSession) lines(name string) []string {
	b, _ := os.ReadFile(filepath.Join(s.dir, name))
	if len(b) == 0 {
		return nil
	}
	return strings.Split(strings.TrimRight(string(b), "\n"), "\n")
}

// A line that comes in while a tool call runs is kept and taken when the call
// ends: UserPromptSubmit runs for it, its text reaches Claude, and the turn goes
// on to its own end, with no turn of the line's own.
func TestALineInAToolCallIsTakenWhenTheCallEnds(t *testing.T) {
	for name, open := range map[string]func() *lineSession{
		"a session of a service": func() *lineSession { return serviceLines(t, Session{}) },
		"a session of claude --bg": func() *lineSession {
			s, _ := backgroundLines(t, Session{})
			return s
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := open()
			s.waitStatus("idle")
			s.answer("UserPromptSubmit", `{"hookSpecificOutput":{"hookEventName":"UserPromptSubmit","additionalContext":"reaches Claude"}}`)
			s.script("tool Bash")
			s.send("one")
			waitFor(t, filepath.Join(s.dir, "tool.1.started"))
			s.waitStatus("busy")
			s.send("two")
			waitFor(t, filepath.Join(s.dir, "held.txt"))
			s.touch("tool.1.release", "")
			s.waitEvents("UserPromptSubmit one", "PreToolUse", "PostToolUse", "UserPromptSubmit two", "Stop")
			s.waitStatus("idle")
			if got := s.lines("saw.jsonl"); len(got) != 2 || got[0] != `"reaches Claude"` {
				t.Errorf("what reached Claude: %q", got)
			}
		})
	}
}

// In a turn that calls no tool the line is kept until the turn's Stop and then
// begins a turn of its own.
func TestALineInATurnWithoutAToolBeginsATurnAfterItsStop(t *testing.T) {
	s, _ := backgroundLines(t, Session{})
	s.waitStatus("idle")
	s.script("pause")
	s.send("one")
	waitFor(t, filepath.Join(s.dir, "pause.1.started"))
	s.send("two")
	waitFor(t, filepath.Join(s.dir, "held.txt"))
	s.touch("pause.1.release", "")
	s.waitEvents("UserPromptSubmit one", "Stop", "UserPromptSubmit two", "Stop")
}

// A session that waits for a person says so in its record, keeps the lines
// that come in, and goes on when it is answered.
func TestAPermissionWaitShowsInTheRecordAndKeepsTheLines(t *testing.T) {
	s, _ := backgroundLines(t, Session{})
	s.waitStatus("idle")
	s.script("permission Bash")
	s.send("one")
	s.waitStatus("waiting")
	if got := string(waitFor(t, filepath.Join(s.dir, "permission.txt"))); got != "Bash" {
		t.Errorf("the tool it waits for: %q", got)
	}
	s.send("two")
	waitFor(t, filepath.Join(s.dir, "held.txt"))
	s.touch("permission.answer", "allow")
	s.waitEvents("UserPromptSubmit one", "Stop", "UserPromptSubmit two", "Stop")
	if got := string(waitFor(t, filepath.Join(s.dir, "permission.answered"))); got != "allow" {
		t.Errorf("its answer: %q", got)
	}
}

// An interrupted turn fires no Stop; the session is idle again.
func TestAnInterruptedTurnFiresNoStop(t *testing.T) {
	s, _ := backgroundLines(t, Session{})
	s.waitStatus("idle")
	s.script("tool Bash", "text never said")
	s.send("one")
	waitFor(t, filepath.Join(s.dir, "tool.1.started"))
	s.touch("interrupt", "")
	s.waitStatus("idle")
	s.waitEvents("UserPromptSubmit one", "PreToolUse")
	if _, err := os.Stat(filepath.Join(s.dir, "shown.jsonl")); err == nil {
		t.Error("an interrupted turn went on to say its text")
	}
	// It takes the next line as a turn of its own.
	s.send("two")
	s.waitEvents("UserPromptSubmit one", "PreToolUse", "UserPromptSubmit two", "Stop")
}

// A turn that failed ends with StopFailure, with the class of the failure, and
// without Stop.
func TestAFailedTurnEndsWithStopFailureAndItsClass(t *testing.T) {
	s, _ := backgroundLines(t, Session{})
	s.waitStatus("idle")
	s.script("stopfailure rate_limit")
	s.send("one")
	s.waitEvents("UserPromptSubmit one", "StopFailure")
	b, _ := os.ReadFile(s.log)
	if !strings.Contains(string(b), `"error":"rate_limit"`) || strings.Contains(string(b), "\nStop ") {
		t.Errorf("the hooks' log: %s", b)
	}
	s.waitStatus("idle")
}

// A line refused on purpose is not taken: no hook runs for it.
func TestALineRefusedOnPurposeIsNotTaken(t *testing.T) {
	s, _ := backgroundLines(t, Session{})
	s.waitStatus("idle")
	s.touch("refuse", "")
	conn, err := net.Dial("unix", s.record()["messagingSocketPath"].(string))
	if err != nil {
		t.Fatal(err)
	}
	_, _ = conn.Write([]byte(`{"type":"user","message":{"role":"user","content":"refused"}}` + "\n"))
	_, _ = conn.Read(make([]byte, 1)) // it is closed on us: refused
	conn.Close()
	if err := os.Remove(filepath.Join(s.dir, "refuse")); err != nil {
		t.Fatal(err)
	}
	s.send("taken")
	s.waitEvents("UserPromptSubmit taken", "Stop")
}

// MessageDisplay runs for a text of Claude's with the fields Claude Code gives
// it; what the hook gives as displayContent is what is shown, and the transcript
// keeps the text.
func TestMessageDisplayRunsForAWholeText(t *testing.T) {
	s, _ := backgroundLines(t, Session{Transcript: true})
	s.waitStatus("idle")
	s.answer("MessageDisplay", `{"hookSpecificOutput":{"hookEventName":"MessageDisplay","displayContent":"the text\n\nand a note"}}`)
	s.script("text the text")
	s.send("one")
	s.waitEvents("UserPromptSubmit one", "MessageDisplay", "Stop")
	b, _ := os.ReadFile(s.log)
	var call struct {
		ID, Delta string
		Index     int
		Final     bool
	}
	for _, l := range strings.Split(string(b), "\n") {
		if in, ok := strings.CutPrefix(l, "MessageDisplay "); ok {
			var f map[string]any
			_ = json.Unmarshal([]byte(in), &f)
			call.ID, _ = f["message_id"].(string)
			call.Delta, _ = f["delta"].(string)
			call.Final, _ = f["final"].(bool)
			call.Index = int(f["index"].(float64))
		}
	}
	if call.ID == "" || call.Delta != "the text" || call.Index != 0 || !call.Final {
		t.Errorf("the hook's input: %+v", call)
	}
	var shown struct{ Text string }
	if err := json.Unmarshal([]byte(s.lines("shown.jsonl")[0]), &shown); err != nil || shown.Text != "the text\n\nand a note" {
		t.Errorf("what is shown: %q (%v)", s.lines("shown.jsonl"), err)
	}
	tr, _ := filepath.Glob(filepath.Join(s.home, ".claude", "projects", "*", "*.jsonl"))
	if len(tr) != 1 {
		t.Fatalf("transcripts: %v", tr)
	}
	if text, _ := os.ReadFile(tr[0]); !strings.Contains(string(text), `"the text"`) || strings.Contains(string(text), "a note") {
		t.Errorf("the transcript: %s", text)
	}
}

// In a session of claude --bg a text comes in pieces and the hook runs for each,
// with final true for the last alone.
func TestMessageDisplayRunsForEachPieceOfAText(t *testing.T) {
	s, _ := backgroundLines(t, Session{})
	s.waitStatus("idle")
	s.script("pieces 3 one two three four five six")
	s.send("go")
	s.waitEvents("UserPromptSubmit go", "MessageDisplay", "MessageDisplay", "MessageDisplay", "Stop")
	b, _ := os.ReadFile(s.log)
	var got, finals string
	var id string
	for _, l := range strings.Split(string(b), "\n") {
		in, ok := strings.CutPrefix(l, "MessageDisplay ")
		if !ok {
			continue
		}
		var f map[string]any
		_ = json.Unmarshal([]byte(in), &f)
		if i, _ := f["message_id"].(string); id != "" && i != id {
			t.Errorf("the pieces have two message ids: %s %s", id, i)
		} else {
			id = i
		}
		if int(f["index"].(float64)) != len(finals) {
			t.Errorf("index %v after %d pieces", f["index"], len(finals))
		}
		got += f["delta"].(string)
		finals += map[bool]string{true: "T", false: "F"}[f["final"].(bool)]
	}
	if got != "one two three four five six" || finals != "FFT" {
		t.Errorf("the pieces %q, final %q", got, finals)
	}
	var shown struct{ Text string }
	if err := json.Unmarshal([]byte(s.lines("shown.jsonl")[0]), &shown); err != nil || shown.Text != got {
		t.Errorf("what is shown: %q (%v)", s.lines("shown.jsonl"), err)
	}
}

// A systemMessage is shown as rows that begin with the event's name, one for
// each line, and stands in the transcript; Claude is not given it.
func TestASystemMessageIsShownInRowsAndNotGivenToClaude(t *testing.T) {
	s, _ := backgroundLines(t, Session{Transcript: true})
	s.waitStatus("idle")
	s.answer("Stop", `{"systemMessage":"first\r\nsecond\nthird"}`)
	s.answer("UserPromptSubmit", `{"hookSpecificOutput":{"hookEventName":"UserPromptSubmit","additionalContext":"for Claude"}}`)
	s.send("one")
	s.waitEvents("UserPromptSubmit one", "Stop")
	s.waitStatus("idle")
	want := []string{"Stop says: first", "Stop says: second", "Stop says: third"}
	if got := s.lines("notices.txt"); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("the rows %q, want %q", got, want)
	}
	if got := s.lines("saw.jsonl"); len(got) != 1 || strings.Contains(got[0], "says") {
		t.Errorf("what reached Claude: %q", got)
	}
	tr, _ := filepath.Glob(filepath.Join(s.home, ".claude", "projects", "*", "*.jsonl"))
	if len(tr) != 1 {
		t.Fatalf("transcripts: %v", tr)
	}
	if text, _ := os.ReadFile(tr[0]); !strings.Contains(string(text), `"type":"hook_system_message"`) {
		t.Errorf("the transcript: %s", text)
	}
}

// The tool AskUserQuestion that a hook's text asks for is shown as a question and
// waits for its answer, as before.
func TestTheQuestionOfAHookWaitsForItsAnswer(t *testing.T) {
	s := serviceLines(t, Session{})
	s.waitStatus("idle")
	s.answer("UserPromptSubmit", `{"hookSpecificOutput":{"hookEventName":"UserPromptSubmit","additionalContext":"call AskUserQuestion"}}`)
	s.send("one")
	s.waitStatus("waiting")
	if got := string(waitFor(t, filepath.Join(s.dir, "question.txt"))); got != "call AskUserQuestion" {
		t.Errorf("the question: %q", got)
	}
	s.touch("answer.txt", "Later")
	s.waitEvents("UserPromptSubmit one", "PreToolUse", "PostToolUse", "Stop")
	if got := string(waitFor(t, filepath.Join(s.dir, "answered.txt"))); got != "" {
		t.Errorf("what the hook gave after the answer: %q", got)
	}
}

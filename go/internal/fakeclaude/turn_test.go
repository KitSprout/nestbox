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
	records string // the RecordDir
	root    string // where its hook logs and is told what to do
	log     string // each hook call: its event and its input
	calls   string // a file for each hook call, made as it begins, named by its number
	answers string // what the hook does (see hookScript)
	pid     int
}

// everyHook registers each event that a session can run, for sessions of a test
// that have no settings file and no plugin.
var everyHook = func() (out []HookOn) {
	for _, e := range []string{"SessionStart", "SessionEnd", "UserPromptSubmit", "Stop", "StopFailure", "Interrupt",
		"PreToolUse", "PostToolUse", "PermissionRequest", "Notification", "MessageDisplay"} {
		out = append(out, HookOn{Event: e})
	}
	return out
}()

// hookScript is the hook of every session of lines, one file for all: macOS
// examines a program it has not seen for a third of a second, one after the other.
// LINES_OF_TEST names the folder of its session, where it logs its event and input; the
// files of the folder answers say what else it does: <Event>.hold makes it wait for
// <Event>.go, <Event> is what it prints, only for an input that holds the text of
// <Event>.when where that is there, and <Event>.exit is its exit code.
const hookScript = `#!/bin/sh
in=$(cat)
a="$LINES_OF_TEST/answers/$2"
printf '%s %s\n' "$2" "$in" >> "$LINES_OF_TEST/hooks.log"
: > "$LINES_OF_TEST/calls/$(($(wc -l < "$LINES_OF_TEST/hooks.log")))"
if [ -f "$a.hold" ]; then
  while [ -f "$a.hold" ] && [ ! -f "$a.go" ]; do sleep 0.02; done
fi
if [ -f "$a" ]; then
  if [ ! -f "$a.when" ] || printf '%s' "$in" | grep -qF "$(cat "$a.when")"; then cat "$a"; fi
fi
[ -f "$a.exit" ] && exit "$(cat "$a.exit")"
exit 0
`

// hookFile is the file of hookScript; TestMain writes and removes it.
var hookFile string

// newLineSession is what a session of lines needs before it is opened.
func newLineSession(t *testing.T) *lineSession {
	t.Helper()
	root := t.TempDir()
	s := &lineSession{t: t, cwd: t.TempDir(), records: t.TempDir(), root: root, log: filepath.Join(root, "hooks.log"),
		calls: filepath.Join(root, "calls"), answers: filepath.Join(root, "answers")}
	for _, dir := range []string{s.answers, s.calls} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

// setUp writes the control file. The home is a short one: a socket's path may
// hold 103 characters on macOS, and the socket lies in the home.
func (s *lineSession) setUp(c Control) {
	s.t.Helper()
	c.RecordDir = s.records
	home, err := os.MkdirTemp("/tmp", "nbfake")
	if err != nil {
		s.t.Fatal(err)
	}
	s.t.Cleanup(func() { _ = os.RemoveAll(home) })
	s.home = home
	s.exe, s.env = Setup(s.t, c)
	for i, e := range s.env {
		if strings.HasPrefix(e, "HOME=") {
			s.env[i] = "HOME=" + home
		}
	}
}

// session is c with what every session of lines has.
func (s *lineSession) session(c Session) Session {
	c.Dir, c.Command, c.Env, c.Hooks, c.Lines = s.t.TempDir(), []string{hookFile}, []string{"LINES_OF_TEST=" + s.root}, true, true
	if c.Registered == nil {
		c.Registered = everyHook
	}
	return c
}

// serviceLines is a session of a service that takes lines.
func serviceLines(t *testing.T, c Session) *lineSession {
	t.Helper()
	return serviceLinesIn(t, c, nil)
}

// serviceLinesIn is serviceLines with more environment and more arguments.
func serviceLinesIn(t *testing.T, c Session, env []string, args ...string) *lineSession {
	t.Helper()
	s := newLineSession(t)
	c = s.session(c)
	c.IDs = true
	s.setUp(Control{Service: Service{Register: true, Session: &c}})
	s.env = append(s.env, env...)
	cmd, stop := startService(t, s.exe, s.env, s.cwd, t.TempDir(), args...)
	t.Cleanup(stop)
	s.dir = filepath.Join(c.Dir, strconv.Itoa(cmd.Process.Pid))
	waitFor(t, filepath.Join(s.dir, "session-id"))
	return s
}

var shortID = regexp.MustCompile(`^[0-9a-f]{8}$`)

// backgroundLines opens a session with claude --bg and returns it, once it
// takes lines, with what the command printed.
func backgroundLines(t *testing.T, c Session, args ...string) (*lineSession, string) {
	t.Helper()
	s, said := backgroundPrepared(t, c, nil, args...)
	waitFor(t, filepath.Join(s.dir, "ready"))
	return s, said
}

// backgroundPrepared is backgroundLines after prepare, as soon as the command has
// ended.
func backgroundPrepared(t *testing.T, c Session, prepare func(s *lineSession), args ...string) (*lineSession, string) {
	t.Helper()
	s := newLineSession(t)
	c = s.session(c)
	s.setUp(Control{Background: &c, StopWithinMS: 5000})
	if prepare != nil {
		prepare(s)
	}
	t.Cleanup(func() { endBackground(t, c.Dir) })
	out, err := s.run(append([]string{"--bg"}, args...)...)
	if err != nil {
		t.Fatalf("claude --bg: %v %s", err, out)
	}
	said := strings.TrimSpace(out)
	job := said[strings.LastIndex(said, "\n")+1:]
	if !shortID.MatchString(job) {
		t.Fatalf("claude --bg printed %q, which ends with no short id", said)
	}
	s.dir = filepath.Join(c.Dir, "bg", job)
	s.pid = pidOf(s.dir)
	return s, said
}

// run runs the stand-in with args, in the session's world, to its end.
func (s *lineSession) run(args ...string) (string, error) {
	cmd := exec.Command(s.exe, args...)
	cmd.Env, cmd.Dir = s.env, s.cwd
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// endBackground ends the sessions of claude --bg under dir by taking their
// folders away, which ends each by itself, and waits until they are gone. It
// signals nobody: an id that was one of theirs may be another's by now.
func endBackground(t *testing.T, dir string) {
	t.Helper()
	dirs, _ := filepath.Glob(filepath.Join(dir, "bg", "*"))
	for _, d := range dirs {
		pid := pidOf(d)
		for i := 0; i < 50 && os.RemoveAll(d) != nil; i++ { // a session that writes meanwhile
			_ = clock.Sleep(context.Background(), clock.Real(), 20*time.Millisecond)
		}
		if pid != 0 && !within(10*time.Second, func() bool { return !holds(pid) }) {
			t.Errorf("the session %d of claude --bg still runs without its folder", pid)
		}
	}
}

// holds says whether the process pid is a session of claude --bg.
func holds(pid int) bool {
	out, _ := exec.Command("ps", "-o", "args=", "-p", strconv.Itoa(pid)).Output()
	return strings.TrimSpace(string(out)) == strings.Join(heldBy[len(heldBy)-1], " ")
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
	Steer(s.t, s.dir, "turn", strings.Join(lines, "\n"))
}

func (s *lineSession) touch(name, text string) {
	s.t.Helper()
	Steer(s.t, s.dir, name, text)
}

// answer puts a file into the folder that says what the hooks do.
func (s *lineSession) answer(name, text string) {
	s.t.Helper()
	Steer(s.t, s.answers, name, text)
}

// open writes a line and waits until its turn is at the file of that name.
func (s *lineSession) open(text, name string) {
	s.t.Helper()
	s.send(text)
	waitFor(s.t, filepath.Join(s.dir, name))
}

// hold sends lines that are kept, and waits until all are.
func (s *lineSession) hold(lines ...string) {
	s.t.Helper()
	for _, l := range lines {
		s.send(l)
	}
	s.waitHeld(len(lines))
}

func (s *lineSession) waitHeld(n int) {
	s.t.Helper()
	if !within(10*time.Second, func() bool {
		b, _ := os.ReadFile(filepath.Join(s.dir, "held.txt"))
		return string(b) == strconv.Itoa(n)
	}) {
		s.t.Fatalf("%d lines never were held", n)
	}
}

// waitTurns waits until n turns have ended and the session is idle.
func (s *lineSession) waitTurns(n int) {
	s.t.Helper()
	if !within(10*time.Second, func() bool { return len(s.inputs("Stop")) == n }) {
		s.t.Fatalf("%d turns ended, want %d", len(s.inputs("Stop")), n)
	}
	s.waitStatus("idle")
}

// inputs are the inputs that the hook of event was given.
func (s *lineSession) inputs(event string) (out []map[string]any) {
	b, _ := os.ReadFile(s.log)
	for _, l := range strings.Split(string(b), "\n") {
		if in, ok := strings.CutPrefix(l, event+" "); ok {
			var f map[string]any
			if err := json.Unmarshal([]byte(in), &f); err != nil {
				s.t.Fatalf("the input of %s: %v in %s", event, err, in)
			}
			out = append(out, f)
		}
	}
	return out
}

// began is when the hook call of that number began, from 1.
func (s *lineSession) began(call int) time.Time {
	s.t.Helper()
	st, err := os.Stat(filepath.Join(s.calls, strconv.Itoa(call)))
	if err != nil {
		s.t.Fatal(err)
	}
	return st.ModTime()
}

// transcript is the text of the session's transcript.
func (s *lineSession) transcript() string {
	s.t.Helper()
	tr, _ := filepath.Glob(filepath.Join(s.home, ".claude", "projects", "*", "*.jsonl"))
	if len(tr) != 1 {
		s.t.Fatalf("transcripts: %v", tr)
	}
	b, _ := os.ReadFile(tr[0])
	return string(b)
}

// copied is the text of the session's transcript copy.
func (s *lineSession) copied() string {
	s.t.Helper()
	b, err := os.ReadFile(filepath.Join(s.home, ".claude", "child-logs",
		"bridge-transcript-"+strings.TrimSpace(string(waitFor(s.t, filepath.Join(s.dir, "session-id"))))+".jsonl"))
	if err != nil {
		s.t.Fatal(err)
	}
	return string(b)
}

// expected takes the violations recorded so far, which the test's end would
// otherwise report.
func (s *lineSession) expected() []string {
	s.t.Helper()
	v := Violations(s.t, s.records)
	files, _ := filepath.Glob(filepath.Join(s.records, "violations-*.txt"))
	for _, f := range files {
		_ = os.Remove(f)
	}
	return v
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

const reaches = `{"hookSpecificOutput":{"hookEventName":"UserPromptSubmit","additionalContext":"reaches Claude"}}`

// Lines that come in while a tool call runs are kept and taken when the call
// ends, in their order: UserPromptSubmit runs for each, its text reaches Claude, and
// the turn goes on to its own end, with no turn of theirs.
func TestLinesInAToolCallAreTakenInOrderWhenTheCallEnds(t *testing.T) {
	t.Parallel()
	for name, open := range map[string]func(t *testing.T) *lineSession{
		"a session of a service": func(t *testing.T) *lineSession { return serviceLines(t, Session{}) },
		"a session of claude --bg": func(t *testing.T) *lineSession {
			s, _ := backgroundLines(t, Session{})
			return s
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := open(t)
			s.waitStatus("idle")
			s.answer("UserPromptSubmit", reaches)
			s.script("tool Bash")
			s.open("one", "tool.1.started")
			s.waitStatus("busy")
			s.hold("two", "three")
			s.touch("tool.1.release", "")
			s.waitEvents("UserPromptSubmit one", "PreToolUse", "PostToolUse", "UserPromptSubmit two", "UserPromptSubmit three", "Stop")
			s.waitStatus("idle")
			if got := s.lines("saw.jsonl"); len(got) != 3 || got[0] != `"reaches Claude"` {
				t.Errorf("what reached Claude: %q", got)
			}
		})
	}
}

// In a turn that calls no tool the lines are kept until the turn's Stop. Each then
// begins a turn of its own, the first after a pause.
func TestLinesInATurnWithoutAToolBeginTurnsAfterItsStop(t *testing.T) {
	t.Parallel()
	s, _ := backgroundLines(t, Session{})
	s.waitStatus("idle")
	s.script("pause")
	s.open("one", "pause.1.started")
	s.hold("two", "three")
	s.touch("pause.1.release", "")
	s.waitEvents("UserPromptSubmit one", "Stop", "UserPromptSubmit two", "Stop", "UserPromptSubmit three", "Stop")
	// The third call is Stop's, after SessionStart and UserPromptSubmit. A file
	// system may name a time some milliseconds late.
	if gap := s.began(4).Sub(s.began(3)); gap < afterStop-5*time.Millisecond {
		t.Errorf("the turn of the line began %s after Stop", gap)
	}
}

// While the hook of Stop runs the session is busy still, and idle after it.
func TestASessionIsBusyWhileTheHookOfStopRuns(t *testing.T) {
	t.Parallel()
	s, _ := backgroundLines(t, Session{})
	s.waitStatus("idle")
	s.answer("Stop.hold", "")
	s.send("one")
	s.waitEvents("UserPromptSubmit one", "Stop")
	if got := s.record()["status"]; got != "busy" {
		t.Errorf("the session is %v while Stop's hook runs", got)
	}
	s.answer("Stop.go", "")
	s.waitStatus("idle")
}

// A tool call that waits for a person's permission runs PreToolUse and
// PermissionRequest, says so in the record, gives its notification, and keeps the
// lines that come in until it has been permitted and has ended.
func TestAPermissionQuestionHoldsItsToolCallAndTheLines(t *testing.T) {
	t.Parallel()
	s, _ := backgroundLines(t, Session{})
	s.waitStatus("idle")
	s.script("permission Bash", "pause")
	s.send("one")
	s.waitStatus("waiting")
	if got := string(waitFor(t, filepath.Join(s.dir, "permission.txt"))); got != "Bash" {
		t.Errorf("the tool it waits for: %q", got)
	}
	s.waitEvents("UserPromptSubmit one", "PreToolUse", "PermissionRequest")
	s.touch("notify", "")
	s.waitEvents("UserPromptSubmit one", "PreToolUse", "PermissionRequest", "Notification")
	if got := s.inputs("Notification")[0]["notification_type"]; got != "permission_prompt" {
		t.Errorf("the notification: %v", got)
	}
	s.hold("two")
	s.touch("permission.answer", "allow")
	waitFor(t, filepath.Join(s.dir, "pause.1.started"))
	s.waitEvents("UserPromptSubmit one", "PreToolUse", "PermissionRequest", "Notification", "PostToolUse", "UserPromptSubmit two")
	if got := s.record()["status"]; got != "busy" {
		t.Errorf("the session is %v after the permission", got)
	}
	for _, e := range []string{"PreToolUse", "PermissionRequest", "PostToolUse"} {
		if got := s.inputs(e)[0]["tool_name"]; got != "Bash" {
			t.Errorf("%s names the tool %v", e, got)
		}
	}
	s.touch("pause.1.release", "")
	s.waitEvents("UserPromptSubmit one", "PreToolUse", "PermissionRequest", "Notification", "PostToolUse", "UserPromptSubmit two", "Stop")
	s.waitStatus("idle")
}

// An interrupted turn runs Interrupt, with who interrupted it, and no Stop, in
// whatever it waited; it leaves its own result in the transcript copy, and the next
// line begins a turn.
func TestAnInterruptedTurnRunsInterruptAndNoStop(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		script []string
		asks   bool
		until  string
		before []string
	}{
		"in a tool call":    {script: []string{"tool Bash", "text never said"}, until: "tool.1.started", before: []string{"PreToolUse"}},
		"without a tool":    {script: []string{"pause", "text never said"}, until: "pause.1.started"},
		"at a permission":   {script: []string{"permission Bash", "text never said"}, until: "permission.txt", before: []string{"PreToolUse", "PermissionRequest"}},
		"at its own choice": {asks: true, until: "question.txt", before: []string{"PreToolUse"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := serviceLines(t, Session{Turns: true})
			s.waitStatus("idle")
			if c.asks {
				s.answer("UserPromptSubmit", `{"hookSpecificOutput":{"hookEventName":"UserPromptSubmit","additionalContext":"call AskUserQuestion"}}`)
			} else {
				s.script(c.script...)
			}
			s.open("one", c.until)
			s.touch("interrupt", "")
			want := append(append([]string{"UserPromptSubmit one"}, c.before...), "Interrupt")
			s.waitEvents(want...)
			s.waitStatus("idle")
			s.waitEvents(want...) // and nothing after it
			if got := s.inputs("Interrupt")[0]["source"]; got != "user" {
				t.Errorf("who interrupted it: %v", got)
			}
			if _, err := os.Stat(filepath.Join(s.dir, "shown.jsonl")); err == nil {
				t.Error("an interrupted turn went on to say its text")
			}
			if got := s.copied(); !strings.Contains(got, "error_during_execution") || strings.Contains(got, `"subtype":"success"`) {
				t.Errorf("the transcript copy: %s", got)
			}
			_ = os.Remove(filepath.Join(s.answers, "UserPromptSubmit"))
			s.send("two")
			s.waitEvents(append(want, "UserPromptSubmit two", "Stop")...)
		})
	}
}

// An interrupt left from before is not one of the turn that begins.
func TestAnInterruptFromBeforeATurnIsNotItsOwn(t *testing.T) {
	t.Parallel()
	s, _ := backgroundLines(t, Session{})
	s.waitStatus("idle")
	s.touch("interrupt", "")
	s.script("text said")
	s.send("one")
	s.waitEvents("UserPromptSubmit one", "MessageDisplay", "Stop")
}

// A turn that failed ends with StopFailure, with the class of the failure,
// without Stop and without the result of a good one.
func TestAFailedTurnEndsWithStopFailureAndItsClass(t *testing.T) {
	t.Parallel()
	s := serviceLines(t, Session{Turns: true})
	s.waitStatus("idle")
	s.script("stopfailure rate_limit")
	s.send("one")
	s.waitEvents("UserPromptSubmit one", "StopFailure")
	s.waitStatus("idle")
	if got := s.inputs("StopFailure")[0]["error"]; got != "rate_limit" {
		t.Errorf("the class: %v", got)
	}
	s.waitEvents("UserPromptSubmit one", "StopFailure")
	if got := s.copied(); strings.Contains(got, `"type":"result"`) {
		t.Errorf("the transcript copy has a result: %s", got)
	}
}

// A script that is empty or whose last line is not ended is still being written:
// the turn that begins leaves it, and the next takes the whole of it.
func TestAHalfWrittenScriptIsLeftInPlace(t *testing.T) {
	t.Parallel()
	s, _ := backgroundLines(t, Session{})
	s.waitStatus("idle")
	for i, half := range []string{"", "text whole\ntext ha"} {
		if err := os.WriteFile(filepath.Join(s.dir, "turn"), []byte(half), 0o600); err != nil {
			t.Fatal(err)
		}
		s.send("one")
		s.waitTurns(i + 1)
		if b, err := os.ReadFile(filepath.Join(s.dir, "turn")); err != nil || string(b) != half {
			t.Errorf("the script %q is %q now (%v)", half, b, err)
		}
	}
	if got := s.lines("shown.jsonl"); len(got) != 0 {
		t.Errorf("half a script was played: %q", got)
	}
	s.script("text whole", "text half")
	s.send("two")
	s.waitEvents("UserPromptSubmit one", "Stop", "UserPromptSubmit one", "Stop",
		"UserPromptSubmit two", "MessageDisplay", "MessageDisplay", "Stop")
}

// A line refused on purpose is not taken: no hook runs for it.
func TestALineRefusedOnPurposeIsNotTaken(t *testing.T) {
	t.Parallel()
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

// shown is the text of the last answer as the user sees it.
func (s *lineSession) shown() string {
	s.t.Helper()
	var f struct{ Text string }
	l := s.lines("shown.jsonl")
	if len(l) == 0 {
		s.t.Fatal("nothing is shown")
	}
	if err := json.Unmarshal([]byte(l[len(l)-1]), &f); err != nil {
		s.t.Fatal(err)
	}
	return f.Text
}

func display(text string) string {
	b, _ := json.Marshal(map[string]any{"hookSpecificOutput": map[string]string{"hookEventName": "MessageDisplay", "displayContent": text}})
	return string(b)
}

// MessageDisplay runs for a text of Claude's with the fields Claude Code gives
// it; what the hook gives as displayContent is what is shown, and the transcript
// keeps the text under the id that the hook was given.
func TestMessageDisplayRunsForAWholeText(t *testing.T) {
	t.Parallel()
	s, _ := backgroundLines(t, Session{Transcript: true})
	s.waitStatus("idle")
	s.answer("MessageDisplay", display("the text\n\nand a note"))
	s.script("text the text")
	s.send("one")
	s.waitEvents("UserPromptSubmit one", "MessageDisplay", "Stop")
	in := s.inputs("MessageDisplay")[0]
	id, _ := in["message_id"].(string)
	if id == "" || in["delta"] != "the text" || in["index"] != 0.0 || in["final"] != true {
		t.Errorf("the hook's input: %v", in)
	}
	if got := s.shown(); got != "the text\n\nand a note" {
		t.Errorf("what is shown: %q", got)
	}
	if text := s.transcript(); !strings.Contains(text, `"the text"`) || strings.Contains(text, "a note") || !strings.Contains(text, `"id":"`+id+`"`) {
		t.Errorf("the transcript: %s", text)
	}
}

// In a session of claude --bg a text comes in pieces and the hook runs for each,
// with final true for the last alone. Each answer takes the place of its own piece.
func TestMessageDisplayRunsForEachPieceOfAText(t *testing.T) {
	t.Parallel()
	const text = "one two three four five six"
	for name, c := range map[string]struct{ when, shown string }{
		"no answer":                  {"", text},
		"an answer to the last":      {`"final":true`, "one two three four in its place"},
		"an answer to each but that": {`"final":false`, "in its placein its placefive six"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, _ := backgroundLines(t, Session{})
			s.waitStatus("idle")
			if c.when != "" {
				s.answer("MessageDisplay.when", c.when)
				s.answer("MessageDisplay", display("in its place"))
			}
			s.script("pieces 3 " + text)
			s.send("go")
			s.waitEvents("UserPromptSubmit go", "MessageDisplay", "MessageDisplay", "MessageDisplay", "Stop")
			got, finals := "", ""
			for i, in := range s.inputs("MessageDisplay") {
				if in["message_id"] != s.inputs("MessageDisplay")[0]["message_id"] || in["index"] != float64(i) {
					t.Errorf("piece %d: %v", i, in)
				}
				got += in["delta"].(string)
				finals += map[bool]string{true: "T", false: "F"}[in["final"].(bool)]
			}
			if got != text || finals != "FFT" {
				t.Errorf("the pieces %q, final %q", got, finals)
			}
			if s.shown() != c.shown {
				t.Errorf("what is shown: %q", s.shown())
			}
		})
	}
}

// A hook that fails, or whose answer Claude Code would not read, changes nothing
// of what is shown, reaches Claude with nothing and shows no notice.
func TestTheAnswerOfAHookThatFailedDoesNotCount(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		exit, extra string
		violations  int
	}{
		"exit 1":        {exit: "1"},
		"a wrong shape": {extra: `,"unknown":1`, violations: 2},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, _ := backgroundLines(t, Session{})
			s.waitStatus("idle")
			for event, key := range map[string]string{"MessageDisplay": "displayContent", "UserPromptSubmit": "additionalContext"} {
				s.answer(event, `{"systemMessage":"m","hookSpecificOutput":{"hookEventName":"`+event+`","`+key+`":"not this"`+c.extra+`}}`)
				if c.exit != "" {
					s.answer(event+".exit", c.exit)
				}
			}
			s.script("text the text")
			s.send("one")
			s.waitEvents("UserPromptSubmit one", "MessageDisplay", "Stop")
			if got := s.shown(); got != "the text" {
				t.Errorf("what is shown: %q", got)
			}
			if got := append(s.lines("saw.jsonl"), s.lines("notices.txt")...); len(got) != 0 {
				t.Errorf("what came of the answers: %q", got)
			}
			if v := s.expected(); len(v) != c.violations {
				t.Errorf("violations: %q", v)
			}
		})
	}
}

// A systemMessage is shown as rows that begin with the event's name, one for
// each line, and stands in the transcript; Claude is not given it.
func TestASystemMessageIsShownInRowsAndNotGivenToClaude(t *testing.T) {
	t.Parallel()
	s, _ := backgroundLines(t, Session{Transcript: true})
	s.waitStatus("idle")
	s.answer("Stop", `{"systemMessage":"first\r\nsecond\nthird"}`)
	s.answer("UserPromptSubmit", reaches)
	s.send("one")
	s.waitEvents("UserPromptSubmit one", "Stop")
	s.waitStatus("idle")
	want := []string{"Stop says: first", "Stop says: second", "Stop says: third"}
	if got := s.lines("notices.txt"); !slices.Equal(got, want) {
		t.Errorf("the rows %q, want %q", got, want)
	}
	if got := s.lines("saw.jsonl"); len(got) != 1 || strings.Contains(got[0], "says") {
		t.Errorf("what reached Claude: %q", got)
	}
	if text := s.transcript(); !strings.Contains(text, `"type":"hook_system_message"`) {
		t.Errorf("the transcript: %s", text)
	}
}

// A text of a hook's above 10,000 characters is cut to the path of a file with the
// whole and a preview, and recorded, since no test should mean to send one.
func TestALongTextOfAHookIsCutAndRecorded(t *testing.T) {
	t.Parallel()
	s, _ := backgroundLines(t, Session{})
	s.waitStatus("idle")
	fits, long := strings.Repeat("a", 10_000), strings.Repeat("b", 10_001)
	s.answer("UserPromptSubmit", `{"systemMessage":"`+fits+`","hookSpecificOutput":{"hookEventName":"UserPromptSubmit","additionalContext":"`+long+`"}}`)
	s.answer("Stop", `{"systemMessage":"`+long+`"}`)
	s.send("one")
	s.waitEvents("UserPromptSubmit one", "Stop")
	s.waitStatus("idle")
	var saw string
	if err := json.Unmarshal([]byte(s.lines("saw.jsonl")[0]), &saw); err != nil {
		t.Fatal(err)
	}
	path, preview, _ := strings.Cut(saw, "\n")
	if whole, err := os.ReadFile(path); err != nil || string(whole) != long || preview != long[:2_000] {
		t.Errorf("what reached Claude: %d characters, the path %q (%v) and %d of a preview", len(saw), path, err, len(preview))
	}
	rows := s.lines("notices.txt")
	if len(rows) != 3 || rows[0] != "UserPromptSubmit says: "+fits || rows[2] != "Stop says: "+long[:2_000] {
		t.Errorf("%d rows of notices", len(rows))
	}
	if v := s.expected(); len(v) != 2 || !strings.Contains(v[0], "UserPromptSubmit: additionalContext has 10001") ||
		!strings.Contains(v[1], "Stop: systemMessage has 10001") {
		t.Errorf("violations: %q", v)
	}
}

// The tool AskUserQuestion that a hook's text asks for is shown as a question and
// waits for its answer. A line that comes meanwhile is taken when the call ends.
func TestTheQuestionOfAHookWaitsForItsAnswerAndHoldsTheLines(t *testing.T) {
	t.Parallel()
	s := serviceLines(t, Session{})
	s.waitStatus("idle")
	s.answer("UserPromptSubmit.when", `"prompt":"one"`)
	s.answer("UserPromptSubmit", `{"hookSpecificOutput":{"hookEventName":"UserPromptSubmit","additionalContext":"call AskUserQuestion"}}`)
	s.answer("PostToolUse", `{"hookSpecificOutput":{"hookEventName":"PostToolUse","additionalContext":"brought"}}`)
	s.send("one")
	s.waitStatus("waiting")
	if got := string(waitFor(t, filepath.Join(s.dir, "question.txt"))); got != "call AskUserQuestion" {
		t.Errorf("the question: %q", got)
	}
	s.touch("notify", "")
	s.waitEvents("UserPromptSubmit one", "PreToolUse", "Notification")
	s.hold("two")
	s.touch("answer.txt", "Later")
	s.waitEvents("UserPromptSubmit one", "PreToolUse", "Notification", "PostToolUse", "UserPromptSubmit two", "Stop")
	if got := string(waitFor(t, filepath.Join(s.dir, "answered.txt"))); got != "brought" {
		t.Errorf("what the hook gave after the answer: %q", got)
	}
}

// A turn of the user's holds the lines that come in and follows its script as one
// of a line does, and does not begin beside another.
//
//gate:slow it starts the stand-in as processes and steers them through three turns; the time follows the host's load
func TestATurnOfTheUsersHoldsLinesAndRunsAlone(t *testing.T) {
	t.Parallel()
	s := serviceLines(t, Session{Turns: true, Transcript: true})
	s.waitStatus("idle")
	ask := func(name string) {
		t.Helper()
		if err := writeRequest(filepath.Join(s.dir, name+".in"), []byte("{}")); err != nil {
			t.Fatal(err)
		}
	}
	s.script("tool Bash", "pause")
	ask("mine")
	waitFor(t, filepath.Join(s.dir, "tool.1.started"))
	if got := s.record()["status"]; got != "busy" {
		t.Errorf("the session is %v in a turn of the user's", got)
	}
	s.hold("two")
	s.touch("tool.1.release", "")
	waitFor(t, filepath.Join(s.dir, "pause.2.started"))
	s.hold("three")
	s.script("tool Read")
	s.touch("pause.2.release", "")
	waitFor(t, filepath.Join(s.dir, "tool.3.started")) // the turn of the line kept
	ask("next")
	s.touch("tool.3.release", "")
	waitFor(t, filepath.Join(s.dir, "next.out"))
	s.waitEvents("UserPromptSubmit mine", "PreToolUse", "PostToolUse", "UserPromptSubmit two", "Stop",
		"UserPromptSubmit three", "PreToolUse", "PostToolUse", "Stop", "UserPromptSubmit next", "Stop")
	s.waitStatus("idle")
}

// The prompt of a turn stands in the transcript only once its hook has run: a line
// with the marks of one from outside, the message of claude --bg as the user's own.
func TestThePromptsRecordComesAfterItsHook(t *testing.T) {
	t.Parallel()
	prompts := func(s *lineSession) (out []string) {
		for _, l := range strings.Split(s.transcript(), "\n") {
			if strings.Contains(l, `"type":"user"`) {
				out = append(out, l)
			}
		}
		return out
	}
	s, _ := backgroundPrepared(t, Session{Transcript: true}, func(s *lineSession) { s.answer("UserPromptSubmit.hold", "") },
		"--name", "a title", "the first message")
	s.waitEvents("UserPromptSubmit the first message")
	if got := prompts(s); len(got) != 0 {
		t.Errorf("before its hook has ended the transcript has %q", got)
	}
	s.answer("UserPromptSubmit.go", "")
	s.waitStatus("idle")
	s.send("a line")
	s.waitEvents("UserPromptSubmit the first message", "Stop", "UserPromptSubmit a line", "Stop")
	got := prompts(s)
	outside := func(l string) bool {
		return strings.Contains(l, `"isMeta":true`) && strings.Contains(l, `"promptSource":"system"`)
	}
	if len(got) != 2 || !strings.Contains(got[0], "the first message") || outside(got[0]) || !strings.Contains(got[1], "a line") || !outside(got[1]) {
		t.Errorf("the prompts in the transcript: %q", got)
	}
}

// A permission that is refused ends its turn as interrupted, and the line that came
// meanwhile begins a turn of its own right after it.
func TestARefusedPermissionInterruptsTheTurnAndTheLineBeginsTheNext(t *testing.T) {
	t.Parallel()
	s, _ := backgroundLines(t, Session{})
	s.waitStatus("idle")
	s.script("permission Bash", "text never said")
	s.send("one")
	s.waitStatus("waiting")
	s.hold("two")
	s.touch("permission.answer", "deny")
	s.waitEvents("UserPromptSubmit one", "PreToolUse", "PermissionRequest", "Interrupt", "UserPromptSubmit two", "Stop")
	s.waitStatus("idle")
}

// A session that skips permission questions takes a line only where its settings let it
// in; one switched to that mode goes by the same.
func TestASessionThatSkipsPermissionQuestionsTakesALineOnlyWithTheSettingForIt(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		settings, mode string
		takes          bool
	}{
		"asks":          {settings: `{}`, takes: true},
		"holds":         {settings: `{"crossSessionInbound": "hold"}`},
		"skips":         {settings: `{}`, mode: "bypassPermissions"},
		"skips, let in": {settings: `{"crossSessionInbound": "accept"}`, mode: "bypassPermissions", takes: true},
		"skips no more": {settings: `{}`, mode: "default", takes: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			args := []string{"--settings", c.settings}
			if c.mode != "" && c.mode != "default" {
				args = append(args, "--permission-mode", c.mode)
			}
			s := serviceLinesIn(t, Session{}, nil, args...)
			s.waitStatus("idle")
			if c.mode == "default" {
				s.touch("mode", c.mode)
			}
			s.send("one")
			if !c.takes {
				waitFor(t, filepath.Join(s.dir, "keptout.jsonl"))
				s.waitEvents()
				return
			}
			s.waitEvents("UserPromptSubmit one", "Stop")
			if c.mode != "" {
				if got := s.inputs("Stop")[0]["permission_mode"]; got != c.mode {
					t.Errorf("the hooks are told the mode %v", got)
				}
			}
		})
	}
}

func TestAClearedSessionGoesOnUnderAnotherIDAtTheSameSocket(t *testing.T) {
	t.Parallel()
	s := serviceLines(t, Session{})
	s.waitStatus("idle")
	before := s.record()
	s.send("one")
	s.waitEvents("UserPromptSubmit one", "Stop")
	s.touch("clear", "")
	s.waitEvents("UserPromptSubmit one", "Stop", "SessionEnd", "SessionStart")
	s.waitStatus("idle")
	after := s.record()
	if after["sessionId"] == before["sessionId"] || after["messagingSocketPath"] != before["messagingSocketPath"] {
		t.Fatalf("before %v, after %v", before, after)
	}
	s.send("two")
	s.waitEvents("UserPromptSubmit one", "Stop", "SessionEnd", "SessionStart", "UserPromptSubmit two", "Stop")
}

// A question that stands when the service is stopped stands again in the session that the
// next one takes up: its answer runs the tool's hooks, and an empty prompt after them.
func TestAQuestionStandsAgainOnceItsSessionIsTakenUp(t *testing.T) {
	t.Parallel()
	s := newLineSession(t)
	c := s.session(Session{Readopt: true})
	c.IDs = true
	s.setUp(Control{Service: Service{Register: true, Session: &c}})
	start := func() *exec.Cmd {
		cmd, stop := startService(t, s.exe, s.env, s.cwd, t.TempDir())
		t.Cleanup(stop)
		s.dir, s.pid = filepath.Join(c.Dir, strconv.Itoa(cmd.Process.Pid)), 0
		waitFor(t, filepath.Join(s.dir, "session-id"))
		return cmd
	}
	first := start()
	s.waitStatus("idle")
	s.answer("UserPromptSubmit", `{"hookSpecificOutput":{"hookEventName":"UserPromptSubmit","additionalContext":"call AskUserQuestion once, with the question \"web: 1 message waiting.\" and two options"}}`)
	s.answer("UserPromptSubmit.when", "one")
	s.open("one", "question.txt")
	_ = first.Process.Signal(syscall.SIGINT)
	_ = first.Wait()
	_ = os.RemoveAll(filepath.Join(s.home, ".claude", "sessions")) // of the process that ended
	before := []string{"UserPromptSubmit one", "PreToolUse", "SessionEnd"}
	s.waitEvents(before...)
	start()
	waitFor(t, filepath.Join(s.dir, "question.txt"))
	s.waitStatus("waiting")
	s.touch("answer.txt", "Later")
	s.waitEvents(append(before, "SessionStart", "PreToolUse", "PostToolUse", "UserPromptSubmit", "Stop")...)
	s.waitStatus("idle")
	if got := s.inputs("SessionStart")[1]["source"]; got != "resume" {
		t.Errorf("it starts again by %v", got)
	}
	answers, _ := s.inputs("PostToolUse")[0]["tool_response"].(map[string]any)["answers"].(map[string]any)
	if answers["web: 1 message waiting."] != "Later" {
		t.Errorf("the answers: %v", answers)
	}
}

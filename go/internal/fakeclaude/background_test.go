package fakeclaude

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"nestbox/internal/clock"
)

func alive(pid int) bool { return pid > 0 && syscall.Kill(pid, 0) == nil }

// claude --bg opens a session that outlives the command, prints its short id,
// which is jobId in the session's record and the start of its whole id, ignores
// --session-id and says so, and takes the message as its first turn.
func TestBackgroundOpensASessionWithItsMessageAndPrintsItsShortID(t *testing.T) {
	t.Parallel()
	s, said := backgroundLines(t, Session{Transcript: true}, "--remote-control", "--name", "a title", "--session-id", "cse_mine", "the first message")
	if !strings.Contains(said, "--session-id") {
		t.Errorf("it does not say that --session-id is ignored: %q", said)
	}
	s.waitEvents("UserPromptSubmit the first message", "Stop")
	s.waitStatus("idle")
	s.waitBridge()
	r := s.record()
	job := filepath.Base(s.dir)
	if r["jobId"] != job || !strings.HasPrefix(r["sessionId"].(string), job+"-") {
		t.Errorf("the record: %v, for the short id %s", r, job)
	}
	if strings.Contains(r["sessionId"].(string), "cse_mine") {
		t.Errorf("the session took the id it was given: %v", r)
	}
	if got := s.inputs("SessionStart")[0]["session_id"]; got != r["sessionId"] {
		t.Errorf("the hooks are given the id %v, the record %v", got, r["sessionId"])
	}
	if text := s.transcript(); !strings.Contains(text, `"customTitle":"a title"`) {
		t.Errorf("its title is not in its transcript: %s", text)
	}
	// It stays after the command that opened it.
	if !alive(s.pid) {
		t.Error("the session ended with the command")
	}
}

// Neither the command line of a session of claude --bg nor that of a process above
// it names the session: they are those of the real one.
func TestTheCommandLinesOfABackgroundSessionDoNotNameIt(t *testing.T) {
	t.Parallel()
	s, _ := backgroundLines(t, Session{}, "--remote-control", "--name", "a title", "the first message")
	pid := s.pid
	for i := len(heldBy) - 1; i >= 0; i-- {
		out, err := exec.Command("ps", "-ww", "-o", "args=", "-p", strconv.Itoa(pid)).Output()
		if got := strings.TrimSpace(string(out)); err != nil || got != strings.Join(heldBy[i], " ") {
			t.Fatalf("the command line of %d is %q (%v), want %q", pid, got, err, heldBy[i])
		}
		if pid, err = parentOf(pid); err != nil {
			t.Fatal(err)
		}
	}
}

// The short id is printed without waiting for the hook of SessionStart.
func TestTheShortIDDoesNotWaitForTheHookOfSessionStart(t *testing.T) {
	t.Parallel()
	s, _ := backgroundPrepared(t, Session{}, func(s *lineSession) { s.answer("SessionStart.hold", "") })
	if _, err := os.Stat(filepath.Join(s.dir, "ready")); err == nil {
		t.Error("the session was ready before its hook had ended")
	}
	s.answer("SessionStart.go", "")
	s.waitStatus("idle")
}

// waitBridge waits until the record has the session's id at the backend.
func (s *lineSession) waitBridge() {
	s.t.Helper()
	if !within(10*time.Second, func() bool { return s.record()["bridgeSessionId"] != "" }) {
		s.t.Fatalf("no bridge session: %v", s.record())
	}
}

// The record is there before the hook of SessionStart ends, its id at the backend
// follows, and a line that comes meanwhile begins no turn before the message has: with
// none, once the hook has ended. With LateRecord there is no record before that.
func TestTheRecordComesBeforeTheHookOfSessionStart(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		args []string
		want []string
	}{
		{"a message", []string{"--remote-control", "--name", "a title", "the message"},
			[]string{"UserPromptSubmit the message", "Stop", "UserPromptSubmit a line", "Stop"}},
		{"none", []string{"--remote-control"}, []string{"UserPromptSubmit a line", "Stop"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s, _ := backgroundPrepared(t, Session{}, func(s *lineSession) { s.answer("SessionStart.hold", "") }, c.args...)
			if got := s.record()["bridgeSessionId"]; got != "" {
				t.Errorf("bridgeSessionId %v at once", got)
			}
			s.send("a line")
			s.waitHeld(1)
			s.waitBridge()
			if _, err := os.Stat(filepath.Join(s.dir, "ready")); err == nil {
				t.Error("the hook had ended by then")
			}
			s.answer("SessionStart.go", "")
			s.waitEvents(c.want...)
		})
	}
	t.Run("late", func(t *testing.T) {
		t.Parallel()
		s, _ := backgroundPrepared(t, Session{LateRecord: true}, func(s *lineSession) { s.answer("SessionStart.hold", "") })
		_ = clock.Sleep(context.Background(), clock.Real(), 200*time.Millisecond) // nothing is to come
		if r, _ := filepath.Glob(filepath.Join(s.home, ".claude", "sessions", "*.json")); len(r) != 0 {
			t.Errorf("records before the hook has ended: %v", r)
		}
		s.answer("SessionStart.go", "")
		s.waitStatus("idle")
	})
}

// Without Remote Control the session has no bridge session, and without a message
// no turn begins.
func TestBackgroundWithoutRemoteControlHasNoBridgeSession(t *testing.T) {
	t.Parallel()
	s, _ := backgroundLines(t, Session{})
	s.waitStatus("idle")
	if got := s.record()["bridgeSessionId"]; got != "" {
		t.Errorf("bridgeSessionId %v", got)
	}
	if ev := s.events(); len(ev) != 1 || ev[0] != "SessionStart" {
		t.Errorf("the hooks ran as %q with no message", ev)
	}
}

// The arguments of claude --bg are read by the help of claude: an option it does
// not have and a settings file that is not there are refused, an option takes what
// the help says, and what the stand-in does not do is not passed over.
func TestTheArgumentsOfBackgroundAreReadByTheHelp(t *testing.T) {
	t.Parallel()
	missing := filepath.Join(t.TempDir(), "none.json")
	for _, c := range []struct {
		args             []string
		refused, unbuilt string
		want             bgOpts
	}{
		{args: []string{"--bg", "--remote-control", "--name", "n", "hello"}, want: bgOpts{name: "n", message: "hello", remote: true}},
		{args: []string{"--background", "-n", "n", "--debug-file=/d", "hello", "--session-id", "x"},
			want: bgOpts{name: "n", debug: "/d", message: "hello", sessionID: true}},
		{args: []string{"--bg", "--permission-mode", "plan", "hello"}, want: bgOpts{mode: "plan", message: "hello"}},
		{args: []string{"--bg", "--settings", `{"hooks":{}}`, "hello"}, want: bgOpts{settings: `{"hooks":{}}`, message: "hello"}},
		{args: []string{"--bg", "--remote-control", "box", "hello"}, want: bgOpts{remote: true, message: "hello"}},
		{args: []string{"--bg", "--remote-control", "hello"}, want: bgOpts{remote: true}}, // the name
		{args: []string{"--bg", "--add-dir", "/a", "hello"}},                              // both are folders
		{args: []string{"--bg", "--titel", "n", "hello"}, refused: "error: unknown option '--titel'"},
		{args: []string{"--bg", "hello", "--name"}, refused: "--name has no value"},
		{args: []string{"--bg", "--settings", missing, "hello"}, refused: "no such file"},
		{args: []string{"--bg", "--settings", "{", "hello"}, refused: "--settings"},
		{args: []string{"--bg", "--resume", "0a1b2c3d", "hello"}, unbuilt: "--resume"},
		{args: []string{"--bg", "-r", "0a1b2c3d"}, unbuilt: "-r"},
		{args: []string{"--bg", "hello", "again"}, unbuilt: "more than one message"},
	} {
		got, refused, unbuilt := parseBg(claudeHelpText, c.args)
		if (refused != "") != (c.refused != "") || !strings.Contains(refused, c.refused) || unbuilt != c.unbuilt {
			t.Errorf("%q: refused %q, not built %q", c.args, refused, unbuilt)
		}
		if refused+unbuilt == "" && got != c.want {
			t.Errorf("%q is read as %+v", c.args, got)
		}
	}
}

// Refused, claude --bg opens nothing and ends with 1; what is not built into the
// stand-in is a violation besides.
func TestBackgroundRefusedOpensNoSession(t *testing.T) {
	t.Parallel()
	s := newLineSession(t)
	c := s.session(Session{})
	s.setUp(Control{Background: &c})
	t.Cleanup(func() { endBackground(t, c.Dir) })
	for option, violations := range map[string]int{"--titel": 0, "--resume": 1} {
		out, err := s.run("--bg", option, "x", "hello")
		if ended, ok := err.(*exec.ExitError); !ok || ended.ExitCode() != 1 || option == "--titel" && out != "error: unknown option '--titel'\n" {
			t.Errorf("%s: %v %q", option, err, out)
		}
		if v := s.expected(); len(v) != violations {
			t.Errorf("%s: violations %q", option, v)
		}
	}
	if dirs, _ := os.ReadDir(filepath.Join(c.Dir, "bg")); len(dirs) != 0 {
		t.Errorf("sessions: %v", dirs)
	}
}

// claude stop <id> ends and archives the session: once it returns, the hook of
// SessionEnd has run, however long it took, and the process is gone.
func TestStopEndsASessionOfBackground(t *testing.T) {
	t.Parallel()
	s, _ := backgroundLines(t, Session{}, "--remote-control", "--name", "a title", "hello")
	s.waitEvents("UserPromptSubmit hello", "Stop")
	s.waitStatus("idle")
	s.answer("SessionEnd.hold", "")
	go func() {
		_ = clock.Sleep(context.Background(), clock.Real(), 300*time.Millisecond)
		_ = os.Remove(filepath.Join(s.answers, "SessionEnd.hold"))
	}()
	out, err := s.run("stop", filepath.Base(s.dir))
	if err != nil {
		t.Fatalf("claude stop: %v %s", err, out)
	}
	if alive(s.pid) {
		t.Error("the session still runs")
	}
	s.waitEvents("UserPromptSubmit hello", "Stop", "SessionEnd")
	if _, err := s.run("stop", "00000000"); err == nil {
		t.Error("claude stop of an id that no session has ended well")
	}
}

// claude stop of a session that goes on ends with 1 and says so.
//
//gate:slow it starts the stand-in as processes and waits for one that does not end; the time follows the host's load
func TestStopFailsWhereTheSessionGoesOn(t *testing.T) {
	t.Parallel()
	s, _ := backgroundLines(t, Session{})
	s.waitStatus("idle")
	s.answer("SessionEnd.hold", "")
	s.env = append(s.env, EnvControl+"="+s.stopWithin(200))
	out, err := s.run("stop", filepath.Base(s.dir))
	if ended, ok := err.(*exec.ExitError); !ok || ended.ExitCode() != 1 || !strings.Contains(out, "still runs") {
		t.Errorf("claude stop: %v %q", err, out)
	}
	if !alive(s.pid) {
		t.Error("the session ended")
	}
	s.answer("SessionEnd.go", "")
}

// stopWithin is a control file in which claude stop waits that many milliseconds.
func (s *lineSession) stopWithin(ms int) string {
	s.t.Helper()
	path := filepath.Join(s.t.TempDir(), "control.json")
	Write(s.t, path, Control{RecordDir: s.records, StopWithinMS: ms, Background: &Session{Dir: filepath.Dir(filepath.Dir(s.dir))}})
	return path
}

// Archived in the app, a session of --bg goes on: its record has no bridge session
// any more and says of its turn what it said, its debug log tells it once, and it
// still takes a line.
func TestArchivedInTheAppASessionOfBackgroundGoesOn(t *testing.T) {
	t.Parallel()
	debug := filepath.Join(t.TempDir(), "debug.log")
	s, _ := backgroundLines(t, Session{}, "--remote-control", "--debug-file", debug)
	s.waitStatus("idle")
	s.waitBridge()
	s.script("permission Bash")
	s.open("one", "permission.txt")
	s.touch("archive", "")
	if !within(10*time.Second, func() bool { return s.record()["bridgeSessionId"] == "" }) {
		t.Fatalf("the record after: %v", s.record())
	}
	if got := s.record()["status"]; got != "waiting" {
		t.Errorf("archived at a question the session is %v", got)
	}
	s.touch("permission.answer", "allow")
	s.waitTurns(1)
	s.send("still there")
	s.waitTurns(2)
	if got := s.record()["bridgeSessionId"]; got != "" {
		t.Errorf("bridgeSessionId after another turn: %v", got)
	}
	const says = "this session was ended or archived from another device or app (code 4090)\n"
	if log := waitForAll(t, debug, says); strings.Count(log, says) != 1 {
		t.Errorf("the debug log: %s", log)
	}
	if !alive(s.pid) {
		t.Error("the session ended when it was archived")
	}
}

// A turn's status and the app's archiving change one record: neither undoes the
// other when they come together. The race detector sees where they do not share a
// lock.
func TestAStatusAndAnArchivingAtOnceBothStandInTheRecord(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	cv := &session{job: "0a1b2c3d", local: "0a1b2c3d-1", bridge: "cse_a", socket: "/s"}
	turn := make(chan struct{})
	go func() {
		defer close(turn)
		for range 50 {
			cv.status("busy")
			cv.status("waiting")
		}
	}()
	cv.archiveInApp()
	<-turn
	b, err := os.ReadFile(recordPath())
	var r map[string]any
	if err != nil || json.Unmarshal(b, &r) != nil || r["status"] != "waiting" || r["bridgeSessionId"] != "" {
		t.Errorf("the record: %s (%v)", b, err)
	}
}

// What the race detector says in a session of claude --bg goes to a file beside the
// records, and the test's end reports it.
func TestARaceInABackgroundSessionIsReported(t *testing.T) {
	t.Parallel()
	s, _ := backgroundLines(t, Session{})
	if err := writeRequest(filepath.Join(s.dir, "run.env.in"), []byte(`printf %s "$GORACE"`)); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(s.records, raceLog)
	if got := string(waitFor(t, filepath.Join(s.dir, "run.env.out"))); got != "atexit_sleep_ms=0 log_path="+log {
		t.Errorf("the race detector's options: %q", got)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, raceLog+".12"), []byte("a race"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := raceReports(t, dir); len(got) != 1 || got[0] != "a race" {
		t.Errorf("the reports: %q", got)
	}
}

// Held until a file is there, claude --bg has written its record and opened nothing.
func TestACommandIsHeldAfterItsRecordUntilItsFileIsThere(t *testing.T) {
	t.Parallel()
	s := newLineSession(t)
	c, file := s.session(Session{}), filepath.Join(t.TempDir(), "go")
	s.setUp(Control{Background: &c, HoldUntil: map[string]string{"background": file}})
	t.Cleanup(func() { endBackground(t, c.Dir) })
	done := make(chan error, 1)
	go func() { _, err := s.run("--bg"); done <- err }()
	if !within(10*time.Second, func() bool { return len(Records(t, s.records)) == 1 }) {
		t.Fatal("no record")
	}
	_ = clock.Sleep(context.Background(), clock.Real(), 100*time.Millisecond) // nothing is to come
	if dirs, _ := os.ReadDir(filepath.Join(c.Dir, "bg")); len(dirs) != 0 || len(done) != 0 {
		t.Errorf("it went on: %v", dirs)
	}
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Error(err)
	}
	if dirs, _ := os.ReadDir(filepath.Join(c.Dir, "bg")); len(dirs) != 1 {
		t.Errorf("sessions: %v", dirs)
	}
}

// Without the option a session of claude --bg begins in auto, unlike one of a service.
func TestASessionInTheBackgroundBeginsInAutoUnlessItIsGivenAMode(t *testing.T) {
	t.Parallel()
	for want, args := range map[string][]string{"auto": {"hello"}, "default": {"--permission-mode", "default", "hello"}} {
		s, _ := backgroundLines(t, Session{}, args...)
		s.waitEvents("UserPromptSubmit hello", "Stop")
		if got := s.inputs("Stop")[0]["permission_mode"]; got != want {
			t.Errorf("%q: the hooks are told the mode %v", args, got)
		}
	}
}

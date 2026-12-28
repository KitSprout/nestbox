package fakeclaude

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"nestbox/internal/clock"
)

func alive(pid int) bool { return syscall.Kill(pid, 0) == nil }

// claude --bg opens a session that outlives the command, prints its short id,
// which is jobId in the session's record and the start of its whole id, ignores
// --session-id and says so, and takes the message as its first turn.
func TestBackgroundOpensASessionWithItsMessageAndPrintsItsShortID(t *testing.T) {
	s, said := backgroundLines(t, Session{Transcript: true}, "--remote-control", "--name", "a title", "--session-id", "cse_mine", "the first message")
	if !strings.Contains(said, "--session-id") {
		t.Errorf("it does not say that --session-id is ignored: %q", said)
	}
	s.waitEvents("UserPromptSubmit the first message", "Stop")
	s.waitStatus("idle")
	r := s.record()
	job := filepath.Base(s.dir)
	if r["jobId"] != job || !strings.HasPrefix(r["sessionId"].(string), job+"-") || r["bridgeSessionId"] == "" {
		t.Errorf("the record: %v, for the short id %s", r, job)
	}
	if strings.Contains(r["sessionId"].(string), "cse_mine") {
		t.Errorf("the session took the id it was given: %v", r)
	}
	b, _ := os.ReadFile(s.log)
	if !strings.Contains(string(b), `"session_id":"`+r["sessionId"].(string)+`"`) {
		t.Errorf("the hooks are not given the record's session id: %s", b)
	}
	tr, _ := filepath.Glob(filepath.Join(s.home, ".claude", "projects", "*", r["sessionId"].(string)+".jsonl"))
	if len(tr) != 1 {
		t.Fatalf("its transcript: %v", tr)
	}
	if text, _ := os.ReadFile(tr[0]); !strings.Contains(string(text), `"customTitle":"a title"`) {
		t.Errorf("its title is not in its transcript: %s", text)
	}
	// It stays after the command that opened it.
	if !alive(s.pid) {
		t.Error("the session ended with the command")
	}
}

// Without Remote Control the session has no bridge session, and without a message
// no turn begins.
func TestBackgroundWithoutRemoteControlHasNoBridgeSession(t *testing.T) {
	s, _ := backgroundLines(t, Session{})
	s.waitStatus("idle")
	if got := s.record()["bridgeSessionId"]; got != "" {
		t.Errorf("bridgeSessionId %v", got)
	}
	if ev := s.events(); len(ev) != 1 || ev[0] != "SessionStart" {
		t.Errorf("the hooks ran as %q with no message", ev)
	}
}

// claude stop <id> ends and archives the session: its SessionEnd hook runs and its
// process is gone.
func TestStopEndsASessionOfBackground(t *testing.T) {
	s, _ := backgroundLines(t, Session{}, "--remote-control", "hello")
	s.waitEvents("UserPromptSubmit hello", "Stop")
	cmd := exec.Command(s.exe, "stop", filepath.Base(s.dir))
	cmd.Env, cmd.Dir = s.env, s.cwd
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("claude stop: %v %s", err, out)
	}
	deadline := clock.Real().Now().Add(10 * time.Second)
	for alive(s.pid) && clock.Real().Now().Before(deadline) {
		_ = clock.Sleep(context.Background(), clock.Real(), 20*time.Millisecond)
	}
	if alive(s.pid) {
		t.Fatal("the session still runs")
	}
	s.waitEvents("UserPromptSubmit hello", "Stop", "SessionEnd")
	cmd = exec.Command(s.exe, "stop", "00000000")
	cmd.Env, cmd.Dir = s.env, s.cwd
	if err := cmd.Run(); err == nil {
		t.Error("claude stop of an id that no session has ended well")
	}
}

// Archived in the app, a session of --bg goes on: its record has no bridge session
// any more, its debug log has the code, and it still takes a line.
func TestArchivedInTheAppASessionOfBackgroundGoesOn(t *testing.T) {
	debug := filepath.Join(t.TempDir(), "debug.log")
	s, _ := backgroundLines(t, Session{}, "--remote-control", "--debug-file", debug, "hello")
	s.waitEvents("UserPromptSubmit hello", "Stop")
	if s.record()["bridgeSessionId"] == "" {
		t.Fatalf("no bridge session before: %v", s.record())
	}
	s.touch("archive", "")
	waitForAll(t, debug, "code 4090")
	deadline := clock.Real().Now().Add(10 * time.Second)
	for s.record()["bridgeSessionId"] != "" && clock.Real().Now().Before(deadline) {
		_ = clock.Sleep(context.Background(), clock.Real(), 20*time.Millisecond)
	}
	if got := s.record()["bridgeSessionId"]; got != "" {
		t.Errorf("bridgeSessionId after: %v", got)
	}
	s.send("still there")
	s.waitEvents("UserPromptSubmit hello", "Stop", "UserPromptSubmit still there", "Stop")
	if !alive(s.pid) {
		t.Error("the session ended when it was archived")
	}
}

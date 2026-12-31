package fakeclaude

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// withWaiter registers, beside every hook, one that waits to wake its session, armed when it
// starts and after each turn.
func withWaiter(seconds int) []HookOn {
	return waiterAt(seconds, "SessionStart", "Stop", "Interrupt") // the last starts none
}

func waiterAt(seconds int, events ...string) []HookOn {
	out := append([]HookOn{}, everyHook...)
	for _, e := range events {
		out = append(out, HookOn{Event: e, Word: "Wait", Rewake: &Rewake{Seconds: seconds}})
	}
	return out
}

// waiters are the process ids of all that waited so far.
func (s *lineSession) waiters() (out []int) {
	files, _ := filepath.Glob(filepath.Join(s.root, "waits.*"))
	for _, f := range files {
		pid, _ := strconv.Atoi(strings.TrimPrefix(filepath.Base(f), "waits."))
		out = append(out, pid)
	}
	return out
}

func (s *lineSession) waitWaiters(n int) {
	s.t.Helper()
	if !within(10*time.Second, func() bool { return len(s.waiters()) == n }) {
		s.t.Fatalf("%d hooks waited, want %d", len(s.waiters()), n)
	}
}

// wake has one waiter wake the session, and wants the session to have what it wrote or keep it.
func (s *lineSession) wake(text string) {
	s.t.Helper()
	Steer(s.t, s.root, "wake", text)
}

func feedback(from, text string) string {
	return fill("hook_feedback", "command", from, "text", text)
}

func waiting(t *testing.T, c Session) *lineSession {
	t.Helper()
	c.Registered = withWaiter(0)
	s := serviceLines(t, c)
	s.waitStatus("idle")
	s.waitWaiters(1)
	return s
}

// The idle session begins a turn with what the hook wrote, whose Stop says that a hook had
// it go on; the hook of that Stop waits next, and a turn of a line is as before.
func TestAHookThatEndsWithTwoWakesTheIdleSession(t *testing.T) {
	t.Parallel()
	s := waiting(t, Session{Transcript: true})
	s.answer("UserPromptSubmit", reaches)
	s.wake("look here")
	s.waitEvents("UserPromptSubmit "+feedback("SessionStart:startup", "look here"), "Stop")
	s.waitWaiters(2)
	s.wake("and here")
	s.waitEvents("UserPromptSubmit "+feedback("SessionStart:startup", "look here"), "Stop", "UserPromptSubmit "+feedback("Stop", "and here"), "Stop")
	s.waitStatus("idle")
	s.send("a line")
	s.waitTurns(3)
	for i, want := range []bool{true, true, false} {
		if in := s.inputs("Stop")[i]; in["stop_hook_active"] != want || len(in["background_tasks"].([]any)) != 0 {
			t.Errorf("the end of turn %d: %v", i+1, in)
		}
	}
	if got := s.lines("saw.jsonl"); len(got) != 3 {
		t.Errorf("what reached Claude: %q", got)
	}
	if tr := s.transcript(); strings.Count(tr, `"turnOrigin":"task_notification"`) != 2 {
		t.Errorf("the transcript: %s", tr)
	}
}

// In a tool call it is kept and taken in the same turn; at a question that is answered too.
func TestAWakeIsKeptWhileTheSessionIsAtWorkOrWaits(t *testing.T) {
	t.Parallel()
	woken := "UserPromptSubmit " + feedback("SessionStart:startup", "look")
	for name, c := range map[string]struct {
		script, status, file, text string
		want                       []string
	}{
		"a tool call": {"tool Bash", "busy", "tool.1.release", "",
			[]string{"UserPromptSubmit one", "PreToolUse", "PostToolUse", woken, "Stop"}},
		"a question that is answered": {"permission Bash", "waiting", "permission.answer", "allow",
			[]string{"UserPromptSubmit one", "PreToolUse", "PermissionRequest", "PostToolUse", woken, "Stop"}},
		"one that is left": {"permission Bash", "waiting", "permission.answer", "deny",
			[]string{"UserPromptSubmit one", "PreToolUse", "PermissionRequest", "Interrupt", woken, "Stop"}},
		"a turn without a tool": {"pause", "busy", "pause.1.release", "",
			[]string{"UserPromptSubmit one", "Stop", woken, "Stop"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := waiting(t, Session{})
			s.script(c.script)
			s.send("one")
			s.waitStatus(c.status)
			s.wake("look")
			s.waitHeld(1)
			s.touch(c.file, c.text)
			s.waitEvents(c.want...)
			s.waitStatus("idle")
		})
	}
}

// Broken off from outside, a question takes what was kept with it: no turn begins, and since
// an interrupted turn has no Stop, no hook waits any more.
func TestAWakeIsLostWithAQuestionThatIsBrokenOffFromOutside(t *testing.T) {
	t.Parallel()
	s := waiting(t, Session{})
	s.script("permission Bash")
	s.send("one")
	s.waitStatus("waiting")
	s.wake("look")
	s.waitHeld(1)
	s.touch("cancel", "")
	s.waitEvents("UserPromptSubmit one", "PreToolUse", "PermissionRequest", "Interrupt")
	s.waitStatus("idle")
	s.send("two")
	s.waitEvents("UserPromptSubmit one", "PreToolUse", "PermissionRequest", "Interrupt", "UserPromptSubmit two", "Stop")
	s.waitWaiters(2) // the first one, and that of the turn that ended
}

// One that is started as a turn begins waits on after that turn was interrupted, and one is
// started for the prompt of a wake too.
func TestAHookThatAPromptStartedOutlivesAnInterruptedTurn(t *testing.T) {
	t.Parallel()
	s := serviceLines(t, Session{Registered: waiterAt(0, "UserPromptSubmit"), Script: "pause"})
	s.waitStatus("idle")
	s.send("one")
	waitFor(t, filepath.Join(s.dir, "pause.1.started")) // else the next one is the first
	s.waitWaiters(1)
	s.touch("interrupt", "")
	s.waitEvents("UserPromptSubmit one", "Interrupt")
	s.waitStatus("idle")
	s.wake("look")
	s.waitWaiters(2)
	s.touch("pause.2.release", "")
	s.waitEvents("UserPromptSubmit one", "Interrupt", "UserPromptSubmit "+feedback("UserPromptSubmit", "look"), "Stop")
}

// A session of claude --bg without a prompt begins its first turn with a wake, and one that
// skips permission questions is woken though it lets no line in.
func TestAWakeNeedsNoPromptBeforeItAndNoSettingThatLetsLinesIn(t *testing.T) {
	t.Parallel()
	s, _ := backgroundLines(t, Session{Registered: waiterAt(0, "SessionStart")})
	s.waitWaiters(1)
	s.touch("mode", "bypassPermissions")
	s.wake("look")
	s.waitEvents("UserPromptSubmit "+feedback("SessionStart:startup", "look"), "Stop")
}

// Past its time, and when its session ends, a waiting hook is ended without a word; a
// session that is killed leaves it.
func TestWhatEndsAHookThatWaits(t *testing.T) {
	t.Parallel()
	gone := func(t *testing.T, pid int) {
		t.Helper()
		if !within(10*time.Second, func() bool { return !alive(pid) }) {
			t.Error("the hook goes on")
		}
	}
	t.Run("its time", func(t *testing.T) {
		t.Parallel()
		// Its time counts from its start. On a busy computer a program can need longer than
		// that until it runs, and is ended before it waits: then it is given more.
		var s *lineSession
		for seconds := 1; seconds <= 8; seconds *= 2 {
			s = serviceLines(t, Session{Registered: withWaiter(seconds)})
			if within(time.Duration(seconds+1)*time.Second, func() bool { return len(s.waiters()) == 1 }) {
				break
			}
		}
		s.waitWaiters(1)
		gone(t, s.waiters()[0])
		s.send("one")
		s.waitEvents("UserPromptSubmit one", "Stop")
	})
	t.Run("the end of its session", func(t *testing.T) {
		t.Parallel()
		s, _ := backgroundLines(t, Session{Registered: withWaiter(0)})
		s.waitWaiters(1)
		if out, err := s.run("stop", filepath.Base(s.dir)); err != nil {
			t.Fatalf("%v %s", err, out)
		}
		gone(t, s.waiters()[0])
		s.waitEvents("SessionEnd")
	})
	t.Run("not its session's kill", func(t *testing.T) {
		t.Parallel()
		s, _ := backgroundLines(t, Session{Registered: withWaiter(0)})
		s.waitWaiters(1)
		pid := s.waiters()[0]
		if err := syscall.Kill(s.pid, syscall.SIGKILL); err != nil {
			t.Fatal(err)
		}
		if !within(10*time.Second, func() bool { return !alive(s.pid) }) || !alive(pid) {
			t.Error("the hook ended with its session, or the session goes on")
		}
		s.wake("to nowhere")
		gone(t, pid)
		if _, err := os.Stat(filepath.Join(s.root, "wake")); err == nil {
			t.Error("it did not take what it was given")
		}
	})
}

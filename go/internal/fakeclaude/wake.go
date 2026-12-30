package fakeclaude

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"syscall"
	"time"

	"nestbox/internal/clock"
)

// A hook registered with asyncRewake runs beside the session, at most as long as its
// timeout says. Where it ends with 2, what it wrote to standard error comes to the
// session as a prompt, in Claude Code's own words for it.
//
// Measured of Claude Code, each once or a few times, with 2.1.352, and idle and busy with
// 2.1.358 too: the idle session begins a turn, whose UserPromptSubmit is given the whole
// text and whose Stop has stop_hook_active true. In a tool call the text is kept until the
// call has ended and is then taken in the same turn; in a turn without a further tool it
// begins one of its own right after. While a question waits for a person it is kept:
// answered, it comes in within the turn; left with Esc, it begins a turn of its own; broken
// off from outside it is lost, and no turn begins. The hook waits on while turns begin, end
// and are interrupted, and is not among the background_tasks of a Stop. One that
// UserPromptSubmit starts is started for the prompt of a wake too. A session that skips
// permission questions is woken without crossSessionInbound, and one of claude --bg without
// a prompt begins its first turn so. On Interrupt none is started (the hooks page). Past
// its timeout the hook is ended without a word. The end of the session, and its archiving,
// end it with SIGTERM before SessionEnd runs. A session that is killed hard leaves it alive.
//
// Not measured, and so only the stand-in's own choice:
//   - stop_hook_active at the end of a turn that such a text only joined (false);
//   - that SIGTERM goes to the process that the entry names and not to what that one
//     started, and that the timeout ends it with SIGKILL, in the same way;
//   - what becomes of the lines of others where the turn is broken off from outside
//     (they are lost too).

// Rewake is the asyncRewake of a hook that is registered.
type Rewake struct {
	// Run is the entry's own program and arguments. It is run as it stands, since its exit
	// code counts; without one the session's Command is, as for every other hook.
	Run []string `json:"run,omitempty"`
	// Seconds is the entry's timeout; 0 for none.
	Seconds int `json:"seconds,omitempty"`
}

// rewakes is the exit code by which such a hook wakes its session.
const rewakes = 2

// kept is what came to a session that was at work: a line, or the text of a wake.
type kept struct {
	text string
	wake bool
}

// prompt is what it begins a turn with.
func (k kept) prompt() prompt {
	if k.wake {
		return prompt{text: k.text, record: "transcript_record/user_wake", wake: true}
	}
	return byLine(k.text)
}

// arm starts the hooks with asyncRewake that take the event. The caller holds mu.
func (cv *session) arm(event string, in map[string]any, input []byte) {
	if event == "Interrupt" {
		return
	}
	for _, h := range cv.hooks {
		if h.Rewake != nil && h.takes(event, in) {
			cv.startWaiter(h, event, in, input)
		}
	}
}

func (cv *session) startWaiter(h HookOn, event string, in map[string]any, input []byte) {
	run := h.Rewake.Run
	if len(run) == 0 {
		word := event
		if h.Word != "" {
			word = h.Word
		}
		run = append(append([]string{}, cv.session.Command...)[:1:1], "hook", word)
	}
	ctx, cancel := context.Background(), func() {}
	if h.Rewake.Seconds > 0 {
		ctx, cancel = clock.WithTimeout(ctx, clock.Real(), time.Duration(h.Rewake.Seconds)*time.Second)
	}
	cmd := exec.CommandContext(ctx, run[0], run[1:]...)
	cmd.Env = append(os.Environ(), cv.session.Env...)
	cmd.Stdin = bytes.NewReader(input)
	var said bytes.Buffer
	cmd.Stderr = &said
	cmd.WaitDelay = time.Second // what it started may hold its output open
	cv.wmu.Lock()
	defer cv.wmu.Unlock()
	if cv.over || cmd.Start() != nil {
		cancel()
		return
	}
	if cv.waiters == nil {
		cv.waiters = map[*exec.Cmd]bool{}
	}
	cv.waiters[cmd] = true
	from := event
	if source, _ := in["source"].(string); event == "SessionStart" {
		from += ":" + source
	}
	go func() {
		defer cancel()
		err := cmd.Wait()
		cv.wmu.Lock()
		delete(cv.waiters, cmd)
		over := cv.over
		cv.wmu.Unlock()
		var ended *exec.ExitError
		if !over && errors.As(err, &ended) && ended.ExitCode() == rewakes {
			cv.takeAny(kept{text: fill("hook_feedback", "command", from, "text", said.String()), wake: true})
		}
	}()
}

// endWaiters ends the hooks that wait, as the end of the session does.
func (cv *session) endWaiters() {
	cv.wmu.Lock()
	defer cv.wmu.Unlock()
	cv.over = true
	for cmd := range cv.waiters {
		_ = cmd.Process.Signal(syscall.SIGTERM)
	}
}

// brokenOff says whether the turn is interrupted now, by the file "interrupt",
// or by the file "cancel", which drops what was kept as well.
func (cv *session) brokenOff() bool {
	if cv.told("interrupt") {
		return true
	}
	if !cv.told("cancel") {
		return false
	}
	cv.lmu.Lock()
	defer cv.lmu.Unlock()
	cv.held = nil
	cv.write("held.txt", "0")
	return true
}

package fakeclaude

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"nestbox/internal/clock"
)

// session is a running session child of a service.
type session struct {
	session   *Session
	dir       string // where its requests come
	id        string // its backend id, "" when it has none
	debugFile string // its own debug log, "" when it has none
	parent    int    // its service's process id
	copyFile  string // its transcript copy, "" when it has none
	records   string // where violations are recorded (the control's RecordDir)
	// transcript is Claude Code's own transcript of it, "" when it keeps
	// none; title is its newest title.
	transcript, title string

	socket string // where it takes lines, "" when it takes none

	// job, local and bridge are those of a session that claude --bg opened:
	// the short id it prints, the id its hooks are given (which begins with
	// the short id) and its id at the backend, "" without Remote Control.
	// detached says that its parent is not its service.
	job, local, bridge string
	detached           bool
	archived           bool // the app archived it and its process went on

	lmu   sync.Mutex // the lines taken, apart from mu: a line comes in during a turn
	busy  bool       // a turn runs
	held  []string   // the lines kept during it
	tools int        // the tool calls and pauses it has had, which name their files

	version string // the version it says it is
	turns   int    // the turns it has had, which name its records

	mu sync.Mutex // one hook or record at a time
}

// LocalID is the session's id as its hooks are given it: a UUID, the
// same for the same backend id, as a session taken up again keeps
// its hooks' id.
func LocalID(id string) string {
	h := sha1.Sum([]byte(id))
	return fmt.Sprintf("%x-%x-%x-%x-%x", h[0:4], h[4:6], h[6:8], h[8:10], h[10:16])
}

// localID is the id the session's hooks and records are given.
func (cv *session) localID() string {
	if cv.local != "" {
		return cv.local
	}
	return LocalID(cv.id)
}

// copyPath is where the transcript copy of the session id lies: under the
// home's .claude/child-logs, as Claude Code writes it from 2.1.332.
func copyPath(id string) string {
	return filepath.Join(os.Getenv("HOME"), ".claude", "child-logs", fill("transcript_copy/name", "id", id))
}

// hook runs the session's own hook of event with Claude Code's fields and
// extra ones, and returns its exit code; -1 when it did not run.
func (cv *session) hook(event string, extra map[string]any) int {
	code, _ := cv.hookText(event, extra)
	return code
}

// hookText is hook with the text the hook's answer gives the model.
func (cv *session) hookText(event string, extra map[string]any) (int, string) {
	code, out := cv.hookRaw(event, extra)
	return code, hookContext(out)
}

// hookRaw is hook with what the hook wrote to its standard output. A
// systemMessage in an answer that was good is shown (see notice).
func (cv *session) hookRaw(event string, extra map[string]any) (int, []byte) {
	if cv.session == nil || len(cv.session.Command) == 0 {
		return -1, nil
	}
	wd, _ := os.Getwd()
	in := map[string]any{"session_id": cv.localID(), "hook_event_name": event, "cwd": wd}
	if cv.transcript != "" {
		in["transcript_path"] = cv.transcript
	}
	for k, v := range extra {
		in[k] = v
	}
	b, _ := json.Marshal(in)
	cmd := exec.Command(cv.session.Command[0], "hook", event)
	cmd.Env = append(os.Environ(), cv.session.Env...)
	cmd.Stdin = bytes.NewReader(b)
	var out bytes.Buffer
	cmd.Stdout = &out
	_ = cmd.Run()
	if cmd.ProcessState == nil {
		return -1, nil
	}
	code := cmd.ProcessState.ExitCode()
	if code == 0 {
		if why := checkHookOutput(event, out.Bytes()); why != "" {
			violation(cv.records, why)
		} else {
			if t := hookTitle(out.Bytes()); t != "" {
				cv.setTitle(t)
			}
			if m := hookSystemMessage(out.Bytes()); m != "" {
				cv.notice(event, m)
			}
		}
	}
	return code, out.Bytes()
}

// hookTitle is the title a hook's JSON answer gives, "" when none.
func hookTitle(out []byte) string {
	var a struct {
		Specific struct {
			SessionTitle string `json:"sessionTitle"`
		} `json:"hookSpecificOutput"`
	}
	if json.Unmarshal(bytes.TrimSpace(out), &a) != nil {
		return ""
	}
	return a.Specific.SessionTitle
}

// setTitle gives the session a title: the real one writes it to its
// transcript with the agent name beside it.
func (cv *session) setTitle(t string) {
	cv.title = t
	cv.writeTitle()
}

// writeTitle writes the newest title to the transcript again.
func (cv *session) writeTitle() {
	if cv.title == "" {
		return
	}
	for _, name := range []string{"transcript_record/custom_title", "transcript_record/agent_name"} {
		cv.own(fill(name, "title", inString(cv.title), "session", cv.localID()))
	}
}

// own appends one record to Claude Code's own transcript.
func (cv *session) own(r string) {
	if cv.transcript == "" {
		return
	}
	if os.MkdirAll(filepath.Dir(cv.transcript), 0o700) != nil {
		return
	}
	f, err := os.OpenFile(cv.transcript, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.WriteString(r + "\n")
}

// ownPrompt and ownAnswer are the records of a turn in Claude Code's own
// transcript: the prompt, and the model's answer to it. An answer has an id that
// no other has, a session taken up again included: tokens are counted by it.
func (cv *session) ownPrompt(text string) {
	cv.turns++
	cv.own(fill("transcript_record/user", "text", inString(text), "uuid", "u"+strconv.Itoa(cv.turns),
		"time", stamp(), "session", cv.localID(), "version", cv.version))
}

func (cv *session) ownAnswer(text string) {
	n := strconv.Itoa(cv.turns)
	cv.own(fill("transcript_record/answer", "model", "fake-model", "id", "msg_fake"+strconv.Itoa(os.Getpid())+"_"+n, "text", inString(text),
		"uuid", "a"+n, "time", stamp(), "session", cv.localID(), "version", cv.version))
}

// stamp is the time of a record.
func stamp() string { return clock.Real().Now().UTC().Format(time.RFC3339Nano) }

// start runs the SessionStart hook (source startup) and writes its end to
// the debug log in the first form, and its record to the transcript copy.
func (cv *session) start() {
	cv.mu.Lock()
	defer cv.mu.Unlock()
	t0 := clock.Real().Now()
	code := cv.hook("SessionStart", map[string]any{"source": "startup"})
	appendLines(cv.debugFile, fill("hook_ended/first", "hook", "SessionStart:startup", "code", strconv.Itoa(code),
		"ms", strconv.FormatInt(clock.Real().Now().Sub(t0).Milliseconds(), 10)))
	cv.record("transcript_copy/hook_response", "hook", "SessionStart:startup", "code", strconv.Itoa(code))
}

// end ends the session as Claude Code does: its SessionEnd hook (reason
// other) with its end in the second form, then the exit code.
func (cv *session) end(code int) {
	if cv.session != nil && cv.session.Hooks {
		cv.mu.Lock()
		c := cv.hook("SessionEnd", map[string]any{"reason": "other"})
		appendLines(cv.debugFile, fill("hook_ended/second", "hook", "SessionEnd:other", "code", strconv.Itoa(c)))
		cv.mu.Unlock()
	}
	os.Exit(code)
}

// record appends one record to the transcript copy, from its sample and the
// values that one takes beside the session and the time.
func (cv *session) record(name string, with ...string) {
	if cv.copyFile == "" {
		return
	}
	r := fill(name, append(with, "session", inString(cv.id), "time", stamp())...)
	if os.MkdirAll(filepath.Dir(cv.copyFile), 0o700) != nil {
		return
	}
	f, err := os.OpenFile(cv.copyFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.WriteString(r + "\n")
}

// orphanLimit bounds how long a session that outlives its service runs
// on, so no test leaves one for good.
const orphanLimit = 10 * time.Minute

// converse is the session child: for each new .in file in its folder it
// runs the command and writes the .out file, then keeps waiting. It ends
// once its service is gone, unless it is to outlive it; on SIGTERM, as its
// service sends it at a graceful stop; when it is archived; and once its
// folder is gone (its test ended).
func converse(c Control, args []string) {
	cv := &session{session: c.Service.Session, dir: args[0], id: flag(args, "--session-id"),
		debugFile: flag(args, "--debug-file"), records: c.RecordDir, version: c.Version}
	// The service names itself: read here, the parent may already be gone and
	// the session given another.
	if has(args, "--detached") && c.Background != nil {
		cv.session, cv.detached = c.Background, true
		cv.job, cv.local, cv.bridge = flag(args, "--job"), flag(args, "--local"), flag(args, "--bridge")
		cv.title = flag(args, "--name")
	}
	cv.parent, _ = strconv.Atoi(flag(args, "--parent"))
	if cv.parent == 0 {
		cv.parent = os.Getppid()
	}
	if cv.id != "" && cv.session != nil && cv.session.Turns {
		cv.copyFile = copyPath(cv.id)
	}
	if cv.id != "" && cv.session != nil && cv.session.Transcript {
		cv.transcript = filepath.Join(projectDir(), cv.localID()+".jsonl")
	}
	terms := make(chan os.Signal, 1)
	signal.Notify(terms, syscall.SIGTERM)
	go func() {
		<-terms
		cv.end(143)
	}()
	// SessionStart runs first, before any request or archive is looked at,
	// as a real session runs it right after it is spawned.
	if cv.session != nil && cv.session.Hooks {
		cv.start()
	}
	if cv.session != nil && cv.session.Lines && cv.id != "" {
		cv.listen()
	}
	var begun time.Time
	if cv.detached {
		// A session of claude --bg has no service; its first turn is its message.
		begun = clock.Real().Now()
		cv.writeTitle()
		cv.write("ready", strconv.Itoa(os.Getpid()))
		if b, err := os.ReadFile(filepath.Join(cv.dir, "first-message")); err == nil && cv.socket != "" {
			cv.mu.Lock()
			cv.ownPrompt(string(b))
			cv.mu.Unlock()
			cv.take(string(b))
		}
	}
	if cv.session != nil && cv.session.HeartbeatMS > 0 && cv.debugFile != "" {
		go cv.heartbeats(time.Duration(cv.session.HeartbeatMS) * time.Millisecond)
	}
	done := map[string]bool{}
	var orphaned time.Time
	for {
		if cv.detached {
			if clock.Real().Now().Sub(begun) > orphanLimit {
				os.Exit(0)
			}
			if _, err := os.Stat(filepath.Join(cv.dir, "stop")); err == nil {
				cv.end(0)
			}
			if _, err := os.Stat(filepath.Join(cv.dir, "archive")); err == nil && !cv.archived {
				cv.archiveInApp()
			}
		} else if os.Getppid() != cv.parent {
			if cv.session == nil || !cv.session.Outlive {
				os.Exit(0)
			}
			if orphaned.IsZero() {
				orphaned = clock.Real().Now()
			}
			if clock.Real().Now().Sub(orphaned) > orphanLimit {
				os.Exit(0)
			}
		}
		if _, err := os.Stat(cv.dir); err != nil {
			os.Exit(0)
		}
		if _, err := os.Stat(filepath.Join(cv.dir, "archive")); err == nil && !cv.detached {
			appendLines(cv.debugFile, fill("archive_end"))
			cv.end(0)
		}
		names, _ := filepath.Glob(filepath.Join(cv.dir, "*.in"))
		sort.Strings(names)
		for _, in := range names {
			if done[in] || cv.session == nil || len(cv.session.Command) == 0 {
				continue
			}
			if st, err := os.Stat(in); err == nil && st.Size() == 0 && strings.HasPrefix(filepath.Base(in), "rename.") {
				continue // its text is not there yet: no title is empty
			}
			done[in] = true
			cv.request(in)
		}
		_ = clock.Sleep(context.Background(), clock.Real(), 50*time.Millisecond)
	}
}

// heartbeats writes the session's heartbeat line every interval, and the
// failure line instead while the service is offline (its control file read
// each time).
func (cv *session) heartbeats(every time.Duration) {
	for {
		_ = clock.Sleep(context.Background(), clock.Real(), every)
		if loadControl().Service.Offline {
			appendLines(cv.debugFile, fill("session_heartbeat_failed"))
		} else {
			appendLines(cv.debugFile, fill("session_heartbeat_sent"))
		}
	}
}

// request runs the command for one request file and writes its answer. A
// request named hook.<Event>.<name>.in runs the program as the hook of that
// event instead, and one named run.<name>.in runs its content as a shell
// command, as Claude Code's own tool for commands does. With turns, any other request is a turn: the prompt's
// record and UserPromptSubmit before the command, the result's record and
// Stop after its answer is written; a request named interrupted.<name>.in
// is a turn that is interrupted, which fires no Stop.
func (cv *session) request(in string) {
	input, err := os.ReadFile(in)
	if err != nil {
		return
	}
	s := cv.session
	base := filepath.Base(in)
	name := strings.TrimSuffix(base, ".in")
	if strings.HasPrefix(base, "rename.") {
		cv.mu.Lock()
		cv.setTitle(strings.TrimSpace(string(input)))
		cv.mu.Unlock()
		answer := strings.TrimSuffix(in, ".in") + ".out"
		if os.WriteFile(answer+".tmp", nil, 0o600) == nil {
			_ = os.Rename(answer+".tmp", answer)
		}
		return
	}
	if strings.HasPrefix(base, "run.") {
		cmd := exec.Command("/bin/sh", "-c", string(input))
		cmd.Env = append(os.Environ(), s.Env...)
		out, _ := cmd.CombinedOutput()
		answer := strings.TrimSuffix(in, ".in") + ".out"
		if os.WriteFile(answer+".tmp", out, 0o600) == nil {
			_ = os.Rename(answer+".tmp", answer)
		}
		return
	}
	cmd := exec.Command(s.Command[0], s.Command[1:]...)
	hook, event := false, ""
	if strings.HasPrefix(base, "hook.") {
		if ev, _, ok := strings.Cut(strings.TrimPrefix(base, "hook."), "."); ok {
			cmd = exec.Command(s.Command[0], "hook", ev)
			hook, event = true, ev
		}
	}
	turn := s.Turns && !hook
	interrupted := strings.HasPrefix(base, "interrupted.")
	if turn {
		cv.mu.Lock()
		// The prompt's record comes after the hook: a hook that reads the
		// transcript does not find it there yet.
		if s.Hooks {
			cv.hook("UserPromptSubmit", map[string]any{"prompt": name})
		}
		cv.record("transcript_copy/user", "text", inString(name))
		cv.ownPrompt(name)
		cv.writeTitle()
		cv.mu.Unlock()
	}
	cmd.Env = append(os.Environ(), s.Env...)
	cmd.Stdin = bytes.NewReader(input)
	var out bytes.Buffer
	cmd.Stdout = &out
	_ = cmd.Run()
	answer := strings.TrimSuffix(in, ".in") + ".out"
	written := out.Bytes()
	switch {
	case hook && cmd.ProcessState != nil && cmd.ProcessState.ExitCode() == 0:
		if why := checkHookOutput(event, written); why != "" {
			violation(cv.records, why)
		}
	case !hook:
		// Claude Code reads the answers of an MCP server as its client does
		// and refuses the server whose answers are out of shape: nothing it
		// answered reaches the session, which the answer file then says.
		if why := checkMCP(input, written); why != "" {
			violation(cv.records, "MCP server refused: "+why)
			written, _ = json.Marshal(map[string]string{RefusedKey: why})
			written = append(written, '\n')
		}
	}
	if os.WriteFile(answer+".tmp", written, 0o600) == nil {
		_ = os.Rename(answer+".tmp", answer)
	}
	if turn {
		cv.mu.Lock()
		result := "transcript_copy/result"
		if interrupted {
			result = "transcript_copy/result_interrupted"
		}
		cv.record(result)
		cv.ownAnswer("done")
		cv.writeTitle()
		if s.Hooks && !interrupted {
			cv.hook("Stop", map[string]any{"stop_hook_active": false})
		}
		cv.mu.Unlock()
	}
}

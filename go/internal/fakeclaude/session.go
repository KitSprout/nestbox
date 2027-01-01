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
	"slices"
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

	// job, local and bridge are those of a session that claude --bg opened:
	// the short id it prints, the id its hooks are given (which begins with
	// the short id) and its id at the backend, "" without Remote Control.
	// detached says that its parent is not its service.
	job, local, bridge string
	detached           bool

	// The session's record: state is its status, socket where it takes lines, ""
	// when it takes none. They and bridge change in changeRecord alone.
	rmu           sync.Mutex
	socket, state string

	lmu  sync.Mutex // the lines taken, apart from mu: a line comes in during a turn
	busy bool       // a turn runs
	held []kept     // what was kept during it
	// broken: the last turn was interrupted.
	broken bool
	tools  int // the tool calls and pauses it has had, which name their files

	// settings is the --settings it was given, startMode the permission mode it starts in,
	// "" for Claude Code's own; clears counts the times it was cleared.
	settings, startMode string
	clears              int
	resumed             bool // it goes on with a session of before

	version string   // the version it says it is
	hooks   []HookOn // what is registered

	wmu     sync.Mutex         // what follows of the hooks that wait to wake it
	waiters map[*exec.Cmd]bool // those that run
	over    bool               // the session ends, so none wakes it any more

	looking         sync.Mutex // one look at a time at what ends the session
	archived        bool       // the app archived it and its process went on
	begun, orphaned time.Time

	mu sync.Mutex // one hook or record at a time
	// The numbers of its records and of the files it keeps for long texts.
	turns, notices, long int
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
// transcript: the prompt, and an answer of the model's. An answer has an id that
// no other has, a session taken up again included: tokens are counted by it.
func (cv *session) ownPrompt(p prompt) {
	cv.turns++
	cv.own(fill(p.record, "text", inString(p.text), "uuid", "u"+strconv.Itoa(cv.turns),
		"time", stamp(), "session", cv.localID(), "version", cv.version))
}

func (cv *session) ownAnswer(number int, text string) {
	cv.own(fill("transcript_record/answer", "model", "fake-model", "id", answerID(number), "text", inString(text),
		"uuid", "a"+strconv.Itoa(number), "time", stamp(), "session", cv.localID(), "version", cv.version))
}

// answers numbers the next answer.
func (cv *session) answers() int {
	cv.turns++
	return cv.turns
}

// answerID is the id of the answer of that number.
func answerID(number int) string {
	return "msg_fake" + strconv.Itoa(os.Getpid()) + "_" + strconv.Itoa(number)
}

// stamp is the time of a record.
func stamp() string { return clock.Real().Now().UTC().Format(time.RFC3339Nano) }

// start runs the SessionStart hook (source startup, or resume when it is taken up again) and writes its end to
// the debug log in the first form, and its record to the transcript copy.
func (cv *session) start() {
	cv.mu.Lock()
	defer cv.mu.Unlock()
	t0 := clock.Real().Now()
	source := "startup"
	if cv.resumed {
		source = "resume"
	}
	a := cv.hook("SessionStart", map[string]any{"source": source})
	if !a.ran {
		return
	}
	appendLines(cv.debugFile, fill("hook_ended/first", "hook", "SessionStart:"+source, "code", strconv.Itoa(a.code),
		"ms", strconv.FormatInt(clock.Real().Now().Sub(t0).Milliseconds(), 10)))
	cv.record("transcript_copy/hook_response", "hook", "SessionStart:"+source, "code", strconv.Itoa(a.code))
}

// end ends the session as Claude Code does: its SessionEnd hook (reason
// other) with its end in the second form, then the exit code.
func (cv *session) end(code int) {
	cv.endWaiters()
	cv.mu.Lock() // kept: nothing runs or is written after the end
	if a := cv.hook("SessionEnd", map[string]any{"reason": "other"}); a.ran {
		appendLines(cv.debugFile, fill("hook_ended/second", "hook", "SessionEnd:other", "code", strconv.Itoa(a.code)))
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
// as look says, and on SIGTERM, as its service sends it at a graceful stop.
func converse(c Control, args []string) {
	cv := &session{session: c.Service.Session, dir: args[0], id: flag(args, "--session-id"),
		debugFile: flag(args, "--debug-file"), records: c.RecordDir, version: c.Version}
	// The service names itself: read here, the parent may already be gone and
	// the session given another.
	cv.resumed = slices.Contains(args, "--resume")
	cv.parent, _ = strconv.Atoi(flag(args, "--parent"))
	if cv.parent == 0 {
		cv.parent = os.Getppid()
	}
	settings := os.Getenv(envSettings)
	cv.startMode = os.Getenv(envMode)
	_ = os.Unsetenv(envSettings)
	_ = os.Unsetenv(envMode)
	cv.live(settings, "")
}

// live is a session from its start to its end, with the --settings it was given
// and the message that is its first turn, "" for none.
func (cv *session) live(settings, message string) {
	cv.begun, cv.settings = clock.Real().Now(), settings
	if f, err := readSettings(settings); settings != "" && err == nil {
		for name, value := range f.Env {
			_ = os.Setenv(name, value)
		}
	}
	if cv.session != nil {
		cv.hooks = readHooks(settings, os.Getenv(envPlugins), cv.session.Registered)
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
	takes := cv.session != nil && cv.session.Lines && cv.id != ""
	early := takes && cv.detached && !cv.session.LateRecord
	if cv.detached {
		cv.claim() // no line begins a turn before the message has, or the hook has ended
	}
	if early {
		cv.listen()
	}
	// SessionStart runs before any request or archive is looked at, as a real
	// session runs it right after it is spawned.
	cv.start()
	stood, err := os.ReadFile(cv.boxFile())
	stands := cv.resumed && err == nil
	if stands {
		cv.claim() // before the first line can come
	}
	if takes && !early {
		cv.listen()
	}
	if stands {
		go cv.boxAgain(string(stood))
	}
	if cv.detached {
		cv.mu.Lock()
		cv.writeTitle()
		cv.mu.Unlock()
		if message != "" {
			go cv.run(prompt{text: message, record: "transcript_record/user"})
		} else if next, ok := cv.following(); ok {
			go cv.run(next)
		}
		cv.write("ready", strconv.Itoa(os.Getpid()))
	}
	if cv.session != nil && cv.session.HeartbeatMS > 0 && cv.debugFile != "" {
		go cv.heartbeats(time.Duration(cv.session.HeartbeatMS) * time.Millisecond)
	}
	done := map[string]bool{}
	for {
		cv.look()
		if _, err := os.Stat(filepath.Join(cv.dir, "clear")); err == nil && cv.claim() {
			cv.told("clear")
			cv.clear()
			if next, ok := cv.following(); ok {
				go cv.run(next)
			}
		}
		names, _ := filepath.Glob(filepath.Join(cv.dir, "*.in"))
		sort.Strings(names)
		for _, in := range names {
			if done[in] || cv.session == nil || len(cv.session.Command) == 0 {
				continue
			}
			base := filepath.Base(in)
			input, err := os.ReadFile(in)
			if err != nil || len(input) == 0 && strings.HasPrefix(base, "rename.") {
				continue // gone, or its text is not there yet: no title is empty
			}
			if cv.isTurn(base) && !cv.claim() {
				break // it and what follows it wait for the turn that runs
			}
			done[in] = true
			cv.request(base, input)
		}
		_ = clock.Sleep(context.Background(), clock.Real(), 50*time.Millisecond)
	}
}

// clear is the user's /clear: the session ends and starts for its hooks, and goes on
// under another id with the same process, record and socket.
func (cv *session) clear() {
	cv.mu.Lock()
	defer cv.mu.Unlock()
	cv.hook("SessionEnd", map[string]any{"reason": "clear"})
	cv.changeRecord(func() {
		cv.clears++
		cv.local = LocalID(cv.id + "/" + strconv.Itoa(cv.clears))
	})
	if cv.transcript != "" {
		cv.transcript = filepath.Join(projectDir(), cv.localID()+".jsonl")
	}
	cv.hook("SessionStart", map[string]any{"source": "clear"})
}

// mode is the permission mode the session is in, "" for Claude Code's own.
func (cv *session) mode() string {
	if b, err := os.ReadFile(filepath.Join(cv.dir, "mode")); err == nil {
		return strings.TrimSpace(string(b))
	}
	return cv.startMode
}

// letsIn says whether the session takes a line from outside: where permission questions
// are skipped only with the setting for it.
func (cv *session) letsIn() bool {
	f, _ := readSettings(cv.settings)
	return f.Inbound != "hold" && f.Inbound != "refuse" && (cv.mode() != "bypassPermissions" || f.Inbound == "accept")
}

// look ends the session where something ends it: its service is gone, unless it
// is to outlive it; it is archived; the backend has it no more; its folder is gone (its test ended). A
// session of claude --bg has no service: it is stopped, or its folder is gone,
// and archived in the app it goes on. Each wait of a turn looks too.
func (cv *session) look() {
	cv.looking.Lock()
	defer cv.looking.Unlock()
	if cv.detached {
		if clock.Real().Now().Sub(cv.begun) > orphanLimit || os.Getppid() != cv.parent {
			cv.gone()
		}
		if _, err := os.Stat(filepath.Join(cv.dir, "stop")); err == nil {
			cv.end(0)
		}
		if _, err := os.Stat(filepath.Join(cv.dir, "archive")); err == nil && !cv.archived {
			cv.archiveInApp()
		}
	} else if os.Getppid() != cv.parent {
		if cv.session == nil || !cv.session.Outlive {
			cv.gone()
		}
		if cv.orphaned.IsZero() {
			cv.orphaned = clock.Real().Now()
		}
		if clock.Real().Now().Sub(cv.orphaned) > orphanLimit {
			cv.gone()
		}
	}
	if _, err := os.Stat(cv.dir); err != nil {
		cv.gone()
	}
	if _, err := os.Stat(filepath.Join(cv.dir, "archive")); err == nil && !cv.detached {
		appendLines(cv.debugFile, fill("archive_end"))
		cv.end(0)
	}
	if _, err := os.Stat(filepath.Join(cv.dir, "not-found")); err == nil && !cv.detached {
		cv.notFound()
	}
}

// notFound ends the session as one that the backend has no more: its log says so and no hook
// runs. Its service writes its end (service.startSession).
func (cv *session) notFound() {
	cv.endWaiters()
	appendLines(cv.debugFile, fill("delivery_not_found"), fill("delivery_not_found"), fill("session_not_found"))
	os.Exit(exitNotFound)
}

// gone ends the session's process without its hooks.
func (cv *session) gone() {
	cv.endWaiters()
	os.Exit(0)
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

// isTurn says whether the request of that name is a turn of the user's.
func (cv *session) isTurn(base string) bool {
	return cv.session.Turns && !strings.HasPrefix(base, "rename.") && !strings.HasPrefix(base, "run.") && hookOf(base) == ""
}

// hookOf is the event of a request that runs the program as a hook, "" for others.
func hookOf(base string) string {
	if rest, ok := strings.CutPrefix(base, "hook."); ok {
		if event, _, ok := strings.Cut(rest, "."); ok {
			return event
		}
	}
	return ""
}

// request runs the command for one request file and writes its answer. A
// request named hook.<Event>.<name>.in runs the program as the hook of that
// event instead, whether it is registered or not, and one named run.<name>.in
// runs its content as a shell command, as Claude Code's own tool for commands
// does. With turns, any other request is a turn of the user's, which holds the
// lines that come in and follows its script as any other (turn.go): the prompt's
// record after UserPromptSubmit and before the command, the result's record and
// Stop after its answer is written. A request named interrupted.<name>.in is a
// turn that is interrupted without a hook that tells it: only its result's record
// does. The file "interrupt" is the interrupt that a real session tells.
func (cv *session) request(base string, input []byte) {
	s := cv.session
	name := strings.TrimSuffix(base, ".in")
	answer := func(b []byte) { cv.write(name+".out", string(b)) }
	event := hookOf(base)
	switch {
	case strings.HasPrefix(base, "rename."):
		cv.mu.Lock()
		cv.setTitle(strings.TrimSpace(string(input)))
		cv.mu.Unlock()
		answer(nil)
	case strings.HasPrefix(base, "run."):
		cmd := exec.Command("/bin/sh", "-c", string(input))
		cmd.Env = append(os.Environ(), s.Env...)
		out, _ := cmd.CombinedOutput()
		answer(out)
	case event != "":
		out, code := cv.command(input, "hook", event)
		if code == 0 {
			if why := checkHookOutput(event, out); why != "" {
				violation(cv.records, why)
			} else {
				for _, why := range tooLong(event, readAnswer(out)) {
					violation(cv.records, why)
				}
			}
		}
		answer(out)
	default:
		// Claude Code reads the answers of an MCP server as its client does
		// and refuses the server whose answers are out of shape: nothing it
		// answered reaches the session, which the answer file then says.
		// What a question about the call would show is written to <name>.asked.
		tools := func() {
			input, asked := cv.writeInput(input)
			if asked != nil {
				cv.write(name+".asked", string(asked))
			}
			out, _ := cv.command(input, s.Command[1:]...)
			if why := checkMCP(input, out); why != "" {
				violation(cv.records, "MCP server refused: "+why)
				out, _ = json.Marshal(map[string]string{RefusedKey: why})
				out = append(out, '\n')
			}
			answer(out)
		}
		if !s.Turns {
			tools()
			return
		}
		cv.turn(prompt{text: name, record: "transcript_record/user", request: tools, untold: strings.HasPrefix(base, "interrupted.")})
		if next, ok := cv.following(); ok {
			go cv.run(next)
		}
	}
}

// command runs the session's program with args and input, and returns what it
// wrote and its exit code, -1 when it did not start.
func (cv *session) command(input []byte, args ...string) ([]byte, int) {
	cmd := exec.Command(cv.session.Command[0], args...)
	cmd.Env = append(os.Environ(), cv.session.Env...)
	cmd.Stdin = bytes.NewReader(input)
	var out bytes.Buffer
	cmd.Stdout = &out
	_ = cmd.Run()
	if cmd.ProcessState == nil {
		return out.Bytes(), -1
	}
	return out.Bytes(), cmd.ProcessState.ExitCode()
}

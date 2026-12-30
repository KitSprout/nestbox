package fakeclaude

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"nestbox/internal/clock"
)

// What a session does with a line that comes in, and what a turn can hold.
//
// Measured of Claude Code, each once or a few times, with 2.1.352, 2.1.355 or
// 2.1.358: a line written to the socket of a session in a turn is kept; when the
// present tool call has ended, UserPromptSubmit runs for it and its text reaches
// Claude, and the turn goes on. In a turn that calls no further tool the line is
// kept until that turn's Stop and then begins a turn of its own,
// UserPromptSubmit 60 ms later. While the hook of Stop runs the session is busy.
// A turn that is interrupted runs Interrupt and no Stop, with source "user" where
// a question was left with Esc, which runs no PostToolUse either. At a permission
// question PermissionRequest runs, the session is "waiting", and 6 s later comes
// a Notification of the type permission_prompt; the same comes 6 s after a
// question of Claude's own. A line that came during a permission question is kept:
// once it is allowed the line is taken at the end of the call, in the same turn; once it is
// refused, by No or Esc, Interrupt runs, neither PostToolUse nor Stop, and the line begins a
// turn of its own 3 to 11 ms later. A session that skips permission questions
// takes no line unless crossSessionInbound is accept in the settings. /clear keeps the
// process and the socket and changes the session's id. A line kept is lost with the
// process.
// A question that stands when the service is stopped stands again once the session is
// taken up.
// A hook's systemMessage is shown as a row, not given to Claude, and stands in
// the transcript. MessageDisplay runs for each text of Claude's, in a background
// session for each piece of one, with message_id, index, delta and final, true
// for the last piece alone. What it gives as displayContent takes the place of its
// own piece and of no other (measured in a terminal); one that fails leaves the
// piece as it is.
//
// From the documentation alone: that a failed turn runs StopFailure, with its
// class in "error"; none could be provoked.
//
// Not measured, and so only the stand-in's own choice:
//   - that a line is taken at the end of a call that a question of Claude's own held
//     up, as at the end of any other;
//   - how several held lines are taken (each as its own prompt, in order);
//   - that a line begins its turn with a record in the transcript only after its
//     hook has run, the text of that record (the bare line), and what stands
//     there of a line taken within a turn (nothing here);
//   - what an interrupt elsewhere than at a permission question, or a failed turn, does
//     to the lines held (they are kept, and begin a turn), and that an interrupt
//     anywhere, one from outside among them, has the source "user";
//   - what a failed turn leaves in the transcript copy (nothing here);
//   - what a prompt of the user's does that comes in a running turn (it waits
//     for the turn's end);
//   - what the session says of itself between a Stop and the turn of a held line
//     ("busy" here);
//   - how Claude Code refuses a line (the connection is closed).

// afterStop is how long after a turn's Stop a line that was kept during it
// starts a turn of its own (measured, once).
const afterStop = 60 * time.Millisecond

// afterInterrupt is the same after a turn that was interrupted (3 to 11 ms, five times).
const afterInterrupt = 5 * time.Millisecond

// A turn's script is the file "turn" in the session's folder, read and
// removed when a turn begins, else the control file's Session.Script. One
// directive a line, each line ended:
//
//	tool NAME          a call of the tool NAME: PreToolUse, then the call
//	                   lasts until the file tool.<n>.release is there (tool.<n>.started
//	                   says it began), then PostToolUse and the lines held are taken
//	pause              Claude works with no tool until pause.<n>.release is there
//	permission NAME    a call of the tool NAME that a person has to permit:
//	                   PreToolUse, PermissionRequest, the record says waiting and
//	                   permission.txt names the tool; once permission.answer is there
//	                   with the word allow, PostToolUse and the lines held, or with
//	                   the word deny, the end of the turn as interrupted
//	text TEXT          a text of Claude's, MessageDisplay once, whole
//	pieces N TEXT      the same text in N pieces cut at its words
//	stopfailure CLASS  the turn ends as one that failed, with the class of the failure
//
// The file "interrupt" in the folder interrupts the turn that runs, at its
// next wait or directive, and "cancel" does so as a request from outside does, by which
// what was kept is lost; one left from before is removed when a turn begins.
// The file "notify" gives the notification that comes 6 s after a question;
// "refuse" makes the session refuse each line; "mode" holds the permission mode it was
// switched to, "clear" is the user's /clear, taken while no turn runs. A test writes them
// with Steer.
// What reaches Claude is appended to saw.jsonl, what is shown of its texts to
// shown.jsonl, and the number of lines held is written to held.txt.
var scriptLine = regexp.MustCompile(`^(?:(tool|permission|text|pieces|stopfailure) (.+)|(pause))$`)

// prompt is what begins a turn, or reaches Claude within one.
type prompt struct {
	text   string
	record string // the sample of its record in the transcript, "" for none
	// request is what a request of the user's does in its turn; nil for others.
	request func()
	// untold: the turn is interrupted and no hook tells it.
	untold bool
	// wake: a hook of its own woke the session.
	wake bool
}

// byLine is the prompt of a line that begins a turn.
func byLine(text string) prompt {
	return prompt{text: text, record: "transcript_record/user_outside"}
}

// take is a line that comes in from outside: a turn at once when the session
// is idle, else kept.
func (cv *session) take(text string) { cv.takeAny(kept{text: text}) }

func (cv *session) takeAny(k kept) {
	cv.lmu.Lock()
	defer cv.lmu.Unlock()
	if cv.busy {
		cv.held = append(cv.held, k)
		cv.write("held.txt", strconv.Itoa(len(cv.held)))
		return
	}
	cv.busy = true
	go cv.run(k.prompt())
}

// claim makes the session busy for a turn; false while one runs.
func (cv *session) claim() bool {
	cv.lmu.Lock()
	defer cv.lmu.Unlock()
	if cv.busy {
		return false
	}
	cv.busy = true
	return true
}

// run is a turn and those that the lines kept meanwhile begin, one after the
// other.
func (cv *session) run(p prompt) {
	for ok := true; ok; p, ok = cv.following() {
		cv.turn(p)
	}
}

// following is the turn after the one that ended: of the first line kept, after
// its pause. With none the session is idle.
func (cv *session) following() (prompt, bool) {
	cv.lmu.Lock()
	if len(cv.held) == 0 {
		cv.busy = false
		cv.status("idle")
		cv.lmu.Unlock()
		return prompt{}, false
	}
	next := cv.held[0]
	cv.held = cv.held[1:]
	cv.write("held.txt", strconv.Itoa(len(cv.held)))
	pause := afterStop
	if cv.broken {
		pause = afterInterrupt
	}
	cv.lmu.Unlock()
	_ = clock.Sleep(context.Background(), clock.Real(), pause)
	return next.prompt(), true
}

// takeHeld is the lines kept, at the end of a tool call: each runs its
// UserPromptSubmit and what the hook gives reaches Claude.
func (cv *session) takeHeld() {
	cv.lmu.Lock()
	lines := cv.held
	cv.held = nil
	if len(lines) > 0 {
		cv.write("held.txt", "0")
	}
	cv.lmu.Unlock()
	for _, l := range lines {
		cv.submit(prompt{text: l.text})
	}
}

// submit runs UserPromptSubmit for a prompt, and what its text gives goes to
// Claude. The prompt's record comes after the hook: a hook that reads the
// transcript does not find it there yet.
func (cv *session) submit(p prompt) string {
	cv.mu.Lock()
	defer cv.mu.Unlock()
	note := cv.hook("UserPromptSubmit", map[string]any{"prompt": p.text}).context
	if note != "" {
		cv.append("saw.jsonl", note)
	}
	if p.request != nil {
		cv.record("transcript_copy/user", "text", inString(p.text))
	}
	if p.record != "" {
		cv.ownPrompt(p)
		cv.writeTitle()
	}
	return note
}

// append writes v as one line of JSON to the file of that name in the session's
// folder.
func (cv *session) append(name string, v any) {
	b, _ := json.Marshal(v)
	f, err := os.OpenFile(filepath.Join(cv.dir, name), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(append(b, '\n'))
}

// told says whether the file of that name is in the folder, and removes it.
func (cv *session) told(name string) bool {
	return os.Remove(filepath.Join(cv.dir, name)) == nil
}

// waitFile waits for the file of that name in the folder; false when the turn is
// interrupted first. It reads the file and removes it. Where a person is waited
// for, the file "notify" runs the notification that says so.
func (cv *session) waitFile(name string, person bool) (string, bool) {
	p := filepath.Join(cv.dir, name)
	for {
		if person && cv.told("notify") {
			cv.mu.Lock()
			cv.hook("Notification", map[string]any{"notification_type": "permission_prompt"})
			cv.mu.Unlock()
		}
		if b, err := os.ReadFile(p); err == nil && (len(b) > 0 || strings.HasSuffix(name, ".release")) {
			_ = os.Remove(p)
			return string(b), true
		}
		if cv.brokenOff() {
			return "", false
		}
		cv.look()
		_ = clock.Sleep(context.Background(), clock.Real(), 50*time.Millisecond)
	}
}

// script is the script of the turn that begins: its own file, else the control's.
// A file whose last line is not ended is still being written, and is left for the
// next turn.
func (cv *session) script() []string {
	text := ""
	p := filepath.Join(cv.dir, "turn")
	if b, err := os.ReadFile(p); err == nil && strings.HasSuffix(string(b), "\n") {
		_ = os.Remove(p)
		text = string(b)
	} else if cv.session != nil {
		text = cv.session.Script
	}
	var out []string
	for _, l := range strings.Split(text, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

// turn is one turn: its prompt, a question where the hook's text asks for one,
// what a request of the user's does, its script and its end.
func (cv *session) turn(p prompt) {
	cv.told("interrupt")
	cv.told("cancel")
	cv.status("busy")
	note := cv.submit(p)
	end, class := "Stop", ""
	if cv.socket != "" && strings.Contains(note, "call AskUserQuestion") && !cv.question(note) {
		end = "Interrupt"
	}
	if end == "Stop" && p.request != nil {
		p.request()
	}
	if end == "Stop" {
		end, class = cv.play(cv.script())
	}
	cv.lmu.Lock()
	cv.broken = end == "Interrupt"
	cv.lmu.Unlock()
	cv.mu.Lock()
	defer cv.mu.Unlock()
	switch {
	case p.untold || end == "Interrupt":
		cv.record("transcript_copy/result_interrupted")
	case end == "Stop":
		cv.record("transcript_copy/result")
	}
	if p.request != nil && end == "Stop" {
		cv.ownAnswer(cv.answers(), "done")
	}
	cv.writeTitle()
	switch {
	case p.untold:
	case end == "Interrupt":
		cv.hook("Interrupt", map[string]any{"source": "user"})
	case end == "StopFailure":
		cv.hook("StopFailure", map[string]any{"error": class})
	default:
		cv.hook("Stop", map[string]any{"stop_hook_active": p.wake, "background_tasks": []any{}})
	}
}

// question is the tool AskUserQuestion, which a hook's text asked for: the session
// writes that text to question.txt in its folder and waits for the file
// answer.txt, whose text is the answer; what the hook then gives is written to
// answered.txt. It is false when the question was left without an answer.
func (cv *session) question(note string) bool {
	tool := map[string]any{"tool_name": "AskUserQuestion"}
	cv.toolHook("PreToolUse", tool)
	_ = os.WriteFile(cv.boxFile(), []byte(note), 0o600)
	answer, ok := cv.box(note)
	if !ok {
		return false
	}
	cv.answered(note, answer)
	cv.takeHeld()
	return true
}

// askedFor finds the question in the text that asks for it.
var askedFor = regexp.MustCompile(`the question "([^"]*)"`)

// box is the question before the user, until it is answered; false when it was left.
func (cv *session) box(note string) (answer string, ok bool) {
	cv.told("notify")
	cv.status("waiting")
	cv.write("question.txt", note)
	answer, ok = cv.waitFile("answer.txt", true)
	_ = os.Remove(cv.boxFile())
	if ok {
		cv.status("busy")
	}
	return answer, ok
}

func (cv *session) answered(note, answer string) {
	question := "Which one?"
	if m := askedFor.FindStringSubmatch(note); m != nil {
		question = m[1]
	}
	cv.write("answered.txt", cv.toolHook("PostToolUse", map[string]any{"tool_name": "AskUserQuestion", "tool_response": map[string]any{
		"questions": []any{map[string]any{"question": question, "header": "Inbox", "options": []any{map[string]string{"label": "Bring it in"}, map[string]string{"label": "Later"}}}},
		"answers":   map[string]string{question: answer}}}))
}

// boxFile keeps the question that stands while the session's process ends, for the one
// that takes the session up again.
func (cv *session) boxFile() string {
	return filepath.Join(filepath.Dir(cv.dir), "box."+cv.id)
}

// boxAgain shows the question that stood when the session's process ended. Measured: its
// answer runs PreToolUse once more, PostToolUse, and UserPromptSubmit with an empty prompt.
func (cv *session) boxAgain(note string) {
	answer, ok := cv.box(note)
	if ok {
		cv.toolHook("PreToolUse", map[string]any{"tool_name": "AskUserQuestion"})
		cv.answered(note, answer)
		cv.submit(prompt{})
	}
	cv.mu.Lock()
	if ok {
		cv.record("transcript_copy/result")
		cv.hook("Stop", map[string]any{"stop_hook_active": false, "background_tasks": []any{}})
	} else {
		cv.record("transcript_copy/result_interrupted")
		cv.hook("Interrupt", map[string]any{"source": "user"})
	}
	cv.mu.Unlock()
	if next, ok := cv.following(); ok {
		cv.run(next)
	}
}

// toolHook runs a hook of a tool call and returns the text it gives.
func (cv *session) toolHook(event string, in map[string]any) string {
	cv.mu.Lock()
	defer cv.mu.Unlock()
	return cv.hook(event, in).context
}

// play runs the directives of a script and says how the turn ended: "Stop",
// "StopFailure" with its class, or "Interrupt".
func (cv *session) play(lines []string) (end, class string) {
	for _, line := range lines {
		if cv.brokenOff() {
			return "Interrupt", ""
		}
		m := scriptLine.FindStringSubmatch(line)
		if m == nil {
			violation(cv.records, "script of a turn: no directive in "+strconv.Quote(line))
			continue
		}
		arg := m[2]
		switch m[1] + m[3] {
		case "tool":
			n := cv.next()
			tool := map[string]any{"tool_name": arg}
			cv.toolHook("PreToolUse", tool)
			cv.write("tool."+n+".started", arg)
			if _, ok := cv.waitFile("tool."+n+".release", false); !ok {
				return "Interrupt", ""
			}
			cv.toolHook("PostToolUse", tool)
			cv.takeHeld()
		case "pause":
			n := cv.next()
			cv.write("pause."+n+".started", "")
			if _, ok := cv.waitFile("pause."+n+".release", false); !ok {
				return "Interrupt", ""
			}
		case "permission":
			if !cv.permission(arg) {
				return "Interrupt", ""
			}
		case "text":
			cv.display(arg, 1)
		case "pieces":
			count, text, _ := strings.Cut(arg, " ")
			n, err := strconv.Atoi(count)
			if err != nil || n < 1 {
				violation(cv.records, "script of a turn: pieces needs a number: "+strconv.Quote(line))
				continue
			}
			cv.display(text, n)
		case "stopfailure":
			return "StopFailure", arg
		}
	}
	return "Stop", ""
}

// permission is a tool call that a person has to permit; false when it was refused or the
// turn was interrupted.
func (cv *session) permission(name string) bool {
	tool := map[string]any{"tool_name": name}
	cv.toolHook("PreToolUse", tool)
	cv.toolHook("PermissionRequest", tool)
	cv.told("notify")
	cv.status("waiting")
	cv.write("permission.txt", name)
	answer, ok := cv.waitFile("permission.answer", true)
	if !ok {
		return false
	}
	switch answer = strings.TrimSpace(answer); answer {
	case "allow":
	case "deny":
		return false
	default:
		violation(cv.records, "script of a turn: a permission is answered with allow or deny, not "+strconv.Quote(answer))
	}
	cv.status("busy")
	cv.toolHook("PostToolUse", tool)
	cv.takeHeld()
	return true
}

// next numbers the tool calls and pauses of the session, from 1.
func (cv *session) next() string {
	cv.lmu.Lock()
	defer cv.lmu.Unlock()
	cv.tools++
	return strconv.Itoa(cv.tools)
}

// display is a text of Claude's, whole or cut into n pieces at its words, each
// piece run through MessageDisplay. What the hook gives as displayContent
// replaces what is shown of that piece; the transcript keeps the text.
func (cv *session) display(text string, n int) {
	cv.mu.Lock()
	number := cv.answers()
	cv.mu.Unlock()
	pieces := cut(text, n)
	shown := ""
	for i, p := range pieces {
		final := i == len(pieces)-1
		cv.mu.Lock()
		a := cv.hook("MessageDisplay", map[string]any{"message_id": answerID(number), "index": i, "delta": p, "final": final})
		cv.mu.Unlock()
		if a.display != "" {
			p = a.display
		}
		shown += p
	}
	cv.mu.Lock()
	cv.ownAnswer(number, text)
	cv.mu.Unlock()
	cv.append("shown.jsonl", map[string]any{"message_id": answerID(number), "pieces": len(pieces), "text": shown})
}

// cut is text in at most n pieces that together are the text, cut after words.
func cut(text string, n int) []string {
	words := strings.SplitAfter(text, " ")
	n = max(1, min(n, len(words)))
	out := make([]string, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, strings.Join(words[i*len(words)/n:(i+1)*len(words)/n], ""))
	}
	return out
}

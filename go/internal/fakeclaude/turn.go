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
// Measured of Claude Code (the facts of lines and displays, 2.1.358): a line
// written to the socket of a session in a turn is kept; when the present tool
// call has ended, UserPromptSubmit runs for it and its text reaches Claude,
// and the turn goes on. In a turn that calls no further tool the line is
// kept until that turn's Stop and then begins a turn of its own,
// UserPromptSubmit 60 ms later. A turn that is interrupted fires no Stop.
// A hook's systemMessage is shown as a row, not given to Claude, and stands in
// the transcript. MessageDisplay runs for each text of Claude's, in a
// background session for each piece of one, with message_id, index, delta
// and final, true for the last piece alone.
//
// Not measured, and so only the stand-in's own choice: how several held lines
// are taken (each as its own prompt, in order); what an interrupt does to the
// lines held (they are kept and each begins a turn); the hook events around a
// permission wait (none runs); what a turn ended by StopFailure does to the
// lines held (as after Stop); how Claude Code refuses a line (the connection
// is closed); what is the delta of a piece (the piece alone); what is shown of a
// text that is in pieces when its last piece has a displayContent (it replaces
// all of them).

// afterStop is how long after a turn's Stop a line that was kept during it
// starts a turn of its own (measured, once).
const afterStop = 60 * time.Millisecond

// A turn's script is the file "turn" in the session's folder, read and
// removed when a turn begins, else the control file's Session.Script. One
// directive a line:
//
//	tool NAME          a call of the tool NAME: PreToolUse, then the call
//	                   lasts until the file tool.<n>.release is there (tool.<n>.started
//	                   says it began), then PostToolUse and the lines held are taken
//	pause              Claude works with no tool until pause.<n>.release is there
//	permission NAME    the session waits for a person: its record says
//	                   waiting, permission.txt names the tool, and the turn goes on
//	                   once permission.answer is there (its text is kept in
//	                   permission.answered)
//	text TEXT          a text of Claude's, MessageDisplay once, whole
//	pieces N TEXT      the same text in N pieces cut at its words
//	stopfailure CLASS  the turn ends as one that failed, with the class of the failure
//
// The file "interrupt" in the folder interrupts the turn that runs, at its
// next wait or directive; "refuse" makes the session refuse each line.
// What reaches Claude is appended to saw.jsonl, what is shown of its texts to
// shown.jsonl, and the number of lines held is written to held.txt.
var scriptLine = regexp.MustCompile(`^(tool|pause|permission|text|pieces|stopfailure)(?: (.*))?$`)

// take is a line that comes in from outside: a turn at once when the session
// is idle, else kept.
func (cv *session) take(text string) {
	cv.lmu.Lock()
	if cv.busy {
		cv.held = append(cv.held, text)
		cv.write("held.txt", strconv.Itoa(len(cv.held)))
		cv.lmu.Unlock()
		return
	}
	cv.busy = true
	cv.lmu.Unlock()
	go cv.run(text)
}

// run is the turns of the session, one after the other, while lines are kept.
func (cv *session) run(text string) {
	for {
		cv.turn(text)
		cv.lmu.Lock()
		if len(cv.held) == 0 {
			cv.busy = false
			cv.status("idle")
			cv.lmu.Unlock()
			return
		}
		text, cv.held = cv.held[0], cv.held[1:]
		cv.write("held.txt", strconv.Itoa(len(cv.held)))
		cv.lmu.Unlock()
		_ = clock.Sleep(context.Background(), clock.Real(), afterStop)
	}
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
		cv.prompt(l)
	}
}

// prompt runs UserPromptSubmit for a prompt, and what its text gives goes to
// Claude.
func (cv *session) prompt(text string) string {
	cv.mu.Lock()
	_, note := cv.hookText("UserPromptSubmit", map[string]any{"prompt": text})
	cv.mu.Unlock()
	if note != "" {
		cv.append("saw.jsonl", note)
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

// interrupted tells that a person interrupted the turn, once.
func (cv *session) interrupted() bool {
	p := filepath.Join(cv.dir, "interrupt")
	if _, err := os.Stat(p); err != nil {
		return false
	}
	_ = os.Remove(p)
	return true
}

// waitFile waits for the file of that name in the folder; false when the turn is
// interrupted first. It reads the file and removes it.
func (cv *session) waitFile(name string) (string, bool) {
	p := filepath.Join(cv.dir, name)
	for {
		if b, err := os.ReadFile(p); err == nil && (len(b) > 0 || strings.HasSuffix(name, ".release")) {
			_ = os.Remove(p)
			return string(b), true
		}
		if cv.interrupted() {
			return "", false
		}
		_ = clock.Sleep(context.Background(), clock.Real(), 50*time.Millisecond)
	}
}

// script is the script of the turn that begins: its own file, else the control's.
func (cv *session) script() []string {
	text := ""
	p := filepath.Join(cv.dir, "turn")
	if b, err := os.ReadFile(p); err == nil {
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

// turn is one turn that a line starts. Where the hook's text asks for the tool
// AskUserQuestion, the session shows the question: it writes that text to
// question.txt in its folder and waits for the file answer.txt, whose text is
// the answer; what the hook then gives is written to answered.txt.
func (cv *session) turn(text string) {
	cv.mu.Lock()
	cv.status("busy")
	cv.mu.Unlock()
	note := cv.prompt(text)
	end, failed := "Stop", ""
	if strings.Contains(note, "call AskUserQuestion") {
		cv.mu.Lock()
		cv.hook("PreToolUse", map[string]any{"tool_name": "AskUserQuestion"})
		cv.status("waiting")
		cv.write("question.txt", note)
		cv.mu.Unlock()
		answer, ok := cv.waitFile("answer.txt")
		if !ok {
			end = ""
		} else {
			cv.mu.Lock()
			_, brought := cv.hookText("PostToolUse", map[string]any{"tool_name": "AskUserQuestion", "tool_response": map[string]any{
				"questions": []any{map[string]any{"header": "Inbox", "options": []any{map[string]string{"label": "Bring it in"}, map[string]string{"label": "Later"}}}},
				"answers":   map[string]string{"q": answer}}})
			cv.write("answered.txt", brought)
			cv.status("busy")
			cv.mu.Unlock()
		}
	}
	if end != "" {
		end, failed = cv.play(cv.script())
	}
	cv.mu.Lock()
	defer cv.mu.Unlock()
	switch end {
	case "":
		cv.record("transcript_copy/result_interrupted")
	case "StopFailure":
		cv.record("transcript_copy/result")
		cv.hook("StopFailure", map[string]any{"error": failed})
	default:
		cv.record("transcript_copy/result")
		cv.hook("Stop", map[string]any{"stop_hook_active": false, "background_tasks": []any{}})
	}
}

// play runs the directives of a script and says how the turn ended: "Stop",
// "StopFailure" with its class, or "" when it was interrupted.
func (cv *session) play(lines []string) (end, failed string) {
	for _, line := range lines {
		if cv.interrupted() {
			return "", ""
		}
		m := scriptLine.FindStringSubmatch(line)
		if m == nil {
			violation(cv.records, "script of a turn: no directive in "+strconv.Quote(line))
			continue
		}
		arg := m[2]
		switch m[1] {
		case "tool":
			n := cv.next()
			cv.mu.Lock()
			cv.hook("PreToolUse", map[string]any{"tool_name": arg})
			cv.mu.Unlock()
			cv.write("tool."+n+".started", arg)
			if _, ok := cv.waitFile("tool." + n + ".release"); !ok {
				return "", ""
			}
			cv.mu.Lock()
			cv.hook("PostToolUse", map[string]any{"tool_name": arg})
			cv.mu.Unlock()
			cv.takeHeld()
		case "pause":
			n := cv.next()
			cv.write("pause."+n+".started", "")
			if _, ok := cv.waitFile("pause." + n + ".release"); !ok {
				return "", ""
			}
		case "permission":
			cv.mu.Lock()
			cv.status("waiting")
			cv.write("permission.txt", arg)
			cv.mu.Unlock()
			answer, ok := cv.waitFile("permission.answer")
			if !ok {
				return "", ""
			}
			cv.write("permission.answered", answer)
			cv.mu.Lock()
			cv.status("busy")
			cv.mu.Unlock()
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

// next numbers the tool calls and pauses of the session, from 1.
func (cv *session) next() string {
	cv.lmu.Lock()
	defer cv.lmu.Unlock()
	cv.tools++
	return strconv.Itoa(cv.tools)
}

// display is a text of Claude's, whole or cut into n pieces at its words, each
// piece run through MessageDisplay. What the hook gives as displayContent of
// the last piece replaces what is shown; the transcript keeps the text.
func (cv *session) display(text string, n int) {
	id := "msg_fake" + strconv.Itoa(os.Getpid()) + "_" + strconv.Itoa(cv.turns+1)
	pieces := cut(text, n)
	shown := text
	for i, p := range pieces {
		final := i == len(pieces)-1
		cv.mu.Lock()
		_, out := cv.hookRaw("MessageDisplay", map[string]any{"message_id": id, "index": i, "delta": p, "final": final})
		cv.mu.Unlock()
		if d := hookDisplay(out); final && d != "" {
			shown = d
		}
	}
	cv.mu.Lock()
	cv.turns++
	cv.ownAnswer(text)
	cv.mu.Unlock()
	cv.append("shown.jsonl", map[string]any{"message_id": id, "pieces": len(pieces), "text": shown})
}

// cut is text in at most n pieces that together are the text, cut after words.
func cut(text string, n int) []string {
	words := strings.SplitAfter(text, " ")
	if n > len(words) {
		n = len(words)
	}
	if n < 1 {
		return []string{text}
	}
	out := make([]string, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, strings.Join(words[i*len(words)/n:(i+1)*len(words)/n], ""))
	}
	return out
}

// hookDisplay is the displayContent a hook's JSON answer gives, "" when none.
func hookDisplay(out []byte) string {
	var a struct {
		Specific struct {
			Content string `json:"displayContent"`
		} `json:"hookSpecificOutput"`
	}
	if json.Unmarshal([]byte(strings.TrimSpace(string(out))), &a) != nil {
		return ""
	}
	return a.Specific.Content
}

// hookSystemMessage is the systemMessage a hook's JSON answer gives, "" when none.
func hookSystemMessage(out []byte) string {
	var a struct {
		Message string `json:"systemMessage"`
	}
	if json.Unmarshal([]byte(strings.TrimSpace(string(out))), &a) != nil {
		return ""
	}
	return a.Message
}

var lineBreak = regexp.MustCompile(`\r\n|\n|\r`)

// notice is what a systemMessage shows (measured, the app and the transcript):
// a folded row, in which each line begins with the name of the hook's event and
// "says: ", a line break of any kind beginning a new line. It is not given to
// Claude and stands in the transcript as an attachment; the rows are appended to
// notices.txt in the session's folder. Of the attachment only its type was seen.
func (cv *session) notice(event, message string) {
	var rows []string
	for _, l := range lineBreak.Split(message, -1) {
		rows = append(rows, event+" says: "+l)
	}
	text := strings.Join(rows, "\n")
	if cv.dir != "" {
		if f, err := os.OpenFile(filepath.Join(cv.dir, "notices.txt"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
			_, _ = f.WriteString(text + "\n")
			f.Close()
		}
	}
	cv.own(fill("transcript_record/hook_system_message", "text", inString(text), "event", event,
		"uuid", "n"+strconv.Itoa(cv.turns), "time", stamp(), "session", cv.localID(), "version", cv.version))
}

package fakeclaude

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"nestbox/internal/clock"
)

// hookContext is the text a hook's JSON answer gives the model, "" when none.
func hookContext(out []byte) string {
	var a struct {
		Specific struct {
			Context string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if json.Unmarshal(bytes.TrimSpace(out), &a) != nil {
		return ""
	}
	return a.Specific.Context
}

// listen opens the session's socket and keeps its record, idle.
func (cv *session) listen() {
	socket := strings.TrimSuffix(recordPath(), ".json") + ".sock"
	if os.MkdirAll(filepath.Dir(socket), 0o700) != nil {
		return
	}
	l, err := net.Listen("unix", socket)
	if err != nil {
		return
	}
	cv.socket = socket
	cv.status("idle")
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			var in struct {
				Message struct {
					Content string `json:"content"`
				} `json:"message"`
			}
			b, _ := bufio.NewReader(conn).ReadBytes('\n')
			conn.Close()
			if json.Unmarshal(b, &in) == nil && in.Message.Content != "" {
				cv.line(in.Message.Content)
			}
		}
	}()
}

// recordPath is Claude Code's record of the session's process.
func recordPath() string {
	return filepath.Join(filepath.Dir(filepath.Dir(projectDir())), "sessions", strconv.Itoa(os.Getpid())+".json")
}

func (cv *session) status(s string) {
	b := []byte(fill("open_session_record", "pid", strconv.Itoa(os.Getpid()), "session", LocalID(cv.id),
		"status", s, "socket", inString(cv.socket)))
	p := recordPath()
	if os.MkdirAll(filepath.Dir(p), 0o700) == nil && os.WriteFile(p+".tmp", b, 0o600) == nil {
		_ = os.Rename(p+".tmp", p)
	}
}

// write puts a file into the session's folder in one step, since a test reads it as
// soon as it is there.
func (cv *session) write(name, text string) {
	p := filepath.Join(cv.dir, name)
	if os.WriteFile(p+".tmp", []byte(text), 0o600) == nil {
		_ = os.Rename(p+".tmp", p)
	}
}

// line is a turn that a line from outside starts. Where the hook's text asks
// for the tool AskUserQuestion, the session shows the question: it writes that
// text to question.txt in its folder and waits for the file answer.txt, whose
// text is the answer; what the hook then gives is written to answered.txt.
func (cv *session) line(text string) {
	cv.mu.Lock()
	defer cv.mu.Unlock()
	cv.status("busy")
	_, note := cv.hookText("UserPromptSubmit", map[string]any{"prompt": text})
	if strings.Contains(note, "call AskUserQuestion") {
		cv.hook("PreToolUse", map[string]any{"tool_name": "AskUserQuestion"})
		cv.status("waiting")
		cv.write("question.txt", note)
		var answer []byte
		for len(answer) == 0 { // the test writes it in place
			_ = clock.Sleep(context.Background(), clock.Real(), 50*time.Millisecond)
			answer, _ = os.ReadFile(filepath.Join(cv.dir, "answer.txt"))
		}
		_, brought := cv.hookText("PostToolUse", map[string]any{"tool_name": "AskUserQuestion", "tool_response": map[string]any{
			"questions": []any{map[string]any{"header": "Inbox", "options": []any{map[string]string{"label": "Bring it in"}, map[string]string{"label": "Later"}}}},
			"answers":   map[string]string{"q": string(answer)}}})
		cv.write("answered.txt", brought)
	}
	cv.record("transcript_copy/result")
	cv.hook("Stop", map[string]any{"stop_hook_active": false, "background_tasks": []any{}})
	cv.status("idle")
}

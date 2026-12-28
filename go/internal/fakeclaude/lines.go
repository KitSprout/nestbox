package fakeclaude

import (
	"bufio"
	"bytes"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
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
			if _, err := os.Stat(filepath.Join(cv.dir, "refuse")); err == nil {
				// A line refused on purpose: the connection is closed and
				// nothing is taken. How Claude Code refuses one was not measured.
				conn.Close()
				continue
			}
			var in struct {
				Message struct {
					Content string `json:"content"`
				} `json:"message"`
			}
			b, _ := bufio.NewReader(conn).ReadBytes('\n')
			conn.Close()
			if json.Unmarshal(b, &in) == nil && in.Message.Content != "" {
				cv.take(in.Message.Content)
			}
		}
	}()
}

// recordPath is Claude Code's record of the session's process.
func recordPath() string {
	return filepath.Join(filepath.Dir(filepath.Dir(projectDir())), "sessions", strconv.Itoa(os.Getpid())+".json")
}

func (cv *session) status(s string) {
	b := []byte(fill("open_session_record", "pid", strconv.Itoa(os.Getpid()), "session", cv.localID(),
		"status", s, "socket", inString(cv.socket)))
	if cv.job != "" {
		b = []byte(fill("open_session_record/background", "pid", strconv.Itoa(os.Getpid()), "session", cv.localID(), "job", cv.job,
			"status", s, "socket", inString(cv.socket), "bridge", inString(cv.bridge)))
	}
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

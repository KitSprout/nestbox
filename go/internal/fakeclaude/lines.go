package fakeclaude

import (
	"bufio"
	"cmp"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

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
	cv.changeRecord(func() { cv.socket, cv.state = socket, "idle" })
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
			switch {
			case json.Unmarshal(b, &in) != nil || in.Message.Content == "":
			case cv.letsIn():
				cv.take(in.Message.Content)
			default: // how Claude Code shows one that it keeps out was not measured
				cv.append("keptout.jsonl", in.Message.Content)
			}
		}
	}()
}

// recordPath is Claude Code's record of the session's process.
func recordPath() string {
	return filepath.Join(filepath.Dir(filepath.Dir(projectDir())), "sessions", strconv.Itoa(os.Getpid())+".json")
}

// status puts the session's status into its record.
func (cv *session) status(s string) { cv.changeRecord(func() { cv.state = s }) }

// changeRecord changes what the session's record says and writes it: the one place
// that does either, so that one change never undoes another. A session that takes
// no lines keeps no record.
func (cv *session) changeRecord(change func()) {
	cv.rmu.Lock()
	defer cv.rmu.Unlock()
	change()
	if cv.socket == "" {
		return
	}
	b := []byte(fill("open_session_record", "pid", strconv.Itoa(os.Getpid()), "session", cv.localID(),
		"status", cv.state, "socket", inString(cv.socket)))
	if cv.job != "" {
		b = []byte(fill("open_session_record/background", "pid", strconv.Itoa(os.Getpid()), "session", cv.localID(), "job", cv.job, "name", inString(cmp.Or(cv.title, cv.job)),
			"status", cv.state, "socket", inString(cv.socket), "bridge", inString(cv.bridge)))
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

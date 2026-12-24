package claudecli

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"time"
)

// SessionIdle is the status of a session that waits for the next prompt.
const SessionIdle = "idle"

// OpenSession is a session that runs, by the record Claude Code keeps of it.
type OpenSession struct {
	ID     string `json:"sessionId"` // the id its hooks give
	Status string `json:"status"`    // idle, busy or waiting
	Socket string `json:"messagingSocketPath"`
}

// OpenSessions reads the records of the sessions that run, by their id; one
// that cannot be read is left out, and of two with one id, as a killed process
// may leave, the newer counts.
func OpenSessions(configDir string) map[string]OpenSession {
	files, _ := filepath.Glob(filepath.Join(configDir, "sessions", "*.json"))
	out := map[string]OpenSession{}
	written := map[string]time.Time{}
	for _, f := range files {
		var s OpenSession
		b, err := os.ReadFile(f)
		if err != nil || json.Unmarshal(b, &s) != nil || s.ID == "" {
			continue
		}
		var at time.Time
		if st, err := os.Stat(f); err == nil {
			at = st.ModTime()
		}
		if old, twice := written[s.ID]; !twice || at.After(old) {
			out[s.ID], written[s.ID] = s, at
		}
	}
	return out
}

// sendTimeout bounds one line to a session's socket.
const sendTimeout = 5 * time.Second

// SendLine writes text to a session's socket, where an idle session takes it
// up as a prompt. No answer comes back.
func SendLine(ctx context.Context, socket, text string) error {
	b, err := json.Marshal(map[string]any{"type": "user", "message": map[string]string{"role": "user", "content": text}})
	if err != nil {
		return err
	}
	conn, err := (&net.Dialer{Timeout: sendTimeout}).DialContext(ctx, "unix", socket)
	if err != nil {
		return err
	}
	defer conn.Close()
	if d, ok := ctx.Deadline(); ok {
		_ = conn.SetWriteDeadline(d)
	}
	_, err = conn.Write(append(b, '\n'))
	return err
}

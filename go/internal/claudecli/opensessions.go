package claudecli

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"time"

	"nestbox/internal/claudetext"
)

// OpenSessions reads the records of the sessions that run, by their id; one
// that cannot be read is left out, and of two with one id, as a killed process
// may leave, the newer counts.
func OpenSessions(configDir string) map[string]claudetext.OpenSession {
	files, _ := filepath.Glob(filepath.Join(configDir, "sessions", "*.json"))
	out := map[string]claudetext.OpenSession{}
	written := map[string]time.Time{}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		s, ok := claudetext.ParseOpenSession(b)
		if !ok {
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
	line, err := claudetext.PromptLine(text)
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
	_, err = conn.Write(line)
	return err
}

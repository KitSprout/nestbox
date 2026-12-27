package claudetext

import "encoding/json"

// SessionIdle is the status of a session that waits for the next prompt.
const SessionIdle = "idle"

// OpenSession is a session that runs, by the record Claude Code keeps of it.
type OpenSession struct {
	ID     string `json:"sessionId"` // the id its hooks give
	Status string `json:"status"`    // idle, busy or waiting
	Socket string `json:"messagingSocketPath"`
}

// ParseOpenSession reads the record of one session; ok is false when it is none.
func ParseOpenSession(b []byte) (s OpenSession, ok bool) {
	if json.Unmarshal(b, &s) != nil || s.ID == "" {
		return OpenSession{}, false
	}
	return s, true
}

// PromptLine is the line that, written to a session's socket, gives it text as a
// prompt.
func PromptLine(text string) ([]byte, error) {
	b, err := json.Marshal(map[string]any{"type": "user", "message": map[string]string{"role": "user", "content": text}})
	return append(b, '\n'), err
}

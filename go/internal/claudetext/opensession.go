package claudetext

import (
	"encoding/json"
	"slices"
	"strings"

	"nestbox/internal/pattern"
)

// SessionIdle is the status of a session that waits for the next prompt.
const SessionIdle = "idle"

// SessionBusy is the status of a session at work.
const SessionBusy = "busy"

// OpenSession is a session that runs, by the record Claude Code keeps of it.
type OpenSession struct {
	ID     string `json:"sessionId"` // the id its hooks give
	Status string `json:"status"`    // idle, busy or waiting
	Socket string `json:"messagingSocketPath"`
	// Job is the short id of a session in the background, "" for any other, and
	// Bridge its id at the backend; "" without Remote Control and once it was
	// archived in the app.
	Job    string `json:"jobId"`
	Bridge string `json:"bridgeSessionId"`
	// Started is the start of its process as Claude Code wrote it down (proc.Info.StartedAs);
	// "" where the record has none that is a text.
	Started string `json:"-"`
}

// ParseOpenSession reads the record of one session; ok is false when it is none.
func ParseOpenSession(b []byte) (s OpenSession, ok bool) {
	if json.Unmarshal(b, &s) != nil || s.ID == "" {
		return OpenSession{}, false
	}
	var by struct {
		Started any `json:"procStart"`
	}
	_ = json.Unmarshal(b, &by)
	s.Started, _ = by.Started.(string)
	return s, true
}

// jobID is the short id of a session in the background.
var jobID = pattern.Late(`\b[0-9a-f]{8}\b`)

// OpenedJob is the short id in what claude --bg printed; "" where there is none, or
// where it cannot be told which it is. title is the session's, whose words are none.
func OpenedJob(printed, title string) string {
	named := jobID().FindAllString(title, -1)
	job := ""
	for _, id := range jobID().FindAllString(string(StripANSI([]byte(printed))), -1) {
		switch {
		case slices.Contains(named, id) || id == job:
		case job != "":
			return ""
		default:
			job = id
		}
	}
	return job
}

// IsJob reports whether s is the record of the session that claude --bg printed job
// for: the whole id begins with the short one.
func (s OpenSession) IsJob(job string) bool {
	return job != "" && s.Job == job && strings.HasPrefix(s.ID, job)
}

// archivedElsewhere is what the debug log of a session in the background says once it
// was archived in the app; its process goes on.
const archivedElsewhere = "archived from another device or app (code 4090)"

// ArchivedElsewhere reports whether a line of a session's debug log says so.
func ArchivedElsewhere(line string) bool { return strings.Contains(line, archivedElsewhere) }

// PromptLine is the line that, written to a session's socket, gives it text as a
// prompt.
func PromptLine(text string) ([]byte, error) {
	b, err := json.Marshal(map[string]any{"type": "user", "message": map[string]string{"role": "user", "content": text}})
	return append(b, '\n'), err
}

// HasOpenSession tells whether a record of a session that runs has what nestbox reads
// of it; untold of one that is no whole object, as while it is written.
func HasOpenSession(b []byte) Has {
	if s, ok := ParseOpenSession(b); ok && s.Status != "" && s.Socket != "" {
		return HasIt
	}
	if fieldsOf(b) == nil {
		return HasUntold
	}
	return HasNot
}

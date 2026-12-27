// Package files reads the files that tell what no hook does about a
// session: the transcript copy and debug log a service writes for each
// session process, the service's own debug log, and Claude Code's
// transcript with its title and last context figure. Only the ends of the
// files are read, and no state is kept beyond what a caller hands back in.
package files

// A session's context figure, read from Claude Code's own transcript of
// it (the file the hooks name): the tokens in use at its last model reply.
// Only numbers are read, never the text.

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// contextReadTail is the most of a transcript's end a context read takes.
//
//nestbox:fixed context_read_tail
const contextReadTail = 1 << 20

type transcriptLine struct {
	Type        string    `json:"type"`
	IsSidechain bool      `json:"isSidechain"`
	Timestamp   time.Time `json:"timestamp"`
	Message     struct {
		Model string `json:"model"`
		Usage *struct {
			Input         int64 `json:"input_tokens"`
			CacheCreation int64 `json:"cache_creation_input_tokens"`
			CacheRead     int64 `json:"cache_read_input_tokens"`
			// Writes, by the lifetime the request gave the cache.
			Writes *struct {
				Hour    int64 `json:"ephemeral_1h_input_tokens"`
				Minutes int64 `json:"ephemeral_5m_input_tokens"`
			} `json:"cache_creation"`
		} `json:"usage"`
	} `json:"message"`
}

// Figure is what a transcript's last main-thread model reply says; Model is
// empty when the read found none.
type Figure struct {
	Used  int64
	Model string
	At    time.Time
	// CacheTTL is the prompt cache's lifetime in use: that of the newest
	// main-thread reply that wrote cache (one hour if it wrote any one-hour
	// tokens, else five minutes); 0 when the read found no such reply.
	CacheTTL time.Duration
}

// cacheTTL is the cache lifetime a reply's writes used; 0 when it wrote none.
func (l *transcriptLine) cacheTTL() time.Duration {
	w := l.Message.Usage.Writes
	switch {
	case w == nil:
		return 0
	case w.Hour > 0:
		return time.Hour
	case w.Minutes > 0:
		return 5 * time.Minute
	}
	return 0
}

// LastContext reads the end of the transcript at path (at most
// contextReadTail bytes) for the last main-thread model reply, and for the
// cache lifetime the replies before it in the same bytes, back to the newest
// that wrote cache, when that reply only read it.
func LastContext(path string) (Figure, error) {
	f, err := os.Open(path)
	if err != nil {
		return Figure{}, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return Figure{}, err
	}
	start := int64(0)
	if st.Size() > contextReadTail {
		start = st.Size() - contextReadTail
	}
	buf := make([]byte, st.Size()-start)
	if _, err := f.ReadAt(buf, start); err != nil && err != io.EOF {
		return Figure{}, err
	}
	if start > 0 { // the first line is cut: drop it
		if i := bytes.IndexByte(buf, '\n'); i >= 0 {
			buf = buf[i+1:]
		} else {
			buf = nil
		}
	}
	lines := bytes.Split(buf, []byte{'\n'})
	var fig Figure
	for i := len(lines) - 1; i >= 0; i-- {
		var l transcriptLine
		if len(bytes.TrimSpace(lines[i])) == 0 || json.Unmarshal(lines[i], &l) != nil {
			continue
		}
		if l.Type != "assistant" || l.IsSidechain || l.Message.Usage == nil || l.Message.Model == "" || l.Message.Model == "<synthetic>" {
			continue
		}
		if fig.Model == "" {
			u := l.Message.Usage
			fig = Figure{Used: u.Input + u.CacheCreation + u.CacheRead, Model: l.Message.Model, At: l.Timestamp}
		}
		if fig.CacheTTL = l.cacheTTL(); fig.CacheTTL > 0 {
			break
		}
	}
	return fig, nil
}

// findClaudeTranscript is the transcript of a session whose hooks never
// named one: the file named by its session id under one of the config
// folder's project folders; "" when there is none.
func findClaudeTranscript(configDir, id string) string {
	if configDir == "" || id == "" || strings.ContainsAny(id, `/\`) || strings.HasPrefix(id, "pid:") {
		return ""
	}
	hits, err := filepath.Glob(filepath.Join(configDir, "projects", "*", id+".jsonl"))
	if err != nil || len(hits) == 0 {
		return ""
	}
	return hits[0]
}

// TranscriptOf is the path of a session's Claude Code transcript: the
// one its hooks named, else the file of its local session id (or its own id)
// under the config folder.
func TranscriptOf(named, localID, id, configDir string) string {
	if named != "" {
		return named
	}
	if p := findClaudeTranscript(configDir, localID); p != "" {
		return p
	}
	return findClaudeTranscript(configDir, id)
}

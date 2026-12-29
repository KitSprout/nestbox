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
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"nestbox/internal/claudetext"
	"nestbox/internal/fsx"
)

// contextReadTail is the most of a transcript's end a context read takes.
//
//nestbox:fixed context_read_tail
const contextReadTail = 1 << 20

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
		r, ok := claudetext.ParseReply(lines[i])
		if !ok {
			continue
		}
		if fig.Model == "" {
			fig = Figure{Used: r.Used, Model: r.Model, At: r.At}
		}
		if fig.CacheTTL = r.CacheTTL; fig.CacheTTL > 0 {
			break
		}
	}
	return fig, nil
}

// HasRecords tells whether the end of the transcript at path holds a record in a form
// known.
func HasRecords(path string) claudetext.Has {
	f, err := os.Open(path)
	if err != nil {
		return claudetext.HasUntold
	}
	defer f.Close()
	return claudetext.HasRecords(bytes.Split(tailOf(f), []byte{'\n'}))
}

// findClaudeTranscript is the transcript of a session whose hooks never
// named one: the file named by its session id under one of the config
// folder's project folders; "" when there is none.
func findClaudeTranscript(configDir, id string) string {
	if configDir == "" || id == "" || strings.ContainsAny(id, `/\`) || strings.HasPrefix(id, "pid:") {
		return ""
	}
	// The file is asked for by its name: a project's folder can hold thousands.
	projects, _ := fsx.Match(configDir, "projects/*")
	for _, dir := range projects {
		p := filepath.Join(dir, id+".jsonl")
		if _, err := os.Lstat(p); err == nil {
			return p
		}
	}
	return ""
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

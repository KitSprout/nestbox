package plugin

import (
	"bytes"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"nestbox/internal/claudetext"
)

// hookFailure is one hook of the plugin that did not run to its end, as a
// session's debug log records it.
type hookFailure struct {
	At     time.Time // the line's time
	Hook   string    // the event with its matched value, as the line names it ("SessionStart:startup")
	Ending string    // how it ended ("finished with status 1 (27ms)", "timed out after 5000ms (5035ms)")
}

// parseHooksLine reads one line of a debug log: ok when it is a failure of a
// hook of nestbox's plugin, on one of the plugin's events. The plugin loaded
// through CLAUDE_CODE_PLUGIN_DIRS is the first hook of each of its events.
func parseHooksLine(line string) (hookFailure, bool) {
	l, ok := claudetext.ParseDebugLine(line)
	if !ok {
		return hookFailure{}, false
	}
	h, ok := l.HookEnd(pluginName)
	if !ok || !h.Failed || !slices.Contains(HookEvents(), h.Event) {
		return hookFailure{}, false
	}
	return hookFailure{At: l.At, Hook: h.Hook, Ending: h.Ending}, true
}

// tailKept is the most of a log's end one scan reads.
const tailKept = 1 << 20

// scanLog reads the complete lines of the debug log at path from byte offset
// from on (where an earlier scan stopped; 0 for none) and returns the hook
// failures among them that are after since, and where the next scan starts:
// after the last complete line read. A file shorter than from is a new one,
// read from its start. Only the last tailKept bytes are read. An unreadable
// file has no failures and the next scan starts where this one did.
func scanLog(path string, from int64, since time.Time) ([]hookFailure, int64) {
	f, err := os.Open(path)
	if err != nil {
		return nil, from
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, from
	}
	size := st.Size()
	if from > size {
		from = 0
	}
	start := max(from, size-tailKept)
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return nil, from
	}
	b, err := io.ReadAll(io.LimitReader(f, size-start))
	if err != nil {
		return nil, from
	}
	end := bytes.LastIndexByte(b, '\n')
	if end < 0 {
		return nil, from
	}
	lines := strings.Split(string(b[:end]), "\n")
	if start > from {
		lines = lines[1:] // the read began inside a line
	}
	var out []hookFailure
	for _, l := range lines {
		if fl, ok := parseHooksLine(l); ok && fl.At.After(since) {
			out = append(out, fl)
		}
	}
	return out, start + int64(end) + 1
}

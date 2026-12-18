package plugin

import (
	"bytes"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
)

// A hook's line in a session's debug log, as Claude Code writes it:
// "<time> [DEBUG] Hooks: <event>[:<value>] [command hook] (plugin
// nestbox@inline) <ending>". The plugin loaded through
// CLAUDE_CODE_PLUGIN_DIRS is named nestbox@inline.
const (
	hooksPrefix  = "Hooks: "
	pluginMark   = "] (plugin " + pluginName + "@inline) "
	endFinished  = "finished with status "
	endCompleted = "completed with status "
	endTimedOut  = "timed out after "
	endNoStart   = "failed to start"
	commandStart = " ["
)

// hookFailure is one hook of the plugin that did not run to its end, as a
// session's debug log records it.
type hookFailure struct {
	At     time.Time // the line's time
	Hook   string    // the event with its matched value, as the line names it ("SessionStart:startup")
	Ending string    // how it ended ("finished with status 1 (27ms)", "timed out after 5000ms (5035ms)")
}

// parseHooksLine reads one line of a debug log: ok when it is a failure of a
// hook of nestbox's plugin. A non-zero status, a time-out and a hook that
// failed to start count; "moved to the background" and "cancelled" do not.
// The line counts only as the logger's own message: it begins with "Hooks: "
// and names one of the plugin's events before the command, or it is the
// second form (parseSecondForm), which begins with the event. The same words
// elsewhere in a line, above all in the echo of a hook's output that the log
// writes, are not a hook's end.
func parseHooksLine(line string) (hookFailure, bool) {
	at, msg, ok := parseDebugLine(line)
	if !ok {
		return hookFailure{}, false
	}
	if !strings.HasPrefix(msg, hooksPrefix) {
		return parseSecondForm(at, msg)
	}
	rest := msg[len(hooksPrefix):]
	j := strings.Index(rest, pluginMark)
	if j < 0 {
		return hookFailure{}, false
	}
	hook, _, _ := strings.Cut(rest[:j], commandStart)
	event, _, _ := strings.Cut(hook, ":")
	if strings.ContainsAny(hook, " \t") || !slices.Contains(HookEvents(), event) {
		return hookFailure{}, false
	}
	ending := strings.TrimSpace(rest[j+len(pluginMark):])
	if !failedEnding(ending) {
		return hookFailure{}, false
	}
	return hookFailure{At: at, Hook: hook, Ending: ending}, true
}

// The second form of a hook's end, which names no plugin:
// "<event>[:<value>] [command hook N] completed with status S", or
// "[command hook]" when the event has one hook only. nestbox's plugin is
// the first hook of each of its events (the first form names it as command
// hook 1), so only hook 1, or the only hook, is taken as nestbox's.
var secondFormHooks = []string{" [command hook 1] ", " [command hook] "}

func parseSecondForm(at time.Time, msg string) (hookFailure, bool) {
	for _, mark := range secondFormHooks {
		hook, ending, ok := strings.Cut(msg, mark)
		if !ok {
			continue
		}
		event, _, _ := strings.Cut(hook, ":")
		if hook == "" || strings.ContainsAny(hook, " \t") || !slices.Contains(HookEvents(), event) ||
			!strings.HasPrefix(ending, endCompleted) || !failedEnding(ending) {
			return hookFailure{}, false
		}
		return hookFailure{At: at, Hook: hook, Ending: strings.TrimSpace(ending)}, true
	}
	return hookFailure{}, false
}

// parseDebugLine splits a stamped line, "2026-11-20T14:54:38.306Z [DEBUG]
// message": its time and its message after the level tag. ok is false for
// anything else, such as the continuation of an entry.
func parseDebugLine(s string) (at time.Time, msg string, ok bool) {
	tok, rest, found := strings.Cut(s, " ")
	if !found || len(tok) < 20 || tok[4] != '-' || tok[10] != 'T' || len(rest) < 3 || rest[0] != '[' {
		return time.Time{}, "", false
	}
	at, err := time.Parse(time.RFC3339Nano, tok)
	if err != nil {
		return time.Time{}, "", false
	}
	end := strings.Index(rest, "] ")
	if end < 2 {
		return time.Time{}, "", false
	}
	for _, c := range rest[1:end] {
		if c < 'A' || c > 'Z' {
			return time.Time{}, "", false
		}
	}
	return at, rest[end+2:], true
}

// failedEnding tells whether a hook's ending is one that counts as a
// failure.
func failedEnding(ending string) bool {
	switch {
	case strings.HasPrefix(ending, endFinished), strings.HasPrefix(ending, endCompleted):
		rest := strings.TrimPrefix(strings.TrimPrefix(ending, endFinished), endCompleted)
		word, _, _ := strings.Cut(rest, " ")
		n, err := strconv.Atoi(word)
		return err == nil && n != 0
	case strings.HasPrefix(ending, endTimedOut), strings.HasPrefix(ending, endNoStart):
		return true
	}
	return false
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

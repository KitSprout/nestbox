package files

// The files of a session that tell what no hook does, as observed on
// real Claude Code: the transcript copy the service writes for each
// session (bridge-transcript-<id>.jsonl, one JSON record per message
// it relays) and the session's own debug log (debug-<id>.log beside
// the service's debug log). Up to 2.1.328 the copy lies beside the service's
// debug log; from 2.1.332 under the home's .claude/child-logs, and the
// service's debug log names each process's copy as it spawns it. Only the
// ends of these files are read.
//
// Everything here rests on the records' and lines' format as captured on
// real services; the module asks only the exported functions, so a change of
// format is met in this package.

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"nestbox/internal/core/hooktext"
)

// tailBytes is how much of the end of a file is read: well beyond the
// records of a turn's end, while a long session's file stays unread.
const tailBytes = 1 << 20

// linesFrom reads the complete lines of path from the byte offset from on,
// at most the last tailBytes of that part, each with its offset, and where
// the next read starts. A line cut by the start of the read and one still
// being written are left out; a file shorter than from is read from its
// start.
func linesFrom(path string, from int64) (lines []string, offs []int64, next int64, err error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, from, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, nil, from, err
	}
	size := info.Size()
	if from > size {
		from = 0
	}
	start := max(from, size-tailBytes)
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return nil, nil, from, err
	}
	b, err := io.ReadAll(io.LimitReader(f, size-start))
	if err != nil {
		return nil, nil, from, err
	}
	end := bytes.LastIndexByte(b, '\n')
	if end < 0 {
		return []string{}, []int64{}, from, nil
	}
	lines = strings.Split(string(b[:end]), "\n")
	offs = make([]int64, len(lines))
	off := start
	for i, l := range lines {
		offs[i] = off
		off += int64(len(l)) + 1
	}
	if start > from {
		lines, offs = lines[1:], offs[1:]
	}
	return lines, offs, start + int64(end) + 1, nil
}

// record is what is read of a transcript copy's record.
type record struct {
	Type    string `json:"type"`
	Subtype string `json:"subtype"`
	Hook    string `json:"hook_name"`
	Request struct {
		Subtype string `json:"subtype"`
		Reason  string `json:"reason"`
	} `json:"request"`
}

// turnStart: a user message, or system/init for a turn the session
// starts by itself.
func (r record) turnStart() bool {
	return r.Type == "user" || r.Type == "system" && r.Subtype == "init"
}

// result: every turn's end leaves one, an interrupted turn's included.
func (r record) result() bool { return r.Type == "result" }

// newProcess: the SessionStart hook's record each process writes once.
func (r record) newProcess() bool {
	return r.Type == "system" && (r.Subtype == "hook_response" || r.Subtype == "hook_started") &&
		strings.HasPrefix(r.Hook, "SessionStart")
}

func (r record) endSession() bool {
	return r.Type == "control_request" && r.Request.Subtype == "end_session"
}

// promptRecord is what is read of a transcript's user record to tell who
// sent it.
type promptRecord struct {
	Type         string `json:"type"`
	IsMeta       bool   `json:"isMeta"`
	PromptSource string `json:"promptSource"`
	Message      struct {
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

// systemPrompt: a prompt Claude Code sent by itself, not the user.
func (r promptRecord) systemPrompt() bool { return r.IsMeta || r.PromptSource == "system" }

// text is the record's message text: a string, or its text parts joined.
func (r promptRecord) text() string {
	var s string
	if json.Unmarshal(r.Message.Content, &s) == nil {
		return s
	}
	var parts []struct {
		Type, Text string
	}
	if json.Unmarshal(r.Message.Content, &parts) != nil {
		return ""
	}
	var b strings.Builder
	for _, p := range parts {
		if p.Type == "text" {
			b.WriteString(p.Text)
		}
	}
	return b.String()
}

// of tells whether the record is the prompt's. Around a line that a local
// program wrote to the session Claude Code puts words of its own.
func (r promptRecord) of(prompt string) bool {
	t := r.text()
	if t == prompt {
		return true
	}
	rest, ok := strings.CutPrefix(t, hooktext.Lead+"\n"+prompt)
	return ok && r.systemPrompt() && (rest == "" || rest[0] == '\n')
}

// promptTailBytes is how much of a transcript's end is read for its last
// record.
const promptTailBytes = 64 << 10

// PromptAhead is how far on a prompt's record is looked for, in bytes: Claude
// Code writes it before what the turn does.
const PromptAhead = 1 << 20

func records(path string) ([]record, []int64, error) {
	lines, offs, _, err := linesFrom(path, 0)
	if err != nil {
		return nil, nil, err
	}
	out, at := make([]record, 0, len(lines)), make([]int64, 0, len(lines))
	for i, l := range lines {
		var r record
		if json.Unmarshal([]byte(l), &r) == nil {
			out, at = append(out, r), append(at, offs[i])
		}
	}
	return out, at, nil
}

// Turns is what the end of a transcript copy says of its turns: the offsets
// of its newest turn start and newest result, -1 for none in the part read.
// recognised tells whether the part read held any record of a known kind,
// so that a copy saying nothing (empty, or in a format not known) is not
// taken for one with no turn.
type Turns struct {
	start, result int64
	recognised    bool
}

func (t Turns) Known() bool { return t.start >= 0 || t.result >= 0 }
func (t Turns) Ended() bool { return t.result > t.start }

// turnsOf reads the turns at the end of a transcript copy.
func turnsOf(path string) (Turns, error) {
	t := Turns{start: -1, result: -1}
	recs, offs, err := records(path)
	if err != nil {
		return t, err
	}
	for i, r := range recs {
		switch {
		case r.turnStart():
			t.start = offs[i]
		case r.result():
			t.result = offs[i]
		case r.newProcess(), r.endSession():
		default:
			continue
		}
		t.recognised = true
	}
	return t, nil
}

// Copies keeps what was read of each transcript copy, so that a copy
// unchanged since the last scan is not read again. It is used by one
// worker at a time.
type Copies map[string]copyRead

type copyRead struct {
	size int64
	mod  time.Time
	t    Turns
	used bool
}

// Turns reads the turns of a copy, again only when its size or time changed,
// and its size.
func (c Copies) Turns(path string) (Turns, int64, error) {
	info, err := os.Stat(path)
	if err != nil {
		return Turns{start: -1, result: -1}, 0, err
	}
	if r, ok := c[path]; ok && r.size == info.Size() && r.mod.Equal(info.ModTime()) {
		r.used = true
		c[path] = r
		return r.t, r.size, nil
	}
	t, err := turnsOf(path)
	if err != nil {
		delete(c, path)
		return t, 0, err
	}
	c[path] = copyRead{size: info.Size(), mod: info.ModTime(), t: t, used: true}
	return t, info.Size(), nil
}

// Prune drops the copies not read since the last prune.
func (c Copies) Prune() {
	for p, r := range c {
		if !r.used {
			delete(c, p)
			continue
		}
		r.used = false
		c[p] = r
	}
}

// NoTurnUnderWay tells from a transcript copy alone whether no turn is
// under way: no turn at all (a session never used) or the newest turn
// start has a result after it. known is false when the file cannot be read,
// when the part read holds no record of a known kind (an empty copy, or a
// format not known), and when the file is longer than the part read and
// that part holds no turn.
func NoTurnUnderWay(t Turns, size int64) (idle, known bool) {
	switch {
	case t.Known():
		return t.Ended(), true
	case !t.recognised, size > tailBytes:
		return false, false
	}
	return true, true
}

// Debug log lines read for archiving, each only as the logger's own
// message: the same words echoed in a hook's output never count.
const (
	lineArchived = "[print.ts] end_session received, reason=archived"
	lineStale    = "[print.ts] stale 'archived' end_session ignored"
	lineEpoch    = "CCRClient: Epoch mismatch (409, reason="
	lineEpochArc = "CCRClient: Epoch mismatch (409, reason=session_not_active)"
)

// ArchivedAt tells whether a session's own debug log has an archive's
// end_session stamped between from and to: the archive that ended it then,
// whatever its log says later (a refused resume after a restart, say).
func ArchivedAt(sessionDebugLog string, from, to time.Time) bool {
	lines, _, _, err := linesFrom(sessionDebugLog, 0)
	if err != nil {
		return false
	}
	for _, text := range lines {
		if l, ok := parseDebugLine(text); ok && !l.at.Before(from) && !l.at.After(to) && l.says(lineArchived) {
			return true
		}
	}
	return false
}

// Archived tells whether a session whose process ended was archived.
// Its own debug log decides first, from the lines stamped since its process
// started (the newest such line wins): an archive's end_session, or the
// Epoch mismatch of an archived pre-created session after a restart;
// any other Epoch mismatch and a stale end_session are not. Else the
// transcript copy's newest end_session with reason archived counts, unless
// a later process or turn started after it, or the lifecycle began with a
// resume.
func Archived(sessionDebugLog, transcript string, since time.Time) bool {
	if lines, _, _, err := linesFrom(sessionDebugLog, 0); err == nil {
		from := since.Add(-time.Second)
		decided, arc := false, false
		for _, text := range lines {
			l, ok := parseDebugLine(text)
			if !ok || l.at.Before(from) {
				continue
			}
			switch {
			case l.says(lineArchived):
				decided, arc = true, true
			case l.says(lineStale):
				decided, arc = true, false
			case l.says(lineEpochArc):
				decided, arc = true, true
			case l.says(lineEpoch):
				decided, arc = true, false
			}
		}
		if decided {
			return arc
		}
	}
	if transcript == "" {
		return false
	}
	recs, _, err := records(transcript)
	if err != nil {
		return false
	}
	end, resumed := false, false
	for _, r := range recs {
		switch {
		case r.newProcess():
			end, resumed = false, strings.HasSuffix(r.Hook, ":resume")
		case r.endSession():
			end = r.Request.Reason == "archived" && !resumed
		case r.turnStart():
			end = false
		}
	}
	return end
}

// debugLine is one stamped line of a Claude Code debug log:
// "<ISO time> [<LEVEL>] <message>".
type debugLine struct {
	at    time.Time
	level string
	msg   string
}

func parseDebugLine(s string) (debugLine, bool) {
	tok, rest, ok := strings.Cut(s, " ")
	if !ok || len(tok) < 20 || tok[4] != '-' || tok[10] != 'T' {
		return debugLine{}, false
	}
	at, err := time.Parse(time.RFC3339Nano, tok)
	if err != nil || len(rest) < 3 || rest[0] != '[' {
		return debugLine{}, false
	}
	end := strings.Index(rest, "] ")
	if end < 2 {
		return debugLine{}, false
	}
	for _, c := range rest[1:end] {
		if c < 'A' || c > 'Z' {
			return debugLine{}, false
		}
	}
	return debugLine{at: at, level: rest[1:end], msg: rest[end+2:]}, true
}

// says reports whether the logger's message begins with pattern.
func (l debugLine) says(pattern string) bool { return strings.HasPrefix(l.msg, pattern) }

// maxDetail is the most characters an event quotes of a log line.
const maxDetail = 200

// detail is what an event quotes of a log line: its message without a
// quoted error's stack and "Error: " prefixes, cut to maxDetail characters.
func detail(l debugLine) string {
	s := l.msg
	if rest, quoted := strings.CutPrefix(s, `"`); quoted {
		msg, _, stack := strings.Cut(rest, `\n`)
		if !stack {
			msg = strings.TrimSuffix(msg, `"`)
		}
		bare := msg
		for {
			next, ok := strings.CutPrefix(bare, "Error: ")
			if !ok {
				break
			}
			bare = next
		}
		if strings.TrimSpace(bare) != "" {
			msg = bare
		}
		s = msg
	}
	if utf8.RuneCountInString(s) <= maxDetail {
		return s
	}
	return string([]rune(s)[:maxDetail-1]) + "…"
}

// TranscriptName is the file name of a session's transcript copy.
func TranscriptName(id string) string { return "bridge-transcript-" + id + ".jsonl" }

// Lines of the service's debug log the module reads.
const (
	lineTranscriptLog = "[bridge:session] Transcript log: "
	lineAtCapacity    = "[bridge:work] At capacity ("
	lineSpawnError    = "spawn error: "
	lineNoFolder      = "Bridge session failed: working folder not found"
	lineProcessExited = "Bridge session failed: Process exited with error"
	// lineExitStatus is the service's line for a session process that
	// ended: "[bridge:session] sessionId=... workId=<id> exited
	// status=<status> duration=<d>". It comes just before the line above
	// and is the only one of the two that names the session.
	lineExitStatus = "[bridge:session] "
	exitWorkID     = " workId="
	exitStatus     = " exited status="
	exitDuration   = " duration="
)

// exitPair is how close the line naming an ended process must come before
// the failure line for the two to be one exit.
const exitPair = time.Second

// maxLogLine bounds a line the service log follower looks at; longer lines
// are passed over.
const maxLogLine = 64 << 10

// ServiceLog follows one service's debug log: each read takes only what was
// written since the last. It notes the transcript copy each session
// process was given and the lines that say a session could not open.
// It is used by one worker at a time.
//
// Claude Code appends to the log across runs, so a follower that starts
// afresh (a warden start, a service start) takes the cannot-open lines only
// when stamped at since or later, and its first read takes at most the last
// firstReadBytes of the file.
type ServiceLog struct {
	Path  string
	Since time.Time
	off   int64
	named map[string]string // by session id, the newest copy named for it
	// exit is the newest line naming an ended session process, for
	// the failure line that follows it.
	exit exitLine
}

// exitLine is one line naming an ended session process.
type exitLine struct {
	session string
	at      time.Time
	start   time.Time
}

// firstReadBytes bounds a follower's first read of a service's debug log,
// which a long-lived service may have grown large: well beyond the lines of
// the sessions of any one run.
const firstReadBytes = 8 << 20

// OpenLine is a service log line that says a session could not open.
type OpenLine struct {
	Reason string // ReasonFull or ReasonCannotStart
	Exited bool   // a process exit, which a registered session's death also writes
	At     time.Time
	Detail string
	// Session is the session whose process exited, when the service named
	// it; "" when not. Refused tells that the session's own debug log
	// says the backend refused it as archived (a session of an earlier
	// run that the service resumed); Cause is the last error that log gave
	// for this process, "" when none. DebugLog is the session's own
	// debug log when Session is known, else the service's.
	Session  string
	Refused  bool
	Cause    string
	DebugLog string
}

// Reasons of an open failure.
const (
	ReasonFull        = "at_capacity"
	ReasonCannotStart = "cannot_start"
)

// Update reads the lines written since the last read.
func (s *ServiceLog) Update() ([]OpenLine, error) {
	f, err := os.Open(s.Path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	size := info.Size()
	if size < s.off {
		s.off = 0
	}
	if size == s.off {
		return nil, nil
	}
	long := false
	if s.off == 0 && size > firstReadBytes {
		// The line cut by the start of the read is passed over.
		s.off, long = size-firstReadBytes, true
	}
	if _, err := f.Seek(s.off, io.SeekStart); err != nil {
		return nil, err
	}
	br := bufio.NewReaderSize(io.LimitReader(f, size-s.off), maxLogLine)
	read := s.off
	var out []OpenLine
	for {
		chunk, err := br.ReadSlice('\n')
		read += int64(len(chunk))
		switch {
		case err == nil:
			if !long {
				if o, ok := s.note(strings.TrimRight(string(chunk), "\r\n")); ok {
					out = append(out, o)
				}
			}
			long, s.off = false, read
		case errors.Is(err, bufio.ErrBufferFull):
			long = true
		case errors.Is(err, io.EOF):
			return out, nil
		default:
			return out, err
		}
	}
}

// note takes one complete line.
func (s *ServiceLog) note(text string) (OpenLine, bool) {
	l, ok := parseDebugLine(text)
	if !ok {
		return OpenLine{}, false
	}
	switch {
	case l.says(lineTranscriptLog):
		s.name(strings.TrimSpace(strings.TrimPrefix(l.msg, lineTranscriptLog)))
	case l.at.Before(s.Since):
		// A failure to open before this follower's start was a former
		// run's or was judged by the warden then.
	case l.says(lineAtCapacity):
		return OpenLine{Reason: ReasonFull, At: l.at, Detail: detail(l), DebugLog: s.Path}, true
	case strings.Contains(l.msg, lineProcessExited):
		o := OpenLine{Reason: ReasonCannotStart, Exited: true, At: l.at, Detail: detail(l), DebugLog: s.Path}
		if e := s.exit; e.session != "" && !l.at.Before(e.at) && l.at.Sub(e.at) <= exitPair {
			s.exit = exitLine{}
			o.Session, o.DebugLog = e.session, filepath.Join(filepath.Dir(s.Path), "debug-"+e.session+".log")
			o.Refused = Archived(o.DebugLog, s.named[e.session], e.start)
			o.Cause = lastError(o.DebugLog, e.start)
		}
		return o, true
	case strings.Contains(l.msg, lineSpawnError) || strings.Contains(l.msg, lineNoFolder):
		return OpenLine{Reason: ReasonCannotStart, At: l.at, Detail: detail(l), DebugLog: s.Path}, true
	case l.says(lineExitStatus):
		if e, ok := parseExit(l); ok {
			s.exit = e
		}
	}
	return OpenLine{}, false
}

// parseExit reads a line naming an ended session process; its start is
// the line's time less the duration the line gives, else a second before.
func parseExit(l debugLine) (exitLine, bool) {
	_, rest, ok := strings.Cut(l.msg, exitWorkID)
	if !ok {
		return exitLine{}, false
	}
	id, rest, ok := strings.Cut(rest, exitStatus)
	if !ok || id == "" || strings.ContainsAny(id, " /") {
		return exitLine{}, false
	}
	e := exitLine{session: id, at: l.at, start: l.at.Add(-exitPair)}
	if _, d, ok := strings.Cut(rest, exitDuration); ok {
		// A duration over a minute has its parts apart ("6h 28m 37s"):
		// the parts are read up to the first word that is none.
		var parts []string
		for _, w := range strings.Fields(d) {
			if _, err := time.ParseDuration(w); err != nil {
				break
			}
			parts = append(parts, w)
		}
		if dur, err := time.ParseDuration(strings.Join(parts, "")); err == nil && dur >= 0 {
			e.start = l.at.Add(-dur - exitPair)
		}
	}
	return e, true
}

// lastError is the message of the last error line a session's debug
// log stamped since its process started, as an event quotes it; "" when
// none.
func lastError(sessionDebugLog string, since time.Time) string {
	lines, _, _, err := linesFrom(sessionDebugLog, 0)
	if err != nil {
		return ""
	}
	from, last := since.Add(-time.Second), ""
	for _, text := range lines {
		if l, ok := parseDebugLine(text); ok && l.level == "ERROR" && !l.at.Before(from) {
			last = strings.TrimPrefix(detail(l), "Error: ")
		}
	}
	return last
}

// Named is the transcript copy the log named for the session, "" when
// none.
func (s *ServiceLog) Named(id string) string { return s.named[id] }

func (s *ServiceLog) name(path string) {
	if !filepath.IsAbs(path) {
		return
	}
	path = filepath.Clean(path)
	id, ok := strings.CutPrefix(filepath.Base(path), "bridge-transcript-")
	if !ok {
		return
	}
	if id, ok = strings.CutSuffix(id, ".jsonl"); !ok || id == "" {
		return
	}
	if s.named == nil {
		s.named = map[string]string{}
	}
	s.named[id] = path
}

// startMargin is how much earlier than a process's start its transcript
// copy may have been written and still count as its own: the service opens
// the file a moment before it spawns the process.
const startMargin = 100 * time.Millisecond

func writtenSince(path string, start time.Time) (os.FileInfo, bool) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, false
	}
	return info, !info.ModTime().Before(start.Add(-startMargin))
}

// FindTranscript is the transcript copy of the session process that
// started at start, "" when none can be told: the path the service's debug
// log named, once the process has written it; else the one place of places
// written since the start (none when two different files were). A copy
// older than the process is an earlier process's and never counts.
func FindTranscript(named string, places []string, start time.Time) string {
	if start.IsZero() {
		return ""
	}
	if named != "" {
		if _, ok := writtenSince(named, start); ok {
			return named
		}
		return ""
	}
	found, foundInfo := "", os.FileInfo(nil)
	for _, p := range places {
		info, ok := writtenSince(p, start)
		if !ok {
			continue
		}
		if foundInfo != nil && !os.SameFile(foundInfo, info) {
			return ""
		}
		if foundInfo == nil {
			found, foundInfo = p, info
		}
	}
	return found
}

// PromptMark is where in the transcript at path to look for the record of the
// prompt just submitted: from its last record on, which may already be it.
func PromptMark(path string) int64 {
	info, err := os.Stat(path)
	if err != nil {
		return 0
	}
	_, offs, _, err := linesFrom(path, max(0, info.Size()-promptTailBytes))
	if err != nil || len(offs) == 0 {
		return info.Size()
	}
	return offs[len(offs)-1]
}

// PromptSince looks for the record of a prompt in the transcript at path from
// the offset from on. system tells whether Claude Code sent it by itself
// rather than the user; found is false while the transcript cannot be read or
// holds no such record, and the next look then begins at next.
func PromptSince(path string, from int64, prompt string) (system, found bool, next int64) {
	f, err := os.Open(path)
	if err != nil {
		return false, false, from
	}
	defer f.Close()
	if _, err := f.Seek(from, io.SeekStart); err != nil {
		return false, false, from
	}
	b, err := io.ReadAll(io.LimitReader(f, PromptAhead))
	if err != nil {
		return false, false, from
	}
	end := bytes.LastIndexByte(b, '\n') + 1
	if end == 0 && len(b) == PromptAhead {
		end = len(b) // one record longer than that: not a prompt's
	}
	for _, l := range strings.Split(string(b[:end]), "\n") {
		var r promptRecord
		if json.Unmarshal([]byte(l), &r) == nil && r.Type == "user" && r.of(prompt) {
			return r.systemPrompt(), true, from
		}
	}
	return false, false, from + int64(end)
}

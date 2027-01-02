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
// What a record or a line says is read in claudetext, whose forms were captured
// on real services; which part of a file counts is decided here.

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"nestbox/internal/claudetext"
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

// promptTailBytes is how much of a transcript's end is read for its last
// record.
const promptTailBytes = 64 << 10

// PromptAhead is how far on a prompt's record is looked for, in bytes: Claude
// Code writes it before what the turn does.
const PromptAhead = 1 << 20

func records(path string) ([]claudetext.CopyRecord, []int64, error) {
	lines, offs, _, err := linesFrom(path, 0)
	if err != nil {
		return nil, nil, err
	}
	out, at := make([]claudetext.CopyRecord, 0, len(lines)), make([]int64, 0, len(lines))
	for i, l := range lines {
		if r, ok := claudetext.ParseCopyRecord([]byte(l)); ok {
			out, at = append(out, r), append(at, offs[i])
		}
	}
	return out, at, nil
}

// Turns is what the end of a transcript copy says of its turns: the offsets
// of its newest turn start, newest init record and newest result, -1 for none in the
// part read. An init record counts as a start once Claude's work follows it; until then
// it may be one without a turn.
// recognised tells whether the part read held any record of a known kind,
// so that a copy saying nothing (empty, or in a format not known) is not
// taken for one with no turn.
type Turns struct {
	start, init, result int64
	recognised          bool
}

func (t Turns) Known() bool { return t.start >= 0 || t.init >= 0 || t.result >= 0 }

// Ended says that the newest turn has ended, an init record alone taken for the start of
// one: a turn that the session began by itself is not ended by the one before.
func (t Turns) Ended() bool { return t.result > max(t.start, t.init) }

// Over is Ended for a session whose hooks have said that its turn is over: an init record
// alone is no new one.
func (t Turns) Over() bool { return t.result > t.start }

// turnsOf reads the turns at the end of a transcript copy.
func turnsOf(path string) (Turns, error) {
	t := Turns{start: -1, init: -1, result: -1}
	recs, offs, err := records(path)
	if err != nil {
		return t, err
	}
	for i, r := range recs {
		switch r.Kind {
		case claudetext.CopyTurnStart:
			t.start = offs[i]
		case claudetext.CopyInit:
			t.init = offs[i]
		case claudetext.CopyWork:
			if t.init > t.result {
				t.start = max(t.start, t.init)
			}
			continue
		case claudetext.CopyTurnEnd:
			t.result = offs[i]
		case claudetext.CopyNewProcess, claudetext.CopyEndSession:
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
		return Turns{start: -1, init: -1, result: -1}, 0, err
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

// ArchivedAt tells whether a session's own debug log has an archive's
// end_session stamped between from and to: the archive that ended it then,
// whatever its log says later (a refused resume after a restart, say).
func ArchivedAt(sessionDebugLog string, from, to time.Time) bool {
	lines, _, _, err := linesFrom(sessionDebugLog, 0)
	if err != nil {
		return false
	}
	for _, text := range lines {
		l, ok := claudetext.ParseDebugLine(text)
		if !ok || l.At.Before(from) || l.At.After(to) {
			continue
		}
		if e, ok := l.InSession().(claudetext.ArchiveEnd); ok && !e.Stale {
			return true
		}
	}
	return false
}

// Archived tells whether a session whose process ended was archived.
// Its own debug log, which lies at one of the places debugLogs, decides first,
// from the lines stamped since its process
// started (the newest such line wins): an archive's end_session, or the
// Epoch mismatch of an archived pre-created session after a restart;
// any other Epoch mismatch and a stale end_session are not. Else the
// transcript copy's newest end_session with reason archived counts, unless
// a later process or turn started after it, or the lifecycle began with a
// resume.
func Archived(debugLogs []string, transcript string, since time.Time) bool {
	from := since.Add(-time.Second)
	for _, log := range debugLogs {
		lines, _, _, err := linesFrom(log, 0)
		if err != nil {
			continue
		}
		decided, arc := false, false
		for _, text := range lines {
			l, ok := claudetext.ParseDebugLine(text)
			if !ok || l.At.Before(from) {
				continue
			}
			switch v := l.InSession().(type) {
			case claudetext.ArchiveEnd:
				decided, arc = true, !v.Stale
			case claudetext.Refused:
				decided, arc = true, v.Archived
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
		switch r.Kind {
		case claudetext.CopyNewProcess:
			end, resumed = false, r.Resumed
		case claudetext.CopyEndSession:
			end = r.Archived && !resumed
		case claudetext.CopyTurnStart, claudetext.CopyInit:
			end = false
		}
	}
	return end
}

// maxDetail is the most characters an event quotes of a log line.
const maxDetail = 200

// detail is what an event quotes of a log line: its text, cut to maxDetail
// characters.
func detail(l claudetext.DebugLine) string {
	s := l.Text()
	if utf8.RuneCountInString(s) <= maxDetail {
		return s
	}
	return string([]rune(s)[:maxDetail-1]) + "…"
}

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
	// run is when the service whose log it follows now began, ended whether a line of
	// it since then named an ended process of a session, begun the sessions whose
	// process it named since then, and gone when each of those was first found
	// without its process.
	run   time.Time
	ended bool
	begun map[string]bool
	gone  map[string]time.Time
}

// goneWait is how long the line that a session's process ended may come after the
// process is gone.
const goneWait = time.Minute

// Follow says since when the service runs that writes the log now. What an earlier one
// wrote, or left open, says nothing of it: it may have been another version, and one
// that ends need not say that its sessions did.
func (s *ServiceLog) Follow(run time.Time) {
	if s.begun == nil || !s.run.Equal(run) {
		s.run, s.ended, s.begun, s.gone = run, false, map[string]bool{}, map[string]time.Time{}
	}
}

// Gone notes that the process of a session of this run is gone.
func (s *ServiceLog) Gone(id string, now time.Time) {
	if _, ok := s.gone[id]; !ok && s.begun[id] {
		s.gone[id] = now
	}
}

// Runs notes that the session has a process, perhaps again.
func (s *ServiceLog) Runs(id string) { delete(s.gone, id) }

// TellsEnds tells whether the log has the line of an ended process: not where one is
// gone for goneWait without it, though the log named the session when it began.
func (s *ServiceLog) TellsEnds(now time.Time) claudetext.Has {
	if s.ended {
		return claudetext.HasIt
	}
	for _, at := range s.gone {
		if now.Sub(at) >= goneWait {
			return claudetext.HasNot
		}
	}
	return claudetext.HasUntold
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
	Gone     time.Time // when that log said that the backend has the session no more, else zero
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
	l, ok := claudetext.ParseDebugLine(text)
	if !ok {
		return OpenLine{}, false
	}
	said := l.OfProcesses()
	if c, ok := said.(claudetext.CopyNamed); ok {
		s.name(c.Path)
		if id, ok := claudetext.CopySession(filepath.Base(c.Path)); ok && s.begun != nil && !l.At.Before(s.run) {
			s.begun[id] = true
		}
		return OpenLine{}, false
	}
	if e, ok := said.(claudetext.ProcessEnded); ok && !l.At.Before(s.run) && e.Session != "" {
		s.ended = true // one before this follower's start too
	}
	if l.At.Before(s.Since) {
		// A failure to open before this follower's start was a former
		// run's or was judged by the warden then.
		return OpenLine{}, false
	}
	switch v := said.(type) {
	case claudetext.AtCapacity:
		return OpenLine{Reason: ReasonFull, At: l.At, Detail: detail(l), DebugLog: s.Path}, true
	case claudetext.CannotStart:
		o := OpenLine{Reason: ReasonCannotStart, Exited: v.Exited, At: l.At, Detail: detail(l), DebugLog: s.Path}
		if e := s.exit; v.Exited && e.session != "" && !l.At.Before(e.at) && l.At.Sub(e.at) <= exitPair {
			s.exit = exitLine{}
			o.Session, o.DebugLog = e.session, filepath.Join(filepath.Dir(s.Path), claudetext.SessionLogName(e.session))
			o.Refused = Archived([]string{o.DebugLog}, s.named[e.session], e.start)
			o.Gone = GoneAt([]string{o.DebugLog}, e.start)
			o.Cause = lastError(o.DebugLog, e.start)
		}
		return o, true
	case claudetext.ProcessEnded:
		s.exit = exitOf(l.At, v)
	}
	return OpenLine{}, false
}

// exitOf is the exit of a session's process that a line stamped at names: it
// started as long before as it ran, less exitPair.
func exitOf(at time.Time, e claudetext.ProcessEnded) exitLine {
	return exitLine{session: e.Session, at: at, start: at.Add(-e.Ran - exitPair)}
}

// lastError is the message of the last error line a session's debug
// log stamped since its process started, as an event quotes it; "" when
// none. The end of a hook is no cause: a session goes on after it, and each wake of nestbox's
// leaves such a line.
func lastError(sessionDebugLog string, since time.Time) string {
	lines, _, _, err := linesFrom(sessionDebugLog, 0)
	if err != nil {
		return ""
	}
	from, last := since.Add(-time.Second), ""
	for _, text := range lines {
		if l, ok := claudetext.ParseDebugLine(text); ok && l.Level == claudetext.LevelError && !l.OfHook() && !l.At.Before(from) {
			last = strings.TrimPrefix(detail(l), claudetext.ErrorLead)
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
	id, ok := claudetext.CopySession(filepath.Base(path))
	if !ok {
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
		if r, ok := claudetext.ParsePrompt([]byte(l)); ok && r.Is(prompt) {
			return r.BySystem, true, from
		}
	}
	return false, false, from + int64(end)
}

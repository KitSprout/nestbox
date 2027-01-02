// Package scan reads the session processes under the running services and
// the signal files the hook program spooled; it runs in workers and touches
// no state of the sessions module.
package scan

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"nestbox/internal/claudetext"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/proc"
	"nestbox/internal/sessions/files"
)

// ExitNear is how close to a registered session's process ending a
// process exit line must be to be that session's death.
const ExitNear = 10 * time.Second

// Child is one session process under a held service.
type Child struct {
	Folder string
	ID     string // its backend id, or "pid:<n>"
	Start  time.Time
	// Transcript is its transcript copy, "" when none can be told.
	Transcript string
	// NoTurn and NoTurnKnown: what the copy says of a turn under way, read
	// only for a process that never sent a signal.
	NoTurn, NoTurnKnown bool
	// CopyEnded and CopyKnown: what the copy says of the newest turn, read
	// for a registered session, CopyOver the same where its hooks have said that the
	// turn is over (files.Turns); ReadAt is when the read began.
	CopyEnded, CopyOver, CopyKnown bool
	ReadAt                         time.Time
	// Ctx is the transcript's latest context, read when the copy shows the
	// turn that began at CtxFor has ended; CtxRead tells a read was made
	// (Ctx.Model is empty when the transcript had no reply).
	Ctx     files.Figure
	CtxFor  time.Time
	CtxRead bool
	// Worked: a registered session of In.Quiet has worked a turn in this process, by a
	// reply since it began.
	Worked bool
}

// CtxJob is a registered session whose turn has not been read for its
// context yet.
type CtxJob struct {
	Transcript, LocalID, ID string
	Turn                    time.Time
	Stopped                 bool // its hooks have said that the turn is over
}

// QuietJob is where the transcript of a registered session is found, and when its newest
// signal came.
type QuietJob struct {
	Transcript, LocalID string
	Signal              time.Time
}

// QuietSince says whether a process that began at start has had no signal, by the newest
// one of its session. One close before it may be its own, as the system's clock has it.
func QuietSince(start, signal time.Time) bool { return signal.Before(start.Add(-time.Second)) }

// QuietReads keeps when the last reply in a transcript was, by its path, so that one that has
// not changed is not read at each scan. It is used by one worker at a time.
type QuietReads map[string]quietRead

type quietRead struct {
	size      int64
	mod, last time.Time
}

// worked says whether a turn was worked in the process that began at start: the transcript
// holds a reply since then. One that cannot be read says nothing.
func (r QuietReads) worked(path string, start time.Time) bool {
	info, err := os.Stat(path)
	if err != nil {
		return false
	}
	read, ok := r[path]
	if !ok || read.size != info.Size() || !read.mod.Equal(info.ModTime()) {
		last, err := files.LastContext(path)
		if err != nil {
			return false
		}
		read = quietRead{info.Size(), info.ModTime(), last.At}
		r[path] = read
	}
	return !read.last.IsZero() && !read.last.Before(start)
}

// Known is a registered session as the module last saw its process.
type Known struct {
	Folder, Transcript string
	Start              time.Time
}

// In is what a process scan needs.
type In struct {
	Proc       proc.Proc
	Lay        layout.Layout
	Services   map[int]string    // the running services by pid
	Began      map[int]time.Time // and when each began
	Registered map[string]bool
	CtxJobs    map[string]CtxJob // by session id
	ConfigDir  string
	// Quiet are the registered sessions whose newest signal is as old as given: where that
	// is before a process of theirs began, a turn of it is looked for.
	Quiet  map[string]QuietJob
	Read   QuietReads                   // used by this worker only
	Seen   map[string]Known             // the registered sessions' processes as last seen
	Ending map[string]Known             // sessions a SessionEnd ended, Start being when
	Logs   map[string]*files.ServiceLog // by folder; used by this worker only
	Copies files.Copies                 // used by this worker only
	Now    func() time.Time
	// Look are, by folder, the capabilities of its Claude Code version that are not
	// known to be there: only for those is anything read beside the rest.
	Look map[string][]string
}

// The capabilities that a scan can tell of.
const (
	CapEndLines   = "session_end_lines"
	CapRecord     = "session_record"
	CapTranscript = "transcript"
)

// Saw is what a scan saw of a capability in a folder.
type Saw struct {
	Folder, Capability string
	Has                claudetext.Has
}

// Out is what a process scan found.
type Out struct {
	Kids     []Child
	Archived map[string]bool // registered sessions whose process is gone: archived or not
	// Gone: those of them that are not archived and that the backend has no more, by when
	// their log said so.
	Gone map[string]time.Time
	// EndArchived: sessions a SessionEnd ended whose process is gone,
	// archived or not by the archive line of that end.
	EndArchived map[string]bool
	Opens       map[string][]files.OpenLine // by folder, the lines saying a session could not open
	// Saw is what was seen of In.Look, and NoRecord the registered sessions that run
	// and of which Claude Code keeps no record, or one without what is read.
	Saw      []Saw
	NoRecord []string
}

// saw notes what a scan saw, but for what says nothing.
func (o *Out) saw(folder, capability string, has claudetext.Has) {
	if has != claudetext.HasUntold {
		o.Saw = append(o.Saw, Saw{folder, capability, has})
	}
}

func (in In) looks(folder, capability string) bool {
	return slices.Contains(in.Look[folder], capability)
}

// logFolders are the folders a session's files may lie in beside its service's
// debug log: those of a session that an earlier version's service held stay where
// that version had them.
func logFolders(lay layout.Layout, folder string) []string {
	return []string{lay.ServiceLogs(ipc.Folder(folder).Parts()), lay.OlderServiceLogs(folder)}
}

// places are where a session's transcript copy may lie when the
// service's debug log names none: beside the service's debug log (up to
// 2.1.328) and under the home's .claude/child-logs (from 2.1.332).
func places(lay layout.Layout, folder, id string) []string {
	var out []string
	for _, dir := range append(logFolders(lay, folder), lay.ClaudeChildLogs()) {
		out = append(out, filepath.Join(dir, claudetext.CopyName(id)))
	}
	return out
}

// DebugLogs are where a session's own debug log may lie, beside the service's.
func DebugLogs(lay layout.Layout, folder, id string) []string {
	var out []string
	for _, dir := range logFolders(lay, folder) {
		out = append(out, filepath.Join(dir, claudetext.SessionLogName(id)))
	}
	return out
}

// transcriptHas tells whether the version of a process that began at start writes a
// transcript in a form known, a turn of it being over: by a reply since then. One of an
// earlier process, perhaps of another version, says nothing, and neither does a turn
// that was broken off without a reply.
func transcriptHas(path string, last files.Figure, start time.Time) claudetext.Has {
	switch {
	case last.Model != "" && !last.At.Before(start):
		return claudetext.HasIt
	case last.Model == "" && files.HasRecords(path) == claudetext.HasNot:
		return claudetext.HasNot
	}
	return claudetext.HasUntold
}

// Run finds the Claude Code processes whose parent is a running service
// and reads what their files say. It runs in a worker.
func Run(in In) (Out, error) {
	out := Out{Archived: map[string]bool{}, Gone: map[string]time.Time{}, EndArchived: map[string]bool{}, Opens: map[string][]files.OpenLine{}}
	all, err := in.Proc.List()
	if err != nil {
		return out, err
	}
	served := map[string]bool{}
	for pid, f := range in.Services {
		served[f] = true
		if lg := in.Logs[f]; lg != nil {
			lg.Follow(in.Began[pid])
			if lines, err := lg.Update(); err == nil {
				out.Opens[f] = lines
			}
		}
	}
	running := map[string]bool{}
	for _, i := range all {
		folder, ok := in.Services[i.PPID]
		if !ok {
			continue
		}
		full, err := in.Proc.Get(i.PID)
		if err != nil || !proc.IsClaude(full) {
			continue
		}
		id := proc.BackendID(full.Args)
		if id == "" {
			id = "pid:" + strconv.Itoa(i.PID)
		}
		k := Child{Folder: folder, ID: id, Start: full.Start}
		var named string
		if lg := in.Logs[folder]; lg != nil {
			named = lg.Named(id)
			lg.Runs(id)
		}
		k.Transcript = files.FindTranscript(named, places(in.Lay, folder, id), k.Start)
		if k.Transcript != "" {
			k.ReadAt = in.Now()
			if t, size, err := in.Copies.Turns(k.Transcript); err == nil {
				if in.Registered[id] {
					k.CopyEnded, k.CopyOver, k.CopyKnown = t.Ended(), t.Over(), t.Known()
					if job, ok := in.CtxJobs[id]; ok && k.CopyKnown && (k.CopyEnded || job.Stopped && k.CopyOver) {
						path := files.TranscriptOf(job.Transcript, job.LocalID, job.ID, in.ConfigDir)
						k.CtxFor, k.CtxRead = job.Turn, true
						if path != "" {
							if fig, err := files.LastContext(path); err == nil {
								k.Ctx = fig
								if in.looks(folder, CapTranscript) {
									out.saw(folder, CapTranscript, transcriptHas(path, fig, k.Start))
								}
							}
						}
					}
				} else {
					k.NoTurn, k.NoTurnKnown = files.NoTurnUnderWay(t, size)
				}
			}
		}
		if q, ok := in.Quiet[id]; ok && QuietSince(k.Start, q.Signal) {
			k.Worked = in.Read.worked(files.TranscriptOf(q.Transcript, q.LocalID, id, in.ConfigDir), k.Start)
		}
		if in.Registered[id] && in.looks(folder, CapRecord) {
			b, err := os.ReadFile(filepath.Join(in.ConfigDir, "sessions", strconv.Itoa(i.PID)+".json"))
			switch {
			case err == nil && claudetext.HasOpenSession(b) == claudetext.HasIt:
				out.saw(folder, CapRecord, claudetext.HasIt)
			case errors.Is(err, fs.ErrNotExist), err == nil && claudetext.HasOpenSession(b) == claudetext.HasNot:
				out.NoRecord = append(out.NoRecord, id)
			}
		}
		running[id] = true
		out.Kids = append(out.Kids, k)
	}
	in.Copies.Prune()
	for id, s := range in.Seen {
		if served[s.Folder] && !running[id] {
			if lg := in.Logs[s.Folder]; lg != nil {
				lg.Gone(id, in.Now())
			}
			tr := s.Transcript
			if tr == "" {
				var named string
				if lg := in.Logs[s.Folder]; lg != nil {
					named = lg.Named(id)
				}
				tr = files.FindTranscript(named, places(in.Lay, s.Folder, id), s.Start)
			}
			logs := DebugLogs(in.Lay, s.Folder, id)
			if out.Archived[id] = files.Archived(logs, tr, s.Start); !out.Archived[id] {
				if at := files.GoneAt(logs, s.Start); !at.IsZero() {
					out.Gone[id] = at
				}
			}
		}
	}
	for f := range served {
		if lg := in.Logs[f]; lg != nil && in.looks(f, CapEndLines) {
			out.saw(f, CapEndLines, lg.TellsEnds(in.Now()))
		}
	}
	for id, e := range in.Ending {
		if served[e.Folder] && !running[id] {
			out.EndArchived[id] = slices.ContainsFunc(DebugLogs(in.Lay, e.Folder, id), func(log string) bool {
				return files.ArchivedAt(log, e.Start.Add(-ExitNear), e.Start.Add(ExitNear))
			})
		}
	}
	return out, nil
}

// Package scan reads the session processes under the running services and
// the signal files the hook program spooled; it runs in workers and touches
// no state of the sessions module.
package scan

import (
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
	// for a registered session; ReadAt is when the read began.
	CopyEnded, CopyKnown bool
	ReadAt               time.Time
	// Ctx is the transcript's latest context, read when the copy shows the
	// turn that began at CtxFor has ended; CtxRead tells a read was made
	// (Ctx.Model is empty when the transcript had no reply).
	Ctx     files.Figure
	CtxFor  time.Time
	CtxRead bool
}

// CtxJob is a registered session whose turn has not been read for its
// context yet.
type CtxJob struct {
	Transcript, LocalID, ID string
	Turn                    time.Time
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
	Services   map[int]string // the running services by pid
	Registered map[string]bool
	CtxJobs    map[string]CtxJob // by session id
	ConfigDir  string
	Seen       map[string]Known             // the registered sessions' processes as last seen
	Ending     map[string]Known             // sessions a SessionEnd ended, Start being when
	Logs       map[string]*files.ServiceLog // by folder; used by this worker only
	Copies     files.Copies                 // used by this worker only
	Now        func() time.Time
}

// Out is what a process scan found.
type Out struct {
	Kids     []Child
	Archived map[string]bool // registered sessions whose process is gone: archived or not
	// EndArchived: sessions a SessionEnd ended whose process is gone,
	// archived or not by the archive line of that end.
	EndArchived map[string]bool
	Opens       map[string][]files.OpenLine // by folder, the lines saying a session could not open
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

// inDebugLog reports whether says holds of a session's own debug log, beside the
// service's.
func inDebugLog(lay layout.Layout, folder, id string, says func(path string) bool) bool {
	return slices.ContainsFunc(logFolders(lay, folder), func(dir string) bool {
		return says(filepath.Join(dir, claudetext.SessionLogName(id)))
	})
}

// Run finds the Claude Code processes whose parent is a running service
// and reads what their files say. It runs in a worker.
func Run(in In) (Out, error) {
	out := Out{Archived: map[string]bool{}, EndArchived: map[string]bool{}, Opens: map[string][]files.OpenLine{}}
	all, err := in.Proc.List()
	if err != nil {
		return out, err
	}
	served := map[string]bool{}
	for _, f := range in.Services {
		served[f] = true
		if lg := in.Logs[f]; lg != nil {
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
		}
		k.Transcript = files.FindTranscript(named, places(in.Lay, folder, id), k.Start)
		if k.Transcript != "" {
			k.ReadAt = in.Now()
			if t, size, err := in.Copies.Turns(k.Transcript); err == nil {
				if in.Registered[id] {
					k.CopyEnded, k.CopyKnown = t.Ended(), t.Known()
					if job, ok := in.CtxJobs[id]; ok && k.CopyKnown && k.CopyEnded {
						path := files.TranscriptOf(job.Transcript, job.LocalID, job.ID, in.ConfigDir)
						k.CtxFor, k.CtxRead = job.Turn, true
						if path != "" {
							if fig, err := files.LastContext(path); err == nil {
								k.Ctx = fig
							}
						}
					}
				} else {
					k.NoTurn, k.NoTurnKnown = files.NoTurnUnderWay(t, size)
				}
			}
		}
		running[id] = true
		out.Kids = append(out.Kids, k)
	}
	in.Copies.Prune()
	for id, s := range in.Seen {
		if served[s.Folder] && !running[id] {
			tr := s.Transcript
			if tr == "" {
				var named string
				if lg := in.Logs[s.Folder]; lg != nil {
					named = lg.Named(id)
				}
				tr = files.FindTranscript(named, places(in.Lay, s.Folder, id), s.Start)
			}
			out.Archived[id] = inDebugLog(in.Lay, s.Folder, id, func(log string) bool { return files.Archived(log, tr, s.Start) })
		}
	}
	for id, e := range in.Ending {
		if served[e.Folder] && !running[id] {
			out.EndArchived[id] = inDebugLog(in.Lay, e.Folder, id, func(log string) bool {
				return files.ArchivedAt(log, e.Start.Add(-ExitNear), e.Start.Add(ExitNear))
			})
		}
	}
	return out, nil
}

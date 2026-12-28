package online

import (
	"context"
	"slices"
	"time"

	"nestbox/internal/claudetext"
	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/fsx"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/proc"
)

// Who runs a server that nestbox did not start.
const (
	byClaudeService = "claude_service"
	byHand          = "hand"
)

// ElsewhereAfter is how long a Remote Control server that nestbox did not start has to
// run in a folder before the folder is marked as served by it too. One that Claude
// Code refuses, since the folder is served already, ends by itself after 72 seconds.
//
//nestbox:fixed served_elsewhere_after
const ElsewhereAfter = 90 * time.Second

// elsewhere is such a server.
type elsewhere struct {
	By    string    `json:"by"`
	PID   int       `json:"pid"`
	Since time.Time `json:"since"`
	run   string
}

// is reports whether i is the process of the server.
func (e elsewhere) is(i proc.Info) bool { return i.PID == e.PID && !i.Ended && i.Is(e.Since, e.run) }

// Processes is the host's process table and what tells a process's working folder.
type Processes struct {
	proc.Proc
	Cwd func(pid int) (string, error)
}

// WithProcesses replaces the host's processes, among which the servers are looked for
// that nestbox did not start.
func WithProcesses(p Processes) Option { return func(m *Module) { m.procs = p } }

// elsewhereTick looks for those servers every coredecl.RecheckInterval.
func (m *Module) elsewhereTick() {
	defer m.c.At(m.c.Now().Add(coredecl.RecheckInterval), core.Judge, "online.elsewhere", m.elsewhereTick)
	m.lookElsewhere()
}

// lookElsewhere looks, in a worker, for a server in an enabled folder that nestbox did
// not start. It does so every coredecl.RecheckInterval and at each start of a service;
// starts that come together share one look. While no service of a folder runs no
// process is looked for: a server found before is then only seen to be still there.
func (m *Module) lookElsewhere() {
	if m.looking {
		m.lookAgain = true
		return
	}
	in := elsewhereInput{Now: m.c.Now(), After: m.scaled(ElsewhereAfter), Procs: m.procs, Parent: m.c.Servers().Parent,
		Own: map[int]bool{}, Cwd: map[string]string{}, Known: map[string]elsewhere{}}
	for _, folder := range m.c.Facts().Folders() {
		p, ok := m.c.Servers().State(folder)
		runs := ok && p.State == ipc.StateRunning
		if runs {
			in.Own[p.PID] = true
		}
		if en, _ := m.c.Facts().Enabled(folder); !en {
			continue
		}
		in.Runs = in.Runs || runs
		if sp, ok := m.c.Servers().Spec(folder); ok && sp.Cwd != "" {
			in.Cwd[folder] = sp.Cwd
		}
		if e := m.state(folder).elsewhere; e != nil {
			in.Known[folder] = *e
		}
	}
	if !in.Runs && len(in.Known) == 0 {
		return
	}
	m.looking = true
	core.Go(m.c, "online.elsewhere", 0, in, func(_ context.Context, in elsewhereInput) (map[string]elsewhere, error) {
		return in.look()
	}, func(found map[string]elsewhere, err error) {
		m.looking = false
		if err != nil {
			m.c.Log().Info("online.elsewhere", "the host's processes could not be read; what is known of other servers stays", "error", err.Error())
		} else {
			m.foundElsewhere(found)
		}
		if m.lookAgain {
			m.lookAgain = false
			m.lookElsewhere()
		}
	})
}

// foundElsewhere takes the servers that were found, by folder.
func (m *Module) foundElsewhere(found map[string]elsewhere) {
	for _, folder := range m.c.Facts().Folders() {
		if en, _ := m.c.Facts().Enabled(folder); !en {
			continue // onEnabled took the mark
		}
		s := m.state(folder)
		e, has := found[folder]
		switch was := s.elsewhere; {
		case has && (was == nil || was.PID != e.PID || was.run != e.run):
			m.c.Log().Info("online.elsewhere", "a Remote Control server that nestbox did not start runs in the folder too",
				"folder", folder, "by", e.By, "pid", e.PID, "since", e.Since.UTC().Format(time.RFC3339))
		case !has && was != nil:
			m.c.Log().Info("online.elsewhere", "the other Remote Control server in the folder is gone", "folder", folder, "pid", was.PID)
		}
		s.elsewhere = nil
		if has {
			s.elsewhere = &e
		}
	}
}

// elsewhereInput is what a look needs, so that it can run outside the loop.
type elsewhereInput struct {
	Now    time.Time
	After  time.Duration
	Procs  Processes
	Parent func(pid int) bool // whether a process is one whose children nestbox's servers are
	Runs   bool               // whether the service of an enabled folder runs
	Own    map[int]bool       // the processes of nestbox's own servers
	Cwd    map[string]string  // each enabled folder's path
	Known  map[string]elsewhere
}

// look finds the servers, by folder; of several in one folder the one that has run
// longest. What cannot be read of a process is unknown: it marks no folder, and takes
// no mark from one.
func (in elsewhereInput) look() (map[string]elsewhere, error) {
	found := map[string]elsewhere{}
	still := func(folder string, e elsewhere) {
		if was, ok := found[folder]; !ok || e.Since.Before(was.Since) || e.Since.Equal(was.Since) && e.PID < was.PID {
			found[folder] = e
		}
	}
	if !in.Runs {
		in.keep(nil, still)
		return found, nil
	}
	servers, err := proc.RemoteControls(in.Procs, func(i proc.Info) bool {
		return in.Own[i.PID] || in.Parent(i.PPID) || in.Now.Sub(i.Start) < in.After
	})
	if err != nil {
		return nil, err
	}
	read := map[int]bool{} // the servers whose folder is known
	for _, i := range servers {
		if ofNestbox(i.Args) {
			continue
		}
		cwd, err := in.Procs.Cwd(i.PID)
		if err != nil {
			continue
		}
		read[i.PID] = true
		by := ""
		for folder, path := range in.Cwd {
			if !fsx.SameFolder(cwd, path) {
				continue
			}
			if by == "" {
				by = in.by(i)
			}
			still(folder, elsewhere{By: by, PID: i.PID, Since: i.Start.UTC().Truncate(time.Second), run: i.Run})
		}
	}
	in.keep(read, still)
	return found, nil
}

// keep gives still each server known from before that is there yet, but for those
// whose folder was read anew.
func (in elsewhereInput) keep(read map[int]bool, still func(string, elsewhere)) {
	for folder, e := range in.Known {
		if read[e.PID] {
			continue
		}
		if i, err := in.Procs.Get(e.PID); err == nil && e.is(i) && (i.ArgsErr != nil || claudetext.IsServer(i.Exe, i.Args)) {
			still(folder, e)
		}
	}
}

// by says who runs the server: Claude Code's own service when that is its parent.
func (in elsewhereInput) by(i proc.Info) string {
	if p, err := in.Procs.Get(i.PPID); err == nil && claudetext.IsDaemon(p.Exe, p.Args) {
		return byClaudeService
	}
	return byHand
}

// ofNestbox reports whether an installation of nestbox started a server with these
// arguments: this one, whose keeper may be gone and the server not yet, or another
// one of the host.
func ofNestbox(args []string) bool {
	i := slices.Index(args, "--settings")
	return i >= 0 && i+1 < len(args) && layout.IsServiceSettings(args[i+1])
}

package online

import (
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/serverholder"
	"nestbox/internal/ipc"
)

// The two ways in which a service tells of its connection, as capabilities of
// Claude Code. Each is judged by the other: only a service that one of them shows
// connected can show that the other is gone.
const (
	capStatusLines = "status_lines"
	capDebugLog    = "debug_log"
)

// see tells what the run shows of its Claude Code version. That something is missing
// is told only of a run that is connected and had api.OnlineWait to write it, whose
// output is kept whole and that is young enough for its log to be, and after two
// looks: a version is not said to lack what another cause kept away.
func (m *Module) see(folder string, s *folderState, in inputs, whole bool) {
	if s.lackRun != s.pid {
		s.lackRun, s.lacks = s.pid, map[string]time.Time{}
	}
	lines := in.HasLine || in.Connected
	age := in.Now.Sub(s.started)
	judged := in.Probe == probeOK && age >= in.Wait && age <= 2*in.Wait
	m.seeOne(folder, s, in.Now, capStatusLines, lines, judged && whole && in.Debug.Registered)
	m.seeOne(folder, s, in.Now, capDebugLog, in.Debug.Told, judged && in.Connected && in.Debug.Written)
}

func (m *Module) seeOne(folder string, s *folderState, now time.Time, capability string, there, judged bool) {
	switch {
	case there:
	case !judged:
		delete(s.lacks, capability)
		return
	case s.lacks[capability].IsZero():
		s.lacks[capability] = now
		return
	case now.Sub(s.lacks[capability]) < m.scaled(signalInterval):
		return
	}
	core.SeeCapability(m.c, core.CapabilitySeen{Version: m.c.Facts().ClaudeVersion(ipc.Folder(folder)),
		Capability: capability, Folder: folder, There: there})
}

// wholeRun tells whether the output of the run of pid is kept from its beginning.
func wholeRun(out serverholder.Output, pid int) bool {
	for _, r := range out.Runs {
		if r.PID == pid {
			return !r.Cut
		}
	}
	return false
}

package sessions

import (
	"maps"
	"slices"
	"time"

	"nestbox/internal/claudecheck"
	"nestbox/internal/claudetext"
	"nestbox/internal/core"
	"nestbox/internal/core/records"
	"nestbox/internal/ipc"
	"nestbox/internal/sessions/scan"
)

// recordWait is how long Claude Code may keep no record of a session that runs before
// its version counts as one that keeps none: a process that is ending has none left.
const recordWait = time.Minute

// unseen are the capabilities that a scan can tell and that the version of each
// service is not known to have.
func (m *Module) unseen(services map[int]string) map[string][]string {
	out := map[string][]string{}
	for _, folder := range services {
		version := m.c.Facts().ClaudeVersion(ipc.Folder(folder))
		for _, name := range []string{scan.CapEndLines, scan.CapRecord, scan.CapTranscript} {
			if f, _ := records.Capability(m.c, version, name); version != "" && f.Result != claudecheck.Yes {
				out[folder] = append(out[folder], name)
			}
		}
	}
	return out
}

// tellSeen tells what a scan saw of the versions that the services run. A service that
// was started anew meanwhile may run another one.
func (m *Module) tellSeen(services map[int]string, out scan.Out) {
	same := map[string]bool{}
	for pid, folder := range services {
		p, ok := m.c.Servers().State(folder)
		same[folder] = ok && p.State == ipc.StateRunning && p.PID == pid
	}
	see := func(folder, capability string, there bool) {
		if same[folder] {
			core.SeeCapability(m.c, core.CapabilitySeen{Version: m.c.Facts().ClaudeVersion(ipc.Folder(folder)),
				Capability: capability, Folder: folder, There: there})
		}
	}
	for _, s := range out.Saw {
		see(s.Folder, s.Capability, s.Has == claudetext.HasIt)
	}
	now := m.c.Now()
	maps.DeleteFunc(m.noRecord, func(id string, _ time.Time) bool { return !slices.Contains(out.NoRecord, id) })
	for _, id := range out.NoRecord {
		since, ok := m.noRecord[id]
		switch cv := m.sessions[id]; {
		case !ok:
			m.noRecord[id] = now
		case now.Sub(since) >= recordWait && cv != nil:
			see(cv.folder, scan.CapRecord, false)
		}
	}
}

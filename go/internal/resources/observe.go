package resources

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path/filepath"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/statusdoc"
	"nestbox/internal/events"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/proc"
	"nestbox/internal/sysinfo"
	"nestbox/internal/textfmt"
)

// observeTimeout bounds one round of readings.
const observeTimeout = time.Minute

// figures are what the status shows of one service. A figure is -1 when
// it could not be read.
type figures struct {
	MemoryMB int64
	LogsMB   int64
	At       time.Time
}

// serviceGroup is where a service runs, as the keeper last said.
type serviceGroup struct {
	Service ipc.Service
	PGID    int
	// State is "running" (a group to measure), "idle" (no process: no
	// memory), or "unknown" (starting, or never reported).
	State string
}

const (
	groupRunning = "running"
	groupIdle    = "idle"
	groupUnknown = "unknown"
)

type observeIn struct {
	Layout layout.Layout
	Groups []serviceGroup
	Sys    sysinfo.Sysinfo
	Procs  proc.Proc
}

type observation struct {
	Disk    sysinfo.Disk
	DiskErr string
	Mem     sysinfo.Memory
	MemErr  string
	Figures map[ipc.Service]figures
}

// observe starts one round of readings in a worker.
func (m *Module) observe() {
	if m.observing {
		return
	}
	in := observeIn{Layout: m.c.Layout(), Sys: m.sys, Procs: m.procs}
	f := m.c.Facts()
	for _, of := range m.c.Services().All() {
		g := serviceGroup{Service: of, State: groupUnknown}
		if p, ok := m.c.Servers().StateOf(of); ok {
			switch {
			case p.State == ipc.StateRunning && p.PGID > 1:
				g.State, g.PGID = groupRunning, p.PGID
			case p.State == ipc.StateStarting:
			default:
				g.State = groupIdle
			}
		} else if f.WaitsFor(of) != "" {
			g.State = groupIdle // it was not started yet
		}
		in.Groups = append(in.Groups, g)
	}
	m.observing = true
	core.Go(m.c, "resources_observe", observeTimeout, in, readHost, m.observed)
}

// readHost reads the disk, the memory and each service's figures. It runs
// as a worker: it touches no state of the module.
func readHost(_ context.Context, in observeIn) (observation, error) {
	var o observation
	if d, err := in.Sys.Disk(in.Layout.Data); err != nil {
		o.DiskErr = err.Error()
	} else {
		o.Disk = d
	}
	if mem, err := in.Sys.Memory(); err != nil {
		o.MemErr = err.Error()
	} else {
		o.Mem = mem
	}
	o.Figures = figureSet(in)
	return o, nil
}

// figureSet measures each service: the resident memory of every process in its
// group (the keeper starts each service in a group of its own, and its sessions
// stay in it), and the files of its logs, for a folder's also those it has under
// the run folder. The processes are listed once for all.
func figureSet(in observeIn) map[ipc.Service]figures {
	sums := map[int]int64{}
	memoryKnown := false
	want := map[int]bool{}
	for _, g := range in.Groups {
		if g.State == groupRunning {
			want[g.PGID] = true
		}
	}
	if len(want) > 0 {
		if all, err := in.Procs.List(); err == nil {
			members := map[int][]int{}
			var pids []int
			for _, p := range all {
				if want[p.PGID] {
					members[p.PGID] = append(members[p.PGID], p.PID)
					pids = append(pids, p.PID)
				}
			}
			if rss, err := in.Sys.Resident(pids); err == nil {
				memoryKnown = true
				for pgid, list := range members {
					for _, pid := range list {
						sums[pgid] += rss[pid]
					}
				}
			}
		}
	}
	out := map[ipc.Service]figures{}
	for _, g := range in.Groups {
		fig := figures{MemoryMB: -1}
		switch g.State {
		case groupIdle:
			fig.MemoryMB = 0
		case groupRunning:
			if memoryKnown {
				fig.MemoryMB = toMB(sums[g.PGID])
			}
		}
		fig.LogsMB = -1
		dirs := []string{in.Layout.ServiceLogs(g.Service.Parts())}
		if folder, ok := g.Service.Folder(); ok {
			dirs = append(dirs, in.Layout.OlderServiceLogs(folder), in.Layout.ServiceFiles(g.Service.Parts()))
		}
		if n, err := dirBytes(dirs...); err == nil {
			fig.LogsMB = toMB(n)
		}
		out[g.Service] = fig
	}
	return out
}

// toMB is bytes in MB, rounded to the nearest.
func toMB(b int64) int64 { return (b + 1<<19) >> 20 }

// dirBytes is the size of the regular files under dirs, never following a
// symbolic link; a folder that does not exist has none.
func dirBytes(dirs ...string) (int64, error) {
	var total int64
	for _, dir := range dirs {
		err := filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
			if err != nil {
				if errors.Is(err, fs.ErrNotExist) {
					return nil
				}
				return err
			}
			if d.Type().IsRegular() {
				if fi, err := d.Info(); err == nil {
					total += fi.Size()
				}
			}
			return nil
		})
		if err != nil {
			return 0, err
		}
	}
	return total, nil
}

// observed takes a round of readings in the loop: it records the figures and
// judges the disk and the memory.
func (m *Module) observed(o observation, err error) {
	m.observing = false
	if err != nil {
		m.c.Log().WarnErr("resources.observe", logx.Code(err, "observe_failed"), "the host could not be read")
		return
	}
	now := m.c.Now()
	maps.DeleteFunc(m.figures, func(of ipc.Service, _ figures) bool { _, read := o.Figures[of]; return !read })
	for of, f := range o.Figures {
		f.At = now
		m.figures[of] = f
	}
	failed := o.DiskErr != "" || o.MemErr != ""
	if failed && !m.readFailed {
		m.c.Log().Warn("resources.observe", "host_unreadable", "free disk or memory could not be read",
			"disk", o.DiskErr, "memory", o.MemErr)
	}
	m.readFailed = failed
	m.judgeDisk(o)
	m.judgeMemory(o, now)
}

func (m *Module) judgeDisk(o observation) {
	limit := keyDiskFreePct.Get(m.c.Settings())
	if limit.Off {
		m.clear(codeDiskLow, &m.disk)
		return
	}
	if o.DiskErr != "" {
		return
	}
	free := o.Disk.FreePct()
	if free >= float64(limit.V) {
		m.clear(codeDiskLow, &m.disk)
		return
	}
	if m.disk != low {
		m.disk = low
		m.c.Emit(codeDiskLow, events.Occurrence{
			Fields: map[string]string{"free_pct": fmt.Sprintf("%.1f", free), "limit_pct": fmt.Sprint(limit.V),
				"free_bytes": fmt.Sprint(o.Disk.Free), "total_bytes": fmt.Sprint(o.Disk.Total)}})
		m.c.Log().Info("resources.disk", "free disk is below its limit", "free_pct", free)
	}
	// Trim the logs by their caps at once, whatever the hour.
	m.sweep()
}

func (m *Module) judgeMemory(o observation, now time.Time) {
	limit := keyMemoryFreePct.Get(m.c.Settings())
	if limit.Off {
		m.memBelow = time.Time{}
		m.clear(codeMemoryLow, &m.memory)
		return
	}
	if o.MemErr != "" {
		return
	}
	free := o.Mem.AvailablePct()
	if free >= float64(limit.V) {
		m.memBelow = time.Time{}
		m.clear(codeMemoryLow, &m.memory)
		return
	}
	if m.memBelow.IsZero() {
		m.memBelow = now
	}
	var window time.Duration
	if w := keyMemoryWindow.Get(m.c.Settings()); !w.Off {
		window = w.V
	}
	if now.Sub(m.memBelow) < window || m.memory == low {
		return
	}
	m.memory = low
	m.c.Emit(codeMemoryLow, events.Occurrence{
		Fields: map[string]string{"free_pct": fmt.Sprintf("%.1f", free), "limit_pct": fmt.Sprint(limit.V),
			"window": textfmt.Span(window.Round(time.Second))}})
	m.c.Log().Info("resources.memory", "free memory is below its limit", "free_pct", free)
}

// clear closes the event of a reading that is back above its limit. The
// event is closed at the first reading of a run too, so one left open (or
// held after an acknowledgement) by an earlier run ends when its cause is
// gone.
func (m *Module) clear(code *events.Code, v *verdict) {
	if *v == fine {
		return
	}
	*v = fine
	m.c.Resolve(code, "", "")
}

// human writes bytes with a binary unit.
func human(b uint64) string {
	units := []string{"B", "KB", "MB", "GB", "TB"}
	f, i := float64(b), 0
	for f >= 1024 && i < len(units)-1 {
		f /= 1024
		i++
	}
	if i == 0 {
		return fmt.Sprintf("%d B", b)
	}
	return fmt.Sprintf("%.1f %s", f, units[i])
}

// Where the figures of a service are read from.
const (
	sourceProcesses = "process table"
	sourceData      = "data location"
)

// statusPart gives each folder's and each other service's memory and log use, and
// the size of Claude Code's own files outside the data location, with the cap of
// nestbox's own logs.
func (m *Module) statusPart(b *statusdoc.Builder) {
	for _, of := range m.c.Services().All() {
		give := func(field string, v any, source string, at time.Time) { b.ServiceAt(of, field, v, source, at) }
		unread := func(field, source string, at time.Time) { b.UnreadService(of, field, source, at) }
		if folder, ok := of.Folder(); ok {
			give = func(field string, v any, source string, at time.Time) { b.FolderAt(folder, field, v, source, at) }
			unread = func(field, source string, at time.Time) { b.UnreadFolder(folder, field, source, at) }
		}
		f, taken := m.figures[of]
		if !taken { // not measured yet, which is not the same as unread
			f.At = b.Now()
		}
		for _, x := range []struct {
			field, source string
			mb            int64
		}{{"memory_mb", sourceProcesses, f.MemoryMB}, {"logs_mb", sourceData, f.LogsMB}} {
			switch {
			case !taken:
				give(x.field, nil, x.source, f.At)
			case x.mb < 0:
				unread(x.field, x.source, f.At)
			default:
				give(x.field, x.mb, x.source, f.At)
			}
		}
	}
	const outside, source = "resources.claude_logs_outside", "Claude Code's config folder"
	if m.outside == nil {
		b.Host(outside, nil, source) // not measured yet
		return
	}
	if m.outside.Err {
		b.UnreadHost(outside, source, m.outside.At)
		return
	}
	// The cap nestbox's own logs have as set, which the full status
	// measures these files against; none when off.
	var limit any
	if c := keyLogTotalMB.Get(m.c.Settings()); !c.Off {
		limit = c.V
	}
	b.HostAt(outside, map[string]any{"bytes": m.outside.Bytes, "path": m.outside.Path, "limit_mb": limit}, source, m.outside.At)
}

// extensionTakes is what the service of an extension takes, each -1 when it is not known.
func (m *Module) extensionTakes(name string) (memoryMB, logsMB int64) {
	if f, ok := m.figures[ipc.Extension(name)]; ok {
		return f.MemoryMB, f.LogsMB
	}
	return -1, -1
}

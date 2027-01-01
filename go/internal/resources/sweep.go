package resources

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/core"
	"nestbox/internal/events"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/sysinfo"
)

// sweepTimeout bounds one sweep of the files.
const sweepTimeout = 5 * time.Minute

type sweepIn struct {
	Layout layout.Layout
	Clock  clock.Clock
	Sys    sysinfo.Sysinfo
	Now    time.Time
	// Zero values are caps that are off.
	FileBytes  int64
	TotalBytes int64
	TotalPct   int
	Retention  time.Duration
	// Held are the debug logs of the services that run or may run and of the sessions
	// that nestbox opened: each stays open
	// however long it was quiet.
	Held map[string]bool
	// KeeperPID is the keeper's process, 0 without one.
	KeeperPID int
}

// sweepOut is what a sweep did, for the record and the event.
type sweepOut struct {
	Rotated, Deleted, Emptied int
	FreedBytes                int64
	CapReached                bool
	Tmp, Rejected             int
	Outside                   outsideFigures
	Own                       []any // nestbox's own figures (ownFigures)
	Errors                    []string
}

// outsideFigures is the size of the files Claude Code keeps outside the data
// location for the services.
type outsideFigures struct {
	Bytes int64
	Path  string
	At    time.Time
	Err   bool
}

// sweep starts a sweep: the database's part in the loop, the files' part in
// a worker. A sweep already running is left to finish.
func (m *Module) sweep() {
	if m.sweeping {
		return
	}
	set := m.c.Settings()
	in := sweepIn{Layout: m.c.Layout(), Clock: m.c.Clock(), Sys: m.sys, Now: m.c.Now(), KeeperPID: m.c.KeeperPID()}
	if c := keyLogFileMB.Get(set); !c.Off {
		in.FileBytes = int64(c.V) * bytesPerMB
	}
	if c := keyLogTotalMB.Get(set); !c.Off {
		in.TotalBytes = int64(c.V) * bytesPerMB
	}
	if c := keyLogTotalPct.Get(set); !c.Off {
		in.TotalPct = c.V
	}
	if c := keyLogRetention.Get(set); !c.Off {
		in.Retention = c.V
	}
	in.Held = map[string]bool{}
	greeted := m.c.Facts().Keeper().Version != "" // the keeper has said what runs
	for _, f := range append([]string{core.EntryFolder}, m.c.Facts().Folders()...) {
		switch sp, ok := m.c.Servers().State(f); {
		case !ok && !greeted: // whether it runs is not known, nor with which launch spec
			in.Held[in.Layout.ServiceDebugLog(ipc.Folder(f).Parts())] = true
			in.Held[in.Layout.OlderServiceDebugLog(f)] = true
		case ok && sp.State == ipc.StateRunning:
			in.Held[m.c.Services().DebugLog(f)] = true
		}
	}
	for _, s := range core.Opened(m.c).All() {
		kind, name := ipc.Folder(s.Folder).Parts()
		in.Held[in.Layout.SessionDebugLog(kind, name, s.Seq)] = true
	}
	m.pruneRecords(in.Retention)
	m.sweeping = true
	core.Go(m.c, "resources_sweep", sweepTimeout, in, sweepFiles, m.swept)
}

// pruneRecords deletes the closed events and the change records past the
// retention, in the loop's own transaction; an open event is never deleted,
// and the change service keeps the last confirmed copy of each file.
func (m *Module) pruneRecords(retention time.Duration) {
	if retention <= 0 {
		return
	}
	var closed, changes int
	var err error
	closed, err = m.c.Events().PruneClosed(context.Background(), retention)
	if err != nil {
		m.c.Log().WarnErr("resources.sweep", logx.Code(err, "events_not_pruned"), "closed events could not be pruned")
	}
	changes, err = m.c.Changes().Prune(m.c.Now().Add(-retention))
	if err != nil {
		m.c.Log().WarnErr("resources.sweep", logx.Code(err, "changes_not_pruned"), "change records could not be pruned")
	}
	m.c.Log().Debug("resources.sweep", "records past the retention were deleted", "events", closed, "changes", changes)
}

// sweepFiles is the files' part of a sweep. It runs as a worker: it touches
// no state of the module and no database.
func sweepFiles(ctx context.Context, in sweepIn) (sweepOut, error) {
	var out sweepOut
	lay := in.Layout
	out.rotateAndTrim(ctx, in)
	var errs []error
	if n, err := cleanFolder(ctx, lay.Tmp(), in.Now, tmpFileAge); err != nil {
		errs = append(errs, err)
	} else {
		out.Tmp = n
	}
	if in.Retention > 0 {
		if n, err := cleanFolder(ctx, lay.Rejected(), in.Now, in.Retention); err != nil {
			errs = append(errs, err)
		} else {
			out.Rejected = n
		}
	}
	out.Outside = measureOutside(lay, in.Now)
	out.Own = ownFigures(in)
	for _, err := range errs {
		out.Errors = append(out.Errors, err.Error())
	}
	return out, nil
}

// ownSink says a log file is rotated by its own writer, which checks the size
// on each write: the warden's and the keeper's files.
func ownSink(lay layout.Layout, path string) bool {
	return path == lay.WardenLog() || path == lay.KeeperLog()
}

// logFiles are the files the caps are for: all under logs/ but the log of the
// switches, which its own writer keeps to the last two conversions.
func logFiles(lay layout.Layout) ([]logx.File, error) {
	files, err := logx.ListFiles(lay.Logs())
	return slices.DeleteFunc(files, func(f logx.File) bool { return f.Path == lay.SwitchLog() }), err
}

// rotateAndTrim keeps the log files within their caps: a file over the size
// is rotated by copy and truncate (a process may keep it open), then the old
// files go, then the oldest until the total is under its cap.
func (o *sweepOut) rotateAndTrim(ctx context.Context, in sweepIn) {
	lay := in.Layout
	files, err := logFiles(lay)
	if err != nil {
		o.Errors = append(o.Errors, err.Error())
		return
	}
	if in.FileBytes > 0 {
		rotated := false
		for _, f := range files {
			if f.Size <= in.FileBytes || logx.IsRotated(f.Path) || ownSink(lay, f.Path) {
				continue
			}
			if _, err := logx.Rotate(f.Path, in.Clock); err != nil {
				o.Errors = append(o.Errors, err.Error())
				continue
			}
			o.Rotated++
			rotated = true
		}
		if rotated {
			if files, err = logFiles(lay); err != nil {
				o.Errors = append(o.Errors, err.Error())
				return
			}
		}
	}
	for i := range files {
		files[i].Open = isOpen(lay, files[i], in.Now, in.Held)
	}
	lim := logx.Limits{Retention: in.Retention, TotalBytes: in.TotalBytes, PartitionPct: in.TotalPct}
	if in.TotalPct > 0 {
		if d, err := in.Sys.Disk(lay.Data); err == nil {
			lim.PartitionBytes = int64(d.Total)
		}
	}
	plan := logx.PlanSweep(files, lim, in.Now)
	for _, f := range plan.Delete {
		if ctx.Err() != nil {
			return
		}
		removed, err := logx.Remove(f)
		if err != nil {
			o.Errors = append(o.Errors, err.Error())
		}
		if removed {
			o.Deleted++
			o.FreedBytes += f.Size
		}
	}
	for _, f := range plan.Empty {
		if err := logx.Empty(f); err != nil {
			o.Errors = append(o.Errors, err.Error())
			continue
		}
		o.Emptied++
		o.FreedBytes += f.Size
	}
	o.CapReached = plan.CapReached
	removeEmptyFolders(lay.OlderServiceLogs(""))
}

// removeEmptyFolders deletes dir and the folders in it that hold nothing any more.
// It goes through no link.
func removeEmptyFolders(dir string) {
	if fi, err := os.Lstat(filepath.Dir(dir)); err != nil || !fi.IsDir() {
		return
	}
	var folders []string
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			folders = append(folders, p)
		}
		return nil
	})
	for _, p := range slices.Backward(folders) {
		_ = os.Remove(p) // which fails for one that holds something
	}
}

// isOpen says whether a process keeps the file open: nestbox's own live logs,
// the logs in the services' folders written to a short while ago, and
// the debug log of every running service.
func isOpen(lay layout.Layout, f logx.File, now time.Time, held map[string]bool) bool {
	if ownSink(lay, f.Path) {
		return true
	}
	// What the runs of a service printed is written by nestbox, which keeps no such
	// file open.
	if logx.IsRotated(f.Path) || filepath.Base(f.Path) == filepath.Base(lay.ServiceLog("", "")) {
		return false
	}
	in := func(dir string) bool { return strings.HasPrefix(f.Path, dir+string(os.PathSeparator)) }
	if !in(lay.ServiceLogs("", "")) && !in(lay.OlderServiceLogs("")) {
		return false
	}
	// A service's own debug log stays open as long as the service runs.
	return now.Sub(f.ModTime) < recentlyWritten || held[f.Path]
}

// cleanFolder deletes the entries of dir, directly in it, whose own time is
// older than age. A symbolic link is judged and removed itself, never what it
// points to, and a folder that is itself a link is left alone.
func cleanFolder(ctx context.Context, dir string, now time.Time, age time.Duration) (int, error) {
	st, err := os.Lstat(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return 0, nil
		}
		return 0, err
	}
	if !st.IsDir() {
		return 0, fmt.Errorf("%s is not a folder (a link, say): not cleaned", dir)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, err
	}
	var errs []error
	n := 0
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return n, errors.Join(append(errs, err)...)
		}
		fi, err := e.Info() // lstat
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				errs = append(errs, err)
			}
			continue
		}
		path := filepath.Join(dir, e.Name())
		if now.Sub(newestIn(path, fi)) <= age {
			continue
		}
		if err := os.RemoveAll(path); err != nil {
			errs = append(errs, err)
			continue
		}
		n++
	}
	return n, errors.Join(errs...)
}

// newestIn is the latest modification time of an entry: its own, and for a
// folder that of everything inside it, so a folder still being written is not
// taken for unchanged. A symbolic link is never followed.
func newestIn(path string, fi fs.FileInfo) time.Time {
	newest := fi.ModTime()
	if !fi.IsDir() {
		return newest
	}
	_ = filepath.WalkDir(path, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if i, err := d.Info(); err == nil && i.ModTime().After(newest) {
			newest = i.ModTime()
		}
		return nil
	})
	return newest
}

// measureOutside adds up what Claude Code keeps for sessions that is not
// nestbox's to clean: the copies of sessions (child-logs, under the home's
// .claude) and the working folders of service sessions (bridge-spawn, under
// the config folder). Where those are two folders the path names both.
func measureOutside(lay layout.Layout, now time.Time) outsideFigures {
	o := outsideFigures{Path: lay.ConfigDir, At: now}
	if copies := filepath.Dir(lay.ClaudeChildLogs()); copies != lay.ConfigDir {
		o.Path += " and " + copies
	}
	n, err := dirBytes(lay.ClaudeChildLogs(), lay.ClaudeBridgeSpawn())
	if err != nil {
		o.Err = true
		return o
	}
	o.Bytes = n
	return o
}

// swept takes a sweep's result in the loop: the record, the event for the
// total cap and the notification for the modules with records of their own.
func (m *Module) swept(o sweepOut, err error) {
	m.sweeping = false
	if err != nil {
		m.c.Log().WarnErr("resources.sweep", logx.Code(err, "sweep_failed"), "the sweep did not finish")
		return
	}
	out := o.Outside
	m.outside = &out
	for _, e := range o.Errors {
		m.c.Log().Warn("resources.sweep", "sweep_error", "something could not be deleted or read", "error", e)
	}
	m.c.Log().Info("resources.sweep", "the sweep ran", append([]any{"rotated", o.Rotated, "deleted", o.Deleted,
		"emptied", o.Emptied, "bytes", o.FreedBytes, "tmp", o.Tmp, "rejected", o.Rejected}, o.Own...)...)
	if o.CapReached {
		m.capReached(o)
	}
	var retention time.Duration
	if c := keyLogRetention.Get(m.c.Settings()); !c.Off {
		retention = c.V
	}
	m.c.Notify(core.NotifySweep, core.Sweep{At: m.c.Now(), LogRetention: retention})
}

// capReached tells that the logs reached their total cap, at most once per
// capEventInterval. The last time is read back from the events, so a start
// does not tell again.
func (m *Module) capReached(o sweepOut) {
	evs, err := m.c.Events().List(context.Background(), true)
	if err != nil {
		m.c.Log().WarnErr("resources.sweep", logx.Code(err, "db_read"), "the events could not be read")
		return
	}
	now := m.c.Now()
	for _, e := range evs {
		if e.Code == codeLogCapReached.Name() && now.Sub(e.Started) < capEventInterval {
			return
		}
	}
	m.c.Emit(codeLogCapReached, events.Occurrence{
		Fields: map[string]string{"deleted": fmt.Sprint(o.Deleted), "emptied": fmt.Sprint(o.Emptied),
			"bytes": fmt.Sprint(o.FreedBytes)}})
}

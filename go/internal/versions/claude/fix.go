package claudever

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/services"
	"nestbox/internal/core/whenidle"
	"nestbox/internal/download"
	"nestbox/internal/events"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/store"
	"nestbox/internal/versions/claudever/repair"
	"nestbox/internal/versions/claudever/rollout"
)

// repairs is the little a repair keeps between checks; the rest is read
// from the files at each check, so a warden restart re-derives it.
type repairs struct {
	timer    *core.Timer
	checking bool                 // a check or a fix runs in a worker
	again    bool                 // another check was asked for meanwhile
	suspect  bool                 // hash the executables at the next check
	failed   map[string]bool      // the same version could not be downloaded again
	how      map[string]string    // what was done for a version being repaired
	retryAt  map[string]time.Time // a version given up on is tried again then
}

func (r *repairs) init() {
	r.failed, r.how, r.retryAt = map[string]bool{}, map[string]string{}, map[string]time.Time{}
}

// target is one executable to check.
type target struct {
	Version, Exe, Link, Recorded string
	InUse                        bool
}

// checkSoon checks the executables after the current message.
func (m *Module) checkSoon() {
	m.c.At(m.c.Now(), core.Act, "claudever.check", m.checkFiles)
}

// checkFiles checks the executable of every version in use, and of the
// others a repair could move to, in a worker; it re-arms itself.
func (m *Module) checkFiles() {
	if m.rep.timer != nil {
		m.rep.timer.Stop()
	}
	m.rep.timer = m.c.At(m.c.Now().Add(executableCheckInterval), core.Act, "claudever.check", m.checkFiles)
	if m.rep.checking {
		m.rep.again = true
		return
	}
	inUse := m.inUse()
	var ts []target
	for name, v := range m.vers {
		if v.State == stateDownloading || v.State == rollout.StateBad && !slices.Contains(inUse, name) {
			continue
		}
		ts = append(ts, target{Version: name, Exe: m.c.Layout().ClaudeExe(name), Link: m.c.Layout().ClaudeLink(name),
			Recorded: v.SHA, InUse: slices.Contains(inUse, name)})
	}
	slices.SortFunc(ts, func(a, b target) int { return compareStrings(a.Version, b.Version) })
	deep := m.rep.suspect
	m.rep.suspect, m.rep.checking = false, true
	core.Go(m.c, "claudever.check", 0, ts, func(_ context.Context, ts []target) ([]repair.Files, error) {
		out := make([]repair.Files, len(ts))
		for i, t := range ts {
			out[i] = inspect(t, deep && t.InUse)
		}
		return out, nil
	}, func(fs []repair.Files, _ error) {
		m.rep.checking = false
		m.checked(ts, fs)
		if m.rep.again {
			m.rep.again = false
			m.checkSoon()
		}
	})
}

// inUse lists the versions the services are to run.
func (m *Module) inUse() []string {
	var out []string
	add := func(v string) {
		if v != "" && !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	add(m.active)
	for _, f := range m.c.Facts().Folders() {
		add(m.versionFor(f))
	}
	return out
}

func compareStrings(a, b string) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// inspect reads one executable's files; it runs in a worker. The content
// is hashed only when the file checks fail or deep asks for it.
func inspect(t target, deep bool) repair.Files {
	f := repair.Files{Version: t.Version, Recorded: t.Recorded}
	if st, err := os.Lstat(t.Exe); err == nil {
		f.Exists, f.Regular, f.Executable = true, st.Mode().IsRegular(), st.Mode().Perm()&0o111 == 0o111
	}
	if !t.InUse || t.Recorded == "" || (f.Exists && f.Regular && f.Executable && !deep) {
		return f
	}
	if f.Exists && f.Regular {
		if sum, _, err := download.FileSHA256(t.Exe); err == nil {
			f.Hashed, f.SHA = true, sum
		}
	}
	if f.Hashed && f.SHA == t.Recorded && !f.Executable {
		return f // only the permissions: the link is not needed
	}
	if sum, _, err := download.FileSHA256(t.Link); err == nil {
		f.LinkSHA = sum
	}
	return f
}

// checked acts on a check: one broken version in use at a time is taken a
// step further; sound ones end their repair and release their services.
func (m *Module) checked(ts []target, files []repair.Files) {
	now := m.c.Now()
	var cands []repair.Candidate
	for _, f := range files {
		v := m.vers[f.Version]
		if v == nil {
			continue
		}
		cands = append(cands, repair.Candidate{Version: f.Version, State: v.State, RanHere: v.RanHere,
			Sound: f.Exists && f.Regular && f.Executable})
	}
	acted := false
	for i, f := range files {
		if !ts[i].InUse {
			continue
		}
		f.DownloadFailed = m.rep.failed[f.Version]
		step := repair.Next(f)
		if step == repair.Fine {
			m.sound(f.Version)
			continue
		}
		if at, given := m.rep.retryAt[f.Version]; given {
			if now.Before(at) {
				continue
			}
			delete(m.rep.retryAt, f.Version)
			delete(m.rep.failed, f.Version)
			f.DownloadFailed = false
			step = repair.Next(f)
		}
		if acted {
			continue
		}
		acted = true
		m.c.Log().Info("claudever.repair", "the executable of a Claude Code version needs repair", "version", f.Version,
			"step", string(step))
		switch step {
		case repair.Hash:
			m.rep.suspect = true
			m.checkSoon()
		case repair.Permissions, repair.Link, repair.Download:
			m.fix(ts[i], step)
		case repair.Another:
			m.another(f.Version, cands)
		}
	}
}

// runLogged counts the silent runs of a version in a row; the run that makes
// silentRunsRepair of them has the executable's content hashed at once. A run
// reported silent and then readable is taken back.
func (m *Module) runLogged(data any) {
	r, ok := data.(services.RunLog)
	if !ok {
		return
	}
	v := m.c.Facts().ClaudeVersion(ipc.Folder(r.Folder))
	if v == "" {
		return
	}
	old := m.runLog[r.Folder]
	m.runLog[r.Folder] = runLogState{pid: r.PID, silent: r.Silent}
	switch {
	case r.Silent && !(old.pid == r.PID && old.silent):
		m.silentRuns[v]++
		if m.silentRuns[v] >= silentRunsRepair {
			m.silentRuns[v] = 0
			m.rep.suspect = true
			m.checkSoon()
		}
	case !r.Silent && old.pid == r.PID && old.silent:
		m.silentRuns[v] = max(0, m.silentRuns[v]-1)
	case !r.Silent:
		m.silentRuns[v] = 0
	}
}

// fix takes one repair step in a worker, then checks again.
func (m *Module) fix(t target, step repair.Step) {
	m.rep.checking = true
	m.rep.how[t.Version] = string(step)
	dist := m.dist
	core.Go(m.c, "claudever.repair", 0, t, func(ctx context.Context, t target) (struct{}, error) {
		return struct{}{}, fixFile(ctx, dist, t, step)
	}, func(_ struct{}, err error) {
		m.rep.checking = false
		if err != nil {
			m.c.Log().WarnErr("claudever.repair", err, "a repair step failed", "version", t.Version, "step", string(step))
			if step == repair.Download {
				m.rep.failed[t.Version] = true
			}
		} else {
			m.c.Notify(core.NotifyClaudeRepaired, t.Version)
		}
		m.rep.suspect = true
		m.checkFiles()
	})
}

// fixFile carries out a repair step on the files; it runs in a worker.
func fixFile(ctx context.Context, dist download.Dist, t target, step repair.Step) error {
	switch step {
	case repair.Permissions:
		return os.Chmod(t.Exe, 0o755)
	case repair.Link:
		return putInPlace(t.Exe, func(tmp string) error { return os.Link(t.Link, tmp) })
	case repair.Download:
		if dist == nil {
			return errors.New("the release site cannot be reached")
		}
		man, err := dist.Manifest(ctx, t.Version)
		if err != nil {
			return err
		}
		return putInPlace(t.Exe, func(tmp string) error {
			b, err := dist.Download(ctx, man, tmp)
			if err == nil && t.Recorded != "" && b.Checksum != t.Recorded {
				err = fmt.Errorf("the release of %s now has SHA-256 %s, not the recorded %s", t.Version, b.Checksum, t.Recorded)
			}
			return err
		})
	}
	return nil
}

// putInPlace makes the executable's new content beside it and renames it
// over the old path, so the path never holds part of a file.
func putInPlace(exe string, make func(tmp string) error) error {
	if err := os.MkdirAll(filepath.Dir(exe), layout.DirMode); err != nil {
		return err
	}
	tmp := exe + ".repair"
	if err := os.Remove(tmp); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := make(tmp); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, exe)
}

// foldersOn lists the known folders whose services are to run version.
func (m *Module) foldersOn(version string) []string {
	var out []string
	for _, f := range m.c.Facts().Folders() {
		if m.versionFor(f) == version {
			out = append(out, f)
		}
	}
	return out
}

// sound ends a repair of a version whose executable checks sound again.
func (m *Module) sound(version string) {
	how, repairing := m.rep.how[version]
	_, given := m.rep.retryAt[version]
	delete(m.rep.how, version)
	delete(m.rep.failed, version)
	delete(m.rep.retryAt, version)
	m.write(func(*store.Tx) error {
		released := m.releaseHolds(version)
		if !repairing && (given || released) { // put right by other hands
			m.c.Notify(core.NotifyClaudeRepaired, version)
		}
		if repairing || given || released {
			m.resolveUnavailable(version)
		}
		if repairing {
			m.c.Emit(codeRepaired, events.Occurrence{Fields: map[string]string{"version": version, "how": how}})
			m.c.Log().Info("claudever.repair", "executable repaired", "version", version, "how", how)
		}
		return nil
	})
}

// releaseHolds releases the module's holds of the version's folders.
func (m *Module) releaseHolds(version string) bool {
	if belowMinimum(version) {
		return false // held for the minimum, not for the repair
	}
	released := false
	for _, f := range m.foldersOn(version) {
		for _, h := range m.c.Services().Holds(ipc.Folder(f)) {
			if h.Module == Name && h.Reason == holdUnavailable {
				m.c.Services().Release(ipc.Folder(f), holdUnavailable)
				released = true
			}
		}
	}
	return released
}

// resolveUnavailable closes what giveUp opened for the version.
func (m *Module) resolveUnavailable(version string) {
	m.c.Resolve(codeUnavailable, "", "")
	for _, f := range m.foldersOn(version) {
		m.c.Resolve(events.CodeFolderNeedsAction, f, holdUnavailable)
	}
}

// networkBack runs a repair waiting for its next try now.
func (m *Module) networkBack() {
	if len(m.rep.retryAt) == 0 {
		return
	}
	for v := range m.rep.retryAt {
		m.rep.retryAt[v] = m.c.Now()
	}
	m.checkSoon()
}

// reasonDamaged marks a version whose executable could not be repaired and
// whose services moved to another.
const reasonDamaged = "damaged"

// another moves the services of a version that cannot be repaired in place
// to another usable one, each once idle; with none, its services are held.
func (m *Module) another(broken string, cands []repair.Candidate) {
	other, ok := repair.Pick(cands, broken, m.off())
	if !ok || broken != m.active || !m.ro.Over() {
		m.giveUp(broken)
		return
	}
	folders := m.foldersOn(broken)
	m.write(func(*store.Tx) error {
		// The broken version is no longer in use; it is not the previous
		// usable one either, so previous stays.
		m.setVersion(broken, rollout.StateVerified, reasonDamaged)
		if m.previous == other {
			m.previous = "" // the version moved to is in use now, not the previous one
		}
		m.active = other
		m.setVersion(other, rollout.StateActive, "")
		m.saveState()
		for _, f := range folders {
			m.c.Services().Release(ipc.Folder(f), holdUnavailable)
			if p, _ := m.c.Servers().State(f); p.State == "running" {
				m.c.Services().WhenIdle(ipc.Folder(f), whenidle.Action{Kind: whenidle.Apply, Name: idleMove, Reason: reasonRepaired})
			}
		}
		m.resolveUnavailable(broken)
		m.c.Emit(codeRepaired, events.Occurrence{Form: formMoved,
			Fields: map[string]string{"version": broken, "how": "another", "to": other}})
		return nil
	})
	delete(m.rep.how, broken)
	delete(m.rep.failed, broken)
	m.c.Log().Info("claudever.repair", "services move to another version", "from", broken, "to", other)
	m.c.Services().InvalidateSpecs()
	m.keepLinks()
}

// giveUp holds the services of a version nothing could repair (running ones
// keep running) and tries again every coredecl.RepairCheckInterval.
func (m *Module) giveUp(version string) {
	m.rep.retryAt[version] = m.c.Now().Add(coredecl.RepairCheckInterval)
	delete(m.rep.how, version)
	m.write(func(*store.Tx) error {
		folders := m.foldersOn(version)
		for _, f := range folders {
			m.c.Services().Hold(ipc.Folder(f), holdUnavailable)
		}
		if version == m.active {
			// The version every service is given: no usable Claude Code.
			m.c.Emit(codeUnavailable, events.Occurrence{Form: formUnrepaired, Fields: map[string]string{"version": version}})
			return nil
		}
		// Only the services still on another version are affected.
		for _, f := range folders {
			m.c.Emit(events.CodeFolderNeedsAction, events.Occurrence{Folder: f, Key: holdUnavailable, Form: holdUnavailable,
				Fields: map[string]string{"reason": holdUnavailable, "version": version}})
		}
		return nil
	})
	m.c.Log().Warn("claudever.repair", "claude_unavailable", "no repair step worked; the services are held",
		"version", version)
}

// keepLinks keeps the hard links of the versions in use and before, so a
// later repair can put their content back; it runs in a worker.
func (m *Module) keepLinks() {
	l := m.c.Layout()
	keep := map[string]bool{}
	for _, v := range []string{m.active, m.previous} {
		if v != "" {
			keep[v] = true
		}
	}
	// A link of a version something may still start from stays: removing
	// it could kill that start on macOS. The sweep deletes it with the
	// version.
	inUse := m.keep()
	core.Go(m.c, "claudever.links", 0, keep, func(_ context.Context, keep map[string]bool) (struct{}, error) {
		if err := os.MkdirAll(l.ClaudeLinks(), layout.DirMode); err != nil {
			return struct{}{}, err
		}
		entries, _ := os.ReadDir(l.ClaudeLinks())
		for _, e := range entries {
			if !keep[e.Name()] && !inUse[e.Name()] {
				_ = os.Remove(filepath.Join(l.ClaudeLinks(), e.Name()))
			}
		}
		for v := range keep {
			if _, err := os.Lstat(l.ClaudeLink(v)); err == nil {
				continue
			}
			if st, err := os.Lstat(l.ClaudeExe(v)); err == nil && st.Mode().IsRegular() {
				_ = os.Link(l.ClaudeExe(v), l.ClaudeLink(v))
			}
		}
		return struct{}{}, nil
	}, func(_ struct{}, err error) {
		if err != nil {
			m.c.Log().WarnErr("claudever.links", err, "the hard links of the Claude Code versions could not be kept")
		}
	})
}

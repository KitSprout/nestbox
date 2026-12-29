package nestbox

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"

	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/events"
	"nestbox/internal/layout"
	"nestbox/internal/placing"
	"nestbox/internal/releases"
	"nestbox/internal/store"
)

// relied are the versions the host relies on: the running warden's,
// bin/nestbox's target and the known-good warden.
func (m *Part) relied() []string {
	out := []string{m.c.Version()}
	if t, err := os.Readlink(m.c.Layout().Bin()); err == nil {
		out = append(out, versionOf(t))
	}
	out = append(out, m.c.Facts().Keeper().KnownGoodWarden)
	var vs []string
	for _, v := range out {
		if releases.ValidVersion(v) && !slices.Contains(vs, v) {
			vs = append(vs, v)
		}
	}
	return vs
}

type repairIn struct {
	src  *releases.Source
	lay  layout.Layout
	want map[string]string // version -> recorded SHA-256; "" when none is recorded yet
}

// repairOut is, per version, what the check found and did.
type repairOut struct {
	SHA      map[string]string // the SHA-256 to record: of a version with none recorded, or one install placed again
	Repaired []string
	Damaged  map[string]string // version -> why it is still damaged
	Mismatch bool              // a download did not match the recorded SHA-256
}

// repairCheck checks the versions the host relies on every
// coredecl.RepairCheckInterval: missing, not executable, or not the SHA-256
// recorded when placed. Not executable: the mode is restored. Another build that
// install placed as the same version: its SHA-256 is recorded instead.
// Otherwise the same version is fetched again and used only if its SHA-256
// matches.
func (m *Part) repairCheck() {
	if m.repairing {
		return
	}
	in := repairIn{src: m.src, lay: m.c.Layout(), want: map[string]string{}}
	for _, v := range m.relied() {
		sha := ""
		if x := m.vers[v]; x != nil {
			sha = x.SHA
		}
		in.want[v] = sha
	}
	m.repairing = true
	core.Go(m.c, "nestbox.repair", 0, in, runRepair, func(out repairOut, err error) {
		m.repairing = false
		m.repairDone(out)
		m.makeUpSweep()
	})
}

func runRepair(ctx context.Context, in repairIn) (repairOut, error) {
	out := repairOut{SHA: map[string]string{}, Damaged: map[string]string{}}
	for v, want := range in.want {
		exe := in.lay.NestboxExe(v)
		fi, err := os.Stat(exe)
		if err == nil && want == "" {
			if sum, err := placing.FileSHA(exe); err == nil {
				out.SHA[v] = sum // first sight: recorded as it is
			}
			continue
		}
		if err == nil && fi.Mode().Perm()&0o100 == 0 {
			if os.Chmod(exe, 0o755) == nil {
				out.Repaired = append(out.Repaired, v)
				fi, _ = os.Stat(exe)
			}
		}
		if err == nil {
			if sum, e := placing.FileSHA(exe); e == nil && (sum == want || sum == installedSHA(in.lay, v)) {
				if sum != want {
					out.SHA[v] = sum
				}
				continue
			}
		}
		if want == "" {
			out.Damaged[v] = "missing, and no SHA-256 is recorded to fetch it again"
			continue
		}
		if in.src == nil {
			out.Damaged[v] = "no release site"
			continue
		}
		if e := refetch(ctx, in, v, want); e != nil {
			out.Damaged[v] = e.Error()
			out.Mismatch = out.Mismatch || errors.Is(e, releases.ErrDiffers)
			continue
		}
		out.Repaired = append(out.Repaired, v)
	}
	return out, nil
}

// installedSHA is the SHA-256 of the executable install placed as version,
// or "" when install placed none.
func installedSHA(lay layout.Layout, version string) string {
	b, err := os.ReadFile(lay.NestboxInstalledSum(version))
	if err != nil {
		return ""
	}
	return string(b)
}

// refetch downloads version again beside its executable and renames it
// over the damaged one, never removing the old link first.
func refetch(ctx context.Context, in repairIn, v, want string) error {
	dir := in.lay.NestboxDir(v)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp := filepath.Join(dir, ".nestbox.repair")
	_ = os.Remove(tmp)
	if err := in.src.Repair(ctx, v, tmp, want); err != nil {
		return err
	}
	return os.Rename(tmp, in.lay.NestboxExe(v))
}

func (m *Part) repairDone(out repairOut) {
	for v, sum := range out.SHA {
		m.placed(v, sum)
	}
	for _, v := range out.Repaired {
		m.c.Log().Info("nestbox.repair", "a nestbox executable was repaired", "version", v)
	}
	// Every open damage event of a version now sound, repaired or no longer
	// relied on closes, whichever warden opened it.
	for _, v := range m.openDamaged() {
		if _, still := out.Damaged[v]; !still {
			m.c.Resolve(codeDamaged, "", v)
		}
	}
	for v, why := range out.Damaged {
		m.c.Log().Warn("nestbox.repair", "damaged", "a nestbox executable is damaged and not repaired", "version", v, "why", why)
		m.c.Emit(codeDamaged, events.Occurrence{Key: v, Fields: map[string]string{"version": v, "why": why}})
	}
	next := coredecl.RepairCheckInterval
	if out.Mismatch {
		next = repairRetryAfter
	}
	m.c.At(m.c.Now().Add(next), core.Act, "nestbox.repair", m.repairCheck)
}

// openDamaged lists the versions with an open nestbox_damaged event.
func (m *Part) openDamaged() []string {
	ev := m.c.Events()
	if ev == nil {
		return nil
	}
	var open []events.Event
	err := m.c.Tx(func(tx *store.Tx) error {
		var err error
		open, err = ev.ListTx(context.Background(), tx, false)
		return err
	})
	if err != nil {
		m.c.Log().WarnErr("nestbox.repair", err, "the open events could not be read")
		return nil
	}
	var vs []string
	for _, e := range open {
		if e.Code == codeDamaged.Name() && e.State == events.Open {
			vs = append(vs, e.Key)
		}
	}
	return vs
}

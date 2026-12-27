package setup

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/fsx"
	"nestbox/internal/logx"
	"nestbox/internal/switchlog"
)

// copyInPlace reports whether bin/nestbox names this version's copy and that
// copy holds the bytes of the running executable. A rebuilt executable of the
// same version differs and is placed again.
func copyInPlace(_ context.Context, st *state) (bool, error) {
	dest := st.cfg.Layout.NestboxExe(st.cfg.Version)
	if link, err := os.Readlink(st.cfg.Layout.Bin()); err != nil || link != dest {
		return false, nil
	}
	same, err := sameContent(st.cfg.Self, dest)
	return err == nil && same, nil
}

func sameContent(a, b string) (bool, error) {
	if same, err := fsx.SameFile(a, b); err == nil && same {
		return true, nil
	}
	ba, err := os.ReadFile(a)
	if err != nil {
		return false, err
	}
	bb, err := os.ReadFile(b)
	if err != nil {
		return false, err
	}
	return bytes.Equal(ba, bb), nil
}

// versionsLockWait is how long the copy step waits for the lock of the
// versions folder, which the warden's sweep holds only while it reads the
// link and deletes the unused versions.
const versionsLockWait = 30 * time.Second

// runCopy copies the running executable to versions/nestbox/<version>/ with its
// SHA-256 beside it, by which the warden's check of the executables knows
// another build of the same version from a damaged one, writes
// that version's plugin beside it when a writer is given, and only then moves
// the link bin/nestbox, which the system service starts, to the copy. It does
// so under the lock of the versions folder: a running warden's sweep keeps
// the version bin/nestbox names and works under the same lock, so it never
// deletes the new version before the link names it.
func runCopy(ctx context.Context, st *state) error {
	lay := st.cfg.Layout
	release, err := st.lockVersions(ctx)
	if err != nil {
		return err
	}
	defer release()
	src, err := os.ReadFile(st.cfg.Self)
	if err != nil {
		return fmt.Errorf("reading the running nestbox program: %w", err)
	}
	// What bin/nestbox ran before: other bytes, or no link at all, mean a
	// running keeper must restart to run the new executable.
	old, _ := os.Readlink(lay.Bin())
	var before []byte
	if old != "" {
		before, _ = os.ReadFile(old)
	}
	st.binChanged = old == "" || !bytes.Equal(before, src)
	if err := st.place(); err != nil {
		return err
	}
	bin, _ := switchlog.MoveLinks(lay, st.cfg.Version) // the marketplace is written by a later step
	return bin
}

// lockVersions takes the lock of the versions folder.
func (st *state) lockVersions(ctx context.Context) (release func(), err error) {
	path := st.cfg.Layout.NestboxVersionsLock()
	release, err = fsx.LockWithin(ctx, clock.Real(), path, versionsLockWait)
	if errors.Is(err, fsx.ErrLocked) {
		return nil, fmt.Errorf("another nestbox process has held %s for over 30 seconds", path)
	}
	return release, err
}

// place copies the running executable to its version's folder, with its
// SHA-256 and the version's plugin beside it. The caller holds the lock of the
// versions folder. No link names it by this.
func (st *state) place() error {
	lay := st.cfg.Layout
	src, err := os.ReadFile(st.cfg.Self)
	if err != nil {
		return fmt.Errorf("reading the running nestbox program: %w", err)
	}
	dest := lay.NestboxExe(st.cfg.Version)
	if same, err := fsx.SameFile(st.cfg.Self, dest); err != nil || !same {
		if err := fsx.EnsureDir(lay.NestboxDir(st.cfg.Version)); err != nil {
			return err
		}
		// Written first, so a running warden's check that meets the new
		// executable already finds its SHA-256.
		sum := sha256.Sum256(src)
		if err := fsx.WriteFile(lay.NestboxInstalledSum(st.cfg.Version), []byte(hex.EncodeToString(sum[:])), 0o644); err != nil {
			return err
		}
		if err := fsx.WriteFile(dest, src, 0o755); err != nil {
			return err
		}
		if err := os.Chmod(dest, 0o755); err != nil {
			return err
		}
	}
	if st.cfg.WritePlugin != nil {
		if err := st.cfg.WritePlugin(lay.NestboxPlugin(st.cfg.Version), dest, st.cfg.Version); err != nil {
			return fmt.Errorf("writing the plugin: %w", err)
		}
	}
	return nil
}

// moveLinks makes bin/nestbox name version, which must be placed, and the
// marketplace of the sessions opened by hand with it. That one is written by
// the warden's start too, so its failure is only logged.
func (st *state) moveLinks(version string) error {
	lay := st.cfg.Layout
	exe := switchlog.Exe(lay, version)
	if exe == "" || !fileExists(exe) {
		return fmt.Errorf("the program of nestbox %s is not placed", version)
	}
	bin, market := switchlog.MoveLinks(lay, version)
	if bin != nil {
		return bin
	}
	if version == st.cfg.Version && st.cfg.WriteMarket != nil {
		market = st.cfg.WriteMarket(lay, version)
	}
	if market != nil {
		st.cfg.Log.WarnErr("switch.links", logx.Code(market, "link_failed"), "the marketplace of sessions opened by hand still names the version before")
	}
	return nil
}

// Another build of a version number takes the place of the program there, which
// may be the one that runs: until its switch has ended well, the one before is
// kept beside it, named after that switch. So a kept program without its switch,
// or with one that did not end well, says that the build was only placed.
const beforeMark = ".before-"

func (st *state) kept(version, id string) string {
	return st.cfg.Layout.NestboxExe(version) + beforeMark + id
}

// keptOf are the programs of version that are kept, for whatever switch.
func (st *state) keptOf(version string) []string {
	out, _ := fsx.Match(st.cfg.Layout.NestboxDir(version), filepath.Base(st.kept(version, "*")))
	return out
}

// keepBefore keeps the program that is placed for this version, if one is,
// while the switch id puts this one in its place.
func (st *state) keepBefore(id string) error {
	exe := st.cfg.Layout.NestboxExe(st.cfg.Version)
	if !fileExists(exe) {
		return nil
	}
	if same, err := sameContent(st.cfg.Self, exe); err == nil && same {
		return nil
	}
	st.dropBefore(st.cfg.Version)
	return linkOrCopy(exe, st.kept(st.cfg.Version, id), os.Link)
}

// linkOrCopy gives the file at from a second name, and where the file system
// has no hard links, copies it.
func linkOrCopy(from, to string, link func(string, string) error) error {
	if link(from, to) == nil {
		return nil
	}
	b, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	return fsx.WriteFile(to, b, 0o755)
}

// putBefore puts a program of version that was kept back in its place. Where
// this process runs from that place, its own program is kept for the switch
// that may follow.
func (st *state) putBefore(version string) {
	keeps := st.keptOf(version)
	if version == "" || len(keeps) == 0 {
		return
	}
	lay := st.cfg.Layout
	exe := lay.NestboxExe(version)
	b, err := os.ReadFile(keeps[0])
	if same, serr := fsx.SameFile(st.cfg.Self, exe); err == nil && serr == nil && same {
		if err = linkOrCopy(exe, st.ownPath(), os.Link); err == nil {
			st.cfg.Self = st.ownPath()
		}
	}
	if err == nil {
		sum := sha256.Sum256(b)
		err = errors.Join(os.Rename(keeps[0], exe), fsx.WriteFile(lay.NestboxInstalledSum(version), []byte(hex.EncodeToString(sum[:])), 0o644))
	}
	if err != nil {
		st.cfg.Log.Error("switch.program", logx.Code(err, "program_not_put_back"), "the program before could not be put back in its place")
	}
}

// ownPath is where the program of this process is kept once another took its
// place; dropOwn deletes it at the end.
func (st *state) ownPath() string { return st.cfg.Layout.NestboxExe(st.cfg.Version) + ".installing" }

func (st *state) dropOwn() { _ = os.Remove(st.ownPath()) }

func (st *state) dropBefore(version string) {
	for _, k := range st.keptOf(version) {
		_ = os.Remove(k)
	}
}

// settlePrograms looks, once the last switch is settled, for builds that took
// the place of another of their number. Where the switch that did it ended well
// or stands with its version in place, the one before is no longer needed; else
// the build was only placed, and the one before comes back.
func (st *state) settlePrograms() {
	versions, _ := os.ReadDir(st.cfg.Layout.NestboxVersions())
	j, err := switchlog.Read(st.cfg.Layout.SwitchJournal())
	if switchlog.ForNow(err) {
		return // the next install looks
	}
	for _, v := range versions {
		keeps := st.keptOf(v.Name())
		if len(keeps) == 0 {
			continue
		}
		its := err == nil && j != nil && keeps[0] == st.kept(v.Name(), j.ID)
		switch {
		case its && j.UnderWay():
		case its && (j.Result.Outcome == switchlog.OutcomeDone || j.Result.Outcome == switchlog.OutcomeFailed && st.names(j)):
			st.dropBefore(v.Name())
		default:
			st.putBefore(v.Name())
		}
	}
}

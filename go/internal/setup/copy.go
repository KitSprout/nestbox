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
	return repoint(lay.Bin(), lay.NestboxExe(st.cfg.Version))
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

// repoint makes the link at path name target, in one step.
func repoint(path, target string) error {
	tmp := path + ".new"
	_ = os.Remove(tmp)
	if err := os.Symlink(target, tmp); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// moveLinks makes bin/nestbox name version, which must be placed, and then the
// marketplace of the sessions opened by hand. That one is written by the
// warden's start too, so its failure is only logged.
func (st *state) moveLinks(version string) error {
	lay := st.cfg.Layout
	exe := switchlog.Exe(lay, version)
	if exe == "" || !fileExists(exe) {
		return fmt.Errorf("the program of nestbox %s is not placed", version)
	}
	if err := repoint(lay.Bin(), exe); err != nil {
		return err
	}
	var err error
	if version == st.cfg.Version {
		if st.cfg.WriteMarket != nil {
			err = st.cfg.WriteMarket(lay, version)
		}
	} else if fileExists(filepath.Join(lay.NestboxDir(version), ".claude-plugin")) {
		err = repoint(lay.PluginMarket(), lay.NestboxDir(version))
	}
	if err != nil {
		st.cfg.Log.WarnErr("switch.links", err, "the marketplace of sessions opened by hand still names the version before")
	}
	return nil
}

// A build of the same version number takes the place of the program that runs,
// so until the switch has succeeded the one before is kept beside it.
func (st *state) beforePath(version string) string {
	return st.cfg.Layout.NestboxExe(version) + ".before"
}

// keepBefore keeps the program of version from where this one takes its place.
func (st *state) keepBefore(from string) error {
	if from != st.cfg.Version || !fileExists(st.cfg.Layout.NestboxExe(from)) {
		return nil
	}
	keep := st.beforePath(from)
	_ = os.Remove(keep)
	return os.Link(st.cfg.Layout.NestboxExe(from), keep)
}

// putBefore puts a program that was kept back in its place.
func (st *state) putBefore(version string) {
	if version == "" || !fileExists(st.beforePath(version)) {
		return
	}
	lay := st.cfg.Layout
	b, err := os.ReadFile(st.beforePath(version))
	if err == nil {
		sum := sha256.Sum256(b)
		err = errors.Join(os.Rename(st.beforePath(version), lay.NestboxExe(version)),
			fsx.WriteFile(lay.NestboxInstalledSum(version), []byte(hex.EncodeToString(sum[:])), 0o644))
	}
	if err != nil {
		st.cfg.Log.Error("switch.program", err, "the program before could not be put back in its place")
	}
}

func (st *state) dropBefore(version string) { _ = os.Remove(st.beforePath(version)) }

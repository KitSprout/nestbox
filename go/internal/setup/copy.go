package setup

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/fsx"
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
	src, err := os.ReadFile(st.cfg.Self)
	if err != nil {
		return fmt.Errorf("reading the running nestbox program: %w", err)
	}
	release, err := fsx.LockWithin(ctx, clock.Real(), lay.NestboxVersionsLock(), versionsLockWait)
	if errors.Is(err, fsx.ErrLocked) {
		return fmt.Errorf("another nestbox process has held %s for over 30 seconds", lay.NestboxVersionsLock())
	}
	if err != nil {
		return err
	}
	defer release()
	dest := lay.NestboxExe(st.cfg.Version)
	// What bin/nestbox ran before: other bytes, or no link at all, mean a
	// running keeper must restart to run the new executable.
	old, _ := os.Readlink(lay.Bin())
	var before []byte
	if old != "" {
		before, _ = os.ReadFile(old)
	}
	st.binChanged = old == "" || !bytes.Equal(before, src)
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
	tmp := lay.Bin() + ".new"
	_ = os.Remove(tmp)
	if err := os.Symlink(dest, tmp); err != nil {
		return err
	}
	if err := os.Rename(tmp, lay.Bin()); err != nil {
		return err
	}
	return nil
}

package setup

import (
	"bytes"
	"context"
	"fmt"
	"os"

	"nestbox/internal/setup/program"
	"nestbox/internal/switchlog"
)

// program is the running program as this run places it.
func (st *state) program() *program.Program {
	return &program.Program{Layout: st.cfg.Layout, Version: st.cfg.Version, Self: st.cfg.Self, Log: st.cfg.Log,
		WritePlugin: st.cfg.WritePlugin, WriteMarket: st.cfg.WriteMarket}
}

// putBefore puts a program of version that was kept back in its place, from
// where this process may run.
func (st *state) putBefore(version string) {
	p := st.program()
	p.PutBefore(version)
	st.cfg.Self = p.Self
}

// settlePrograms puts back or drops what earlier switches kept.
func (st *state) settlePrograms() {
	p := st.program()
	p.Settle(st.names)
	st.cfg.Self = p.Self
}

func copyInPlace(_ context.Context, st *state) (bool, error) { return st.program().InPlace(), nil }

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
	p := st.program()
	release, err := p.LockVersions(ctx)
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
	if err := p.Place(); err != nil {
		return err
	}
	bin, _ := switchlog.MoveLinks(lay, st.cfg.Version) // the marketplace is written by a later step
	return bin
}

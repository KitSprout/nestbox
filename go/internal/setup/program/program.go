// Package program places the running nestbox program in the data location, moves
// the links to it, and keeps the program of the same version that it takes the
// place of until that is no longer needed.
package program

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/switchlog"
)

// Program is the running program and where it is placed.
type Program struct {
	Layout  layout.Layout
	Version string
	// Self is the file of the running program. PutBefore changes it where that
	// file gives way to the one before.
	Self string
	Log  *logx.Logger
	// WritePlugin writes the plugin of the version into dir for the executable
	// exe; nil: none is written.
	WritePlugin func(dir, exe, version string) error
	// WriteMarket writes the marketplace of the sessions opened by hand for the
	// version; nil: only its link moves.
	WriteMarket func(lay layout.Layout, version string) error
}

// InPlace reports whether bin/nestbox names this version's copy and that
// copy holds the bytes of the running executable. A rebuilt executable of the
// same version differs and is placed again.
func (p *Program) InPlace() bool {
	dest := p.Layout.NestboxExe(p.Version)
	if link, err := os.Readlink(p.Layout.Bin()); err != nil || link != dest {
		return false
	}
	same, err := SameContent(p.Self, dest)
	return err == nil && same
}

func SameContent(a, b string) (bool, error) {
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

// LockVersions takes the lock of the versions folder.
func (p *Program) LockVersions(ctx context.Context) (release func(), err error) {
	path := p.Layout.NestboxVersionsLock()
	release, err = fsx.LockWithin(ctx, clock.Real(), path, versionsLockWait)
	if errors.Is(err, fsx.ErrLocked) {
		return nil, fmt.Errorf("another nestbox process has held %s for over 30 seconds", path)
	}
	return release, err
}

// Place copies the running executable to its version's folder, with its
// SHA-256 and the version's plugin beside it. The caller holds the lock of the
// versions folder. No link names it by this.
func (p *Program) Place() error {
	lay := p.Layout
	src, err := os.ReadFile(p.Self)
	if err != nil {
		return fmt.Errorf("reading the running nestbox program: %w", err)
	}
	dest := lay.NestboxExe(p.Version)
	if same, err := fsx.SameFile(p.Self, dest); err != nil || !same {
		if err := fsx.EnsureDir(lay.NestboxDir(p.Version)); err != nil {
			return err
		}
		// Written first, so a running warden's check that meets the new
		// executable already finds its SHA-256.
		sum := sha256.Sum256(src)
		if err := fsx.WriteFile(lay.NestboxInstalledSum(p.Version), []byte(hex.EncodeToString(sum[:])), 0o644); err != nil {
			return err
		}
		if err := fsx.WriteFile(dest, src, 0o755); err != nil {
			return err
		}
		if err := os.Chmod(dest, 0o755); err != nil {
			return err
		}
	}
	if p.WritePlugin != nil {
		if err := p.WritePlugin(lay.NestboxPlugin(p.Version), dest, p.Version); err != nil {
			return fmt.Errorf("writing the plugin: %w", err)
		}
	}
	return nil
}

// MoveLinks makes bin/nestbox name version, which must be placed, and the
// marketplace of the sessions opened by hand with it. That one is written by
// the warden's start too, so its failure is only logged.
func (p *Program) MoveLinks(version string) error {
	lay := p.Layout
	exe := switchlog.Exe(lay, version)
	if exe == "" || !there(exe) {
		return fmt.Errorf("the program of nestbox %s is not placed", version)
	}
	bin, market := switchlog.MoveLinks(lay, version)
	if bin != nil {
		return bin
	}
	if version == p.Version && p.WriteMarket != nil {
		market = p.WriteMarket(lay, version)
	}
	if market != nil {
		p.Log.WarnErr("switch.links", logx.Code(market, "link_failed"), "the marketplace of sessions opened by hand still names the version before")
	}
	return nil
}

func there(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// Another build of a version number takes the place of the program there, which
// may be the one that runs: until its switch has ended well, the one before is
// kept beside it, named after that switch. So a kept program without its switch,
// or with one that did not end well, says that the build was only placed.
const beforeMark = ".before-"

func (p *Program) kept(version, id string) string {
	return p.Layout.NestboxExe(version) + beforeMark + id
}

// KeptOf are the programs of version that are kept, for whatever switch.
func (p *Program) KeptOf(version string) []string {
	out, _ := fsx.Match(p.Layout.NestboxDir(version), filepath.Base(p.kept(version, "*")))
	return out
}

// KeepBefore keeps the program that is placed for this version, if one is,
// while the switch id puts this one in its place.
func (p *Program) KeepBefore(id string) error {
	exe := p.Layout.NestboxExe(p.Version)
	if !there(exe) {
		return nil
	}
	if same, err := SameContent(p.Self, exe); err == nil && same {
		return nil
	}
	p.DropBefore(p.Version)
	return LinkOrCopy(exe, p.kept(p.Version, id), 0o755)
}

// LinkOrCopy gives the file at from a second name, and where the file system
// has no hard links, copies it.
func LinkOrCopy(from, to string, mode os.FileMode) error {
	return linkOrCopy(from, to, mode, os.Link)
}

func linkOrCopy(from, to string, mode os.FileMode, link func(string, string) error) error {
	if link(from, to) == nil {
		return nil
	}
	b, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	return fsx.WriteFile(to, b, mode)
}

// PutBefore puts a program of version that was kept back in its place. Where
// this process runs from that place, its own program is kept for the switch
// that may follow.
func (p *Program) PutBefore(version string) {
	keeps := p.KeptOf(version)
	if version == "" || len(keeps) == 0 {
		return
	}
	lay := p.Layout
	exe := lay.NestboxExe(version)
	b, err := os.ReadFile(keeps[0])
	if same, serr := fsx.SameFile(p.Self, exe); err == nil && serr == nil && same {
		if err = LinkOrCopy(exe, p.ownPath(), 0o755); err == nil {
			p.Self = p.ownPath()
		}
	}
	if err == nil {
		sum := sha256.Sum256(b)
		err = errors.Join(os.Rename(keeps[0], exe), fsx.WriteFile(lay.NestboxInstalledSum(version), []byte(hex.EncodeToString(sum[:])), 0o644))
	}
	if err != nil {
		p.Log.Error("switch.program", logx.Code(err, "program_not_put_back"), "the program before could not be put back in its place")
	}
}

// ownPath is where the program of this process is kept once another took its
// place; DropOwn deletes it at the end.
func (p *Program) ownPath() string { return p.Layout.NestboxExe(p.Version) + ".installing" }

func (p *Program) DropOwn() { _ = os.Remove(p.ownPath()) }

func (p *Program) DropBefore(version string) {
	for _, k := range p.KeptOf(version) {
		_ = os.Remove(k)
	}
}

// Settle looks, once the last switch is settled, for builds that took
// the place of another of their number. Where the switch that did it ended well
// or stands with its version in place, the one before is no longer needed; else
// the build was only placed, and the one before comes back. Another switch may have begun
// since that one, whose end the log of the switches has then.
func (p *Program) Settle(inPlace func(*switchlog.Journal) bool) {
	versions, _ := os.ReadDir(p.Layout.NestboxVersions())
	j, err := switchlog.Read(p.Layout.SwitchJournal())
	if switchlog.ForNow(err) {
		return // the next install looks
	}
	for _, v := range versions {
		keeps := p.KeptOf(v.Name())
		if len(keeps) == 0 {
			continue
		}
		its := j
		if err != nil || j == nil || keeps[0] != p.kept(v.Name(), j.ID) {
			_, id, _ := strings.Cut(filepath.Base(keeps[0]), beforeMark)
			its, _ = switchlog.LoggedEnd(p.Layout, id)
		}
		switch {
		case its != nil && its.UnderWay():
		case its != nil && (its.Result.Outcome == switchlog.OutcomeDone || its.Result.Outcome == switchlog.OutcomeFailed &&
			(inPlace(its) || its != j && j != nil && j.From == its.To)):
			p.DropBefore(v.Name())
		default:
			p.PutBefore(v.Name())
		}
	}
}

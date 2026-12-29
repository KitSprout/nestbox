// Package kept decides which versions stay on the disk, by one rule for whatever has
// versions here, and deletes the others. What there is of a kind, and what runs of it,
// the kind's own part says (Shelf); what a switch of versions and the kept backup sets
// name is read here.
package kept

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"nestbox/internal/core"
	"nestbox/internal/decl"
	"nestbox/internal/fsx"
	"nestbox/internal/switchlog"
)

// Grounds are why versions of a kind stay, beside those that a switch under way or a
// kept backup set names.
type Grounds struct {
	InUse    string   // the one in use
	Previous string   // the previous usable one
	Trial    []string // on trial, or fetched and waiting for its turn
	// Running are those that a running process or service was started from, or may
	// still be started from.
	Running []string
	// Placing are those that are being put in their place, by a check or an install.
	Placing []string
	// Unknown says of what the version it runs is not known; nothing of the kind is
	// deleted then.
	Unknown string
}

// Keep are the versions that stay, named among them: every ground counts by itself.
func (g Grounds) Keep(named map[string]bool) map[string]bool {
	out := maps.Clone(named)
	if out == nil {
		out = map[string]bool{}
	}
	for _, v := range slices.Concat([]string{g.InUse, g.Previous}, g.Trial, g.Running, g.Placing) {
		out[v] = true
	}
	return out
}

// Shelf is where the versions of one thing stand on the disk.
type Shelf struct {
	Kind decl.VersionKind
	Name string // which one of the kind, where it has several; "" else
	// Folder holds a folder for each version, with its name; IsVersion tells one,
	// also what a try that was cut off left, from anything else there.
	Folder    string
	IsVersion func(name string) bool
	// Lock is held by whoever puts a version there until it is recorded; ErrBusy
	// while another has it.
	Lock func() (release func(), err error)
	// Grounds are read in the warden's loop, under the lock.
	Grounds func() (Grounds, error)
	// Busy, when set, says right before the deletion that a version may be on its way
	// there after all; it is asked in a worker.
	Busy func() bool
	// Before, when set, comes before a version's folder goes.
	Before func(version string)
	// Gone, when set, takes note of those deleted, in the loop.
	Gone func(versions []string)
}

// ErrBusy is Shelf.Lock's while a version is being placed.
var ErrBusy = errors.New("a version is being placed")

// Sweep deletes the versions of s that nothing needs. The lock is taken before it is read
// what stays, and held until the others are gone: whoever places a version records it
// under that lock, so it is seen here, or the lock is held and nothing is deleted. Nor is
// anything while something that says what stays cannot be read.
func Sweep(c core.Core, s Shelf) {
	log := func(err error, msg string) {
		c.Log().WarnErr("versions.sweep", err, msg, "kind", s.Kind.Name, "name", s.Name)
	}
	if keep, err := s.keep(c); err == nil && len(s.others(keep)) == 0 {
		return // also without the folder; the lock would only stand in somebody's way
	}
	release, err := s.Lock()
	if errors.Is(err, ErrBusy) {
		c.Log().Info("versions.sweep", "a version is being placed; the versions are swept next time", "kind", s.Kind.Name, "name", s.Name)
		return
	}
	if err != nil {
		log(err, "the versions could not be locked; nothing is deleted")
		return
	}
	handed := false
	defer func() {
		if !handed {
			release()
		}
	}()
	keep, err := s.keep(c)
	var unknown notKnown
	if errors.As(err, &unknown) {
		c.Log().Info("versions.sweep", "a version that runs is not known; nothing is deleted", "kind", s.Kind.Name, "name", s.Name, "of", string(unknown))
		return
	}
	if err != nil {
		log(err, "which versions are needed could not be read; nothing is deleted")
		return
	}
	handed = true
	core.Go(c, "versions.sweep", 0, keep, func(_ context.Context, keep map[string]bool) ([]string, error) {
		defer release()
		return s.clear(keep)
	}, func(gone []string, err error) {
		if err != nil {
			log(err, "a version that nothing needs could not be deleted")
		}
		if len(gone) == 0 {
			return
		}
		if s.Gone != nil {
			s.Gone(gone)
		}
		c.Log().Info("versions.sweep", "versions that nothing needs were deleted", "kind", s.Kind.Name, "name", s.Name, "versions", gone)
	})
}

// notKnown is what runs a version that is not known.
type notKnown string

func (n notKnown) Error() string { return "the version of " + string(n) + " is not known" }

// keep are the versions that stay, as it is now; an error where that is not known.
func (s Shelf) keep(c core.Core) (map[string]bool, error) {
	named, err := switchlog.KeptVersions(c.Layout())
	if err = errors.Join(err, named.Unread); err != nil {
		return nil, fmt.Errorf("the versions that a switch or a backup set needs: %w", err)
	}
	g, err := s.Grounds()
	if err == nil && g.Unknown != "" {
		err = notKnown(g.Unknown)
	}
	return g.Keep(named.Of(s.Kind.Name, s.Name)), err
}

// others are the versions there beside those of keep.
func (s Shelf) others(keep map[string]bool) (out []string) {
	entries, _ := os.ReadDir(s.Folder)
	for _, e := range entries {
		if e.IsDir() && s.IsVersion(e.Name()) && !keep[e.Name()] {
			out = append(out, e.Name())
		}
	}
	return out
}

// clear deletes every version but those of keep. What cannot be deleted does not keep the
// others.
func (s Shelf) clear(keep map[string]bool) (gone []string, err error) {
	names := s.others(keep)
	if s.Busy != nil && s.Busy() {
		return nil, nil
	}
	for _, name := range names {
		if s.Before != nil {
			s.Before(name)
		}
		if rerr := fsx.RemoveTree(filepath.Join(s.Folder, name)); rerr != nil {
			err = errors.Join(err, rerr)
			continue
		}
		gone = append(gone, name)
	}
	return gone, err
}

package extension

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/manifest"
	"nestbox/internal/switchlog"
)

var (
	schemeForm = regexp.MustCompile(`^[a-z][a-z0-9+.-]*://`)
	scpForm    = regexp.MustCompile(`^[A-Za-z0-9_.-]+@[A-Za-z0-9.-]+:.`)
)

// SourceOf reads what the user names to add: an address with a scheme or as
// user@host:path, a local folder (it holds a slash or starts with . or ~),
// or a name on the list of extensions (available.json); ok is false for a
// name that is not on it.
func SourceOf(text, home, dir string) (src Source, ok bool) {
	switch {
	case schemeForm.MatchString(text), scpForm.MatchString(text):
		return Source{Kind: FromGit, Address: text}, true
	case strings.Contains(text, "/"), strings.HasPrefix(text, "."), strings.HasPrefix(text, "~"):
		return Source{Kind: FromFolder, Address: manifest.FullPath(text, home, dir)}, true
	}
	e, ok := ListAvailable().Find(text)
	return Source{Kind: FromGit, Address: e.Repository}, ok
}

// Shown is the address as logs and listings show it: an https address
// without what it may carry to sign in, a token or a name and password before
// the host.
func (s Source) Shown() string {
	if u, err := url.Parse(s.Address); err == nil && s.Kind == FromGit && u.User != nil && (u.Scheme == "https" || u.Scheme == "http") {
		u.User = nil
		return u.String()
	}
	if s.Kind == FromGit { // an address url.Parse refuses: cut the sign-in part by hand
		for _, scheme := range []string{"https://", "http://"} {
			rest, ok := strings.CutPrefix(s.Address, scheme)
			if !ok {
				continue
			}
			end := strings.IndexAny(rest, "/?#")
			if end < 0 {
				end = len(rest)
			}
			if at := strings.LastIndex(rest[:end], "@"); at >= 0 {
				return scheme + rest[at+1:]
			}
		}
	}
	return s.Address
}

// lockRetry is how often LockExtension looks whether the lock is free.
const lockRetry = 200 * time.Millisecond

// LockExtension keeps a command of an earlier version, which changed the extension name
// itself, out until release, waiting for one that runs, as long as it takes; waiting
// is called once when it starts to wait. The error is ctx's when it ends
// first.
func LockExtension(ctx context.Context, lay layout.Layout, clk clock.Clock, name string, waiting func()) (release func(), err error) {
	for {
		release, err = fsx.TryLock(lay.ExtensionLock(name))
		if !errors.Is(err, fsx.ErrLocked) {
			return release, err
		}
		if waiting != nil {
			waiting()
			waiting = nil
		}
		if err := clock.Sleep(ctx, clk, lockRetry); err != nil {
			return nil, err
		}
	}
}

// UpdatingError refuses a change of what is stored of the extensions while the
// switch of nestbox's version Journal may put the stored data back.
type UpdatingError struct{ Journal *switchlog.Journal }

func (e *UpdatingError) Error() string { return e.Journal.Updating() }

// Unswitched says whether what is stored of the extensions may be changed: the error is
// an *UpdatingError while a switch of versions may put the stored data back, or why it
// cannot be told whether one does.
func Unswitched(lay layout.Layout) error {
	j, err := switchlog.Risk(lay.SwitchJournal())
	switch {
	case err != nil:
		return fmt.Errorf("nothing is changed: %w", err)
	case j != nil:
		return &UpdatingError{j}
	}
	return nil
}

// Data says whether data of an extension of this name is kept, also where a change that
// was cut off set it aside. A folder
// that cannot be read counts as kept, so it is never removed.
func Data(lay layout.Layout, name string) bool {
	return holdsData(lay.ExtensionData(name)) || holdsData(foldersOf(lay, name).swap) || holdsData(dataCopy(lay, name)) && !there(lay.ExtensionData(name))
}

// DataAt is where its data is, in words.
func DataAt(lay layout.Layout, name string, shown func(path string) string) string {
	at, f := []string{}, foldersOf(lay, name)
	for _, p := range []string{f.data, f.swap} {
		if holdsData(p) {
			at = append(at, shown(p))
		}
	}
	return strings.Join(at, " and ")
}

func holdsData(path string) bool {
	entries, err := os.ReadDir(path)
	if err != nil {
		return !errors.Is(err, os.ErrNotExist)
	}
	return len(entries) > 0
}

// Remove takes the files of an extension away whose row is gone: its code, its secret
// settings, the copy of its data
// from before its last update (data.prev), its lock and, when there is
// nothing in it, its folder. Its data is kept, and the record of an earlier version goes.
func Remove(lay layout.Layout, name string) error {
	f := foldersOf(lay, name)
	err := errors.Join(os.RemoveAll(f.fresh), os.RemoveAll(f.old), os.RemoveAll(lay.ExtensionSecrets(name)), os.RemoveAll(lay.ExtensionVersion(name, "")),
		os.RemoveAll(lay.ExtensionDataPrev(name)), os.RemoveAll(lay.ExtensionRecord(name)), os.RemoveAll(lay.ExtensionLock(name)))
	if !Data(lay, name) {
		err = errors.Join(err, os.RemoveAll(lay.Extension(name)))
	}
	return err
}

// Clashes are the names of installed extensions that are among words, the first words
// of a nestbox's own commands.
func Clashes(names, words []string) []string {
	var out []string
	for _, w := range words {
		if slices.Contains(names, w) && !slices.Contains(out, w) {
			out = append(out, w)
		}
	}
	slices.Sort(out)
	return out
}

// FormerNames are the names of the extensions that an earlier version installed and
// whose records are still files: what was not converted yet.
func FormerNames(lay layout.Layout) []string {
	entries, _ := os.ReadDir(lay.Extensions())
	var out []string
	for _, e := range entries {
		if manifest.CheckName(e.Name()) != nil {
			continue
		}
		if _, err := os.Stat(lay.ExtensionRecord(e.Name())); err == nil {
			out = append(out, e.Name())
		}
	}
	return out
}

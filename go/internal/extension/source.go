package extension

import (
	"context"
	"errors"
	"fmt"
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

var schemeForm = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*://`)

// HasScheme says whether address begins with a scheme, such as https://.
func HasScheme(address string) bool { return schemeForm.MatchString(address) }

var scpForm = regexp.MustCompile(`^[A-Za-z0-9_.-]+@[A-Za-z0-9.-]+:.`)

// SourceOf reads what the user names to add: an address with a scheme or as
// user@host:path, a local folder (it holds a slash or starts with . or ~),
// or a name on the list of extensions (available.json); ok is false for a
// name that is not on it.
func SourceOf(text, home, dir string) (src Source, ok bool) {
	switch {
	case HasScheme(text):
		scheme, rest, _ := strings.Cut(text, "://")
		return Source{Kind: FromGit, Address: strings.ToLower(scheme) + "://" + rest}, true
	case scpForm.MatchString(text):
		return Source{Kind: FromGit, Address: text}, true
	case strings.Contains(text, "/"), strings.HasPrefix(text, "."), strings.HasPrefix(text, "~"):
		return Source{Kind: FromFolder, Address: manifest.FullPath(text, home, dir)}, true
	}
	e, ok := ListAvailable().Find(text)
	return Source{Kind: FromGit, Address: e.Repository}, ok
}

// Shown is the address as logs, listings and records show it: without what it may carry
// to sign in, which is a name and password or a token before the host, or a token after
// "?" or "#". The name alone stays for ssh, which it is part of.
func (s Source) Shown() string {
	if s.Kind != FromGit || !HasScheme(s.Address) {
		return s.Address
	}
	scheme, rest, _ := strings.Cut(s.Address, "://")
	host, path := rest, ""
	if i := strings.Index(rest, "/"); i >= 0 {
		host, path = rest[:i], rest[i:]
	}
	if at := strings.LastIndex(host, "@"); at >= 0 {
		user, _, _ := strings.Cut(host[:at], ":")
		if host = host[at+1:]; strings.Contains(strings.ToLower(scheme), "ssh") && user != "" {
			host = user + "@" + host
		}
	}
	shown, _, _ := strings.Cut(host+path, "?")
	shown, _, _ = strings.Cut(shown, "#")
	return scheme + "://" + shown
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
		return &UpdatingError{Journal: j}
	}
	return nil
}

// Data says whether data of an extension of this name is kept, also where a change that
// was cut off set it aside. A folder
// that cannot be read counts as kept, so it is never removed.
func Data(lay layout.Layout, name string) bool {
	return slices.ContainsFunc(dataIn(lay, name), holdsData)
}

// DataAt is where its data is, in words.
func DataAt(lay layout.Layout, name string, shown func(path string) string) string {
	at := []string{}
	for _, p := range dataIn(lay, name) {
		if holdsData(p) {
			at = append(at, shown(p))
		}
	}
	return strings.Join(at, " and ")
}

// dataIn are where data of the extension can be, there or not.
func dataIn(lay layout.Layout, name string) []string {
	f := foldersOf(lay, name)
	return append([]string{f.data, f.swap, dataCopy(lay, name)}, besides(lay, name, asidePrefix)...)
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

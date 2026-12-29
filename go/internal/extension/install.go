package extension

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"nestbox/internal/clock"
	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/manifest"
	"nestbox/internal/textfmt"
)

// Steps add, update and prepare again an installed extension. Each holds the
// extension's own lock throughout, so that two of them never prepare it at
// once, and the extensions' lock only while it places code or writes the
// record: a preparation may take minutes, and other extensions are not kept
// waiting meanwhile.
type Steps struct {
	Lay     layout.Layout
	Rows    Rows
	Clock   clock.Clock
	Host    manifest.Host
	Environ []string // the user's environment, for a setup
	// Out gets a setup's output and the lines that say what is prepared,
	// where they wait: standard error, so that an answer in JSON stays alone.
	Out io.Writer
	// BeforeData, when set, runs before an update copies or swaps the
	// extension's data: it stops its background service. An error leaves
	// the version in use.
	BeforeData func(name string) error
}

// Rows is where the rows of the installed extensions are: with the warden, which alone
// writes them.
type Rows interface {
	// Row is the row of the extension name; the error is ErrNotInstalled for none.
	Row(name string) (Row, error)
	// Write writes the record of the extension name, made from its row of the revision
	// from, 0 for one that is added; nil takes the row away. The error is ErrChanged
	// where the row is another by now.
	Write(name string, from int64, r *Record) error
}

// prepare prepares the extension name in dir with m, as Prepare does; an
// interrupt or a hang-up ends it and tries no other entry.
func (s Steps) prepare(name string, m *manifest.Manifest, dir string) (string, error) {
	if len(m.Environment) == 0 {
		return "", nil
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	fmt.Fprintf(s.Out, "Preparing %s in %s:\n", name, textfmt.HomePath(dir, s.Lay.Home))
	env, err := Prepare(ctx, s.Lay, m, dir, s.Host, s.Environ, s.Out)
	if err != nil {
		return "", &NotPrepared{err}
	}
	fmt.Fprintf(s.Out, "Prepared with %s.\n", env)
	return env, nil
}

// NotPrepared is the error of a step whose preparation failed.
type NotPrepared struct{ Err error }

func (e *NotPrepared) Error() string {
	if errors.Is(e.Err, ErrCancelled) {
		return "the preparation was interrupted"
	}
	return e.Err.Error()
}
func (e *NotPrepared) Unwrap() error { return e.Err }

// ErrChanged says the extension was changed by another command meanwhile.
var ErrChanged = errors.New("it was changed by another command meanwhile; try again")

// locked runs do under the extensions' lock.
func (s Steps) locked(do func() error) error {
	release, err := Lock(s.Lay, s.Clock)
	if err != nil {
		return err
	}
	defer release()
	return do()
}

// undo takes back that the code f was placed for the extension name, after the
// step failed with err and before its record names it, and adds to err where that
// failed. The code is no part of the data that a switch of versions puts back.
func (s Steps) undo(name string, f *Fetched, err error) error {
	if f == nil {
		return err
	}
	if _, serr := os.Lstat(before(s.Lay, name, f.Version)); errors.Is(serr, os.ErrNotExist) {
		if uerr := unplace(s.Lay, name, f.Version); uerr != nil && !errors.Is(uerr, os.ErrNotExist) {
			return fmt.Errorf("%w; what was placed in %s could not be removed: %v", err, s.Lay.ExtensionVersion(name, f.Version), uerr)
		}
		return err
	}
	if uerr := s.settle(name); uerr != nil {
		return fmt.Errorf("%w; %v", err, uerr)
	}
	return err
}

// settle is the package's, with the version that the row names; without a row nothing is
// in use, and one that cannot be read says nothing.
func (s Steps) settle(name string) error {
	r, err := s.Rows.Row(name)
	switch {
	case errors.Is(err, ErrNotInstalled):
		err = nil
	case err == nil && r.Unread != "":
		err = errors.New(r.Unread)
	}
	return settle(s.Lay, name, r.Version, err)
}

// Settle puts back what a step on the extension name that was cut off had
// replaced, unless another is at work on it.
func (s Steps) Settle(name string) error {
	release, err := fsx.TryLock(s.Lay.ExtensionLock(name))
	if errors.Is(err, fsx.ErrLocked) {
		return nil
	}
	if err != nil {
		return err
	}
	defer release()
	return s.settle(name)
}

// SetSending writes what was chosen for the messages of the installed extension name,
// nil for none.
func (s Steps) SetSending(name string, to *Sending) error {
	return s.locked(func() error {
		r, err := s.Rows.Row(name)
		if err != nil {
			return err
		}
		r.Record.Messages = to
		return s.Rows.Write(name, r.Revision, &r.Record)
	})
}

// own takes the extension's own lock, and settles what a step before left that
// was cut off.
func (s Steps) own(name string) (func(), error) {
	release, err := LockExtension(context.Background(), s.Lay, s.Clock, name, func() {
		fmt.Fprintf(s.Out, "Waiting for another command that prepares %s...\n", name)
	})
	if err != nil {
		return nil, err
	}
	r, err := s.Rows.Row(name)
	if err == nil && r.Unsettled != "" {
		if why := unsettledText(s.Lay, name); why != "" { // the warden does it, once it may
			err = errors.New(why)
		}
	} else if errors.Is(err, ErrNotInstalled) {
		err = nil
	}
	if err == nil {
		err = s.settle(name)
	}
	if err != nil {
		release()
		return nil, err
	}
	return release, nil
}

// Install adds the extension name with the record rec and the manifest m:
// it places what was fetched (f nil: it runs in the folder rec names),
// prepares it and writes its record. free says why the name cannot be
// used, and is asked again once the lock is held. A failed preparation
// removes what was placed, never a folder of the user's.
func (s Steps) Install(name string, rec Record, m *manifest.Manifest, f *Fetched, free func() error) error {
	unlock, err := s.own(name)
	if err != nil {
		return err
	}
	defer unlock()
	at := rec.Source.Address
	if err := s.locked(func() error {
		if err := free(); err != nil || f == nil {
			return err
		}
		rec.Version, at = f.Version, s.Lay.ExtensionVersion(name, f.Version)
		return f.Place(s.Lay, name)
	}); err != nil {
		return err
	}
	if rec.Environment, err = s.prepare(name, m, at); err != nil {
		if rerr := s.locked(func() error { return Remove(s.Lay, name) }); rerr != nil {
			return s.undo(name, f, err)
		}
		return err
	}
	err = s.locked(func() error {
		settings, err := SaveSecrets(s.Lay, name, m, rec.Settings)
		if err == nil {
			rec.Settings = settings
			err = s.Rows.Write(name, 0, &rec)
		}
		if err != nil {
			return errors.Join(err, Remove(s.Lay, name))
		}
		return nil
	})
	if err != nil {
		return s.undo(name, f, err)
	}
	_ = s.settle(name) // only space is lost if something stays
	return nil
}

// Update makes version, fetched as f, the extension's current one, with
// the record rec and the manifest m; f nil takes it back to its previous
// version, which keeps the environment it was prepared with. A new version
// is prepared in its own folder, so the one in use runs on meanwhile and
// stays when the preparation fails. from is the revision that rec was made from, which no
// other command may have changed.
func (s Steps) Update(name string, rec Record, m *manifest.Manifest, from int64, f *Fetched) error {
	unlock, err := s.own(name)
	if err != nil {
		return err
	}
	defer unlock()
	unchanged := func() error {
		r, err := s.Rows.Row(name)
		if err == nil && r.Revision != from || errors.Is(err, ErrNotInstalled) {
			return ErrChanged
		}
		return err
	}
	env := rec.PreviousEnvironment
	if f != nil {
		if err := s.locked(func() error {
			if err := unchanged(); err != nil {
				return err
			}
			return f.Place(s.Lay, name)
		}); err != nil {
			return err
		}
		at := s.Lay.ExtensionVersion(name, f.Version)
		if env, err = s.prepare(name, m, at); err != nil {
			return s.undo(name, f, err)
		}
	}
	if s.BeforeData != nil {
		if err := s.BeforeData(name); err != nil {
			return s.undo(name, f, err)
		}
	}
	err = s.locked(func() error {
		if err := unchanged(); err != nil {
			return err
		}
		// The new secrets are written only once the version is in place.
		settings, err := SaveSecrets(s.Lay, name, m, rec.Settings)
		if err != nil {
			return err
		}
		rec.Settings = settings
		write := func(r Record) error { return s.Rows.Write(name, from, &r) }
		if f == nil {
			_, err = Back(s.Lay, name, rec, write)
		} else {
			_, err = Advance(s.Lay, name, rec, f.Version, env, write)
		}
		return err
	})
	if err != nil {
		return s.undo(name, f, err) // the record is written last
	}
	_ = s.settle(name) // only space is lost if something stays
	return nil
}

// PrepareAgain prepares the installed extension x again where it is and
// gives the entry of its environment that was prepared.
func (s Steps) PrepareAgain(x *Installed) (string, error) {
	unlock, err := s.own(x.Name)
	if err != nil {
		return "", err
	}
	defer unlock()
	env, err := s.prepare(x.Name, x.Manifest, x.Dir)
	if err != nil {
		return "", err
	}
	return env, s.locked(func() error {
		r, err := s.Rows.Row(x.Name)
		if err != nil {
			return err
		}
		if r.Version != x.Record.Version {
			return ErrChanged
		}
		r.Record.Environment = env
		return s.Rows.Write(x.Name, r.Revision, &r.Record)
	})
}

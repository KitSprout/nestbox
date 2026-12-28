package sysservice

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"

	"nestbox/internal/fsx"
	"nestbox/internal/layout"
)

// Starter starts nestbox with the host in the place of nestbox's own start-at-boot
// files, and has its process from then on. Claude Code may come to offer that; until
// it does there is none in the program, and the files are nestbox's own.
type Starter interface {
	// Name is who it is, as the user reads it.
	Name() string
	Running(ctx context.Context) (bool, error)
	// Start has nestbox started now, if it does not run.
	Start(ctx context.Context) error
	Stop(ctx context.Context) error
	// Restart replaces the running one and does not wait for it: the caller can be a
	// process of it.
	Restart(ctx context.Context) error
}

// starterOf says who starts nestbox with the host, nil for nestbox's own files. It is
// the one place that does: New asks it, and whatever writes, checks, puts back or
// removes a start-at-boot file, or starts and stops the system service, goes through a
// Manager.
func starterOf(cfg Config) Starter {
	if cfg.Env != layout.MacOS && cfg.Env != layout.Linux {
		return nil // there the platform's package starts nestbox, by a file it reads
	}
	return cfg.Starter
}

// StartsAtBoot is what starts nestbox with the host, as the user reads it; own says
// that it is nestbox's own system service, by its start-at-boot files.
func (m *Manager) StartsAtBoot() (by string, own bool) {
	if t, ok := m.b.(*taken); ok {
		return t.by.Name(), false
	}
	return "the system service", true
}

// OwnFiles are nestbox's own start-at-boot files, whoever starts it.
func (m *Manager) OwnFiles(spec Spec) []File {
	if t, ok := m.b.(*taken); ok {
		return t.yielding.files(spec)
	}
	return m.b.files(spec)
}

// Withdraw removes nestbox's own start-at-boot files where another starts nestbox with
// the host, and leaves alone what runs. Only a file goes that is as recorded or as this
// version writes it; left are the others that are there: one that was changed, and one
// that needs administrator rights. Where the system service of this install's name is
// another install's nothing is done.
func (m *Manager) Withdraw(ctx context.Context, spec Spec, rec Recorded) (removed, left []string, err error) {
	t, ok := m.b.(*taken)
	if !ok {
		return nil, nil, nil
	}
	// It also finds where the own file is.
	if other, err := m.OtherInstall(ctx); err != nil || other != nil {
		return nil, nil, err
	}
	for _, f := range t.yielding.files(spec) {
		data, exists, readErr := fsx.ReadIfExists(f.Path)
		switch {
		case readErr != nil:
			err = errors.Join(err, readErr)
		case !exists:
		case !f.Restorable, !bytes.Equal(data, f.Content) && Hash(data) != rec[f.Path]:
			left = append(left, f.Path)
		default:
			// The registration first: without its file it cannot be ended.
			if e := t.unregister(ctx); e != nil {
				err = errors.Join(err, e)
				continue
			}
			if e := os.Remove(f.Path); e != nil && !errors.Is(e, fs.ErrNotExist) {
				err = errors.Join(err, e)
				continue
			}
			removed = append(removed, f.Path)
		}
	}
	return removed, left, err
}

// yielding is a platform's backend that can let go of the start at boot.
type yielding interface {
	backend
	// holds reports whether the running nestbox is this system service's, also when its
	// file is gone.
	holds(ctx context.Context) (bool, error)
	// unregister has the system service start with the host no longer, and does not
	// stop it.
	unregister(ctx context.Context) error
}

// taken is the platform's backend where another starts nestbox with the host: it has no
// files to write or to check. The process is nestbox's own system service's until that
// ends, and the other's from then on. What is left of nestbox's own is removed with the
// installation.
type taken struct {
	yielding
	by Starter
}

func (t *taken) files(Spec) []File                  { return nil }
func (t *taken) reload(context.Context, bool) error { return nil }
func (t *taken) bootTodo() string                   { return "" }

func (t *taken) install(ctx context.Context, _ Spec) error { return t.start(ctx) }

func (t *taken) running(ctx context.Context) (bool, error) {
	if own, err := t.holds(ctx); own || err != nil {
		return own, err
	}
	return t.by.Running(ctx)
}

func (t *taken) start(ctx context.Context) error {
	if own, err := t.holds(ctx); own || err != nil {
		return err
	}
	return t.by.Start(ctx)
}

func (t *taken) stop(ctx context.Context) error { return t.either(ctx, t.yielding.stop, t.by.Stop) }
func (t *taken) restart(ctx context.Context) error {
	return t.either(ctx, t.yielding.restart, t.by.Restart)
}
func (t *taken) restartApart(ctx context.Context) error {
	return t.either(ctx, t.yielding.restartApart, t.by.Restart)
}

// either does the one where nestbox's own system service has the process, else the
// other.
func (t *taken) either(ctx context.Context, own, others func(context.Context) error) error {
	is, err := t.holds(ctx)
	if err != nil {
		return err
	}
	if is {
		return own(ctx)
	}
	return others(ctx)
}

func (t *taken) remove(ctx context.Context) error {
	return errors.Join(t.stop(ctx), t.yielding.remove(ctx))
}

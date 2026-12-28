package sysservice

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"

	"nestbox/internal/fsx"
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
func starterOf(cfg Config) Starter { return cfg.Starter }

// StartsAtBoot is what starts nestbox with the host, as the user reads it; own says
// that it is nestbox's own system service, by its start-at-boot files.
func (m *Manager) StartsAtBoot() (by string, own bool) {
	if t, ok := m.b.(*taken); ok {
		return t.by.Name(), false
	}
	return "the system service", true
}

// Withdraw removes nestbox's own start-at-boot files where another starts nestbox with
// the host, and leaves alone what runs. Only a file goes that is as recorded or as this
// version writes it; left are the others that are there: one that was changed, and one
// that needs administrator rights.
func (m *Manager) Withdraw(spec Spec, rec Recorded) (removed, left []string, err error) {
	t, ok := m.b.(*taken)
	if !ok {
		return nil, nil, nil
	}
	for _, f := range t.backend.files(spec) {
		data, exists, readErr := fsx.ReadIfExists(f.Path)
		switch {
		case readErr != nil:
			err = errors.Join(err, readErr)
		case !exists:
		case !f.Restorable, !bytes.Equal(data, f.Content) && Hash(data) != rec[f.Path]:
			left = append(left, f.Path)
		default:
			if rmErr := os.Remove(f.Path); rmErr != nil && !errors.Is(rmErr, fs.ErrNotExist) {
				err = errors.Join(err, rmErr)
				continue
			}
			removed = append(removed, f.Path)
		}
	}
	return removed, left, err
}

// taken is the platform's backend where another starts nestbox with the host: it has no
// files to write or to check, and the process is the other's. What is left of nestbox's
// own is still removed with the installation.
type taken struct {
	backend
	by Starter
}

func (t *taken) files(Spec) []File { return nil }

func (t *taken) install(ctx context.Context, _ Spec) error  { return t.by.Start(ctx) }
func (t *taken) running(ctx context.Context) (bool, error)  { return t.by.Running(ctx) }
func (t *taken) start(ctx context.Context) error            { return t.by.Start(ctx) }
func (t *taken) stop(ctx context.Context) error             { return t.by.Stop(ctx) }
func (t *taken) restart(ctx context.Context) error          { return t.by.Restart(ctx) }
func (t *taken) restartApart(ctx context.Context) error     { return t.by.Restart(ctx) }
func (t *taken) reload(context.Context, bool) error         { return nil }
func (t *taken) definition() (name, file string)            { return "", "" }
func (t *taken) loadedFrom(context.Context) (string, error) { return "", nil }
func (t *taken) bootTodo() string                           { return "" }

func (t *taken) remove(ctx context.Context) error {
	return errors.Join(t.by.Stop(ctx), t.backend.remove(ctx))
}

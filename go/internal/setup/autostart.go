package setup

import (
	"context"
	"errors"
	"fmt"
	"os"

	"nestbox/internal/store"
	"nestbox/internal/sysservice"
)

// bootServiceOn reports whether the macOS boot system service is on: recorded by
// nestbox autostart on, or accepted at the question an earlier install asked;
// where the records cannot be read, by its definition file.
func (st *state) bootServiceOn(ctx context.Context) (bool, error) {
	if st.recordsGone {
		for _, f := range st.cfg.Platform.Files(st.systemServiceSpec()) {
			if !f.Restorable && fileExists(f.Path) {
				return true, nil
			}
		}
		return false, nil
	}
	if _, ok, err := st.rec.get(ctx, rowAutostart); err != nil || ok {
		return ok, err
	}
	ans, _, err := st.rec.get(ctx, legacyBootAnswer)
	return ans == legacyAccepted, err
}

// Autostart is nestbox autostart on or off: it installs or removes the macOS
// boot system service, which asks for the administrator password, and records it.
// Where start at boot comes with the system service it says so, or which command
// is missing for it, and changes nothing. It runs only in a real terminal, on a host install has set up.
func Autostart(ctx context.Context, cfg Config, on bool) error {
	if cfg.Out == nil {
		cfg.Out = devNull{}
	}
	if cfg.Err == nil {
		cfg.Err = devNull{}
	}
	if !cfg.Platform.HasBootService() {
		if todo := cfg.Platform.BootTodo(); todo != "" && on {
			return fmt.Errorf("start at boot needs an administrator on this host: run '%s'", todo)
		}
		fmt.Fprintln(cfg.Out, "Start at boot comes with the system service on this host; nothing to change.")
		return nil
	}
	if !cfg.Terminal {
		word := "off"
		if on {
			word = "on"
		}
		return noTerminal("nestbox autostart " + word + " runs in a terminal: it asks for the administrator password")
	}
	lay := cfg.Layout
	if _, err := os.Stat(lay.Data); err != nil {
		return fmt.Errorf("nestbox is not installed on this host: run nestbox install first")
	}
	if err := notAnotherInstalls(ctx, cfg, toActOnThis); err != nil {
		return err
	}
	db, err := store.Open(lay, store.Options{Reader: cfg.Reader, Version: cfg.Version, Clock: cfg.Clock, Log: cfg.Log})
	if older := (*store.OlderError)(nil); errors.As(err, &older) {
		return older // its text says what to do
	}
	if err != nil {
		return fmt.Errorf("opening the records failed: %w", err)
	}
	defer db.Close()
	if rec := db.Recovery(); rec.Kind != store.NotRecovered {
		fmt.Fprintln(cfg.Err, recoveryWarning(rec))
	}
	if err := db.Migrate(Module()); err != nil {
		return fmt.Errorf("preparing the records failed: %w", err)
	}
	st := &state{cfg: cfg, rec: records{db: db, clk: cfg.Clock}, out: cfg.Out, warn: cfg.Err}
	spec, err := st.installSpec(ctx)
	if err != nil {
		return err
	}
	if !on {
		if err := cfg.Platform.RemoveBootService(ctx); err != nil {
			return fmt.Errorf("removing the boot system service failed: %w", err)
		}
		names := []string{rowAutostart, legacyBootAnswer}
		for _, f := range cfg.Platform.Files(spec) {
			if !f.Restorable {
				names = append(names, sysservice.BootFileRow(f.Path))
			}
		}
		if err := st.rec.deleteRows(ctx, names...); err != nil {
			return err
		}
		fmt.Fprintln(cfg.Out, "Start at boot is off.")
		return nil
	}
	if err := cfg.Platform.InstallBootService(ctx, spec); err != nil {
		return fmt.Errorf("installing the boot system service failed: %w", err)
	}
	for _, f := range cfg.Platform.Files(spec) {
		if !f.Restorable && fileExists(f.Path) {
			if err := st.rec.put(ctx, sysservice.BootFileRow(f.Path), sysservice.Hash(f.Content)); err != nil {
				return err
			}
		}
	}
	if err := st.rec.put(ctx, rowAutostart, "on"); err != nil {
		return err
	}
	fmt.Fprintln(cfg.Out, "Start at boot is on.")
	return nil
}

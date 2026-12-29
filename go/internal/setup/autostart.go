package setup

import (
	"context"
	"errors"
	"fmt"
	"os"

	"nestbox/internal/setup/config"
	"nestbox/internal/setup/hostswitch"
	"nestbox/internal/setup/records"
	"nestbox/internal/store"
	"nestbox/internal/sysservice"
)

// bootServiceOn reports whether the macOS boot system service is on: recorded by
// nestbox autostart on, or accepted at the question an earlier install asked;
// where the records cannot be read, by its definition file.
func (st *state) bootServiceOn(ctx context.Context) (bool, error) {
	if st.recordsGone {
		for _, f := range st.Cfg.Platform.OwnFiles(st.SystemServiceSpec()) {
			if !f.Restorable && hostswitch.FileExists(f.Path) {
				return true, nil
			}
		}
		return false, nil
	}
	if _, ok, err := st.rec.Get(ctx, rowAutostart); err != nil || ok {
		return ok, err
	}
	ans, _, err := st.rec.Get(ctx, legacyBootAnswer)
	return ans == legacyAccepted, err
}

// Autostart is nestbox autostart on or off: it installs or removes the macOS
// boot system service, which asks for the administrator password, and records it.
// Where start at boot comes with the system service it says so, or which command
// is missing for it, and changes nothing. It runs only in a real terminal, on a host install has set up.
func Autostart(ctx context.Context, cfg config.Config, on bool) error {
	cfg.Defaults()
	by, own := cfg.Platform.StartsAtBoot()
	if !own && on || !cfg.Platform.HasBootService() {
		if todo := cfg.Platform.BootTodo(); todo != "" && on {
			return fmt.Errorf("start at boot needs an administrator on this host: run '%s'", todo)
		}
		fmt.Fprintf(cfg.Out, "Start at boot comes with %s on this host; nothing to change.\n", by)
		return nil
	}
	if !cfg.Terminal {
		word := map[bool]string{true: "on", false: "off"}[on]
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
	if err := db.Migrate(records.Module()); err != nil {
		return fmt.Errorf("preparing the records failed: %w", err)
	}
	st := &state{Change: hostswitch.Change{Cfg: cfg, Out: cfg.Out, Warn: cfg.Err}, rec: records.Table{DB: db, Clk: cfg.Clock}}
	spec, err := st.installSpec(ctx)
	if err != nil {
		return err
	}
	if !on {
		if err := cfg.Platform.RemoveBootService(ctx); err != nil {
			return fmt.Errorf("removing the boot system service failed: %w", err)
		}
		names := []string{rowAutostart, legacyBootAnswer}
		for _, f := range cfg.Platform.OwnFiles(spec) {
			if !f.Restorable {
				names = append(names, sysservice.BootFileRow(f.Path))
			}
		}
		if err := st.rec.Delete(ctx, names...); err != nil {
			return err
		}
		fmt.Fprintln(cfg.Out, map[bool]string{true: "Start at boot is off.", false: "nestbox's own start at boot is off; " + by + " starts nestbox with this host."}[own])
		return nil
	}
	if err := cfg.Platform.InstallBootService(ctx, spec); err != nil {
		return fmt.Errorf("installing the boot system service failed: %w", err)
	}
	for _, f := range cfg.Platform.Files(spec) {
		if !f.Restorable && hostswitch.FileExists(f.Path) {
			if err := st.rec.Put(ctx, sysservice.BootFileRow(f.Path), sysservice.Hash(f.Content)); err != nil {
				return err
			}
		}
	}
	if err := st.rec.Put(ctx, rowAutostart, "on"); err != nil {
		return err
	}
	fmt.Fprintln(cfg.Out, "Start at boot is on.")
	return nil
}

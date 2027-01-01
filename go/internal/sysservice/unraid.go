package sysservice

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/pattern"
)

// unraid manages the keeper on Unraid, which has no system service manager. The
// plugin carries a control script (nestboxctl) that starts the keeper when
// the array is started, stops the keeper and its services before the array
// stops, and checks once a minute that the keeper runs. Install writes what
// that script reads, on the boot device so it survives a reboot:
//
//	/boot/config/plugins/<plugin>/service.env  the keeper's executable and environment
//	/boot/config/plugins/<plugin>/enabled      present while the service is enabled
//
// and asks the script to start or stop the keeper.
type unraid struct{ cfg Config }

var pluginName = pattern.Late(`^[a-z0-9][a-z0-9.-]{0,63}$`)

// PluginName is the Unraid plugin's name from the environment, or
// DefaultPlugin when it names none or an invalid one.
func PluginName(getenv func(string) string) string {
	if p := getenv(layout.UnraidPluginEnv); pluginName().MatchString(p) {
		return p
	}
	return DefaultPlugin
}

func (u *unraid) configDir() string {
	return filepath.Join(u.cfg.Root, "boot", "config", "plugins", u.cfg.Plugin)
}
func (u *unraid) envPath() string     { return filepath.Join(u.configDir(), "service.env") }
func (u *unraid) enabledPath() string { return filepath.Join(u.configDir(), "enabled") }

// ctl is the plugin's control script, installed by the plugin.
func (u *unraid) ctl() string {
	return filepath.Join(u.cfg.Root, "usr", "local", "emhttp", "plugins", u.cfg.Plugin, "scripts", "nestboxctl")
}

// envFile is the service.env the control script reads: the executable,
// the data location and the environment, one KEY='value' line each, sorted.
func (u *unraid) envFile(spec Spec) string {
	all := map[string]string{"NESTBOX_EXE": spec.Exe, "NESTBOX_DATA": u.cfg.Layout.Data}
	for k, v := range spec.Env {
		all[k] = v
	}
	keys := make([]string, 0, len(all))
	for k := range all {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString("# Written by nestbox install; read by the plugin's nestboxctl. Do not edit.\n")
	for _, k := range keys {
		fmt.Fprintf(&b, "%s=%s\n", k, shQuote(all[k]))
	}
	return b.String()
}

func (u *unraid) files(spec Spec) []File {
	return []File{{Path: u.envPath(), Content: []byte(u.envFile(spec)), Restorable: true, Mode: 0o600}}
}

func (u *unraid) hasCtl() bool {
	_, err := os.Stat(u.ctl())
	return err == nil
}

func (u *unraid) needCtl() error {
	if !u.hasCtl() {
		return fmt.Errorf("the control script nestboxctl of the Unraid plugin %s is not at %s: install the plugin first", u.cfg.Plugin, u.ctl())
	}
	return nil
}

func (u *unraid) install(ctx context.Context, spec Spec) error {
	if err := checkEnv(spec.Env); err != nil {
		return err
	}
	if err := u.needCtl(); err != nil {
		return err
	}
	if err := fsx.EnsureDir(u.cfg.Layout.Logs()); err != nil {
		return err
	}
	if err := os.MkdirAll(u.configDir(), 0o755); err != nil {
		return err
	}
	if err := fsx.WriteFile(u.envPath(), []byte(u.envFile(spec)), 0o600); err != nil {
		return err
	}
	return u.start(ctx)
}

// start enables the service, which the control script's minute check goes by,
// and starts the keeper.
func (u *unraid) start(ctx context.Context) error {
	if err := u.needCtl(); err != nil {
		return err
	}
	if err := fsx.WriteFile(u.enabledPath(), []byte("enabled\n"), 0o644); err != nil {
		return err
	}
	if out, err := u.cfg.Run(ctx, u.ctl(), "start"); err != nil {
		return failed(u.ctl()+" start", out, err)
	}
	return nil
}

// running reports whether the service is enabled and the keeper runs
// (nestboxctl status exits 0 when it runs and 3 when it does not).
func (u *unraid) running(ctx context.Context) (bool, error) {
	if !u.hasCtl() {
		return false, nil // without the plugin nothing starts the keeper
	}
	for _, p := range []string{u.enabledPath(), u.envPath()} {
		if _, err := os.Stat(p); err != nil {
			if os.IsNotExist(err) {
				return false, nil
			}
			return false, err
		}
	}
	if _, err := u.cfg.Run(ctx, u.ctl(), "status"); err != nil {
		if exitedNonZero(err) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// enabled looks for what the control script's minute check goes by.
func (u *unraid) enabled(context.Context) (bool, error) {
	_, err := os.Stat(u.enabledPath())
	if os.IsNotExist(err) || err == nil && !u.hasCtl() {
		return false, nil
	}
	return err == nil, err
}

func (u *unraid) restart(ctx context.Context) error {
	for _, verb := range []string{"stop", "start"} {
		if out, err := u.cfg.Run(ctx, u.ctl(), verb); err != nil {
			return failed(u.ctl()+" "+verb, out, err)
		}
	}
	return nil
}

// restartApart starts the stop and the start in one shell of its own
// session, not waited for, so the start still runs after the stop ended the
// caller.
func (u *unraid) restartApart(ctx context.Context) error {
	ctl := shQuote(u.ctl())
	if out, err := u.cfg.Apart(ctx, "sh", "-c", ctl+" stop && "+ctl+" start"); err != nil {
		return failed(u.ctl()+" stop and start", out, err)
	}
	return nil
}

// reload has nothing to do: the control script reads the file when it starts
// the keeper.
func (u *unraid) reload(context.Context, bool) error { return nil }

func (u *unraid) remove(ctx context.Context) error {
	if err := u.stop(ctx); err != nil {
		return err
	}
	if err := os.Remove(u.envPath()); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// stop disables the service first, so that the minute check does not start
// the keeper again, then stops the keeper and its services.
func (u *unraid) stop(ctx context.Context) error {
	if err := os.Remove(u.enabledPath()); err != nil && !os.IsNotExist(err) {
		return err
	}
	if u.hasCtl() {
		if out, err := u.cfg.Run(ctx, u.ctl(), "stop"); err != nil {
			return failed(u.ctl()+" stop", out, err)
		}
	}
	return nil
}

func (u *unraid) bootService() bootService { return nil }

func (u *unraid) definition() (string, string) { return u.cfg.Plugin, u.envPath() }

// loadedFrom: the plugin's own name keeps installs apart.
func (u *unraid) loadedFrom(context.Context) (string, error) { return "", nil }

func (u *unraid) bootTodo() string { return "" }

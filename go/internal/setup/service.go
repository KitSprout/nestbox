package setup

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"

	"nestbox/internal/layout"
	"nestbox/internal/releases"
	"nestbox/internal/sysservice"
	"nestbox/internal/textfmt"
)

// rowAutostart records that the macOS boot system service is installed (nestbox
// autostart on). legacyBootAnswer is the row an earlier install kept for its
// question about the boot system service; "accepted" there means the system service was
// installed.
const (
	rowAutostart     = "autostart"
	legacyBootAnswer = rowAnswer + "boot_service"
	legacyAccepted   = "accepted"
)

// serviceSpec is what the system service definitions are made from: the link the
// system service starts, PATH and the names of the add-on or plugin installation from the installing environment, and the config
// folder and the data location when install was given them, so every nestbox
// process and service uses the same ones.
func (st *state) systemServiceSpec() sysservice.Spec {
	env := map[string]string{}
	for _, kv := range st.cfg.Environ {
		k, v, ok := strings.Cut(kv, "=")
		if ok && v != "" && (k == "PATH" || k == layout.SystemServiceEnvVar || k == layout.UnraidPluginEnv) {
			env[k] = v
		}
	}
	if st.cfg.Layout.ConfigDirFromEnv {
		env["CLAUDE_CONFIG_DIR"] = st.cfg.Layout.ConfigDir
	}
	if v := st.cfg.Layout.DataVar; v != "" {
		env[v] = filepath.Dir(st.cfg.Layout.Data)
	}
	return sysservice.Spec{Exe: st.cfg.Layout.Bin(), Env: env, User: st.cfg.User}
}

// installSpec is the Spec this run writes the definitions from. A rerun keeps
// the recorded one when only PATH differs (an SSH session or sudo -u has
// another PATH, and that is no reason to rewrite the definition); a changed
// config folder, data location, executable or account makes a new one.
func (st *state) installSpec(ctx context.Context) (sysservice.Spec, error) {
	if st.spec != nil {
		return *st.spec, nil
	}
	spec := st.systemServiceSpec()
	text, ok, err := st.rec.get(ctx, sysservice.SpecRow)
	if err != nil {
		return sysservice.Spec{}, err
	}
	if ok {
		if old, err := sysservice.DecodeSpec(text); err == nil && sameApartFromPath(old, spec) {
			spec = old
		}
	}
	st.spec = &spec
	return spec, nil
}

// sameApartFromPath reports whether two Specs differ in nothing but PATH.
func sameApartFromPath(a, b sysservice.Spec) bool {
	strip := func(env map[string]string) map[string]string {
		out := map[string]string{}
		for k, v := range env {
			if k != "PATH" {
				out[k] = v
			}
		}
		return out
	}
	return a.Exe == b.Exe && a.User == b.User && maps.Equal(strip(a.Env), strip(b.Env))
}

// serviceInPlace reports whether the definition files that nestbox puts back
// itself are there as this install would write them and the system service is
// loaded. Anything else
// runs the step again; it also notes whether the system service ran before, for the
// restart after a changed executable.
func systemServiceInPlace(ctx context.Context, st *state) (bool, error) {
	running, err := st.cfg.Platform.Running(ctx)
	st.wasRunning = err == nil && running
	if !st.wasRunning {
		return false, nil
	}
	// An install that recorded no Spec runs the step again to record it.
	if _, recorded, err := st.rec.get(ctx, sysservice.SpecRow); err != nil || !recorded {
		return false, err
	}
	spec, err := st.installSpec(ctx)
	if err != nil {
		return false, err
	}
	for _, f := range st.cfg.Platform.Files(spec) {
		have, err := os.ReadFile(f.Path)
		if f.Restorable {
			if err != nil || !bytes.Equal(have, f.Content) {
				return false, nil
			}
			continue
		}
	}
	return true, nil
}

// runService writes the system service definition and loads it, and records the hash of each start-at-boot file it wrote, for
// the warden's check.
func runSystemService(ctx context.Context, st *state) error {
	p := st.cfg.Platform
	spec, err := st.installSpec(ctx)
	if err != nil {
		return err
	}
	running, err := p.Running(ctx)
	st.wasRunning = err == nil && running
	if err := p.Install(ctx, spec); err != nil {
		return err
	}
	if todo := p.BootTodo(); todo != "" {
		fmt.Fprintf(st.warn, "nestbox ends when you log out of this host and does not start with it. To change that: %s\n", todo)
	}
	text, err := sysservice.EncodeSpec(spec)
	if err != nil {
		return err
	}
	if err := st.rec.put(ctx, sysservice.SpecRow, text); err != nil {
		return err
	}
	for _, f := range p.Files(spec) {
		if !f.Restorable && !fileExists(f.Path) {
			continue // the boot system service is not on
		}
		if err := st.rec.put(ctx, sysservice.BootFileRow(f.Path), sysservice.Hash(f.Content)); err != nil {
			return err
		}
	}
	return nil
}

// restartIfChanged restarts the system service when it ran before this install and
// the executable bin/nestbox names changed, so the new keeper and warden take
// over, or when an install before this one changed it and stopped before its
// restart; a system service that was not running started with the new executable.
func restartIfChanged(ctx context.Context, st *state) error {
	if !st.wasRunning || !st.binChanged && !st.runsOlder(ctx) {
		return nil
	}
	if st.cfg.insideService() {
		// The restart ends this process tree, install with it: it comes last.
		st.restartLast = true
		fmt.Fprintln(st.out, "The system service restarts to run the new program once install has finished; "+
			"this session's command ends with it")
		return nil
	}
	fmt.Fprintln(st.out, "Restarting the system service to run the new program")
	if err := st.cfg.Platform.Restart(ctx); err != nil {
		return fmt.Errorf("the new nestbox program is in place but the running system service did not restart: %w", err)
	}
	st.restarted = true
	return nil
}

// runsOlder says whether the running warden is of an earlier version than this
// install. One that cannot be asked counts as not, and install says so at its
// end.
func (st *state) runsOlder(ctx context.Context) bool {
	if st.cfg.Warden == nil {
		return false
	}
	v, err := st.status(ctx)
	if err != nil {
		st.cfg.Log.WarnErr("install.restart", err, "the running nestbox version could not be read; no restart for it")
		st.unread = err
		return false
	}
	runs := v.Host.Version
	return releases.ValidVersion(runs) && releases.ValidVersion(st.cfg.Version) && releases.Compare(runs, st.cfg.Version) < 0
}

// restartApart asks for the restart of an install inside the system service,
// after its end is recorded, and does not wait for it: the restart ends
// install. The new keeper's start is what shows it happened.
func (st *state) restartApart(ctx context.Context) error {
	st.cfg.Log.Info("install.restart", "the system service's restart to run the new program is asked for; install ran inside it")
	if err := st.cfg.Platform.RestartApart(ctx); err != nil {
		st.cfg.Log.Error("install.restart", err, "the system service's restart could not be asked for")
		return fmt.Errorf("the new nestbox program is in place but the system service's restart could not be asked for: %w; "+
			"the new program runs from the system service's next start", err)
	}
	return nil
}

// What to do when the system service of this install's name is another
// install's: install can be put apart, the other commands act on this install
// only with its own variable.
const (
	toInstallApart = "To install apart from it, set " + layout.DataHomeEnv + "."
	toActOnThis    = "To act on this install, set its " + layout.DataHomeEnv + "."
)

// notAnotherInstalls refuses, before anything changes, when the system
// service manager has the system service of this install's name loaded from
// another install's definition file.
func notAnotherInstalls(ctx context.Context, cfg Config, todo string) error {
	other, err := cfg.Platform.OtherInstall(ctx)
	if err != nil {
		return fmt.Errorf("asking the system service manager about the system service failed: %w", err)
	}
	if other == nil {
		return nil
	}
	return fmt.Errorf("%s belongs to another nestbox install (%s); nothing was changed. %s",
		other.Name, textfmt.HomePath(other.Definition, cfg.Layout.Home), todo)
}

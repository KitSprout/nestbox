package setup

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"

	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/setup/entryplace"
	"nestbox/internal/setup/outcome"
	"nestbox/internal/sysservice"
	"nestbox/internal/textfmt"
)

// rowAutostart records that the macOS boot system service is installed (nestbox
// autostart on). legacyBootAnswer is the row an earlier install kept for its
// question about the boot system service; "accepted" there means the system service was
// installed.
const (
	rowAutostart     = "autostart"
	legacyBootAnswer = "answer:boot_service"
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
	text, ok, err := st.rec.Get(ctx, sysservice.SpecRow)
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
	if !st.wasRunning && !st.platformStarts {
		return false, nil
	}
	// An install that recorded no Spec runs the step again to record it.
	if _, recorded, err := st.rec.Get(ctx, sysservice.SpecRow); err != nil || !recorded {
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
	if st.platformStarts {
		for _, f := range p.Files(spec) { // what the supervisor's script starts nestbox by
			if err := fsx.WriteFile(f.Path, f.Content, cmp.Or(f.Mode, 0o644)); err != nil {
				return err
			}
		}
	} else if err := p.Install(ctx, spec); err != nil {
		return err
	}
	if !st.wasRunning && !st.platformStarts {
		// The entry is waited for, on a rerun too: only then nestbox runs again.
		st.restarted, st.ran = true, true
	}
	if todo := p.BootTodo(); todo != "" {
		fmt.Fprintf(st.warn, "nestbox ends when you log out of this host and does not start with it. To change that: %s\n", todo)
	}
	text, err := sysservice.EncodeSpec(spec)
	if err != nil {
		return err
	}
	if err := st.rec.Put(ctx, sysservice.SpecRow, text); err != nil {
		return err
	}
	for _, f := range p.Files(spec) {
		if !f.Restorable && !fileExists(f.Path) {
			continue // the boot system service is not on
		}
		if err := st.rec.Put(ctx, sysservice.BootFileRow(f.Path), sysservice.Hash(f.Content)); err != nil {
			return err
		}
	}
	return nil
}

// afterSystemService follows the switch of versions that the keeper goes on with
// that this step started. Where no version was in place though the system service ran, it
// restarts the system service, so that the new keeper and warden take over; a
// change of the version is a switch (changeVersion).
func afterSystemService(ctx context.Context, st *state) error {
	if id := st.pending; id != "" {
		st.pending, st.byItself = "", false
		return st.follow(ctx, id)
	}
	if !st.wasRunning || !st.binChanged {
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

// restartApart asks for the restart of an install inside the system service,
// after its end is recorded, and does not wait for it: the restart ends
// install. The new keeper's start is what shows it happened.
func (st *state) restartApart(ctx context.Context) error {
	st.cfg.Log.Info("install.restart", "the system service's restart to run the new program is asked for; install ran inside it")
	if err := st.cfg.Platform.RestartApart(ctx); err != nil {
		st.cfg.Log.Error("install.restart", err, "the system service's restart could not be asked for")
		return fmt.Errorf("the system service's restart could not be asked for: %w", err)
	}
	return nil
}

// mayInstall looks at how nestbox is run on this host, before anything is written, and
// ends the install where that cannot go well. Data in a later form is told first:
// another version is needed for it, however nestbox is run.
func (st *state) mayInstall(ctx context.Context) error {
	stop := st.platformUpdates()
	if stop == nil {
		stop = st.unknownRun()
	}
	if stop == nil {
		stop = st.managerAway(ctx)
	}
	if stop == nil {
		return nil
	}
	st.report.From = st.standing().version
	if st.cfg.Forms != nil && st.cfg.Target == "" { // else another program than this one is to read it
		if forms, err := st.cfg.Forms(ctx); err == nil && forms.State == DataTooNew {
			return st.dataTooNew(forms)
		}
	}
	return stop
}

// unknownRun is the stop where a later nestbox runs here in a way of its own, which
// this one would replace without knowing it. Records that cannot be read are for the
// check of the stored data to tell.
func (st *state) unknownRun() error {
	text, recorded, err := entryplace.Row(st.cfg.Layout, st.cfg.Reader, sysservice.SpecRow)
	if err != nil || !recorded {
		return nil
	}
	found, known := sysservice.KnownSpec(text)
	if known {
		return nil
	}
	return &outcome.Stop{Code: codeUnknownRun, Detail: "the record of the system service: " + found,
		Text: fmt.Sprintf("nestbox runs here in a way that %s does not know (%s); nothing was changed. "+
			"Go back to the system service with the nestbox that is installed, or run 'nestbox uninstall', which keeps your data, and install then.",
			st.cfg.Version, found)}
}

// managerAway is the stop where systemd does not answer the user. In a session of a
// service the keeper that runs takes the switch, which needs no systemd.
func (st *state) managerAway(ctx context.Context) error {
	if st.cfg.insideService() {
		return nil
	}
	err := st.cfg.Platform.Reachable(ctx)
	if err == nil || ctx.Err() != nil {
		return nil
	}
	who := ""
	if st.cfg.User != "" {
		who = " as " + st.cfg.User
	}
	reason := strings.TrimRight(err.Error(), ". \n")
	return &outcome.Stop{Code: codeNoManager, Detail: reason,
		Text: fmt.Sprintf("nestbox runs as a service of your account's systemd, which cannot be reached here (%s); nothing was changed. "+
			"A shell after su or sudo has no login session of its own: log in to this host%s and run nestbox install again.", reason, who)}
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

package setup

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"os"

	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/setup/servicespec"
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

// systemServiceSpec is the Spec that this command would write.
func (st *state) systemServiceSpec() sysservice.Spec {
	return servicespec.Of(st.cfg.Environ, st.cfg.Layout, st.cfg.User)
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
		if old, err := sysservice.DecodeSpec(text); err == nil && servicespec.SameApartFromPath(old, spec) {
			spec = old
		}
	}
	st.spec = &spec
	return spec, nil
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
		if err := st.placeDefinition(spec); err != nil {
			return err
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

// placeDefinition writes what a package's supervisor starts nestbox by, and starts nothing.
func (st *state) placeDefinition(spec sysservice.Spec) error {
	for _, f := range st.cfg.Platform.Files(spec) {
		if err := fsx.WriteFile(f.Path, f.Content, cmp.Or(f.Mode, 0o644)); err != nil {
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
		stop = servicespec.UnknownRun(st.cfg.Layout, st.cfg.Reader, st.cfg.Version)
	}
	// In a session of a service the keeper that runs takes the switch, which needs no
	// systemd.
	if stop == nil && !st.cfg.insideService() {
		stop = servicespec.ManagerAway(ctx, st.cfg.Platform, st.cfg.User)
	}
	if stop == nil {
		return nil
	}
	st.report.From = st.standing().version
	if st.cfg.Forms != nil && st.cfg.Target == "" && !st.cfg.Update { // else another program than this one is to read it
		if forms, err := st.cfg.Forms(ctx); err == nil && forms.State == DataTooNew {
			return st.dataTooNew(forms)
		}
	}
	return stop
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

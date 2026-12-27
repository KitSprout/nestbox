package setup

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"nestbox/internal/fsx"
	"nestbox/internal/store"
	"nestbox/internal/switching"
	"nestbox/internal/sysservice"
)

// ErrNoTerminal: uninstall asks a question and runs only in a real terminal.
var ErrNoTerminal = errors.New("nestbox uninstall runs in a terminal: it asks you to confirm")

// UninstallOptions tune Uninstall.
type UninstallOptions struct {
	// Purge also deletes the data location and the entry's working folder:
	// the folder itself only if nestbox created it, otherwise what nestbox
	// put in it.
	Purge bool
}

// uninstallAction is one thing uninstall does: the line it is listed under
// and what it does. Each is carried out on its own, so one that fails does
// not keep the others from running.
type uninstallAction struct {
	text string
	run  func(ctx context.Context) error
	// afterStop: the action works on files the install's running
	// processes write (the data location, Claude Code's global file), so it
	// runs only once they have ended.
	afterStop bool
}

// uninstallPlan is what uninstall does, as a person reads it before the
// question: one sentence of what it does and one of what is kept, and the
// actions it carries out on yes.
type uninstallPlan struct {
	does, kept string
	actions    []uninstallAction
	// what is what the two sentences say apart from the number of services.
	what string
}

// Uninstall removes the whole host: every service stops and the start-at-
// boot system service goes, the link goes when it is this install's, and the
// Remote Control consent and the entry folder's trust go when install wrote
// them fully automatically and they were absent before. What the user asked
// for or confirmed, and what was there before, stays, and so does the login.
// The data location, with the records, settings and inbox, stays unless
// Purge asks for it to go. It lists what it will do and asks a yes or no
// question whose default is no; it runs only on yes, and anything else
// cancels with nothing changed. Once confirmed it prints only what differs
// from the list (a result worth knowing, a failure) and the last line.
//
// A switch to another version is looked for before the question and after the
// yes, since it can begin meanwhile. One that a process drives refuses the
// command, one that nothing drives is settled before the stored data is
// opened. Purge is never refused for a switch: it waits a while for its end and
// goes on without.
func Uninstall(ctx context.Context, cfg Config, opt UninstallOptions) error {
	if cfg.Out == nil {
		cfg.Out = devNull{}
	}
	if cfg.Err == nil {
		cfg.Err = devNull{}
	}
	if !cfg.Terminal {
		return ErrNoTerminal
	}
	lay := cfg.Layout
	if _, err := os.Stat(lay.Data); err != nil {
		fmt.Fprintf(cfg.Out, "nestbox is not installed on this host: there is no data location at %s. Nothing to do.\n", lay.Data)
		return nil
	}
	if err := notAnotherInstalls(ctx, cfg, toActOnThis); err != nil {
		return err
	}
	st := &state{cfg: cfg, rec: records{clk: cfg.Clock}, lines: newLineReader(cfg.In), out: cfg.Out, warn: cfg.Err}
	for confirmed := ""; ; {
		// The records are closed while the question stands: a switch that
		// begins then may put another database in their place.
		j, driven := switchUnder(cfg)
		if driven && !opt.Purge {
			return &drivenError{j.To, j.Stage}
		}
		done, err := st.openRecords(j)
		if err != nil {
			return err
		}
		plan, err := st.uninstallActions(ctx, opt, j != nil)
		done()
		if err != nil {
			return err
		}
		if plan.what != confirmed { // asked again only where it is not what was said yes to
			if yes, err := st.confirmUninstall(ctx, plan); err != nil || !yes {
				return err
			}
			confirmed = plan.what
		}
		began := j == nil
		if j, driven = switchUnder(cfg); j == nil {
			if !began {
				continue // it has ended meanwhile
			}
			if done, err = st.openRecords(nil); err != nil {
				return err
			}
			defer done()
			return st.uninstall(ctx, plan, opt)
		}
		if driven && !opt.Purge {
			return &drivenError{j.To, j.Stage}
		}
		runs, err := settle(ctx, cfg, j, opt.Purge)
		switch {
		case runs != "":
			return fmt.Errorf("nestbox %s runs now. Run '%s' again to uninstall it", runs, uninstallCommand(opt))
		case errors.Is(err, ErrNotSettled) && opt.Purge:
			return st.purgeUnsettled(ctx, j, err, confirmed)
		case err != nil:
			return err
		}
	}
}

// openRecords opens the records for the plan: without a switch the database,
// where what install wrote is taken back even if an earlier build wrote it
// under other names; during the switch j what can be read of them, only for
// reading. done closes them.
func (st *state) openRecords(j *switching.Journal) (done func(), err error) {
	cfg := st.cfg
	closed := func(end func()) func() { return func() { end(); st.rec.db = nil } }
	if j != nil {
		db, end := recordsBefore(cfg, j)
		st.rec.db, st.unread = db, db == nil
		return closed(end), nil
	}
	db, err := store.Open(cfg.Layout, store.Options{Reader: cfg.Reader, Version: cfg.Version, Clock: cfg.Clock, Log: cfg.Log, AcceptOlder: true})
	if err != nil {
		return nil, fmt.Errorf("opening the records failed: %w", err)
	}
	if err := db.Migrate(Module()); err != nil {
		db.Close()
		return nil, fmt.Errorf("preparing the records failed: %w", err)
	}
	st.rec.db, st.unread = db, false
	return closed(func() { db.Close() }), nil
}

// purgeUnsettled is uninstall --purge where the switch j did not end, why says
// how: it goes by the records from before the switch, and says what may remain
// where there are none.
func (st *state) purgeUnsettled(ctx context.Context, j *switching.Journal, why error, confirmed string) error {
	fmt.Fprintf(st.warn, "warning: %v; nestbox is stopped and its data deleted all the same\n", why)
	done, err := st.openRecords(j)
	if err != nil {
		return err
	}
	defer done()
	opt := UninstallOptions{Purge: true}
	plan, err := st.uninstallActions(ctx, opt, true)
	if err != nil {
		return err
	}
	if plan.what != confirmed {
		if yes, err := st.confirmUninstall(ctx, plan); err != nil || !yes {
			return err
		}
	}
	if st.unread {
		fmt.Fprintf(st.warn, "warning: the records of what install wrote cannot be read, so these may remain in %s: the Remote Control consent and the entry folder's trust\n",
			st.tilde(st.cfg.Layout.GlobalConfig()))
	}
	return st.uninstall(ctx, plan, opt)
}

// uninstallCommand is the command as it is typed again.
func uninstallCommand(opt UninstallOptions) string {
	if opt.Purge {
		return "nestbox uninstall --purge"
	}
	return "nestbox uninstall"
}

// confirmUninstall says what uninstall does and asks; the default is no.
func (st *state) confirmUninstall(ctx context.Context, plan uninstallPlan) (yes bool, err error) {
	fmt.Fprintln(st.out, plan.does)
	fmt.Fprintln(st.out, plan.kept)
	fmt.Fprint(st.out, "Continue? [y/N] ")
	line, err := st.lines.line(ctx)
	st.endLine()
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if answer := strings.ToLower(strings.TrimSpace(line)); err != nil || (answer != "y" && answer != "yes") {
		fmt.Fprintln(st.out, "Not uninstalled.")
		return false, nil
	}
	return true, nil
}

// uninstall carries out the plan that was confirmed.
func (st *state) uninstall(ctx context.Context, plan uninstallPlan, opt UninstallOptions) error {
	var failed []string
	stopped, waiting := true, false
	for i, a := range plan.actions {
		if a.afterStop && !stopped {
			waiting = true
			continue
		}
		if err := a.run(ctx); err != nil {
			fmt.Fprintf(st.warn, "warning: %s: %v\n", a.text, err)
			failed = append(failed, a.text)
			if i == 0 {
				// A failed removal may still have stopped everything.
				left, lerr := st.stillRunning(ctx, readInstallProcs(st.cfg.Layout.KeeperState()))
				stopped = lerr == nil && len(left) == 0
			}
		}
	}
	again := uninstallCommand(opt)
	if waiting {
		return fmt.Errorf("uninstall did not finish: nestbox did not stop, so nothing was deleted or taken back; run '%s' to finish it once it has stopped", again)
	}
	if len(failed) > 0 {
		return fmt.Errorf("uninstall did not finish: %s; the rest was done; run '%s' to finish it", strings.Join(failed, "; "), again)
	}
	if opt.Purge {
		fmt.Fprintln(st.out, "nestbox and its data are deleted.")
	} else {
		// A result line, which stays on standard output though it ends in
		// a hint.
		fmt.Fprintln(st.out, "nestbox is uninstalled. Your data is kept; run 'nestbox uninstall --purge' to delete it.")
	}
	return nil
}

type devNull struct{}

func (devNull) Write(p []byte) (int, error) { return len(p), nil }

// uninstallActions is what uninstall will do on this host, in the order it
// does it, worked out from the records and from what is there now. During a
// switch the settings may be another version's, and the keeper's own file says
// how many services there are.
func (st *state) uninstallActions(ctx context.Context, opt UninstallOptions, switches bool) (uninstallPlan, error) {
	cfg := st.cfg
	lay := cfg.Layout
	var acts []uninstallAction
	add := func(text string, run func(context.Context) error) {
		acts = append(acts, uninstallAction{text: text, run: run})
	}
	afterStop := func(text string, run func(context.Context) error) {
		acts = append(acts, uninstallAction{text: text, run: run, afterStop: true})
	}
	// What the sentence names: what goes, and what is taken back.
	var removes []string

	// The first action: the rest that waits for the stop is skipped when it
	// fails. The service manager may report the system service removed while
	// the keeper still stops the services (launchd's bootout returns at
	// once), so it waits until nothing of the install runs.
	add("stop every service and remove nestbox's system service", func(ctx context.Context) error {
		ps := readInstallProcs(lay.KeeperState())
		if err := cfg.Platform.Remove(ctx); err != nil {
			return err
		}
		return st.waitStopped(ctx, ps)
	})
	if sc := lay.Shortcut(); fsx.ShortcutState(sc, lay.Bin()) == fsx.ShortcutOurs {
		removes = append(removes, "the nestbox command")
	}
	removes = append(removes, "its system service")
	bootOff := false
	if cfg.Platform.HasBootService() {
		on, err := st.bootServiceOn(ctx)
		if err != nil {
			return uninstallPlan{}, err
		}
		if on {
			bootOff = true
			add("turn off start at boot: remove its system service (asks for the administrator password)", func(ctx context.Context) error {
				return cfg.Platform.RemoveBootService(ctx)
			})
		}
	}
	if sc := lay.Shortcut(); fsx.ShortcutState(sc, lay.Bin()) == fsx.ShortcutOurs {
		add("remove the link "+sc, func(context.Context) error { return os.Remove(sc) })
	}
	for _, t := range []struct{ row, text, what string }{
		{writtenConsent, "take back the Remote Control consent that install wrote", "the Remote Control consent"},
		{writtenEntryTrst, "take back the entry folder's trust that install wrote", "the entry folder's trust"},
	} {
		w, ok, err := st.readWritten(ctx, t.row)
		if err != nil {
			return uninstallPlan{}, err
		}
		if !ok || !w.takenBack() {
			continue
		}
		row, what := t.row, t.what
		// The list just confirmed says it; the result is told only when a
		// step fails. A running Claude Code writes its global file whole,
		// so it is taken back once the services have ended.
		afterStop(t.text, func(ctx context.Context) error {
			_, err := st.takeBack(ctx, row, what)
			return err
		})
	}
	entry, named, err := st.entryPlaceOf(ctx)
	if err != nil {
		return uninstallPlan{}, err
	}
	const keptRest = "the folders' trust, Claude Code settings."
	plan := uninstallPlan{kept: "Kept: your data (" + st.tilde(lay.Data) + "), " + keptRest}
	deletes := ""
	if opt.Purge {
		plan.kept = "Kept: " + keptRest
		deletes = st.tilde(lay.Data) + " and the entry folder " + st.tilde(entry.Path)
		text := "delete the data location " + lay.Data + " and the entry's working folder " + entry.Path + " (the records, settings, inbox and extensions go)"
		if !entry.Created {
			var own []string
			for _, f := range ownEntryFiles(entry) {
				if fileThere(filepath.Join(entry.Path, f)) {
					own = append(own, f)
				}
			}
			text = "delete the data location " + lay.Data + " (the records, settings, inbox and extensions go); keep the entry's working folder " +
				entry.Path + ", which nestbox did not create"
			if len(own) > 0 {
				text += ", removing only what nestbox put in it (" + strings.Join(own, ", ") + ")"
			}
			deletes = st.tilde(lay.Data)
			if len(own) > 0 {
				deletes += " and what nestbox put in " + st.tilde(entry.Path) + " (" + strings.Join(own, ", ") + ")"
			}
			plan.kept = "Kept: the entry folder " + st.tilde(entry.Path) + " (not created by nestbox), " + keptRest
		}
		if !entry.Created && !named {
			// Nothing says what of it is nestbox's.
			text = "delete the data location " + lay.Data + " (the records, settings, inbox and extensions go); keep the folder " + entry.Path
			deletes = st.tilde(lay.Data)
			plan.kept = "Kept: " + keptRest
			if fileThere(entry.Path) {
				plan.kept = "Kept: the entry folder " + st.tilde(entry.Path) + " (nothing says that nestbox created it), " + keptRest
			}
			entry = EntryPlace{}
		}
		afterStop(text, func(context.Context) error {
			if st.rec.db != nil {
				st.rec.db.Close()
			}
			err := os.RemoveAll(lay.Data)
			if entry.Path != "" {
				err = errors.Join(err, purgeEntry(entry))
			}
			if err != nil {
				return err
			}
			if cfg.afterPurge != nil {
				cfg.afterPurge()
			}
			if _, err := os.Lstat(lay.Data); err == nil {
				return fmt.Errorf("%s is there again after it was deleted: a process still writes into it; delete it once nothing of nestbox runs", lay.Data)
			}
			return nil
		})
	} else {
		afterStop("keep the data location "+lay.Data+" (records, settings, inbox), your folders' trust, the Claude Code settings "+
			"written through nestbox and the login", func(ctx context.Context) error {
			names := []string{stepSystemService, stepEntry, stepAnswers, stepShortcut, sysservice.SpecRow, rowAutostart, legacyBootAnswer, rowSetupComplete,
				writtenConsent, writtenEntryTrst, rowEntryDir}
			for row := range mustList(ctx, st.rec, sysservice.BootFilePrefix) {
				names = append(names, sysservice.BootFileRow(row))
			}
			return st.rec.deleteRows(ctx, names...)
		})
	}
	services := len(cfg.Listed) + 1
	if switches {
		services = keptServices(lay.KeeperState())
	}
	plan.does = uninstallSentence(services, removes, bootOff, deletes)
	plan.what = uninstallSentence(0, removes, bootOff, deletes) + plan.kept
	plan.actions = acts
	return plan, nil
}

// uninstallSentence is the one sentence of what uninstall does: the services
// it stops, what it removes, start at boot it turns off and, with --purge,
// what it deletes. What it takes
// back of install's own writes is not said: the person did not ask for those
// and keeps nothing by them.
func uninstallSentence(services int, removes []string, bootOff bool, deletes string) string {
	stops := fmt.Sprintf("stops %d services", services)
	if services == 1 {
		stops = "stops 1 service"
	}
	parts := []string{stops, "removes " + andList(removes)}
	if bootOff {
		parts = append(parts, "turns off start at boot (asks for the administrator password)")
	}
	head := "Uninstall nestbox: "
	if deletes != "" {
		head = "Uninstall nestbox and delete its data: "
		parts = append(parts, "deletes "+deletes)
	}
	if len(parts) == 2 {
		return head + parts[0] + " and " + parts[1] + "."
	}
	return head + strings.Join(parts[:len(parts)-1], ", ") + ", and " + parts[len(parts)-1] + "."
}

// andList joins items as a sentence does: "a", "a and b", "a, b and c".
func andList(items []string) string {
	if len(items) < 2 {
		return strings.Join(items, "")
	}
	return strings.Join(items[:len(items)-1], ", ") + " and " + items[len(items)-1]
}

func mustList(ctx context.Context, r records, prefix string) map[string]string {
	m, _ := r.list(ctx, prefix)
	return m
}

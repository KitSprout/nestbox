package setup

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"nestbox/internal/ccsettings"
	"nestbox/internal/fsx"
	"nestbox/internal/setup/entryplace"
	"nestbox/internal/store"
	"nestbox/internal/sysservice"
)

// ErrNoTerminal: a step that asks something runs only in a real terminal.
var ErrNoTerminal = errors.New("it runs in a terminal only")

// noTerminal is ErrNoTerminal in a step's own words.
type noTerminal string

func (e noTerminal) Error() string { return string(e) }
func (e noTerminal) Unwrap() error { return ErrNoTerminal }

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
func Uninstall(ctx context.Context, cfg Config, opt UninstallOptions) error {
	if cfg.Out == nil {
		cfg.Out = devNull{}
	}
	if cfg.Err == nil {
		cfg.Err = devNull{}
	}
	if !cfg.Terminal {
		return noTerminal("nestbox uninstall runs in a terminal: it asks you to confirm")
	}
	lay := cfg.Layout
	if _, err := os.Stat(lay.Data); err != nil {
		fmt.Fprintf(cfg.Out, "nestbox is not installed on this host: there is no data location at %s. Nothing to do.\n", lay.Data)
		return nil
	}
	if err := notAnotherInstalls(ctx, cfg, toActOnThis); err != nil {
		return err
	}
	st := &state{cfg: cfg, lines: newLineReader(cfg.In), out: cfg.Out, warn: cfg.Err}
	if err := st.settleBeforeRemoval(ctx); err != nil {
		return err
	}
	// A database an earlier build wrote under other names is read as it
	// is: what install wrote is still taken back.
	db, err := store.Open(lay, store.Options{Reader: cfg.Reader, Version: cfg.Version, Clock: cfg.Clock, Log: cfg.Log,
		AcceptOlder: true})
	if err != nil {
		return fmt.Errorf("opening the records failed: %w", err)
	}
	defer db.Close()
	if err := db.Migrate(Module()); err != nil {
		return fmt.Errorf("preparing the records failed: %w", err)
	}
	st.rec = records{db: db, clk: cfg.Clock}
	plan, err := st.uninstallActions(ctx, opt)
	if err != nil {
		return err
	}
	actions := plan.actions
	fmt.Fprintln(st.out, plan.does)
	fmt.Fprintln(st.out, plan.kept)
	fmt.Fprint(st.out, "Continue? [y/N] ")
	line, err := st.lines.line(ctx)
	st.endLine()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if answer := strings.ToLower(strings.TrimSpace(line)); err != nil || (answer != "y" && answer != "yes") {
		fmt.Fprintln(st.out, "Not uninstalled.")
		return nil
	}
	var failed []string
	// Sessions opened by hand that load nestbox's plugin are not changed
	// silently: the user's Claude Code settings are theirs. Asked first, it
	// runs before anything of nestbox goes.
	if hand, err := ccsettings.ReadHandPlugin(lay.UserSettings()); err == nil && (hand.Registered || hand.On) {
		what := "its tools and hooks then fail in every such session"
		if opt.Purge {
			what = "Claude Code then reports the plugin as failing to load"
		}
		fmt.Fprintf(st.out, "Sessions you open yourself load nestbox's plugin; %s. Turn that off too (claude plugin marketplace "+
			"remove %s)? [y/N] ", what, ccsettings.HandMarket)
		line, err := st.lines.line(ctx)
		st.endLine()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if answer := strings.ToLower(strings.TrimSpace(line)); err == nil && (answer == "y" || answer == "yes") {
			if err := st.runHandPlugin(ctx, handPluginCommands(lay.PluginMarket(), false, hand)); err != nil {
				fmt.Fprintf(st.warn, "warning: turn off nestbox's plugin in sessions opened by hand: %v\n", err)
				failed = append(failed, "turn off nestbox's plugin in sessions opened by hand")
			}
		}
	}
	stopped, waiting := true, false
	for i, a := range actions {
		if a.afterStop && !stopped {
			waiting = true
			continue
		}
		if err := a.run(ctx); err != nil {
			fmt.Fprintf(st.warn, "warning: %s: %v\n", a.text, err)
			failed = append(failed, a.text)
			if i == 0 {
				// A failed removal may still have stopped everything.
				left, lerr := st.stillRunning(ctx, st.keeperProcs())
				stopped = lerr == nil && len(left) == 0
			}
		}
	}
	again := "nestbox uninstall"
	if opt.Purge {
		again += " --purge"
	}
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
// does it, worked out from the records and from what is there now.
func (st *state) uninstallActions(ctx context.Context, opt UninstallOptions) (uninstallPlan, error) {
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
		ps := st.keeperProcs()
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
	entry, err := st.entryPlaceOf(ctx)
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
			for _, f := range entryplace.OwnFiles(entry) {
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
		afterStop(text, func(context.Context) error {
			st.rec.db.Close()
			if err := errors.Join(os.RemoveAll(lay.Data), entryplace.Purge(entry)); err != nil {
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
				writtenConsent, writtenEntryTrst, entryplace.RowEntryDir}
			for row := range mustList(ctx, st.rec, sysservice.BootFilePrefix) {
				names = append(names, sysservice.BootFileRow(row))
			}
			return st.rec.deleteRows(ctx, names...)
		})
	}
	plan.does = uninstallSentence(len(cfg.Listed)+1, removes, bootOff, deletes)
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

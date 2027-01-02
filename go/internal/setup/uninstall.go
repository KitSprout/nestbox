package setup

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"nestbox/internal/fsx"
	"nestbox/internal/setup/answers"
	"nestbox/internal/setup/config"
	"nestbox/internal/setup/entryplace"
	"nestbox/internal/setup/hostswitch"
	"nestbox/internal/setup/oldrecords"
	"nestbox/internal/setup/prompt"
	"nestbox/internal/setup/purging"
	"nestbox/internal/setup/records"
	"nestbox/internal/setup/removal"
	"nestbox/internal/store"
	"nestbox/internal/switchlog"
	"nestbox/internal/sysservice"
	"nestbox/internal/textfmt"
)

// ErrNoTerminal: a step that asks something runs only in a real terminal.
var ErrNoTerminal = errors.New("it runs in a terminal only")

// noTerminal is ErrNoTerminal in a step's own words.
type noTerminal string

func (e noTerminal) Error() string { return string(e) }
func (e noTerminal) Unwrap() error { return ErrNoTerminal }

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
// A switch to another version is waited for or settled after the yes, since one
// can begin while the question stands; until then the records are only read.
// Where it cannot be settled nothing is removed (hostswitch.ErrNotSettled), but a purge
// goes on.
func Uninstall(ctx context.Context, cfg config.Config, opt config.UninstallOptions) error {
	cfg.Defaults()
	if !cfg.Terminal {
		return noTerminal("nestbox uninstall runs in a terminal: it asks you to confirm")
	}
	st := &state{Change: hostswitch.Change{Cfg: cfg, Lines: prompt.New(cfg.In), Out: cfg.Out, Warn: cfg.Err, Removal: &opt}, rec: records.Table{Clk: cfg.Clock}}
	if st.notInstalled() {
		return nil
	}
	if err := notAnotherInstalls(ctx, cfg, toActOnThis); err != nil {
		return err
	}
	hand := false // the user said yes to the question about it
	var purgeSince time.Time
	for confirmed, gaveUp := "", false; ; {
		// The records are closed while a question stands and while a switch is
		// settled: either may put another database in their place.
		done, err := st.openRecords(true)
		if err != nil {
			return err
		}
		plan, err := st.toRemove().Plan(ctx)
		done()
		if err != nil {
			return err
		}
		if plan.What != confirmed { // asked again only where it is not what was said yes to
			if yes, err := st.Confirm(ctx, plan.Does+"\n"+plan.Kept+"\n"+plan.Stays+"Continue? [y/N] "); err != nil || !yes {
				if err == nil {
					fmt.Fprintln(st.Out, "Not uninstalled.")
				}
				return err
			}
			if confirmed == "" && !opt.Purge {
				if hand, err = st.askHandPlugin(ctx); err != nil {
					return err
				}
			}
			confirmed = plan.What
		}
		if st.notInstalled() { // another uninstall was faster
			return nil
		}
		if gaveUp {
			return st.toRemove().CarryOut(ctx, plan, hand || plan.Hand != "")
		}
		changed := false
		if opt.Purge {
			if purgeSince.IsZero() {
				purgeSince = cfg.Clock.Now()
			}
			if changed, err = st.WaitBeforePurge(ctx, purgeSince); err != nil && ctx.Err() == nil {
				fmt.Fprintf(st.Warn, "warning: %v; nestbox is stopped and its data deleted all the same\n", err)
				gaveUp = true
				continue
			}
		} else {
			changed, err = st.SettleBeforeRemoval(ctx)
		}
		if err == nil {
			if !changed && !opt.Purge { // whose data goes anyway
				st.waitForExtensions(ctx)
			}
			err = ctx.Err() // a question that Ctrl+C cut off has no answer: nothing is removed
		}
		switch {
		case err != nil:
			return err
		case !changed:
			return st.toRemove().CarryOut(ctx, plan, hand || plan.Hand != "")
		}
		if err := st.anotherInPlace(); err != nil {
			return err
		}
	}
}

// notInstalled says so where there is no data location.
func (st *state) notInstalled() bool {
	if _, err := os.Stat(st.Cfg.Layout.Data); err == nil {
		return false
	}
	fmt.Fprintf(st.Out, "nestbox is not installed on this host: there is no data location at %s. Nothing to do.\n", st.Cfg.Layout.Data)
	return true
}

// anotherInPlace is the error where a switch has brought another version than
// this program into place, which knows its records.
func (st *state) anotherInPlace() error {
	v := st.Standing().Version
	j, err := switchlog.Read(st.Cfg.Layout.SwitchJournal())
	if err != nil || j == nil || v != j.To || v == st.Cfg.Version || j.UnderWay() && st.Removal.Purge {
		return nil
	}
	return st.byVersion(v)
}

// byVersion leaves the rest to the version v, which is in place.
func (st *state) byVersion(v string) error {
	now := "is in place"
	if st.Runs() {
		now = "runs"
	}
	return fmt.Errorf("nestbox %s %s now. Run '%s' again to uninstall it", v, now, st.command())
}

// openRecords opens the records: the database, where what install wrote is taken
// back even if an earlier build wrote it under other names; during a switch what
// can be read of them, only for reading, unless they are to be changed (look is
// false) for a host whose data stays. For a purge a journal that cannot be read
// counts as a switch. A database that is gone, with no copy that comes back, is
// not begun anew: there are no records then. A purge only reads one that is, or
// whose copies are, where a link leads: that stays as it is. done closes them.
func (st *state) openRecords(look bool) (done func(), err error) {
	cfg := st.Cfg
	j, err := switchlog.Read(cfg.Layout.SwitchJournal())
	if switchlog.ForNow(err) && !st.Removal.Purge {
		return nil, hostswitch.UnreadForNow(err)
	}
	st.during = err != nil && st.Removal.Purge || err == nil && j.Begun()
	if st.during && (look || st.Removal.Purge) || store.NothingLeft(cfg.Layout) || st.Removal.Purge && (purging.Linked(cfg.Layout) || store.CopiesUnread(cfg.Layout) != nil) {
		set := ""
		if j != nil {
			set = j.Set
		}
		db, end := oldrecords.Open(cfg.Layout, cfg.Reader, set)
		st.rec.DB, st.recordsGone = db, db == nil
		return func() { end(); st.rec.DB = nil }, nil
	}
	db, err := store.Open(cfg.Layout, store.Options{Reader: cfg.Reader, Version: cfg.Version, Clock: cfg.Clock, Log: cfg.Log, AcceptOlder: true})
	if v := st.Standing().Version; errors.As(err, new(*store.NewerError)) && v != "" && v != cfg.Version {
		return nil, st.byVersion(v)
	}
	if newer := (*store.NewerError)(nil); errors.As(err, &newer) {
		return nil, st.byName(fmt.Errorf("opening the records failed: %w. %s", err, st.WaysOut(newer.WrittenBy, true)))
	}
	if err != nil {
		return nil, fmt.Errorf("opening the records failed: %w", err)
	}
	if err := db.Migrate(records.Module()); err != nil {
		db.Close()
		return nil, fmt.Errorf("preparing the records failed: %w", err)
	}
	st.rec.DB, st.recordsGone = db, false
	return func() { db.Close(); st.rec.DB = nil }, nil
}

// command is the command as it is typed again: by its whole path once the link is
// gone.
func (st *state) command() string {
	if st.Removal.Purge {
		return st.typed() + " uninstall --purge"
	}
	return st.typed() + " uninstall"
}

// typed is how a person types this install's nestbox: by its name where the link
// is this install's, else by the path of the program that is placed.
func (st *state) typed() string {
	lay := st.Cfg.Layout
	if fsx.ShortcutState(lay.Shortcut(), lay.Bin()) == fsx.ShortcutOurs || !hostswitch.FileExists(lay.Bin()) {
		return "nestbox"
	}
	return textfmt.ShellPath(st.Tilde(lay.Bin()))
}

// toFinish says how an uninstall that did not finish is finished.
func (st *state) toFinish(after string) string {
	if lay := st.Cfg.Layout; !hostswitch.FileExists(lay.Bin()) && !hostswitch.FileExists(lay.DB()) {
		return "delete " + st.Tilde(lay.Data) + " to finish it"
	}
	return "run '" + st.command() + "' to finish it" + after
}

// askHandPlugin asks whether nestbox's plugin goes from sessions opened by hand, where
// they have it: the user's Claude Code settings are theirs and are not changed silently.
func (st *state) askHandPlugin(ctx context.Context) (yes bool, err error) {
	if !st.HandPlugin().On() {
		return false, nil
	}
	return st.Confirm(ctx, "Without nestbox its tools answer with an error in sessions opened by hand, until it is installed again.\n"+
		"Also remove nestbox's tools from sessions opened by hand? [y/N] ")
}

// removeHandPlugin takes the plugin out by Claude Code's own commands. Ctrl+C does not
// come between them: half of it would stay in the user's settings.
// What leads to another install by now is that one's and stays.
func (st *state) removeHandPlugin(ctx context.Context) error {
	st.Hand().Forget()
	hand := st.HandPlugin()
	if !hand.Any() {
		return st.HandUnread
	}
	if ok, err := claudeInPlace(ctx, st); err != nil || !ok {
		// Updates have taken the place of the one that install recorded.
		if st.claudeExe = st.Hand().Newest(); st.claudeExe == "" {
			return cmp.Or(err, errors.New("no Claude Code of nestbox's own is there"))
		}
	}
	return st.Hand().Change(context.WithoutCancel(ctx), st.claudeExe, hand.Turned(false))
}

// toRemove is what an uninstall goes by, as the host is now.
func (st *state) toRemove() removal.Host {
	cfg := st.Cfg
	return removal.Host{Layout: cfg.Layout, Platform: cfg.Platform, Purge: st.Removal.Purge, Listed: cfg.Listed, Rec: &st.rec,
		RecordsGone: st.recordsGone, During: st.during, HandUnread: st.HandUnread, Own: cfg.IsOwnText, ClaudeEnv: cfg.ClaudeEnv(),
		StopSessions: cfg.StopSessions, OpenSessions: cfg.OpenSessions, ExtensionServices: cfg.ExtensionServices, Contents: cfg.Contents, AfterPurge: cfg.AfterPurge, Out: st.Out, Warn: st.Warn, Tilde: st.Tilde,
		Rows: []string{stepSystemService, stepEntry, stepAnswers, stepShortcut, sysservice.SpecRow, rowAutostart, legacyBootAnswer, rowSetupComplete,
			answers.WrittenConsent, answers.WrittenEntryTrust, entryplace.RowEntryDir},
		Hand: st.Hand(), HandPlugin: st.HandPlugin, RemoveHand: st.removeHandPlugin, Answers: st.advance, Entry: st.theEntry, BootOn: st.bootServiceOn,
		KeeperProcs: st.KeeperProcs, Ending: st.Ending, ToFinish: st.toFinish, ToPurge: func() string { return st.typed() + " uninstall --purge" }, Open: st.openConfirmed,
		Settle: func(ctx context.Context) error { _, err := st.Settle(ctx, false); return err }}
}

// openConfirmed opens the records for what was confirmed. Where a link of the data
// location is not what a purge said of it, one that a folder without rights hid too,
// nothing is opened: the error names it.
func (st *state) openConfirmed(plan removal.Plan) (done func(), err error) {
	if st.Removal.Purge {
		purging.Allow(st.Cfg.Layout)
		if err := purging.Changed(plan.Places, purging.Places(st.Cfg.Layout), st.Cfg.Layout.Home); err != nil {
			return nil, fmt.Errorf("uninstall did not finish: %w, so nothing was deleted; %s", err, st.toFinish(""))
		}
	}
	return st.openRecords(false)
}

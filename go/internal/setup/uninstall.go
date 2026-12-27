package setup

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"nestbox/internal/ccsettings"
	"nestbox/internal/fsx"
	"nestbox/internal/ipc"
	"nestbox/internal/setup/entryplace"
	"nestbox/internal/setup/oldrecords"
	"nestbox/internal/setup/purging"
	"nestbox/internal/setup/stopping"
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
	// last: it runs only once everything before it is done, since it takes away
	// what another run needs to finish that: the records and the command.
	last bool
}

// uninstallPlan is what uninstall does, as a person reads it before the
// question: one sentence of what it does and one of what is kept, and the
// actions it carries out on yes.
type uninstallPlan struct {
	does, kept string
	actions    []uninstallAction
	// what is what the two sentences say apart from the number of services.
	what string
	// hand are the commands with which a purge turns nestbox's plugin off in
	// sessions opened by hand.
	hand [][]string
	// stays is what the last line of a purge says of the folders that links of
	// the data location lead to.
	stays string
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
// A switch to another version is waited for or settled after the yes, since one
// can begin while the question stands; until then the records are only read.
// Where it cannot be settled nothing is removed (ErrNotSettled), but a purge
// goes on.
func Uninstall(ctx context.Context, cfg Config, opt UninstallOptions) error {
	cfg.defaults()
	if !cfg.Terminal {
		return noTerminal("nestbox uninstall runs in a terminal: it asks you to confirm")
	}
	st := &state{cfg: cfg, rec: records{clk: cfg.Clock}, lines: newLineReader(cfg.In), out: cfg.Out, warn: cfg.Err, removal: &opt}
	if st.notInstalled() {
		return nil
	}
	if err := notAnotherInstalls(ctx, cfg, toActOnThis); err != nil {
		return err
	}
	var hand [][]string
	var purgeSince time.Time
	for confirmed, gaveUp := "", false; ; {
		// The records are closed while a question stands and while a switch is
		// settled: either may put another database in their place.
		done, err := st.openRecords(true)
		if err != nil {
			return err
		}
		plan, err := st.uninstallActions(ctx, opt)
		done()
		if err != nil {
			return err
		}
		if opt.Purge {
			hand = plan.hand
		}
		if plan.what != confirmed { // asked again only where it is not what was said yes to
			if yes, err := st.confirm(ctx, plan.does+"\n"+plan.kept+"\nContinue? [y/N] "); err != nil || !yes {
				if err == nil {
					fmt.Fprintln(st.out, "Not uninstalled.")
				}
				return err
			}
			if confirmed == "" && !opt.Purge {
				if hand, err = st.askHandPlugin(ctx); err != nil {
					return err
				}
			}
			confirmed = plan.what
		}
		if st.notInstalled() { // another uninstall was faster
			return nil
		}
		if gaveUp {
			return st.uninstall(ctx, plan, hand)
		}
		changed := false
		if opt.Purge {
			if purgeSince.IsZero() {
				purgeSince = cfg.Clock.Now()
			}
			if changed, err = st.waitBeforePurge(ctx, purgeSince); err != nil && ctx.Err() == nil {
				fmt.Fprintf(st.warn, "warning: %v; nestbox is stopped and its data deleted all the same\n", err)
				gaveUp = true
				continue
			}
		} else {
			changed, err = st.settleBeforeRemoval(ctx)
		}
		if err == nil {
			err = ctx.Err() // a question that Ctrl+C cut off has no answer: nothing is removed
		}
		switch {
		case err != nil:
			return err
		case !changed:
			return st.uninstall(ctx, plan, hand)
		}
		if err := st.anotherInPlace(); err != nil {
			return err
		}
	}
}

// notInstalled says so where there is no data location.
func (st *state) notInstalled() bool {
	if _, err := os.Stat(st.cfg.Layout.Data); err == nil {
		return false
	}
	fmt.Fprintf(st.out, "nestbox is not installed on this host: there is no data location at %s. Nothing to do.\n", st.cfg.Layout.Data)
	return true
}

// anotherInPlace is the error where a switch has brought another version than
// this program into place, which knows its records.
func (st *state) anotherInPlace() error {
	v := st.standing().version
	j, err := switchlog.Read(st.cfg.Layout.SwitchJournal())
	if err != nil || j == nil || v != j.To || v == st.cfg.Version || j.UnderWay() && st.removal.Purge {
		return nil
	}
	return st.byVersion(v)
}

// byVersion leaves the rest to the version v, which is in place.
func (st *state) byVersion(v string) error {
	now := "is in place"
	if st.runs() {
		now = "runs"
	}
	return fmt.Errorf("nestbox %s %s now. Run '%s' again to uninstall it", v, now, st.command())
}

// openRecords opens the records: the database, where what install wrote is taken
// back even if an earlier build wrote it under other names; during a switch what
// can be read of them, only for reading, unless they are to be changed (look is
// false) for a host whose data stays. For a purge a journal that cannot be read
// counts as a switch. A database that is gone, with no copy that comes back, is
// not begun anew: there are no records then, nor for a purge where a link leads to
// its place and it is not there. done closes them.
func (st *state) openRecords(look bool) (done func(), err error) {
	cfg := st.cfg
	j, err := switchlog.Read(cfg.Layout.SwitchJournal())
	if switchlog.ForNow(err) && !st.removal.Purge {
		return nil, unreadForNow(err)
	}
	st.during = err != nil && st.removal.Purge || err == nil && j.Begun()
	copies, _ := filepath.Glob(filepath.Join(cfg.Layout.DBBackups(), "*.db"))
	if st.during && (look || st.removal.Purge) || len(copies) == 0 && !fileExists(cfg.Layout.DB()) || st.removal.Purge && purging.NoDatabase(cfg.Layout) {
		set := ""
		if j != nil {
			set = j.Set
		}
		db, end := oldrecords.Open(cfg.Layout, cfg.Reader, set)
		st.rec.db, st.recordsGone = db, db == nil
		return func() { end(); st.rec.db = nil }, nil
	}
	db, err := store.Open(cfg.Layout, store.Options{Reader: cfg.Reader, Version: cfg.Version, Clock: cfg.Clock, Log: cfg.Log, AcceptOlder: true})
	if v := st.standing().version; errors.As(err, new(*store.NewerError)) && v != "" && v != cfg.Version {
		return nil, st.byVersion(v)
	}
	if err != nil {
		return nil, fmt.Errorf("opening the records failed: %w", err)
	}
	if err := db.Migrate(Module()); err != nil {
		db.Close()
		return nil, fmt.Errorf("preparing the records failed: %w", err)
	}
	st.rec.db, st.recordsGone = db, false
	return func() { db.Close(); st.rec.db = nil }, nil
}

// command is the command as it is typed again: by its whole path once the link is
// gone.
func (st *state) command() string {
	if st.removal.Purge {
		return st.typed() + " uninstall --purge"
	}
	return st.typed() + " uninstall"
}

// typed is how a person types this install's nestbox: by its name where the link
// is this install's, else by the path of the program that is placed.
func (st *state) typed() string {
	lay := st.cfg.Layout
	if fsx.ShortcutState(lay.Shortcut(), lay.Bin()) == fsx.ShortcutOurs || !fileExists(lay.Bin()) {
		return "nestbox"
	}
	return strings.ReplaceAll(st.tilde(lay.Bin()), " ", `\ `)
}

// toFinish says how an uninstall that did not finish is finished.
func (st *state) toFinish(after string) string {
	if lay := st.cfg.Layout; !fileExists(lay.Bin()) && !fileExists(lay.DB()) {
		return "delete " + st.tilde(lay.Data) + " to finish it"
	}
	return "run '" + st.command() + "' to finish it" + after
}

// confirm asks question; anything but yes is a no.
func (st *state) confirm(ctx context.Context, question string) (yes bool, err error) {
	fmt.Fprint(st.out, question)
	line, err := st.lines.line(ctx)
	st.endLine()
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	answer := strings.ToLower(strings.TrimSpace(line))
	return err == nil && (answer == "y" || answer == "yes"), nil
}

// askHandPlugin asks whether sessions opened by hand stop loading nestbox's
// plugin, where they do load it: the user's Claude Code settings are theirs and
// are not changed silently. It returns the commands that do it, none on a no.
func (st *state) askHandPlugin(ctx context.Context) ([][]string, error) {
	off := st.handPluginOff()
	if off == nil {
		return nil, nil
	}
	yes, err := st.confirm(ctx, fmt.Sprintf("Sessions you open yourself load nestbox's plugin; its tools and hooks then fail in every such session. "+
		"Turn that off too (claude plugin marketplace remove %s)? [y/N] ", ccsettings.HandMarket))
	if err != nil || !yes {
		return nil, err
	}
	return off, nil
}

// handPluginOff are the commands that turn nestbox's plugin off in the sessions
// that the user opens, none where it is off.
func (st *state) handPluginOff() [][]string {
	lay := st.cfg.Layout
	hand, err := ccsettings.ReadHandPlugin(lay.UserSettings())
	if st.handUnread = err; err != nil || !hand.Registered && !hand.On {
		return nil
	}
	return handPluginCommands(lay.PluginMarket(), false, hand)
}

// uninstall carries out the plan that was confirmed. hand are the commands that
// take the plugin out of sessions opened by hand; they run before anything of
// nestbox goes.
func (st *state) uninstall(ctx context.Context, plan uninstallPlan, hand [][]string) error {
	if st.recordsGone {
		fmt.Fprintf(st.warn, "warning: the records of what install wrote cannot be read, so these may remain in %s: the Remote Control consent and the entry folder's trust\n",
			st.tilde(st.cfg.Layout.GlobalConfig()))
	}
	if st.handUnread != nil && st.removal.Purge {
		fmt.Fprintf(st.warn, "warning: %v, so nestbox's plugin may stay on in the sessions you open yourself; run 'claude plugin marketplace remove %s' to turn it off\n",
			st.handUnread, ccsettings.HandMarket)
	}
	var failed []string
	if len(hand) > 0 {
		done, err := st.openRecords(false)
		if err != nil {
			return err
		}
		if err := st.runHandPlugin(ctx, hand); err != nil {
			fmt.Fprintf(st.warn, "warning: turn off nestbox's plugin in sessions opened by hand: %v\n", err)
			failed = append(failed, "turn off nestbox's plugin in sessions opened by hand")
		}
		done()
	}
	before := len(failed) // what the sessions opened by hand load keeps nothing of nestbox
	run := func(a uninstallAction) error {
		err := a.run(ctx)
		if err != nil {
			fmt.Fprintf(st.warn, "warning: %s: %v\n", a.text, err)
			failed = append(failed, a.text)
		}
		return err
	}
	stopped := true
	if run(plan.actions[0]) != nil {
		// A failed removal may still have stopped everything.
		left, err := st.ending().StillRunning(ctx, st.keeperProcs())
		stopped = err == nil && len(left) == 0
	}
	if stopped && !st.removal.Purge { // a switch that began since the last look was cut off by the stop
		if _, err := st.settle(ctx, false); err != nil {
			return fmt.Errorf("uninstall did not finish: %w; %s", err, st.toFinish(""))
		}
	}
	if stopped {
		done, err := st.openRecords(false)
		if err != nil {
			return err
		}
		defer done()
	}
	waiting, left := false, false
	for _, a := range plan.actions[1:] {
		switch {
		case a.afterStop && !stopped:
			waiting = true
		case a.last && len(failed) > before:
			left = true
		default:
			_ = run(a)
		}
	}
	switch {
	case waiting:
		return fmt.Errorf("uninstall did not finish: nestbox did not stop, so nothing was deleted or taken back; %s", st.toFinish(" once it has stopped"))
	case before > 0 && len(failed) == before:
		return fmt.Errorf("uninstall did not finish: %s; the rest was done; run 'claude plugin marketplace remove %s' to finish it", failed[0], ccsettings.HandMarket)
	case len(failed) > before && st.removal.Purge:
		in := []string{st.tilde(st.cfg.Layout.Data)}
		for _, p := range purging.Look(st.cfg.Layout) {
			if p.Own {
				in = append(in, st.placeName(p))
			}
		}
		return fmt.Errorf("uninstall did not finish: %s; your data, or what is left of it, is still in %s; %s", strings.Join(failed, "; "), stopping.AndList(in), st.toFinish(""))
	case left:
		return fmt.Errorf("uninstall did not finish: %s; %s", strings.Join(failed, "; "), st.toFinish(""))
	case len(failed) > 0:
		return fmt.Errorf("uninstall did not finish: %s; the rest was done; %s", strings.Join(failed, "; "), st.toFinish(""))
	case st.removal.Purge:
		fmt.Fprintln(st.out, "nestbox and its data are deleted."+plan.stays)
	default: // a result line, which stays on standard output though it ends in a hint
		fmt.Fprintln(st.out, "nestbox is uninstalled. Your data is kept; run 'nestbox uninstall --purge' to delete it.")
	}
	return nil
}

// uninstallActions is what uninstall will do on this host, in the order it
// does it, worked out from the records and from what is there now. During a
// switch the settings may be another version's; what the keeper runs says then
// how many services there are.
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
	last := func(text string, run func(context.Context) error) {
		acts = append(acts, uninstallAction{text: text, run: run, afterStop: true, last: true})
	}
	// The command goes once nothing is left that needs it.
	link := func() {
		if sc := lay.Shortcut(); fsx.ShortcutState(sc, lay.Bin()) == fsx.ShortcutOurs {
			last("remove the link "+sc, func(context.Context) error {
				if err := os.Remove(sc); !errors.Is(err, fs.ErrNotExist) {
					return err
				}
				return nil
			})
		}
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
		return st.ending().Wait(ctx, ps)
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
	entry, known, err := st.entryPlaceOf(ctx)
	if err != nil {
		return uninstallPlan{}, err
	}
	const keptRest = "the folders' trust, Claude Code settings."
	plan := uninstallPlan{kept: "Kept: your data (" + st.tilde(lay.Data) + "), " + keptRest}
	deletes := ""
	if opt.Purge {
		// What the plugin runs goes too: it is turned off without a question.
		plan.hand = st.handPluginOff()
		data := st.tilde(lay.Data)
		places := purging.Look(lay)
		data += st.placesText(places)
		var stay []string
		for _, p := range places {
			at := st.placeName(p)
			if p.Path == purging.Database {
				at = filepath.Dir(at)
			}
			if p.Own && !slices.Contains(stay, at) {
				stay = append(stay, at)
			}
		}
		if len(stay) > 0 {
			plan.stays = " What else is in " + stopping.AndList(stay) + " stays."
		}
		created := "not created by nestbox"
		if entry.Created && !entry.Whole(lay, cfg.ownText) {
			// Nobody made sure that what else is in it is not the user's.
			// The settings can be theirs as well; only nestbox's text is known.
			created, entry.Created, entry.HadSettings = "it holds more than nestbox's own files", false, true
			if !entryplace.OwnText(entry.Path, cfg.ownText) {
				entry.ClaudeMD = entryplace.ClaudeMDKept
			}
		}
		plan.kept = "Kept: " + keptRest
		deletes = data + " and the entry folder " + st.tilde(entry.Path)
		text := "delete the entry's working folder " + entry.Path
		if !entry.Created {
			var own []string
			for _, f := range entryplace.OwnFiles(entry) {
				if fileThere(filepath.Join(entry.Path, f)) {
					own = append(own, f)
				}
			}
			text = "remove what nestbox put in the entry's working folder " + entry.Path
			deletes = data
			if len(own) > 0 {
				deletes += " and what nestbox put in " + st.tilde(entry.Path) + " (" + strings.Join(own, ", ") + ")"
			}
			plan.kept = "Kept: the entry folder " + st.tilde(entry.Path) + " (" + created + "), " + keptRest
		}
		if !known { // nothing says what of it is nestbox's
			deletes = data
			plan.kept = "Kept: " + keptRest
			if fileThere(entry.Path) {
				plan.kept = "Kept: the entry folder " + st.tilde(entry.Path) + " (nothing says that nestbox created it), " + keptRest
			}
			entry.ClaudeMD, entry.HadSettings = entryplace.ClaudeMDKept, true
		}
		// The records go last: until then a purge that failed or was cut off
		// finds them when it is run again.
		last(text, func(context.Context) error { return entryplace.Purge(entry) })
		text = "delete the data location " + lay.Data + " (the records, settings, inbox and extensions go)"
		last(text, func(context.Context) error {
			if st.rec.db != nil {
				st.rec.db.Close()
			}
			return purging.Contents(lay, places)
		})
		link()
		last(text, func(context.Context) error {
			if err := purging.Rest(lay, places); err != nil {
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
		link()
	}
	services := len(cfg.Listed) + 1
	if st.during {
		folders := 0
		for key := range st.keeperProcs().Services {
			if _, ext := ipc.ExtensionOf(key); !ext {
				folders++
			}
		}
		services = max(services, folders)
	}
	plan.does = uninstallSentence(services, removes, bootOff, plan.hand != nil, deletes)
	plan.what = uninstallSentence(0, removes, bootOff, plan.hand != nil, deletes) + plan.kept
	plan.actions = acts
	return plan, nil
}

// placeName is the place p as a person reads it.
func (st *state) placeName(p purging.Place) string { return textfmt.HomePath(p.To, st.cfg.Layout.Home) }

// placesText says in brackets, after the data location, where its links lead and
// what goes there; "" where there is none.
func (st *state) placesText(places purging.Places) string {
	var out []string
	for _, p := range places {
		what, to := p.Path+" in it is a link", st.placeName(p)
		switch p.Path {
		case "":
			what = "a link"
		case purging.Database:
			what = "its database is a link"
		}
		switch {
		case p.Own && p.Path == purging.Database:
			out = append(out, what+"; "+to+" goes too, with its log and the copies set aside beside it; the folder they lie in stays")
		case p.Own:
			out = append(out, what+"; what nestbox made in "+to+" goes, that folder and what else is in it stay")
		case p.Away:
			out = append(out, what+" to "+to+", which is not there now; only the link goes")
		case p.Whole:
			out = append(out, what+" to "+to+"; only the link goes")
		default:
			out = append(out, what+" to "+to+", which holds nothing of nestbox's; only the link goes")
		}
	}
	if len(out) == 0 {
		return ""
	}
	return " (" + strings.Join(out, "; ") + ")"
}

// uninstallSentence is the one sentence of what uninstall does: the services
// it stops, what it removes, start at boot it turns off and, with --purge,
// what it deletes. What it takes
// back of install's own writes is not said: the person did not ask for those
// and keeps nothing by them.
func uninstallSentence(services int, removes []string, bootOff, handOff bool, deletes string) string {
	stops := fmt.Sprintf("stops %d services", services)
	if services == 1 {
		stops = "stops 1 service"
	}
	parts := []string{stops, "removes " + stopping.AndList(removes)}
	if bootOff {
		parts = append(parts, "turns off start at boot (asks for the administrator password)")
	}
	if handOff {
		parts = append(parts, "turns nestbox's plugin off in the sessions you open yourself")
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

func mustList(ctx context.Context, r records, prefix string) map[string]string {
	m, _ := r.list(ctx, prefix)
	return m
}

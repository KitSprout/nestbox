// Package removal says what an uninstall does on this host and carries it out once it is
// confirmed.
package removal

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"nestbox/internal/ccsettings"
	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/setup/answers"
	"nestbox/internal/setup/entryfolder"
	"nestbox/internal/setup/entryplace"
	"nestbox/internal/setup/handtools"
	"nestbox/internal/setup/purging"
	"nestbox/internal/setup/records"
	"nestbox/internal/setup/stopping"
	"nestbox/internal/store"
	"nestbox/internal/sysservice"
)

// Action is one thing uninstall does: the line it is listed under
// and what it does. Each is carried out on its own, so one that fails does
// not keep the others from running.
type Action struct {
	Text string
	Run  func(ctx context.Context) error
	// AfterStop: the action works on files the install's running
	// processes write (the data location, Claude Code's global file), so it
	// runs only once they have ended.
	AfterStop bool
	// Last: it runs only once everything before it is done, since it takes away
	// what another run needs to finish that: the records and the command.
	Last bool
}

// Plan is what uninstall does, as a person reads it before the
// question: one sentence of what it does and one of what is kept, and the
// actions it carries out on yes.
type Plan struct {
	Does, Kept string
	Actions    []Action
	// What is what the two sentences say apart from the numbers of services and sessions.
	What string
	// Hand says what goes of nestbox's plugin in sessions opened by hand without a
	// question, as the sentence has it; "" for nothing.
	Hand string
	// Places are those that links of the data location lead to, which a purge
	// leaves as they are; Stays says so, a line for each.
	Places []purging.Place
	Stays  string
}

// Host is what an uninstall needs of the host and of the command that runs it.
type Host struct {
	Layout   layout.Layout
	Platform interface {
		Remove(ctx context.Context) error
		HasBootService() bool
		RemoveBootService(ctx context.Context) error
	}
	Purge  bool     // delete the data too
	Listed []string // the folders listed
	// Rec are the records, which are closed and opened anew between the plan and its end;
	// Rows are those that go when the data stays. RecordsGone: none can be read; During: a
	// switch is under way, or it is not known.
	Rec                 *records.Table
	Rows                []string
	RecordsGone, During bool

	Own          func([]byte) bool // whether a text is one of the entry's own
	StopSessions func(ctx context.Context, db *store.DB, claude string, env []string) error
	// OpenSessions is how many of them run; nil: none.
	OpenSessions func(ctx context.Context, db *store.DB) (int, error)
	// ExtensionServices is how many background services of extensions are on; nil: none.
	ExtensionServices func(ctx context.Context, db *store.DB) (int, error)
	ClaudeEnv         []string
	Contents          func(layout.Layout) error // deletes the data location
	AfterPurge        func()                    // for a test; nil: nothing

	Out, Warn io.Writer
	Tilde     func(path string) string // a path as a person types it

	Hand       handtools.Hand
	HandPlugin func() ccsettings.HandPlugin
	HandUnread error // why it is not known whether the plugin is there
	RemoveHand func(ctx context.Context) error

	Answers     func() answers.Answers
	Entry       func() entryfolder.Folder
	BootOn      func(ctx context.Context) (bool, error)
	KeeperProcs func() stopping.KeeperProcs
	Ending      func() stopping.Install
	Settle      func(ctx context.Context) error // a switch that was cut off
	Open        func(plan Plan) (done func(), err error)
	ToFinish    func(after string) string // how an uninstall that did not finish is finished
	ToPurge     func() string             // the command that deletes the data, once the rest is gone
}

// CarryOut carries out the plan that was confirmed. hand: the plugin goes from sessions
// opened by hand, before anything of nestbox does.
func (h Host) CarryOut(ctx context.Context, plan Plan, hand bool) error {
	if h.RecordsGone {
		fmt.Fprintf(h.Warn, "warning: the records of what install wrote cannot be read, so these may remain in %s: the Remote Control consent and the entry folder's trust\n",
			h.Tilde(h.Layout.GlobalConfig()))
	}
	if h.HandUnread != nil {
		fmt.Fprintf(h.Warn, "warning: %v, so nestbox's tools may stay in sessions opened by hand; run 'claude plugin marketplace remove %s' to remove them\n",
			h.HandUnread, ccsettings.HandMarket)
	}
	var failed []string
	if hand {
		done, err := h.Open(plan)
		if err != nil {
			return err
		}
		if err := h.RemoveHand(ctx); err != nil {
			fmt.Fprintf(h.Warn, "warning: remove nestbox's tools from sessions opened by hand: %v\n", err)
			failed = append(failed, "remove nestbox's tools from sessions opened by hand")
		}
		done()
	}
	before := len(failed) // what the sessions opened by hand load keeps nothing of nestbox
	run := func(a Action) error {
		err := a.Run(ctx)
		if err != nil {
			fmt.Fprintf(h.Warn, "warning: %s: %v\n", a.Text, err)
			failed = append(failed, a.Text)
		}
		return err
	}
	stopped := true
	if run(plan.Actions[0]) != nil {
		// A failed removal may still have stopped everything.
		left, err := h.Ending().StillRunning(ctx, h.KeeperProcs())
		stopped = err == nil && len(left) == 0
	}
	if stopped && !h.Purge { // a switch that began since the last look was cut off by the stop
		if err := h.Settle(ctx); err != nil {
			return fmt.Errorf("uninstall did not finish: %w; %s", err, h.ToFinish(""))
		}
	}
	if stopped {
		done, err := h.Open(plan)
		if err != nil {
			return err
		}
		defer done()
	}
	waiting, left := false, false
	for _, a := range plan.Actions[1:] {
		switch {
		case a.AfterStop && !stopped:
			waiting = true
		case a.Last && len(failed) > before:
			left = true
		default:
			_ = run(a)
		}
	}
	switch {
	case waiting:
		return fmt.Errorf("uninstall did not finish: nestbox did not stop, so nothing was deleted or taken back; %s", h.ToFinish(" once it has stopped"))
	case before > 0 && len(failed) == before:
		return fmt.Errorf("uninstall did not finish: %s; the rest was done; run 'claude plugin marketplace remove %s' to finish it", failed[0], ccsettings.HandMarket)
	case left && h.Purge:
		return fmt.Errorf("uninstall did not finish: %s; your data, or what is left of it, is still in %s; %s", strings.Join(failed, "; "),
			h.Tilde(h.Layout.Data), h.ToFinish(""))
	case left:
		return fmt.Errorf("uninstall did not finish: %s; %s", strings.Join(failed, "; "), h.ToFinish(""))
	case len(failed) > 0:
		return fmt.Errorf("uninstall did not finish: %s; the rest was done; %s", strings.Join(failed, "; "), h.ToFinish(""))
	case plan.Stays != "":
		fmt.Fprint(h.Out, "nestbox is deleted.\n"+plan.Stays)
	case h.Purge:
		fmt.Fprintln(h.Out, "nestbox and its data are deleted.")
	default: // a result line, which stays on standard output though it ends in a hint
		fmt.Fprintln(h.Out, "nestbox is uninstalled. Your data is kept. To delete it, run: "+h.ToPurge())
	}
	return nil
}

// Plan is what uninstall will do on this host, in the order it
// does it, worked out from the records and from what is there now. During a
// switch the settings may be another version's; what the keeper runs says then
// how many services there are.
func (h Host) Plan(ctx context.Context) (Plan, error) {
	lay := h.Layout
	var acts []Action
	add := func(text string, run func(context.Context) error) {
		acts = append(acts, Action{Text: text, Run: run})
	}
	afterStop := func(text string, run func(context.Context) error) {
		acts = append(acts, Action{Text: text, Run: run, AfterStop: true})
	}
	last := func(text string, run func(context.Context) error) {
		acts = append(acts, Action{Text: text, Run: run, AfterStop: true, Last: true})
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
		ps := h.KeeperProcs()
		if err := h.Platform.Remove(ctx); err != nil {
			return err
		}
		return h.Ending().Wait(ctx, ps)
	})
	if sc := lay.Shortcut(); fsx.ShortcutState(sc, lay.Bin()) == fsx.ShortcutOurs {
		removes = append(removes, "the nestbox command")
	}
	removes = append(removes, "its system service")
	bootOff := false
	if h.Platform.HasBootService() {
		on, err := h.BootOn(ctx)
		if err != nil {
			return Plan{}, err
		}
		if on {
			bootOff = true
			add("turn off start at boot: remove its system service (asks for the administrator password)", func(ctx context.Context) error {
				return h.Platform.RemoveBootService(ctx)
			})
		}
	}
	if h.StopSessions != nil { // no service is above them, and they need the executable and the records
		afterStop("end the sessions that nestbox opened", func(ctx context.Context) error {
			if h.Rec.DB == nil {
				return nil
			}
			return h.StopSessions(ctx, h.Rec.DB, h.Hand.Newest(), h.ClaudeEnv)
		})
	}
	for _, t := range []struct{ row, text, what string }{
		{answers.WrittenConsent, "take back the Remote Control consent that install wrote", "the Remote Control consent"},
		{answers.WrittenEntryTrust, "take back the entry folder's trust that install wrote", "the entry folder's trust"},
	} {
		w, ok, err := h.Answers().Read(ctx, t.row)
		if err != nil {
			return Plan{}, err
		}
		if !ok || !w.TakenBack() {
			continue
		}
		row, what := t.row, t.what
		// The list just confirmed says it; the result is told only when a
		// step fails. A running Claude Code writes its global file whole,
		// so it is taken back once the services have ended.
		afterStop(t.text, func(ctx context.Context) error {
			_, err := h.Answers().TakeBack(ctx, row, what)
			return err
		})
	}
	entry, known, err := h.Entry().Place(ctx)
	if err != nil {
		return Plan{}, err
	}
	const keptRest = "the folders' trust, Claude Code settings."
	plan := Plan{Kept: "Kept: your data (" + h.Tilde(lay.Data) + "), " + keptRest}
	deletes := ""
	if h.Purge {
		// What the plugin runs goes too: it is taken out without a question.
		if h.HandPlugin().Any() {
			plan.Hand = "removes nestbox's tools from sessions opened by hand"
		}
		data := h.Tilde(lay.Data)
		plan.Places = purging.Places(lay)
		plan.Stays = purging.Says(plan.Places, lay.Home)
		created := "not created by nestbox"
		entry, why := purging.Entry(plan.Places, entry, h.Own, lay.Home)
		switch {
		case why != "":
			created = why
		case entry.Created && !entry.Whole(lay, h.Own):
			// Nobody made sure that what else is in it is not the user's.
			created, entry = entry.NotWhole(), entry.Shared(h.Own)
		case !entry.Created && !entryplace.OwnText(entry.Path, h.Own):
			entry.ClaudeMD = entryplace.ClaudeMDKept // what is there is not nestbox's text
		}
		plan.Kept = "Kept: " + keptRest
		deletes = data + " and the entry folder " + h.Tilde(entry.Path)
		text := "delete the entry's working folder " + entry.Path
		if !entry.Created {
			text = "remove what nestbox put in the entry's working folder " + entry.Path
			deletes = data
			if entry.ClaudeMD != entryplace.ClaudeMDKept && entryplace.FileThere(filepath.Join(entry.Path, entryplace.ClaudeMDFile)) {
				deletes += " and what nestbox put in " + h.Tilde(entry.Path) + " (" + entryplace.ClaudeMDFile + ")"
			}
			plan.Kept = "Kept: the entry folder " + h.Tilde(entry.Path) + " (" + created + "), " + keptRest
		}
		if !known { // nothing says what of it is nestbox's
			deletes = data
			plan.Kept = "Kept: " + keptRest
			if entryplace.FileThere(entry.Path) {
				plan.Kept = "Kept: the entry folder " + h.Tilde(entry.Path) + " (nothing says that nestbox created it), " + keptRest
			}
			entry.ClaudeMD = entryplace.ClaudeMDKept
		}
		// The records go last: until then a purge that failed or was cut off
		// finds them when it is run again.
		last(text, func(ctx context.Context) error { return h.Entry().Purge(ctx, entry) })
		text = "delete the data location " + lay.Data + " (the records, settings, inbox and extensions go)"
		last(text, func(context.Context) error {
			if h.Rec.DB != nil {
				h.Rec.DB.Close()
			}
			return h.Contents(lay)
		})
		link()
		last(text, func(context.Context) error {
			if err := purging.Rest(lay); err != nil {
				return err
			}
			if h.AfterPurge != nil {
				h.AfterPurge()
			}
			if _, err := os.Lstat(lay.Data); err == nil {
				return fmt.Errorf("%s is there again after it was deleted: a process still writes into it; delete it once nothing of nestbox runs", lay.Data)
			}
			return nil
		})
	} else {
		afterStop("keep the data location "+lay.Data+" (records, settings, inbox), your folders' trust, the Claude Code settings "+
			"written through nestbox and the login", func(ctx context.Context) error {
			names := slices.Clone(h.Rows)
			for row := range mustList(ctx, *h.Rec, sysservice.BootFilePrefix) {
				names = append(names, sysservice.BootFileRow(row))
			}
			if err := h.Entry().Leave(ctx, entry); err != nil {
				return err
			}
			return h.Rec.Delete(ctx, names...)
		})
		link()
	}
	now := h.HandPlugin()
	if !h.Purge && now.Any() && !now.Plugin.Present { // it leads nowhere without nestbox
		plan.Hand = "removes nestbox's marketplace from your Claude Code settings"
	}
	if now.Other != "" {
		plan.Kept += fmt.Sprintf("\nKept: the marketplace %s in Claude Code's settings leads to another nestbox (%s).", ccsettings.HandMarket, h.Tilde(now.Other))
	}
	services := len(h.Listed) + 1
	if h.During {
		folders := 0
		for svc := range h.KeeperProcs().Services {
			if _, ok := svc.Folder(); ok {
				folders++
			}
		}
		services = max(services, folders)
	}
	if h.ExtensionServices != nil && h.Rec.DB != nil {
		if of, err := h.ExtensionServices(ctx, h.Rec.DB); err == nil { // a number alone holds up no uninstall
			services += of
		}
	}
	sessions := 0
	if h.OpenSessions != nil && h.Rec.DB != nil {
		if sessions, err = h.OpenSessions(ctx, h.Rec.DB); err != nil {
			return Plan{}, err
		}
	}
	plan.Does = sentence(services, sessions, removes, bootOff, plan.Hand, deletes)
	plan.What = sentence(0, 0, removes, bootOff, plan.Hand, deletes) + plan.Kept + plan.Stays
	plan.Actions = acts
	return plan, nil
}

// sentence is the one sentence of what uninstall does: the services
// it stops, the sessions that nestbox opened and that end with it, what it removes, start at boot it turns off and, with --purge,
// what it deletes. What it takes
// back of install's own writes is not said: the person did not ask for those
// and keeps nothing by them.
func sentence(services, sessions int, removes []string, bootOff bool, hand, deletes string) string {
	stops := fmt.Sprintf("stops %d services", services)
	if services == 1 {
		stops = "stops 1 service"
	}
	parts := []string{stops}
	switch {
	case sessions == 1:
		parts = append(parts, "ends 1 session that nestbox opened")
	case sessions > 1:
		parts = append(parts, fmt.Sprintf("ends %d sessions that nestbox opened", sessions))
	}
	parts = append(parts, "removes "+stopping.AndList(removes))
	if bootOff {
		parts = append(parts, "turns off start at boot (asks for the administrator password)")
	}
	if hand != "" {
		parts = append(parts, hand)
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

func mustList(ctx context.Context, r records.Table, prefix string) map[string]string {
	m, _ := r.List(ctx, prefix)
	return m
}

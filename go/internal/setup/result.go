package setup

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"nestbox/internal/api"
	"nestbox/internal/releases"
	"nestbox/internal/setup/hostswitch"
	"nestbox/internal/setup/outcome"
	"nestbox/internal/setup/reach"
	"nestbox/internal/switchlog"
)

// errNotDone: a step is not done and keeps nothing after it; it is not recorded,
// so the next install does it. What is left of it stands in the state.
var errNotDone = errors.New("the step is not done yet")

// conclude says how an install stands whose steps have run. quiet: none of them
// had anything to do or to say.
func (st *state) conclude(ctx context.Context, quiet bool) (err error) {
	if st.Unread != nil && st.noLogin == "" {
		defer fmt.Fprintf(st.Warn, "It is not known which nestbox version runs. If it is an earlier one, %s runs from the "+
			"system service's next start, such as after a restart of this host.\n", st.Cfg.Version)
	}
	defer func() {
		if err != nil {
			fmt.Fprint(st.Warn, st.hint) // how the command is found, which the failure's text names
		}
	}()
	defer func() {
		if st.restartLast {
			if err = st.RestartApart(ctx); err != nil {
				err = fmt.Errorf("the new nestbox program is in place but %w; it runs from the system service's next start", err)
			}
		}
	}()
	defer func() {
		if err == nil && st.Switched {
			st.followExtensions(ctx)
		}
	}()
	switch {
	case st.PlatformStarts:
		st.end(outcome.AlreadyInstalled, "nestbox is already installed; the platform starts it.")
		return nil
	case st.late != nil:
		return st.late
	case st.noLogin != "":
		return st.withoutLogin(ctx)
	case quiet: // a rerun that found every step done says so, and how the entry is
		st.end(outcome.AlreadyInstalled, "nestbox is already installed. "+st.entryLine(ctx))
		st.wardenSilent()
		return nil
	case st.entryIs != "":
		st.end(outcome.Installed, "nestbox is installed. Its own folder, the entry, is not online: "+st.entryIs+".")
		if st.entryAgain {
			fmt.Fprintln(st.Warn, "Not done yet: waiting for the entry to come online. 'nestbox install' goes on from there.")
		} else if st.waitEnded {
			st.waitedNoMore("the entry comes")
		}
		return nil
	}
	if st.Switched {
		left, err := st.waitOnline(ctx, st.WereOnline)
		switch {
		case ctx.Err() != nil:
			return interrupted(steps()[0])
		case err != nil:
			return st.silent(err)
		case len(left) > 0:
			st.Report.NotOnline = left
			st.end(outcome.Installed, outcome.NotOnlineLine(left))
			if st.waitEnded {
				st.waitedNoMore("the services come")
			}
			return nil
		}
	}
	if st.Unread != nil || st.Switched && !slices.Contains(st.WereOnline, reach.EntryShort) {
		st.end(outcome.Installed, "nestbox is installed. "+st.entryLine(ctx))
		st.wardenSilent()
		return nil
	}
	// The entry starts with no session, so the app shows it only as a folder of
	// this computer.
	st.Report.Entry = reach.StateOnline
	st.end(outcome.Installed, "nestbox is installed. Its own folder, the entry, is online in the Claude app: Code, Devices, this computer, "+
		filepath.Base(st.Cfg.Layout.Entry)+".")
	if st.firstEntry {
		runAs := st.runAs
		if runAs == "" {
			runAs = "nestbox"
		}
		fmt.Fprintf(st.Warn, "Next: %s add <path>\n", runAs)
	}
	return nil
}

// end prints the result on standard output; progress and hint lines go to
// standard error.
func (st *state) end(how, line string) {
	if st.Cfg.Update {
		from := ""
		if st.Report.From != "" {
			from = " from " + st.Report.From
		}
		line = strings.Replace(line, "nestbox is installed.", "nestbox is updated"+from+" to "+st.Report.Version+".", 1)
	}
	st.Report.Outcome, st.Report.Message = how, line
	fmt.Fprintln(st.Out, line)
	fmt.Fprint(st.Warn, st.hint)
}

// waitedNoMore says of who comes online that it does so without this command.
func (st *state) waitedNoMore(comes string) {
	fmt.Fprintf(st.Warn, "The wait was ended; %s online without it. 'nestbox status' shows how it stands.\n", comes)
}

// withoutLogin is the end of an install of a nestbox that was in place, whose
// login has ended: that is no failure where its warden answers. After a switch
// it names the services that ran before and do not come online for it.
func (st *state) withoutLogin(ctx context.Context) error {
	var before []string
	if st.Switched {
		before = st.WereOnline
	}
	left, err := st.waitOnline(ctx, before)
	if ctx.Err() != nil {
		return interrupted(steps()[0])
	} else if err != nil {
		return st.silent(err)
	}
	if state, _, err := reach.EntryState(ctx, st.Cfg.Warden); err == nil {
		st.Report.Entry = state
	}
	how, line := outcome.AlreadyInstalled, "nestbox is already installed"
	if st.Ran || st.Switched {
		how, line = outcome.Installed, "nestbox is installed"
	}
	if st.Report.NotOnline = left; len(left) > 0 {
		line = strings.TrimSuffix(outcome.NotOnlineLine(left), ".")
	}
	st.end(how, line+". "+st.noLogin)
	return nil
}

// silent is the failure of a version that is in place and whose warden does not
// answer.
func (st *state) silent(err error) error {
	why := err.Error()
	if !errors.Is(err, api.ErrNoWarden) {
		why = "nestbox's background process does not answer: " + why
	}
	return &outcome.SwitchError{From: st.Report.From, To: st.Cfg.Version, Stage: switchlog.StageStart, Code: switchlog.CodeStartFailed,
		Reason: why, InPlace: true, Log: st.Cfg.Layout.KeeperLog(), Err: err}
}

// wardenSilent gives the exit code of an install beside a warden that did not
// answer.
func (st *state) wardenSilent() {
	if st.Unread != nil {
		st.Report.Exit = api.ExitWardenDown
	}
}

// entryLine is the entry's state as a rerun reads it: online, another
// state with its reason, or unknown when the warden does not answer.
func (st *state) entryLine(ctx context.Context) string {
	switch {
	case st.Cfg.Warden == nil:
		return "The entry's state is unknown."
	case errors.Is(st.Unread, api.ErrNoWarden):
		return "The entry's state is unknown: nestbox's background process is not answering yet."
	case st.Unread != nil:
		return "The entry's state is unknown: " + st.Unread.Error() + "."
	}
	state, reason, err := reach.EntryState(ctx, st.Cfg.Warden)
	if err == nil {
		st.Report.Entry = state
	}
	switch {
	case err != nil:
		return "The entry's state is unknown: " + err.Error() + "."
	case reason != "":
		return fmt.Sprintf("The entry is %s (%s).", state, reach.ReasonWords(reason))
	}
	return "The entry is " + state + "."
}

// goesOver is the end of this process after its switch: the program that is in place now
// does the other steps of an install.
func (st *state) goesOver(ctx context.Context) error {
	if v := st.Cfg.Version; (releases.Compare(v, hostswitch.AfterSince) < 0 || st.Cfg.Update) && st.Pending == "" {
		return st.conclude(ctx, false) // it could not say what this one did, or has nothing to do
	}
	own := &outcome.Own{Exe: st.Cfg.Self}
	if j, err := switchlog.Read(st.Cfg.Layout.SwitchJournal()); err == nil && j != nil {
		own.After = &outcome.After{Switch: j.ID, Online: st.WereOnline}
	}
	return own
}

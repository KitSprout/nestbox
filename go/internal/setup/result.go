package setup

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"nestbox/internal/api"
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
	if st.unread != nil && st.noLogin == "" {
		defer fmt.Fprintf(st.warn, "It is not known which nestbox version runs. If it is an earlier one, %s runs from the "+
			"system service's next start, such as after a restart of this host.\n", st.cfg.Version)
	}
	defer func() {
		if err != nil {
			fmt.Fprint(st.warn, st.hint) // how the command is found, which the failure's text names
		}
	}()
	defer func() {
		if st.restartLast {
			if err = st.restartApart(ctx); err != nil {
				err = fmt.Errorf("the new nestbox program is in place but %w; it runs from the system service's next start", err)
			}
		}
	}()
	switch {
	case st.platformStarts:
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
		st.end(outcome.Installed, "nestbox is installed. The entry is not online: "+st.entryIs+".")
		if st.entryAgain {
			fmt.Fprintln(st.warn, "Not done yet: waiting for the entry to come online. 'nestbox install' goes on from there.")
		} else if st.waitEnded {
			st.waitedNoMore("the entry comes")
		}
		return nil
	}
	if st.switched {
		left, err := st.waitOnline(ctx, st.wereOnline)
		switch {
		case ctx.Err() != nil:
			return interrupted(steps()[0])
		case err != nil:
			return st.silent(err)
		case len(left) > 0:
			st.report.NotOnline = left
			st.end(outcome.Installed, outcome.NotOnlineLine(left))
			if st.waitEnded {
				st.waitedNoMore("the services come")
			}
			return nil
		}
	}
	if st.unread != nil || st.switched && !slices.Contains(st.wereOnline, reach.EntryShort) {
		st.end(outcome.Installed, "nestbox is installed. "+st.entryLine(ctx))
		st.wardenSilent()
		return nil
	}
	// The entry starts with no session, so the app shows it only as a folder of
	// this computer.
	st.report.Entry = reach.StateOnline
	st.end(outcome.Installed, "nestbox is installed. The entry is online in the Claude app: Code, Devices, this computer, "+
		filepath.Base(st.cfg.Layout.Entry)+".")
	if st.firstEntry {
		runAs := st.runAs
		if runAs == "" {
			runAs = "nestbox"
		}
		fmt.Fprintf(st.warn, "Next: %s add <path>\n", runAs)
	}
	return nil
}

// end prints the result on standard output; progress and hint lines go to
// standard error.
func (st *state) end(how, line string) {
	if st.cfg.Update {
		from := ""
		if st.report.From != "" {
			from = " from " + st.report.From
		}
		line = strings.Replace(line, "nestbox is installed.", "nestbox is updated"+from+" to "+st.report.Version+".", 1)
	}
	st.report.Outcome, st.report.Message = how, line
	fmt.Fprintln(st.out, line)
	fmt.Fprint(st.warn, st.hint)
}

// waitedNoMore says of who comes online that it does so without this command.
func (st *state) waitedNoMore(comes string) {
	fmt.Fprintf(st.warn, "The wait was ended; %s online without it. 'nestbox status' shows how it stands.\n", comes)
}

// withoutLogin is the end of an install of a nestbox that was in place, whose
// login has ended: that is no failure where its warden answers. After a switch
// it names the services that ran before and do not come online for it.
func (st *state) withoutLogin(ctx context.Context) error {
	var before []string
	if st.switched {
		before = st.wereOnline
	}
	left, err := st.waitOnline(ctx, before)
	if ctx.Err() != nil {
		return interrupted(steps()[0])
	} else if err != nil {
		return st.silent(err)
	}
	if state, _, err := reach.EntryState(ctx, st.cfg.Warden); err == nil {
		st.report.Entry = state
	}
	how, line := outcome.AlreadyInstalled, "nestbox is already installed"
	if st.ran || st.switched {
		how, line = outcome.Installed, "nestbox is installed"
	}
	if st.report.NotOnline = left; len(left) > 0 {
		line = strings.TrimSuffix(outcome.NotOnlineLine(left), ".")
	}
	st.end(how, line+". "+st.noLogin)
	return nil
}

// silent is the failure of a version that is in place and whose warden does not
// answer.
func (st *state) silent(err error) error {
	return &outcome.SwitchError{From: st.report.From, To: st.cfg.Version, Stage: switchlog.StageStart, Code: switchlog.CodeStartFailed,
		Reason: "the warden does not answer: " + err.Error(), InPlace: true, Log: st.cfg.Layout.KeeperLog(), Err: err}
}

// wardenSilent gives the exit code of an install beside a warden that did not
// answer.
func (st *state) wardenSilent() {
	if st.unread != nil {
		st.report.Exit = api.ExitWardenDown
	}
}

// entryLine is the entry's state as a rerun reads it: online, another
// state with its reason, or unknown when the warden does not answer.
func (st *state) entryLine(ctx context.Context) string {
	switch {
	case st.cfg.Warden == nil:
		return "The entry's state is unknown."
	case errors.Is(st.unread, api.ErrNoWarden):
		return "The entry's state is unknown: the warden is not answering yet."
	case st.unread != nil:
		return "The entry's state is unknown: " + st.unread.Error() + "."
	}
	state, reason, err := reach.EntryState(ctx, st.cfg.Warden)
	if err == nil {
		st.report.Entry = state
	}
	switch {
	case err != nil:
		return "The entry's state is unknown: " + err.Error() + "."
	case reason != "":
		return fmt.Sprintf("The entry is %s (%s).", state, reach.ReasonWords(reason))
	}
	return "The entry is " + state + "."
}

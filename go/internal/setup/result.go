package setup

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/clock"
	"nestbox/internal/extform"
	"nestbox/internal/extform/brought"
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
	defer func() {
		if err == nil && st.switched {
			st.followExtensions(ctx)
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

// followExtensions says what becomes of the extensions that the version switched to does not
// run, which the warden updates by itself, and leaves those in the report that still rest.
func (st *state) followExtensions(ctx context.Context) {
	j, err := switchlog.Read(st.cfg.Layout.SwitchJournal())
	if err != nil || j == nil || j.Result == nil || j.Result.Outcome != switchlog.OutcomeDone || st.cfg.Warden == nil {
		return
	}
	var names []string
	for _, x := range j.Extensions {
		names = append(names, x.Name)
	}
	follow := brought.Follow{Clock: st.cfg.Clock, Switch: j.ID, Say: func(line string) { fmt.Fprintln(st.warn, line) },
		Ask:   func() (api.Response, error) { return st.askAfterSwitch(ctx) },
		Pause: func(d time.Duration) bool { return clock.Sleep(ctx, st.cfg.Clock, d) == nil }}
	for _, b := range follow.Rows(names) {
		if b.Runs {
			st.report.Extensions = slices.DeleteFunc(st.report.Extensions, func(x switchlog.Extension) bool { return x.Name == b.Name })
		}
	}
}

func (st *state) askAfterSwitch(ctx context.Context) (api.Response, error) {
	req, err := api.NewRequest(extform.OpAfterSwitch, "install", nil)
	if err != nil {
		return api.Response{}, err
	}
	return st.cfg.Warden.Call(ctx, req)
}

// waitForExtensions waits, before nestbox is removed, for the extensions that a change
// prepares or switches now: cut off, an extension is left between two versions.
func (st *state) waitForExtensions(ctx context.Context) {
	if st.cfg.Warden == nil {
		return
	}
	said := false
	for began := st.cfg.Clock.Now(); st.cfg.Clock.Now().Sub(began) < settleWait; said = true {
		a, ok := brought.Read(st.askAfterSwitch(ctx))
		if !ok || len(a.Changing) == 0 {
			return
		}
		if !said {
			fmt.Fprintf(st.warn, "Waiting for a change of these extensions to end: %s.\n", strings.Join(a.Changing, ", "))
		}
		if clock.Sleep(ctx, st.cfg.Clock, followPoll) != nil {
			return
		}
	}
}

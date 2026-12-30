package setup

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/clock"
	"nestbox/internal/extform"
	"nestbox/internal/extform/brought"
	"nestbox/internal/switchlog"
)

// followExtensions says what becomes of the extensions that the version switched to does not
// run, which the warden updates by itself, and leaves those in the report that still rest.
func (st *state) followExtensions(ctx context.Context) {
	j, err := switchlog.Read(st.Cfg.Layout.SwitchJournal())
	if err != nil || j == nil || j.Result == nil || j.Result.Outcome != switchlog.OutcomeDone || st.Cfg.Warden == nil {
		return
	}
	var names []string
	for _, x := range j.Extensions {
		names = append(names, x.Name)
	}
	follow := brought.Follow{Clock: st.Cfg.Clock, Switch: j.ID, Say: func(line string) { fmt.Fprintln(st.Warn, line) },
		Ask:   func() (api.Response, error) { return st.askAfterSwitch(ctx) },
		Pause: func(d time.Duration) bool { return clock.Sleep(ctx, st.Cfg.Clock, d) == nil }}
	for _, b := range follow.Rows(names) {
		if b.Runs {
			st.Report.Extensions = slices.DeleteFunc(st.Report.Extensions, func(x switchlog.Extension) bool { return x.Name == b.Name })
		}
	}
}

func (st *state) askAfterSwitch(ctx context.Context) (api.Response, error) {
	req, err := api.NewRequest(extform.OpAfterSwitch, "install", nil)
	if err != nil {
		return api.Response{}, err
	}
	return st.Cfg.Warden.Call(ctx, req)
}

// changeWait is how long an uninstall waits for such a change, changePoll how often it asks.
const (
	changeWait = 2 * time.Minute
	changePoll = 500 * time.Millisecond
)

// waitForExtensions waits, before nestbox is removed, for the extensions that a change
// prepares or switches now: cut off, an extension is left between two versions.
func (st *state) waitForExtensions(ctx context.Context) {
	if st.Cfg.Warden == nil {
		return
	}
	said := false
	for began := st.Cfg.Clock.Now(); st.Cfg.Clock.Now().Sub(began) < changeWait; said = true {
		a, ok := brought.Read(st.askAfterSwitch(ctx))
		if !ok || len(a.Changing) == 0 {
			return
		}
		if !said {
			fmt.Fprintf(st.Warn, "Waiting for a change of these extensions to end: %s.\n", strings.Join(a.Changing, ", "))
		}
		if clock.Sleep(ctx, st.Cfg.Clock, changePoll) != nil {
			return
		}
	}
}

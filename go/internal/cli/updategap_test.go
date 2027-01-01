package cli

import (
	"strings"
	"testing"

	"nestbox/internal/api"
	"nestbox/internal/layout"
	"nestbox/internal/switchlog"
)

// updatingAt is an update by itself to 0.5.0 whose warden is not there yet.
func updatingAt(through int) *switchlog.Journal {
	j := switchAt(switchlog.KindRolling, rolling[:through]...)
	j.Caller = switchlog.CallerAutomatic
	return j
}

// Typed between the wardens of two versions the command waits for the next one and follows
// the update, with the words that following has.
func TestUpdateTypedBetweenTwoWardensFollowsTheUpdate(t *testing.T) {
	const already = "Claude Code is not checked (off); nestbox is already being updated to 0.5.0."
	const warden, rest = "Starting the background process of nestbox 0.5.0...\n", already + "\nRestarting the services on nestbox 0.5.0...\nChanging to nestbox 0.5.0; all services restart...\n" +
		"Starting nestbox 0.5.0...\nnestbox is updated from 0.4.1 to 0.5.0.\n"
	const waiting = "Waiting for nestbox to answer.\n"
	for name, c := range map[string]struct {
		gap  int
		want string
	}{
		"for a moment": {3, warden + rest},
		"for longer":   {30, warden + waiting + rest},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			o := runOf{alone: true, gap: c.gap, before: func(l layout.Layout) { writes(t, map[int]*switchlog.Journal{1: updatingAt(3)})(l, 1) },
				now:   `{"text":"` + already + `","claude_code":{"checking":false},"nestbox":{"checking":false}}`,
				steps: []func() (api.Response, error){is(started), is(`{}`)},
				journal: func(l layout.Layout, step int) {
					if step == 1 {
						j := withEnd(updatingAt(6), switchlog.OutcomeDone, "", "")
						writes(t, map[int]*switchlog.Journal{1: j})(l, 1)
					}
				}}
			res, u := o.run(t)
			if res.code != 0 || res.out != c.want || res.err != "" || u.runs != c.gap+1 {
				t.Errorf("asked %d times: exit %d, %s\nsaid\n%s\nwant\n%s", u.runs, res.code, res.err, res.out, c.want)
			}
			o.args = []string{"--json"}
			res, _ = o.run(t)
			if a := answerOf(t, res); res.code != 0 || a.Outcome != "done" || a.From != "0.4.1" || a.To != "0.5.0" || !strings.Contains(res.err, warden) {
				t.Errorf("as JSON: %+v, %+v", a, res)
			}
		})
	}
}

// An update that ends before a warden is there is told as it ended, and none is asked for anew.
func TestUpdateTypedBetweenTwoWardensSaysHowTheUpdateEnded(t *testing.T) {
	o := runOf{alone: true, gap: 100, before: func(l layout.Layout) { writes(t, map[int]*switchlog.Journal{1: updatingAt(3)})(l, 1) },
		onGap: func(l layout.Layout, n int) {
			writes(t, map[int]*switchlog.Journal{4: withEnd(updatingAt(3), switchlog.OutcomeReturned, "no_hello", "it said nothing")})(l, n)
		}, steps: []func() (api.Response, error){is(`{}`)}}
	res, u := o.run(t)
	if res.code != 1 || res.err != "error: nestbox was not updated to 0.5.0: starting its background process failed (warden): it said nothing. nestbox 0.4.1 runs again\n" || u.runs != 4 {
		t.Errorf("asked %d times: %+v", u.runs, res)
	}
}

// The wait has an end: that of a stage which takes too long. A switch that nothing drives is
// not waited for at all, and an install that is under way is not told as an update.
//
//gate:slow the command waits for 20 minutes of the test's clock
func TestUpdateTypedBetweenTwoWardensDoesNotWaitForEver(t *testing.T) {
	undriven := updatingAt(3)
	undriven.Driver = nil
	byInstall := switchAt(switchlog.KindRolling, rolling[:5]...)
	byInstall.Caller = switchlog.CallerInstall
	for name, c := range map[string]struct {
		journal *switchlog.Journal
		out     string
		says    string
		once    bool
	}{
		"an update":  {updatingAt(3), "Starting the background process of nestbox 0.5.0...\nWaiting for nestbox to answer.\n", "nestbox is updating to 0.5.0 (warden)", false},
		"an install": {byInstall, "Waiting for nestbox to answer.\n", "nestbox is updating to 0.5.0 (keeper)", false},
		"not driven": {undriven, "", "nothing drives it", true},
		"no switch":  {nil, "", "not running", true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			o := runOf{alone: true, gap: 1 << 20, steps: []func() (api.Response, error){gone}, before: func(l layout.Layout) {
				if c.journal != nil {
					writes(t, map[int]*switchlog.Journal{1: c.journal})(l, 1)
				}
			}}
			res, u := o.run(t)
			if res.code != api.ExitWardenDown || res.out != c.out || !strings.Contains(res.err, c.says) || (u.runs == 1) != c.once || u.runs > 1300 {
				t.Errorf("asked %d times: %+v", u.runs, res)
			}
		})
	}
}

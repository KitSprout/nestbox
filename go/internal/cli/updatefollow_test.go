package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/cli/console"
	"nestbox/internal/clock"
	"nestbox/internal/clocktest"
	"nestbox/internal/coretest"
	"nestbox/internal/extform"
	"nestbox/internal/layout"
	"nestbox/internal/proc"
	"nestbox/internal/switchlog"
)

// updates is a warden that follows an update by a script: each request to
// follow takes the next step.
type updates struct {
	*warden
	mu        sync.Mutex // of what follows: the command leaves a request behind where it goes on without it
	steps     []func() (api.Response, error)
	next      int
	after     []extform.Brought
	cancelled bool // what a cancel answers
	away      int  // how many cancels find no warden
	cancels   int
	now       string            // the answer of update_run
	gap       int               // how many of the first requests for the update find no warden, as those for the versions meanwhile
	onGap     func(int)         // called at each of them, counted from 1
	runs      int               // the requests for the update
	versions  []api.VersionForm // the answers of version_show, the last one for good
}

func (u *updates) Call(req api.Request) (api.Response, error) {
	switch req.Op {
	case "update_run":
		u.runs++
		if u.runs <= u.gap {
			if u.onGap != nil {
				u.onGap(u.runs)
			}
			return gone()
		}
		return api.Response{V: 1, OK: true, Data: json.RawMessage(u.now)}, nil
	case "update_follow":
		return u.step()()
	case "extension_after_switch":
		return api.Reply(extform.AfterSwitch{Switch: "sw-2", Over: true, Rows: u.after})
	case "version_show":
		if u.runs < u.gap {
			return gone()
		}
		return api.Reply(u.shown())
	case "update_cancel":
		u.mu.Lock()
		defer u.mu.Unlock()
		if u.cancels++; u.cancels <= u.away {
			return gone()
		}
		return api.Reply(map[string]bool{"cancelled": u.cancelled})
	}
	return u.warden.Call(req)
}

// step is the next one, the last one for good.
func (u *updates) step() func() (api.Response, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	i := min(u.next, len(u.steps)-1)
	u.next++
	return u.steps[i]
}

func (u *updates) shown() api.VersionForm {
	u.mu.Lock()
	defer u.mu.Unlock()
	v := u.versions[0]
	if len(u.versions) > 1 {
		u.versions = u.versions[1:]
	}
	return v
}

const nowAnswer = `{"text":"Claude Code is being checked for a new version; nestbox is being checked for a new version.",` +
	`"claude_code":{"checking":true},"nestbox":{"checking":true}}`

// is a step that gives a state.
func is(state string) func() (api.Response, error) {
	return func() (api.Response, error) { return api.Response{V: 1, OK: true, Data: json.RawMessage(state)}, nil }
}

func gone() (api.Response, error) {
	return api.Response{}, &api.Error{Code: console.CodeWardenDown, Exit: api.ExitWardenDown, Message: "nestbox's background process is not running."}
}

// versionsAt is how the versions stand with these two in use, both up to date but for change.
func versionsAt(nestbox, claude string, change func(*api.VersionForm)) api.VersionForm {
	up := api.KindVersions{Outcome: api.OutcomeUpToDate}
	v := api.VersionForm{Nestbox: &api.NestboxVersions{Version: nestbox, KindVersions: up}, ClaudeCode: &api.ClaudeVersions{Version: claude, KindVersions: up}}
	if change != nil {
		change(&v)
	}
	return v
}

type runOf struct {
	steps     []func() (api.Response, error)
	after     []extform.Brought // what became of the extensions that rested
	cancelled bool
	away      int
	now       string            // the answer of update_run; "" for nowAnswer
	versions  []api.VersionForm // nil for 0.4.1, up to date
	sig       os.Signal         // sent at the step sigAt, counted from 1
	sigAt     int
	journal   func(l layout.Layout, step int) // called before each step
	before    func(layout.Layout)             // called before the command
	args      []string
	gap       int
	onGap     func(layout.Layout, int)
	alone     bool // the command waits with one timer at a time, as during the switch
}

func (o runOf) run(t *testing.T) (result, *updates) {
	t.Helper()
	w := newWarden(t)
	u := &updates{warden: w, cancelled: o.cancelled, away: o.away, now: nowAnswer, versions: o.versions, after: o.after}
	if u.gap = o.gap; o.onGap != nil {
		u.onGap = func(n int) { o.onGap(w.h.Layout, n) }
	}
	if o.now != "" {
		u.now = o.now
	}
	if u.versions == nil {
		u.versions = []api.VersionForm{versionsAt("0.4.1", "2.1.358", nil)}
	}
	sigs := make(chan os.Signal, 1)
	block := make(chan struct{})
	t.Cleanup(func() { close(block) })
	var sent atomic.Bool
	for i, s := range o.steps {
		u.steps = append(u.steps, func() (api.Response, error) {
			if o.journal != nil {
				o.journal(w.h.Layout, i+1)
			}
			if o.sig != nil && i+1 == o.sigAt && sent.CompareAndSwap(false, true) {
				sigs <- o.sig
				<-block // the warden has nothing new
			}
			return s()
		})
	}
	if o.before != nil {
		o.before(w.h.Layout)
	}
	timers := 2
	if o.alone {
		timers = 1
	}
	clk, stop := clocktest.PumpedOf(timers)
	defer stop()
	var out, errOut safeBuffer
	env := console.Env{Decls: w.h.W.Declarations(), Client: u, Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errOut, Terminal: true,
		Zone: time.UTC, Clock: clk, Layout: w.h.Layout, Signals: func() (<-chan os.Signal, func()) { return sigs, func() {} }}
	code := Run(env, append([]string{"update"}, o.args...))
	return result{code, out.String(), errOut.String()}, u
}

// claudeNot is nowAnswer where Claude Code's check was not started.
var claudeNot = strings.Replace(nowAnswer, `"claude_code":{"checking":true}`, `"claude_code":{"checking":false}`, 1)

const (
	alone     = "The update is cancelled; nestbox was not changed.\n"
	cancelled = "The update is cancelled; nestbox was not changed. A new Claude Code is still taken.\n"
	said      = "Claude Code is being checked for a new version; nestbox is being checked for a new version.\n"
	upToDate  = "Claude Code 2.1.358 is up to date.\n"
	goesOnBy  = "The update goes on without this command.\n"

	checking = `{"seq":1,"state":"checking"}`
	going    = `{"seq":2,"state":"going","to":"0.5.0","switch":"sw-2"}`
	started  = `{"seq":9,"state":"ended","to":"0.5.0","switch":"sw-2","begun":true,"outcome":"started"}`
)

// switchAt is a journal of the update to 0.5.0 that has gone through these stages.
func switchAt(kind string, through ...string) *switchlog.Journal {
	self := switchlog.Self(proc.System())
	j := &switchlog.Journal{ID: "sw-2", Caller: switchlog.CallerUpdate, Kind: kind, From: "0.4.1", To: "0.5.0", OnFailure: switchlog.OnFailureReturn, Driver: &self}
	for i, s := range through {
		j.Begin(s, time.Unix(int64(1_800_000_000+i), 0))
	}
	return j
}

func withEnd(j *switchlog.Journal, outcome, code, detail string) *switchlog.Journal {
	j.End(outcome, code, detail, time.Unix(1_800_000_100, 0))
	return j
}

// writes has the journals stand before the steps they are given for.
func writes(t *testing.T, at map[int]*switchlog.Journal) func(layout.Layout, int) {
	return func(l layout.Layout, step int) {
		if j := at[step]; j != nil {
			if err := switchlog.Write(l.SwitchJournal(), j); err != nil {
				t.Error(err)
			}
		}
	}
}

func answerOf(t *testing.T, res result) (u api.UpdateResult) {
	t.Helper()
	if err := json.Unmarshal([]byte(res.out), &u); err != nil {
		t.Fatalf("standard output is not one object: %v\n%s", err, res.out)
	}
	return u
}

var rolling = []string{switchlog.StageFetch, switchlog.StageCheck, switchlog.StageWarden, switchlog.StageServices, switchlog.StageKeeper, switchlog.StageStart}

// The command says each stage as it begins, by the journal, and ends with the result,
// also where the warden is away meanwhile.
func TestUpdateRunFollowsAnUpdateToItsEnd(t *testing.T) {
	o := runOf{
		alone: true,
		steps: []func() (api.Response, error){is(checking), is(going),
			is(`{"seq":3,"state":"going","to":"0.5.0","switch":"sw-2","lines":["Waiting for the backup to end."]}`),
			is(`{"seq":4,"state":"going","to":"0.5.0","switch":"sw-2","begun":true,"lines":["Waiting for the backup to end.","Working now and interrupted by the update: web."],"extensions":[{"name":"notes","version":"1.2.0","problems":["p","q"]}]}`),
			gone, gone, is(`{"state":"","claude_checking":false}`)},
		versions: []api.VersionForm{versionsAt("0.4.1", "2.1.358", nil), versionsAt("0.5.0", "2.1.358", nil)},
		journal: writes(t, map[int]*switchlog.Journal{2: switchAt(switchlog.KindRolling, rolling[:1]...), 3: switchAt(switchlog.KindRolling, rolling[:2]...),
			6: withEnd(switchAt(switchlog.KindRolling, rolling...), switchlog.OutcomeDone, "", "")}),
	}
	res, _ := o.run(t)
	want := said + "Downloading nestbox 0.5.0...\nChecking this host for nestbox 0.5.0...\nWaiting for the backup to end.\n" +
		"Working now and interrupted by the update: web.\nStarting the background process of nestbox 0.5.0...\nTrying nestbox 0.5.0 in one folder first...\n" +
		"Changing to nestbox 0.5.0; all services restart...\nStarting nestbox 0.5.0...\nnestbox is updated from 0.4.1 to 0.5.0.\n" + upToDate
	for _, l := range strings.SplitAfter(want, "\n") {
		if strings.Count(res.out, l) != 1 && l != "" {
			t.Errorf("%q is there %d times", l, strings.Count(res.out, l))
		}
	}
	if res.code != 0 || !strings.HasSuffix(res.out, "nestbox is updated from 0.4.1 to 0.5.0.\n"+upToDate) || res.err != "" {
		t.Errorf("%+v", res)
	}

	o.args = []string{"--json"}
	o.after = []extform.Brought{{Name: "notes", Text: "notes stays."}}
	res, _ = o.run(t)
	if u := answerOf(t, res); len(u.Extensions) != 1 || u.Message != "nestbox is updated from 0.4.1 to 0.5.0. notes stays." || res.code != 0 {
		t.Errorf("an extension that stays: %+v", u)
	}
	o.after = []extform.Brought{{Name: "notes", Runs: true, Text: "notes runs again."}}
	res, _ = o.run(t)
	if u := answerOf(t, res); len(u.Extensions) != 0 || u.Message != "nestbox is updated from 0.4.1 to 0.5.0. notes runs again." || res.code != 0 {
		t.Errorf("an extension that was updated: %+v", u)
	}
	o.after = nil
	res, _ = o.run(t)
	u := answerOf(t, res)
	if res.code != 0 || u.Outcome != "done" || u.From != "0.4.1" || u.To != "0.5.0" || u.Message != "nestbox is updated from 0.4.1 to 0.5.0." || u.Code != "" || u.Stage != "" ||
		!reflect.DeepEqual(u.Extensions, []api.ResultExtension{{Name: "notes", Version: "1.2.0", Reason: "p; q"}}) || u.Notes == nil ||
		u.ClaudeCode != (api.ClaudeResult{From: "2.1.358", Outcome: "up_to_date"}) || !strings.Contains(res.out, `"schema": 4`) || !strings.Contains(res.err, "Waiting for the backup") {
		t.Errorf("as JSON: %+v\n%+v", u, res)
	}
}

// An update that converts ends with what the user is to know of it.
func TestUpdateRunEndsWithWhatAConversionCouldNotKeep(t *testing.T) {
	o := runOf{
		steps: []func() (api.Response, error){is(going), is(started), is(`{}`)},
		journal: func(l layout.Layout, step int) {
			writes(t, map[int]*switchlog.Journal{2: withEnd(switchAt(switchlog.KindConversion, "fetch", "check", "backup", "convert", "keeper", "start"), switchlog.OutcomeDone, "", "")})(l, step)
			if step == 1 {
				if err := switchlog.WriteRecord(l, clock.Real(), "sw-2", "0.5.0", []switchlog.Line{{What: "rules", Text: "A rule names a former tool.", Entry: "r", Tell: true}, {What: "x", Text: "Not told.", Entry: "y"}}); err != nil {
					t.Error(err)
				}
			}
		},
	}
	res, _ := o.run(t)
	if res.code != 0 || !strings.HasSuffix(res.out, "nestbox is updated from 0.4.1 to 0.5.0.\nA rule names a former tool.\n"+upToDate) ||
		!strings.Contains(res.out, "Copying the stored data before nestbox 0.5.0 converts it...\nConverting the stored data for nestbox 0.5.0...\n") {
		t.Errorf("%+v", res)
	}
	o.args = []string{"--json"}
	res, _ = o.run(t)
	if u := answerOf(t, res); !slices.Equal(u.Notes, []string{"A rule names a former tool."}) {
		t.Errorf("%+v", u)
	}
}

func TestUpdateRunSaysHowAnUpdateFailed(t *testing.T) {
	for name, c := range map[string]struct {
		journal *switchlog.Journal
		want    string
	}{
		"went back": {withEnd(switchAt(switchlog.KindRolling, rolling...), switchlog.OutcomeReturned, switchlog.CodeStartFailed, "the service of web did not come online."),
			"nestbox was not updated to 0.5.0: starting it failed (start): the service of web did not come online. nestbox 0.4.1 runs again"},
		"refused": {withEnd(switchAt(switchlog.KindRolling, rolling[:3]...), switchlog.OutcomeFailed, "file_refused", ""),
			"nestbox was not updated to 0.5.0: starting its background process failed (warden): file refused. nestbox 0.4.1 runs on"},
		"never got to the keeper": {withEnd(switchAt(switchlog.KindRolling, rolling[:3]...), switchlog.OutcomeFailed, switchlog.CodeCutOff, "nestbox restarted before it began"),
			"the update to 0.5.0 was dropped: nestbox restarted before it began"},
	} {
		o := runOf{steps: []func() (api.Response, error){is(going), is(started), is(`{}`)}, journal: writes(t, map[int]*switchlog.Journal{2: c.journal})}
		res, _ := o.run(t)
		if res.code != 1 || res.err != "error: "+c.want+"\n" || !strings.Contains(res.out, upToDate) {
			t.Errorf("%s: %+v", name, res)
		}
		o.args = []string{"--json"}
		res, _ = o.run(t)
		r := c.journal.Result
		if u := answerOf(t, res); res.code != 1 || u.Outcome != r.Outcome || u.Stage != r.Stage || u.Code != r.Code || u.Detail == "" || u.To != "0.5.0" || u.Message != c.want+"." {
			t.Errorf("%s, as JSON: %+v, %+v", name, u, res)
		}
	}
	// Before the switch the warden says it, and there may be no version to name.
	for step, want := range map[string]string{
		`{"seq":2,"state":"ended","outcome":"failed","code":"check_failed","error":"The check for a new nestbox failed: no route."}`:                            "the check for a new nestbox failed: no route",
		`{"seq":3,"state":"ended","to":"0.5.0","outcome":"failed","code":"no_space","error":"nestbox 0.5.0 needs 1.2 GB free to update, and 0.8 GB are free."}`: "nestbox 0.5.0 needs 1.2 GB free to update, and 0.8 GB are free",
		`{"seq":3,"state":"ended","outcome":"failed","code":"unsigned","error":"nestbox 0.5.0 was refused (unsigned)."}`:                                        "nestbox 0.5.0 was refused (unsigned)",
	} {
		o := runOf{steps: []func() (api.Response, error){is(step)}}
		if res, _ := o.run(t); res.code != 1 || res.err != "error: "+want+"\n" {
			t.Errorf("%+v, want %q", res, want)
		}
		o.args = []string{"--json"}
		res, _ := o.run(t)
		if u := answerOf(t, res); res.code != 1 || u.Outcome != "failed" || u.Code == "" || !strings.EqualFold(u.Message, want+".") {
			t.Errorf("as JSON: %+v, %+v", u, res)
		}
	}
}

// With nothing newer the command says so, of both programs, once Claude Code's check has
// ended too.
func TestUpdateRunSaysThatThereIsNothingNewer(t *testing.T) {
	none := `{"seq":2,"state":"none","claude_checking":%v}`
	o := runOf{alone: true, steps: []func() (api.Response, error){is(checking), is(fmt.Sprintf(none, true)), is(fmt.Sprintf(none, true)), is(fmt.Sprintf(none, false))}}
	res, u := o.run(t)
	if res.code != 0 || res.out != said+"nestbox 0.4.1 is up to date.\n"+upToDate || res.err != "" || u.next != 4 {
		t.Errorf("%+v after %d requests", res, u.next)
	}
	o.args = []string{"--json"}
	res, _ = o.run(t)
	if u := answerOf(t, res); res.code != 0 || u.Outcome != "up_to_date" || u.Message != "nestbox 0.4.1 is up to date." || u.From != "0.4.1" || u.To != "" {
		t.Errorf("as JSON: %+v", u)
	}

	o = runOf{steps: []func() (api.Response, error){is(`{}`)}, now: `{"text":"nestbox is not checked (this build has no release key).","nestbox":{"checking":false,"reason":"no_release_key"}}`,
		versions: []api.VersionForm{versionsAt("0.4.1", "", func(v *api.VersionForm) {
			v.Nestbox.Outcome, v.Nestbox.Reason = api.OutcomeNotChecked, api.ReasonNoKey
		})}}
	if res, _ = o.run(t); res.code != 0 || res.err != "" || res.out != "nestbox is not checked (this build has no release key).\n" {
		t.Errorf("a build that does not check: %+v", res)
	}
	o.args = []string{"--json"}
	res, _ = o.run(t)
	if u := answerOf(t, res); res.code != 0 || u.Outcome != "not_checked" || u.Code != "" || u.Message != "nestbox is not checked (this build has no release key)." {
		t.Errorf("a build that does not check, as JSON: %+v", u)
	}
}

func TestUpdateRunSaysHowClaudeCodeStands(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*api.VersionForm)
		now    string // the version in use by then
		text   string
		result api.ClaudeResult
		code   int
	}{
		"on its way": {func(v *api.VersionForm) {
			v.ClaudeCode.Outcome, v.ClaudeCode.Switch = api.OutcomeSwitching, &api.SwitchUnderWay{To: "2.1.400", Stage: "canary", WaitingFor: "idle"}
		}, "2.1.358", "Claude Code 2.1.358: switching to 2.1.400: trying it in one folder first.", api.ClaudeResult{From: "2.1.358", To: "2.1.400", Outcome: "switching"}, 0},
		"in use": {nil, "2.1.400", "Claude Code 2.1.400 is up to date.", api.ClaudeResult{From: "2.1.358", To: "2.1.400", Outcome: "done"}, 0},
		"its check failed": {func(v *api.VersionForm) { v.ClaudeCode.Outcome = api.OutcomeCheckFailed }, "2.1.358", "Claude Code 2.1.358: last check failed.",
			api.ClaudeResult{From: "2.1.358", Outcome: "check_failed"}, 1},
		"refused": {func(v *api.VersionForm) {
			v.ClaudeCode.Outcome, v.ClaudeCode.Reason, v.ClaudeCode.Available = api.OutcomeRefused, "bad_signature", "2.1.400"
		}, "2.1.358", "Claude Code 2.1.358: 2.1.400 refused: its signature is wrong.", api.ClaudeResult{From: "2.1.358", Outcome: "refused"}, 1},
		"below the user's own minimum": {func(v *api.VersionForm) {
			v.ClaudeCode.Outcome, v.ClaudeCode.Reason, v.ClaudeCode.Available = api.OutcomeRefused, api.ReasonBelowMinimum, "2.1.400"
		}, "2.1.358", "Claude Code 2.1.358: 2.1.400 refused: below the minimum version in Claude Code's settings.", api.ClaudeResult{From: "2.1.358", Outcome: "refused"}, 0},
	} {
		o := runOf{steps: []func() (api.Response, error){is(`{"seq":2,"state":"none"}`)}, versions: []api.VersionForm{versionsAt("0.4.1", "2.1.358", nil), versionsAt("0.4.1", c.now, c.change)}}
		res, _ := o.run(t)
		if res.code != c.code || c.code == 0 && !strings.Contains(res.out, c.text+"\n") || c.code != 0 && res.err != "error: "+strings.TrimSuffix(c.text, ".")+"\n" || !strings.Contains(res.out, "nestbox 0.4.1 is up to date.\n") {
			t.Errorf("%s: %+v", name, res)
		}
		o.args = []string{"--json"}
		res, _ = o.run(t)
		if u := answerOf(t, res); res.code != c.code || u.ClaudeCode != c.result || u.Outcome != "up_to_date" || u.Code != "" || !strings.HasPrefix(u.Message, "nestbox 0.4.1 is up to date.") || (c.code != 0) != strings.HasSuffix(u.Message, c.text) {
			t.Errorf("%s, as JSON: %+v", name, u)
		}
	}
}

// A warden that is away for more than a moment is told of once.
func TestUpdateRunSaysThatItWaitsForAWardenThatIsAway(t *testing.T) {
	const waits = "Waiting for nestbox to answer.\n"
	for away, want := range map[int]int{3: 0, 12: 1} {
		steps := []func() (api.Response, error){is(going)}
		for range 2 {
			for range away {
				steps = append(steps, gone)
			}
			steps = append(steps, is(going))
		}
		res, _ := runOf{steps: append(steps, is(`{"seq":3,"state":"none"}`))}.run(t)
		if res.code != 0 || strings.Count(res.out, waits) != want {
			t.Errorf("away for %d s, twice: %+v", away, res)
		}
	}
	res, _ := runOf{steps: []func() (api.Response, error){is(going), is(going)}, sig: os.Interrupt, sigAt: 2, cancelled: true, away: 10}.run(t)
	if res.code != 1 || !strings.HasSuffix(res.out, waits+cancelled) {
		t.Errorf("while it is to be cancelled: %+v", res)
	}
	res, _ = runOf{steps: []func() (api.Response, error){is(going), gone}}.run(t) // no journal, and no warden comes back
	if res.code != api.ExitWardenDown || !strings.Contains(res.err, "not running") {
		t.Errorf("for good: %+v", res)
	}
}

func TestCtrlCCancelsTheUpdateUntilTheSwitchBegins(t *testing.T) {
	quiet, begun := is(going), is(`{"seq":3,"state":"going","to":"0.5.0","switch":"sw-2","begun":true}`)
	res, u := runOf{steps: []func() (api.Response, error){quiet, quiet}, sig: os.Interrupt, sigAt: 2, cancelled: true}.run(t)
	if res.code != 1 || !strings.HasSuffix(res.out, cancelled) || res.err != "" || u.cancels != 1 {
		t.Errorf("before: %+v, %d cancels", res, u.cancels)
	}
	// Claude Code is taken all the same only where this command had it checked.
	for now, want := range map[string]string{nowAnswer: cancelled, claudeNot: alone} {
		o := runOf{steps: []func() (api.Response, error){quiet, quiet}, sig: os.Interrupt, sigAt: 2, cancelled: true, now: now}
		if res, _ = o.run(t); res.code != 1 || !strings.HasSuffix(res.out, "\n"+want) {
			t.Errorf("%+v, want %q", res, want)
		}
		o.args = []string{"--json"}
		res, _ = o.run(t)
		if a := answerOf(t, res); res.code != 1 || a.Outcome != "failed" || a.Code != "cancelled" || a.To != "0.5.0" || a.Message != strings.TrimSpace(want) || a.ClaudeCode.From != "2.1.358" {
			t.Errorf("as JSON: %+v, %+v", a, res)
		}
	}
	res, u = runOf{steps: []func() (api.Response, error){begun, begun}, sig: os.Interrupt, sigAt: 2}.run(t)
	if res.code != 0 || !strings.HasSuffix(res.out, goesOnBy) || u.cancels != 0 {
		t.Errorf("after: %+v, %d cancels", res, u.cancels)
	}
	// It began between the last answer and the signal, or the keeper has it by now.
	for _, then := range []func() (api.Response, error){begun, is(started)} {
		res, u = runOf{steps: []func() (api.Response, error){quiet, quiet, then}, sig: os.Interrupt, sigAt: 2}.run(t)
		if res.code != 0 || !strings.HasSuffix(res.out, goesOnBy) || u.cancels != 1 {
			t.Errorf("just begun: %+v, %d cancels", res, u.cancels)
		}
	}
	// While the warden is away: it is asked again until it is back, or for a while.
	res, u = runOf{steps: []func() (api.Response, error){quiet, gone, gone}, sig: os.Interrupt, sigAt: 3, cancelled: true, away: 2}.run(t)
	if res.code != 1 || !strings.HasSuffix(res.out, cancelled) || u.cancels != 3 {
		t.Errorf("a warden that comes back: %+v, %d cancels", res, u.cancels)
	}
	res, u = runOf{steps: []func() (api.Response, error){quiet, gone, gone}, sig: os.Interrupt, sigAt: 3, away: 1000}.run(t)
	if res.code != 1 || res.err != "error: the update could not be cancelled; it may go on\n" || u.cancels < 5 {
		t.Errorf("a warden that does not: %+v, %d cancels", res, u.cancels)
	}
}

// During the switch Ctrl+C ends the command alone.
func TestCtrlCDuringTheSwitchEndsTheCommandAlone(t *testing.T) {
	for sig, want := range map[os.Signal]string{os.Interrupt: goesOnBy, syscall.SIGHUP: goesOnBy} {
		w := newWarden(t)
		sigs := make(chan os.Signal, 1)
		u := &updates{warden: w, now: nowAnswer, versions: []api.VersionForm{versionsAt("0.4.1", "2.1.358", nil)}, steps: []func() (api.Response, error){is(`{"seq":3,"state":"going","to":"0.5.0","switch":"sw-2","begun":true}`), func() (api.Response, error) {
			writes(t, map[int]*switchlog.Journal{1: switchAt(switchlog.KindRolling, rolling[:4]...)})(w.h.Layout, 1)
			sigs <- sig
			return is(started)()
		}}}
		clk, stop := clocktest.PumpedOf(1)
		var out, errOut safeBuffer
		code := Run(console.Env{Decls: w.h.W.Declarations(), Client: u, Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errOut, Terminal: true,
			Zone: time.UTC, Clock: clk, Layout: w.h.Layout, Signals: func() (<-chan os.Signal, func()) { return sigs, func() {} }}, []string{"update"})
		stop()
		if code != 0 || !strings.HasSuffix(out.String(), want) || u.cancels != 0 {
			t.Errorf("%v: exit %d, %q, %q", sig, code, out.String(), errOut.String())
		}
	}
}

// A request that had only waited, or whose check had not ended, ends with the
// warden.
func TestAnUpdateThatEndedWithTheWardenIsToldAsThat(t *testing.T) {
	const want = "error: nestbox restarted before the update began; run 'nestbox update' to ask for it again\n"
	for name, first := range map[string]string{"checking": checking, "waiting": going} {
		res, _ := runOf{steps: []func() (api.Response, error){is(first), gone, is(`{"seq":0,"state":""}`)}}.run(t)
		if res.code != 1 || res.err != want {
			t.Errorf("%s: %+v", name, res)
		}
	}
	if res, _ := (runOf{steps: []func() (api.Response, error){is(`{"seq":0,"state":""}`)}}).run(t); res.code != 1 || res.err != want {
		t.Errorf("before the first answer: %+v", res)
	}
}

func TestATerminalThatClosesCancelsNothing(t *testing.T) {
	if res, u := (runOf{steps: []func() (api.Response, error){is(going), is(going)}, sig: syscall.SIGHUP, sigAt: 2, cancelled: true}).run(t); u.cancels != 0 || res.code != 0 {
		t.Errorf("%+v, %d cancels", res, u.cancels)
	}
}

// The keeper ends the warden as soon as it has the switch: the last answer may be lost,
// and the journal has it, also where the warden could not say which that is.
func TestTheJournalSaysHowItEndedWhereTheWardenEndedFirst(t *testing.T) {
	done := withEnd(switchAt(switchlog.KindConversion, "backup", "start"), switchlog.OutcomeDone, "", "")
	for name, first := range map[string]string{"named": going, "not named": `{"seq":3,"state":"going","to":"0.5.0","begun":true}`} {
		res, _ := runOf{alone: true, steps: []func() (api.Response, error){is(first), gone}, journal: writes(t, map[int]*switchlog.Journal{2: done})}.run(t)
		if res.code != 0 || !strings.Contains(res.out, "nestbox is updated from 0.4.1 to 0.5.0.\n") {
			t.Errorf("%s: %+v", name, res)
		}
	}
	left := func(l layout.Layout) { // by an install that was killed at its check
		coretest.PlantJournal(t, l, &switchlog.Journal{ID: "sw-1", Caller: switchlog.CallerInstall, Kind: switchlog.KindConversion, From: "0.4.1", To: "0.5.0",
			Stage: switchlog.StageCheck, Driver: &switchlog.Driver{PID: -1}})
	}
	if res, _ := (runOf{steps: []func() (api.Response, error){is(going), gone}, before: left}).run(t); res.code != api.ExitWardenDown {
		t.Errorf("a journal left at its check: %+v", res)
	}
}

// The command does not wait for ever for a switch of which nothing more can be told.
//
//gate:slow the command looks at the journal for 20 minutes of the test's clock
func TestAnUpdateWhoseEndCannotBeTold(t *testing.T) {
	other := withEnd(switchAt(switchlog.KindRolling, "start"), switchlog.OutcomeDone, "", "")
	other.ID, other.To = "sw-3", "0.6.0"
	undriven := switchAt(switchlog.KindRolling, "fetch", "warden")
	undriven.Driver = nil
	for name, c := range map[string]struct {
		journal *switchlog.Journal
		then    string
		want    string
	}{
		"another took its place": {other, started, "another switch, to nestbox 0.6.0, took the place of the update; 'nestbox version' shows how it stands"},
		"refused beside one that waits": {other, `{"seq":9,"state":"ended","to":"0.5.0","outcome":"failed","code":"running","error":"nestbox 0.5.0 was not switched to: busy."}`,
			"nestbox 0.5.0 was not switched to: busy"},
		"no journal":        {nil, started, "what became of the update cannot be read; 'nestbox version' shows which version runs"},
		"nobody drives it":  {undriven, started, "the update to nestbox 0.5.0 stands still (warden), and nothing drives it: run 'nestbox install' to settle it"},
		"it takes for ever": {switchAt(switchlog.KindRolling, "fetch", "start"), started, "the update does not end: starting it has taken 20m by now (start). 'nestbox version' shows how it stands"},
	} {
		res, _ := runOf{alone: true, steps: []func() (api.Response, error){is(started), is(c.then)}, journal: writes(t, map[int]*switchlog.Journal{1: c.journal})}.run(t)
		if res.code != 1 || res.err != "error: "+c.want+"\n" {
			t.Errorf("%s: %+v", name, res)
		}
	}
	// As JSON such an end is not one where nothing was changed.
	res, _ := runOf{alone: true, args: []string{"--json"}, steps: []func() (api.Response, error){is(started)}, journal: writes(t, map[int]*switchlog.Journal{1: undriven})}.run(t)
	if u := answerOf(t, res); res.code != 1 || u.Outcome != "unknown" || u.Code != "unknown_run" || u.Stage != "warden" {
		t.Errorf("as JSON: %+v", u)
	}
	// Nor where the warden is away for good before the switch.
	res, _ = runOf{args: []string{"--json"}, steps: []func() (api.Response, error){is(going), gone}}.run(t)
	if u := answerOf(t, res); res.code != api.ExitWardenDown || u.Outcome != "unknown" || u.To != "0.5.0" {
		t.Errorf("with no warden, as JSON: %+v", u)
	}
}

// The result of nestbox is said before Claude Code is waited for, which the command then
// says; a warden that does not come back is not waited for as long.
func TestTheResultComesBeforeTheWaitForClaudeCode(t *testing.T) {
	const waits = "Waiting for the check of Claude Code, or the download of a new one.\n"
	failed := is(`{"seq":2,"state":"ended","to":"0.5.0","outcome":"failed","code":"no_space","stage":"fetch","error":"It is full.","claude_checking":true}`)
	steps := []func() (api.Response, error){failed}
	for range 30 {
		steps = append(steps, failed)
	}
	res, u := runOf{alone: true, steps: append(steps, is(`{"state":"none"}`)), args: []string{"--json"}}.run(t)
	if at, after := strings.Index(res.err, "it is full"), strings.Index(res.err, waits); at < 0 || after < at || strings.Count(res.err, waits) != 1 || u.next < 30 {
		t.Errorf("%+v after %d requests", res, u.next)
	}
	if a := answerOf(t, res); a.Stage != "fetch" || a.Code != "no_space" || a.Message != "It is full." {
		t.Errorf("%+v", a)
	}
	_, u = runOf{alone: true, steps: []func() (api.Response, error){is(`{"seq":2,"state":"none"}`), gone}}.run(t)
	if u.next > 2+2*int(cancelAway/followAgain) {
		t.Errorf("a warden that is away was asked %d times", u.next)
	}
}

// begin runs the command on a clock that only the test moves; says waits for a line of its
// output, end for its end.
func (u *updates) begin(t *testing.T, args ...string) (clk *clocktest.Fake, says func(string), end func() result) {
	t.Helper()
	clk = clocktest.New(time.Unix(1_800_000_000, 0))
	u.now, u.versions = nowAnswer, []api.VersionForm{versionsAt("0.4.1", "2.1.358", nil)}
	var out, errOut safeBuffer
	ended := make(chan int, 1)
	go func() {
		ended <- Run(console.Env{Decls: u.h.W.Declarations(), Client: u, Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errOut, Terminal: true,
			Zone: time.UTC, Clock: clk, Layout: u.h.Layout, Signals: func() (<-chan os.Signal, func()) { return nil, func() {} }}, append([]string{"update"}, args...))
	}()
	says = func(line string) {
		for !strings.Contains(out.String(), line) {
			runtime.Gosched()
		}
	}
	return clk, says, func() result {
		t.Helper()
		code := clocktest.Receive(t, "the end", ended)
		return result{code, out.String(), errOut.String()}
	}
}

// What the warden said last before the keeper ended it is still told, and what the journal
// has of the extensions counts.
func TestTheLastWordsOfTheWardenAreTold(t *testing.T) {
	done := withEnd(switchAt(switchlog.KindRolling, rolling...), switchlog.OutcomeDone, "", "")
	done.Extensions = []switchlog.Extension{{Name: "notes", Version: "1.2.0", Problems: []string{"p"}}}
	u := &updates{warden: newWarden(t)}
	asked, release := make(chan struct{}), make(chan struct{})
	u.steps = []func() (api.Response, error){is(going), func() (api.Response, error) {
		writes(t, map[int]*switchlog.Journal{1: done})(u.h.Layout, 1)
		close(asked)
		<-release
		return is(`{"seq":3,"state":"going","to":"0.5.0","switch":"sw-2","begun":true,"lines":["Working now and interrupted by the update: web."]}`)()
	}, is(`{}`)}
	clk, _, end := u.begin(t, "--json")
	clocktest.Receive(t, "the request", asked)
	clk.BlockUntil(1)
	clk.Advance(followPoll) // the journal is seen
	clk.BlockUntil(1)
	close(release)
	res := end()
	if a := answerOf(t, res); a.Outcome != "done" || len(a.Extensions) != 1 || !strings.Contains(res.err, "interrupted by the update: web.") {
		t.Errorf("%+v, %+v", a, res)
	}
}

// Of an update by itself that had gone some way before it was asked for only what follows
// is said, and that every service moves; the journal of an earlier try is not taken for it.
func TestUpdateRunJoinsAnUpdateByItself(t *testing.T) {
	by := switchAt(switchlog.KindRolling, rolling[:4]...)
	by.Caller = switchlog.CallerAutomatic
	u := &updates{warden: newWarden(t)}
	u.steps = []func() (api.Response, error){func() (api.Response, error) {
		writes(t, map[int]*switchlog.Journal{1: by})(u.h.Layout, 1)
		return is(started)()
	}, is(`{}`)}
	clk, says, end := u.begin(t)
	says("Restarting the services") // the switch is followed from here on
	clk.BlockUntil(1)
	writes(t, map[int]*switchlog.Journal{1: withEnd(switchAt(switchlog.KindRolling, rolling...), switchlog.OutcomeDone, "", "")})(u.h.Layout, 1)
	clk.Advance(followPoll)
	res := end()
	if want := said + "Restarting the services on nestbox 0.5.0...\nChanging to nestbox 0.5.0; all services restart...\nStarting nestbox 0.5.0...\nnestbox is updated from 0.4.1 to 0.5.0.\n" + upToDate; res.out != want {
		t.Errorf("said\n%s\nwant\n%s", res.out, want)
	}

	earlier := func(l layout.Layout) {
		j := withEnd(switchAt(switchlog.KindRolling, rolling...), switchlog.OutcomeReturned, switchlog.CodeStartFailed, "")
		j.ID = "sw-1"
		writes(t, map[int]*switchlog.Journal{1: j})(l, 1)
	}
	res, _ = runOf{before: earlier, steps: []func() (api.Response, error){is(going), is(going), gone, gone, is(`{"seq":3,"state":"ended","to":"0.5.0","outcome":"failed","code":"no_space","error":"It is full."}`)}}.run(t)
	if res.err != "error: it is full\n" {
		t.Errorf("beside the journal of an earlier try: %+v", res)
	}
}

// A switch of Claude Code that was asked for is followed by its journal too, but not for as
// long as no folder can try the version.
//
//gate:slow the command looks at the journal for 20 minutes of the test's clock
func TestUpdateRunFollowsClaudeCodeToItsEnd(t *testing.T) {
	const from, to = "2.1.358", "2.1.400"
	of := func(id, outcome, code, detail string, through ...string) *switchlog.Journal {
		j := &switchlog.Journal{ID: id, Caller: switchlog.CallerUpdate, Kind: switchlog.KindClaude, Claude: &switchlog.Claude{From: from, To: to}, OnFailure: switchlog.OnFailureReturn}
		for _, s := range through {
			j.Begin(s, time.Unix(1_800_000_000, 0))
		}
		if outcome != "" {
			withEnd(j, outcome, code, detail)
		}
		return j
	}
	byItself := of("sw-c", "", "", "", "canary")
	byItself.Caller = switchlog.CallerAutomatic
	const tried, others = "Trying Claude Code 2.1.400 in one folder first...\n", "Restarting the other services on Claude Code 2.1.400...\n"
	for name, c := range map[string]struct {
		journal *switchlog.Journal
		stuck   string
		out     string // after nestbox's own result
		err     string
		outcome string
	}{
		"done":       {of("sw-c", "done", "", "", "canary", "rollout"), "", tried + others + "Claude Code is updated from 2.1.358 to 2.1.400.\n", "", "done"},
		"went back":  {of("sw-c", "returned", "start_failed", "", "canary", "rollback"), "", tried + "Taking Claude Code 2.1.400 back...\n", "claude Code was not updated to 2.1.400 (rollback): start failed. 2.1.358 runs again", "returned"},
		"held":       {of("sw-c", "", "", "", "canary"), to + " cannot be tried now, since web is held (login_invalid)", tried, "claude Code: 2.1.400 cannot be tried now, since web is held (login_invalid); it goes on by itself once it can", "switching"},
		"for ever":   {of("sw-c", "", "", "", "canary"), "", tried, "claude Code 2.1.400: canary has taken 20m by now; 'nestbox version' shows how it stands", "switching"},
		"by itself":  {byItself, "", upToDate, "", "up_to_date"},
		"one before": {of("sw-0", "done", "", "", "canary"), "", upToDate, "", "up_to_date"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			o := runOf{alone: true, steps: []func() (api.Response, error){is(`{"seq":2,"state":"none","claude_stuck":"` + c.stuck + `"}`)}, before: func(l layout.Layout) {
				writes(t, map[int]*switchlog.Journal{1: of("sw-0", "done", "", "", "canary")})(l, 1)
			}, journal: writes(t, map[int]*switchlog.Journal{1: c.journal})}
			res, _ := o.run(t)
			want, code := "", 0
			if c.err != "" {
				want, code = "error: "+c.err+"\n", 1
			}
			if res.code != code || !strings.EqualFold(res.err, want) || res.out != said+"nestbox 0.4.1 is up to date.\n"+c.out {
				t.Errorf("%s: %+v", name, res)
			}
			o.args = []string{"--json"}
			res, _ = o.run(t)
			if u := answerOf(t, res); res.code != code || u.Outcome != "up_to_date" || u.ClaudeCode.Outcome != c.outcome || u.ClaudeCode.From != from {
				t.Errorf("%s, as JSON: %+v", name, u)
			}
		})
	}
}

// A Claude Code that came with nestbox is judged in every folder after nestbox's own switch
// has ended: the command stays until that is over, and where it is taken back says so.
//
//gate:slow the command asks for 20 minutes of the test's clock
func TestUpdateFollowsAClaudeCodeThatCameWithNestbox(t *testing.T) {
	const from, to = "2.1.358", "2.1.400"
	on := func(waits string) api.VersionForm {
		return versionsAt("0.5.0", to, func(v *api.VersionForm) {
			v.ClaudeCode.Outcome, v.ClaudeCode.Switch = api.OutcomeSwitching, &api.SwitchUnderWay{To: to, Stage: "rollout", WaitingFor: waits}
		})
	}
	ended := func(version, outcome, code string) api.VersionForm {
		return versionsAt("0.5.0", version, func(v *api.VersionForm) {
			v.ClaudeCode.LastSwitch = &api.LastSwitch{From: from, To: to, Outcome: outcome, Code: code}
		})
	}
	const nestbox = "nestbox is updated from 0.4.1 to 0.5.0.\n"
	for name, c := range map[string]struct {
		versions []api.VersionForm
		stuck    string
		out, err string
		outcome  string
	}{
		"done":       {[]api.VersionForm{on(""), on(""), on("backup"), ended(to, "done", "")}, "", nestbox + "Claude Code is updated from 2.1.358 to 2.1.400.\n", "", "done"},
		"taken back": {[]api.VersionForm{on(""), on(""), ended(from, "returned", "start_failed")}, "", nestbox, "Claude Code was not updated to 2.1.400: start failed. 2.1.358 runs again", "returned"},
		"held":       {[]api.VersionForm{on("")}, to + " cannot be tried now, since web is held (login_invalid)", nestbox, "Claude Code: 2.1.400 cannot be tried now, since web is held (login_invalid); it goes on by itself once it can", "switching"},
		"for ever": {[]api.VersionForm{on("")}, "", nestbox + "Waiting until every service runs on Claude Code 2.1.400.\n",
			"Claude Code 2.1.400: the switch to it has taken 20m by now; 'nestbox version' shows how it stands", "switching"},
		"one that waits for idle folders": {[]api.VersionForm{on("idle")}, "", nestbox + "Claude Code 2.1.400: switching to 2.1.400: restarting the others.\n", "", "switching"},
	} {
		done := withEnd(switchAt(switchlog.KindRolling, rolling...), switchlog.OutcomeDone, "", "")
		done.Claude = &switchlog.Claude{From: from, To: to}
		o := runOf{alone: true, args: []string{"--json"}, versions: append([]api.VersionForm{versionsAt("0.4.1", from, nil)}, c.versions...),
			journal: writes(t, map[int]*switchlog.Journal{1: done}), steps: []func() (api.Response, error){is(started), is(`{"claude_stuck":"` + c.stuck + `"}`)}}
		res, _ := o.run(t)
		u := answerOf(t, res)
		if u.Outcome != "done" || u.ClaudeCode != (api.ClaudeResult{From: from, To: to, Outcome: c.outcome}) || (res.code == 0) != (c.err == "") {
			t.Errorf("%s, as JSON: exit %d, %+v", name, res.code, u)
		}
		o.args = nil
		res, _ = o.run(t)
		want := ""
		if c.err != "" {
			want = "error: " + c.err + "\n"
		}
		if !strings.HasSuffix(res.out, c.out) || !strings.EqualFold(res.err, want) {
			t.Errorf("%s: %+v", name, res)
		}
	}
}

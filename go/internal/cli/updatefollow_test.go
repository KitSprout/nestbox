package cli

import (
	"encoding/json"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/cli/console"
	"nestbox/internal/clocktest"
	"nestbox/internal/coretest"
	"nestbox/internal/layout"
	"nestbox/internal/switchlog"
)

// updates is a warden that follows an update by a script: each request to
// follow takes the next step.
type updates struct {
	*warden
	steps     []func() (api.Response, error)
	next      int
	cancelled bool // what a cancel answers
	away      int  // how many cancels find no warden
	cancels   int
	now       string // the answer of update_now
}

func (u *updates) Call(req api.Request) (api.Response, error) {
	switch req.Op {
	case "update_now":
		return api.Response{V: 1, OK: true, Data: json.RawMessage(u.now)}, nil
	case "update_follow":
		i := min(u.next, len(u.steps)-1)
		u.next++
		return u.steps[i]()
	case "update_cancel":
		if u.cancels++; u.cancels <= u.away {
			return gone()
		}
		return api.Reply(map[string]bool{"cancelled": u.cancelled})
	}
	return u.warden.Call(req)
}

const nowAnswer = `{"parts":[{"module":"claudever","text":"Claude Code is being checked on the latest channel.","key":"claude","state":{"checking":true}},` +
	`{"module":"selfupdate","text":"nestbox is being checked for a new version.","key":"nestbox","state":{"checking":true,"started":true}}]}`

// is a step that gives a state; seq and the empty lists are filled in.
func is(state string) func() (api.Response, error) {
	return func() (api.Response, error) { return api.Response{V: 1, OK: true, Data: json.RawMessage(state)}, nil }
}

func gone() (api.Response, error) {
	return api.Response{}, &api.Error{Code: console.CodeWardenDown, Exit: api.ExitWardenDown, Message: "The nestbox warden is not running."}
}

type runOf struct {
	steps     []func() (api.Response, error)
	cancelled bool
	away      int
	now       string    // the answer of update_now; "" for nowAnswer
	sig       os.Signal // sent at the step sigAt, counted from 1
	sigAt     int
	journal   func(layout.Layout, int) // called before each step
	before    func(layout.Layout)      // called before the command
	args      []string
}

func (o runOf) run(t *testing.T) (result, *updates) {
	t.Helper()
	w := newWarden(t)
	u := &updates{warden: w, cancelled: o.cancelled, away: o.away, now: nowAnswer}
	if o.now != "" {
		u.now = o.now
	}
	sigs := make(chan os.Signal, 1)
	block := make(chan struct{})
	t.Cleanup(func() { close(block) })
	for i, s := range o.steps {
		u.steps = append(u.steps, func() (api.Response, error) {
			if o.journal != nil {
				o.journal(w.h.Layout, i+1)
			}
			if o.sig != nil && i+1 == o.sigAt {
				sigs <- o.sig
				<-block // the warden has nothing new
			}
			return s()
		})
	}
	if o.before != nil {
		o.before(w.h.Layout)
	}
	clk, stop := clocktest.Pumped()
	defer stop()
	var out, errOut safeBuffer
	env := console.Env{Decls: w.h.W.Declarations(), Client: u, Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errOut, Terminal: true,
		Zone: time.UTC, Clock: clk, Layout: w.h.Layout, Signals: func() (<-chan os.Signal, func()) { return sigs, func() {} }}
	code := Run(env, append([]string{"update", "run"}, o.args...))
	return result{code, out.String(), strings.TrimPrefix(errOut.String(), "\nNext: nestbox update\n")}, u
}

// claudeNot is nowAnswer where Claude Code's check was not started.
var claudeNot = strings.Replace(nowAnswer, `"state":{"checking":true}`, `"state":{"checking":false}`, 1)

const (
	alone     = "The update is cancelled; nestbox was not changed.\n"
	cancelled = "The update is cancelled; nestbox was not changed. A new Claude Code is still taken.\n"

	said     = "Claude Code is being checked on the latest channel; nestbox is being checked for a new version.\n"
	onItsWay = "nestbox updates to 0.5.0 now and goes on without this command. Run 'nestbox version' to see which version runs."
)

func TestUpdateRunEndsWhereThereIsNoConversion(t *testing.T) {
	res, u := runOf{steps: []func() (api.Response, error){is(`{"seq":1,"state":"checking"}`), is(`{"seq":2,"state":"none"}`)}}.run(t)
	if res.code != 0 || !strings.HasPrefix(res.out, said) || strings.Contains(res.out, "without this command") || res.err != "" || u.next != 2 {
		t.Errorf("%+v after %d requests", res, u.next)
	}
	old, _ := runOf{steps: []func() (api.Response, error){func() (api.Response, error) {
		return api.Fail(&api.Error{Code: api.CodeUnknownOp, Message: "no such operation", Exit: 2}), nil
	}}}.run(t)
	if old.code != 0 || old.err != "" {
		t.Errorf("a warden that knows no following: %+v", old)
	}
}

func TestUpdateRunTellsWhyItsCheckFailed(t *testing.T) {
	steps := []func() (api.Response, error){is(`{"seq":2,"state":"ended","outcome":"failed","code":"check_failed","error":"The check for a new nestbox failed: no route."}`)}
	res, _ := runOf{steps: steps}.run(t)
	if res.code != 1 || res.err != "error: the check for a new nestbox failed: no route\n" {
		t.Errorf("%+v", res)
	}
	res, _ = runOf{steps: steps, args: []string{"--json"}}.run(t)
	if res.code != 1 || !strings.Contains(res.out, `"check_failed"`) || strings.Count(res.out, "\n{") != 0 {
		t.Errorf("as JSON: %+v", res)
	}
}

func TestUpdateRunShowsAConversionUntilItIsHandedOn(t *testing.T) {
	steps := []func() (api.Response, error){
		is(`{"seq":1,"state":"going","to":"0.5.0"}`),
		is(`{"seq":2,"state":"going","to":"0.5.0","lines":["Waiting for the backup to end."]}`),
		is(`{"seq":3,"state":"going","to":"0.5.0","begun":true,"interrupts":["web"],"lines":["Waiting for the backup to end.","Working now and interrupted by the update: web.","Updating Claude Code first: nestbox 0.5.0 needs 2.1.400 or newer."]}`),
		gone, gone, // every service restarts, and the warden
		is(`{"seq":1,"state":"checking","to":"0.5.0","begun":true}`),
		is(`{"seq":9,"state":"ended","to":"0.5.0","begun":true,"extensions":[{"name":"notes","version":"1.2.0","problems":["p"]}],"outcome":"started","lines":["` + onItsWay + `"]}`),
	}
	res, _ := runOf{steps: steps}.run(t)
	want := "Waiting for the backup to end.\nWorking now and interrupted by the update: web.\nUpdating Claude Code first: nestbox 0.5.0 needs 2.1.400 or newer.\n" + onItsWay + "\n"
	if res.code != 0 || !strings.HasPrefix(res.out, said) || !strings.HasSuffix(res.out, want) || res.err != "" {
		t.Errorf("%+v", res)
	}

	res, _ = runOf{steps: steps, args: []string{"--json"}}.run(t)
	var got struct {
		Nestbox struct {
			Checking   bool                  `json:"checking"`
			To         string                `json:"to"`
			Extensions []switchlog.Extension `json:"extensions"`
			Interrupts []string              `json:"interrupts"`
			Outcome    string                `json:"outcome"`
			Code       *string               `json:"code"`
		} `json:"nestbox"`
		Claude map[string]any `json:"claude"`
	}
	if err := json.Unmarshal([]byte(res.out), &got); err != nil {
		t.Fatalf("standard output is not one object: %v\n%s", err, res.out)
	}
	n := got.Nestbox
	if res.code != 0 || !n.Checking || n.To != "0.5.0" || len(n.Extensions) != 1 || len(n.Interrupts) != 1 || n.Outcome != "started" ||
		n.Code == nil || *n.Code != "" || got.Claude["checking"] != true || !strings.Contains(res.err, "Waiting for the backup") {
		t.Errorf("as JSON: %+v", res)
	}
}

// A warden that is away for more than a moment is told of once.
func TestUpdateRunSaysThatItWaitsForAWardenThatIsAway(t *testing.T) {
	begun, last := is(`{"seq":1,"state":"going","to":"0.5.0","begun":true}`), is(`{"seq":9,"state":"ended","to":"0.5.0","begun":true,"outcome":"started","lines":["`+onItsWay+`"]}`)
	const waits = "Waiting for nestbox to answer.\n"
	for away, want := range map[int]int{3: 0, 12: 1} {
		steps := []func() (api.Response, error){begun}
		for range 2 {
			for range away {
				steps = append(steps, gone)
			}
			steps = append(steps, begun)
		}
		res, _ := runOf{steps: append(steps, last)}.run(t)
		if res.code != 0 || strings.Count(res.out, waits) != want || !strings.HasSuffix(res.out, onItsWay+"\n") {
			t.Errorf("away for %d s, twice: %+v", away, res)
		}
	}
	quiet := is(`{"seq":2,"state":"going","to":"0.5.0"}`)
	res, _ := runOf{steps: []func() (api.Response, error){quiet, quiet}, sig: os.Interrupt, sigAt: 2, cancelled: true, away: 10}.run(t)
	if res.code != 1 || !strings.HasSuffix(res.out, waits+cancelled) {
		t.Errorf("while it is to be cancelled: %+v", res)
	}
}

func TestAConversionThatFailsEndsUpdateRunWithTheReason(t *testing.T) {
	steps := []func() (api.Response, error){is(`{"seq":3,"state":"ended","to":"0.5.0","outcome":"failed","code":"no_space","error":"nestbox 0.5.0 needs 1.2 GB free to update, and 0.8 GB are free."}`)}
	res, _ := runOf{steps: steps}.run(t)
	if res.code != 1 || res.err != "error: nestbox 0.5.0 needs 1.2 GB free to update, and 0.8 GB are free\n" {
		t.Errorf("%+v", res)
	}
	res, _ = runOf{steps: steps, args: []string{"--json"}}.run(t)
	if res.code != 1 || !strings.Contains(res.out, `"outcome": "failed"`) || !strings.Contains(res.out, `"code": "no_space"`) || !strings.Contains(res.err, "1.2 GB") {
		t.Errorf("as JSON: %+v", res)
	}
}

func TestCtrlCCancelsTheUpdateUntilTheFirstServiceStops(t *testing.T) {
	quiet := is(`{"seq":2,"state":"going","to":"0.5.0"}`)
	res, u := runOf{steps: []func() (api.Response, error){quiet, quiet}, sig: os.Interrupt, sigAt: 2, cancelled: true}.run(t)
	if res.code != 1 || !strings.HasSuffix(res.out, cancelled) || u.cancels != 1 {
		t.Errorf("before: %+v, %d cancels", res, u.cancels)
	}
	res, _ = runOf{steps: []func() (api.Response, error){quiet, quiet}, sig: os.Interrupt, sigAt: 2, cancelled: true, args: []string{"--json"}}.run(t)
	if res.code != 1 || !strings.Contains(res.out, `"outcome": "cancelled"`) || !strings.Contains(res.out, `"code": "cancelled"`) {
		t.Errorf("before, as JSON: %+v", res)
	}

	// Claude Code is taken all the same only where this command had it checked.
	noClaude := `{"parts":[{"module":"selfupdate","text":"nestbox is being checked for a new version.","key":"nestbox","state":{"checking":true,"started":true}}]}`
	for name, now := range map[string]string{"not checked": claudeNot, "no answer of it": noClaude} {
		res, _ = runOf{steps: []func() (api.Response, error){quiet, quiet}, sig: os.Interrupt, sigAt: 2, cancelled: true, now: now}.run(t)
		if res.code != 1 || !strings.HasSuffix(res.out, "\n"+alone) {
			t.Errorf("Claude Code %s: %+v", name, res)
		}
	}
	for now, want := range map[string]string{nowAnswer: cancelled, claudeNot: alone} {
		res, _ = runOf{steps: []func() (api.Response, error){quiet, quiet}, sig: os.Interrupt, sigAt: 2, cancelled: true, now: now, args: []string{"--json"}}.run(t)
		if res.code != 1 || !strings.HasSuffix(res.err, want) || strings.Contains(res.out, "was not changed") {
			t.Errorf("as JSON: %+v, want %q on standard error", res, want)
		}
	}

	// While the release is still being read there is no version to name.
	reading := is(`{"seq":1,"state":"checking"}`)
	for want, o := range map[string]runOf{"cancelled": {cancelled: true}, "not_cancelled": {away: 1000}} {
		o.steps, o.sig, o.sigAt, o.args = []func() (api.Response, error){reading, reading}, os.Interrupt, 2, []string{"--json"}
		res, _ = o.run(t)
		var got struct {
			Nestbox struct {
				Outcome string  `json:"outcome"`
				Code    string  `json:"code"`
				To      *string `json:"to"`
			} `json:"nestbox"`
		}
		outcome := map[string]string{"cancelled": "cancelled", "not_cancelled": "failed"}[want]
		if err := json.Unmarshal([]byte(res.out), &got); err != nil || res.code != 1 || got.Nestbox.Outcome != outcome || got.Nestbox.Code != want || got.Nestbox.To != nil {
			t.Errorf("while it is checked, %s: %+v, %v", want, res, err)
		}
	}

	begun := is(`{"seq":3,"state":"going","to":"0.5.0","begun":true}`)
	res, u = runOf{steps: []func() (api.Response, error){begun, begun}, sig: os.Interrupt, sigAt: 2}.run(t)
	if res.code != 0 || !strings.HasSuffix(res.out, "The update goes on without this command.\n") || u.cancels != 0 {
		t.Errorf("after: %+v, %d cancels", res, u.cancels)
	}
	// It began between the last answer and the signal.
	res, u = runOf{steps: []func() (api.Response, error){quiet, quiet, begun}, sig: os.Interrupt, sigAt: 2}.run(t)
	if res.code != 0 || !strings.HasSuffix(res.out, "The update goes on without this command.\n") || u.cancels != 1 {
		t.Errorf("just begun: %+v, %d cancels", res, u.cancels)
	}
	// While the warden is away: it is asked again until it is back, or for a
	// while.
	res, u = runOf{steps: []func() (api.Response, error){quiet, gone, gone}, sig: os.Interrupt, sigAt: 3, cancelled: true, away: 2}.run(t)
	if res.code != 1 || !strings.HasSuffix(res.out, cancelled) || u.cancels != 3 {
		t.Errorf("a warden that comes back: %+v, %d cancels", res, u.cancels)
	}
	res, u = runOf{steps: []func() (api.Response, error){quiet, gone, gone}, sig: os.Interrupt, sigAt: 3, away: 1000}.run(t)
	if res.code != 1 || !strings.HasSuffix(res.out, "The update could not be cancelled; it may go on.\n") || u.cancels < 5 {
		t.Errorf("a warden that does not: %+v, %d cancels", res, u.cancels)
	}
	// While all services restart.
	res, _ = runOf{steps: []func() (api.Response, error){begun, gone, gone}, sig: os.Interrupt, sigAt: 3}.run(t)
	if res.code != 0 || !strings.HasSuffix(res.out, "The update goes on without this command.\n") {
		t.Errorf("with the warden away: %+v", res)
	}
}

// A request that had only waited, or whose check had not ended, ends with the
// warden.
func TestAnUpdateThatEndedWithTheWardenIsToldAsThat(t *testing.T) {
	const want = "error: nestbox restarted before the update began; run 'nestbox update run' to ask for it again\n"
	for name, first := range map[string]string{"checking": `{"seq":1,"state":"checking"}`, "waiting": `{"seq":2,"state":"going","to":"0.5.0"}`} {
		res, _ := runOf{steps: []func() (api.Response, error){is(first), gone, is(`{"seq":0,"state":""}`)}}.run(t)
		if res.code != 1 || res.err != want {
			t.Errorf("%s: %+v", name, res)
		}
	}
	none := []func() (api.Response, error){is(`{"seq":0,"state":""}`)}
	if res, _ := (runOf{steps: none}).run(t); res.code != 1 || res.err != want {
		t.Errorf("before the first answer: %+v", res)
	}
	res, _ := runOf{steps: none, now: `{"parts":[{"module":"selfupdate","text":"nestbox is not checked (this build has no release key).","key":"nestbox","state":{"checking":false,"reason":"no_release_key"}}]}`}.run(t)
	if res.code != 0 || res.err != "" {
		t.Errorf("a build that does not check: %+v", res)
	}
}

func TestATerminalThatClosesCancelsNothing(t *testing.T) {
	quiet := is(`{"seq":2,"state":"going","to":"0.5.0"}`)
	if res, u := (runOf{steps: []func() (api.Response, error){quiet, quiet}, sig: syscall.SIGHUP, sigAt: 2, cancelled: true}).run(t); u.cancels != 0 || res.code != 0 {
		t.Errorf("%+v, %d cancels", res, u.cancels)
	}
}

// The keeper ends the warden as soon as it has the switch: the last answer
// may be lost, and the journal has it.
func TestTheJournalSaysThatTheSwitchWasTakenWhereTheWardenEndedFirst(t *testing.T) {
	write := func(change func(*switchlog.Journal)) func(layout.Layout, int) {
		return func(l layout.Layout, step int) {
			if step != 2 {
				return
			}
			j := &switchlog.Journal{ID: "sw-2", Caller: switchlog.CallerUpdate, Kind: switchlog.KindConversion, From: "0.4.1", To: "0.5.0",
				Stage: switchlog.StageBackup, Driver: &switchlog.Driver{PID: 1}}
			change(j)
			if err := switchlog.Write(l.SwitchJournal(), j); err != nil {
				t.Error(err)
			}
		}
	}
	steps := []func() (api.Response, error){is(`{"seq":3,"state":"going","to":"0.5.0","begun":true}`), gone}
	for name, change := range map[string]func(*switchlog.Journal){
		"under way":     func(*switchlog.Journal) {},
		"already ended": func(j *switchlog.Journal) { j.End(switchlog.OutcomeReturned, "", "", time.Unix(0, 0)) },
	} {
		res, u := runOf{steps: steps, journal: write(change)}.run(t)
		if res.code != 0 || !strings.HasSuffix(res.out, onItsWay+"\n") || u.next != 2 {
			t.Errorf("%s: %+v after %d requests", name, res, u.next)
		}
	}
	left := func(l layout.Layout) { // by an install that was killed at its check
		coretest.PlantJournal(t, l, &switchlog.Journal{ID: "sw-1", Caller: switchlog.CallerInstall, Kind: switchlog.KindConversion, From: "0.4.1", To: "0.5.0",
			Stage: switchlog.StageCheck, Driver: &switchlog.Driver{PID: -1}})
	}
	if res, _ := (runOf{steps: steps, before: left}).run(t); res.code != api.ExitWardenDown || strings.Contains(res.out, onItsWay) {
		t.Errorf("a journal left at its check: %+v", res)
	}
	res, _ := runOf{steps: steps}.run(t) // no journal, and no warden comes back
	if res.code != api.ExitWardenDown || !strings.Contains(res.err, "not running") {
		t.Errorf("no journal: %+v", res)
	}
}

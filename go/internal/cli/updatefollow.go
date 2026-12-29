package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"syscall"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/cli/console"
	"nestbox/internal/switchlog"
	"nestbox/internal/switchlog/stages"
	"nestbox/internal/textfmt"
)

// The operations by which update run stays with the update it asked for.
const (
	opUpdateFollow = "update_follow"
	opUpdateCancel = "update_cancel"
)

const (
	// followPoll is how often the journal of the switch is read.
	followPoll = 500 * time.Millisecond
	// followAgain is how often the warden is looked for while it is away, as
	// it is when all services restart for the update.
	followAgain = time.Second
	// followAway is how long the warden may be away, a switch have nobody who drives it,
	// or its journal not be readable.
	followAway = 5 * time.Minute
	// awayTold is how long it may be away before the command says what it
	// waits for.
	awayTold = 5 * time.Second
	// cancelAway is how long a cancel is tried while the warden is away, and how long it is
	// waited for at the end: it is back within moments where it only started again.
	cancelAway = 30 * time.Second
	// lastWords is how long the warden is waited for once the keeper has the switch: it
	// may still say what the update interrupts.
	lastWords = time.Second
	// claudeWait is how long the check of Claude Code is waited for at the end, with the
	// download of a version that it found.
	claudeWait = 10 * time.Minute
)

// updateProgress is where the preparation of the update stands, as the warden says it.
type updateProgress struct {
	Seq            int                   `json:"seq"`
	State          string                `json:"state"`
	Lines          []string              `json:"lines"`
	Begun          bool                  `json:"begun"`
	To             string                `json:"to"`
	Switch         string                `json:"switch"`
	Extensions     []switchlog.Extension `json:"extensions"`
	Outcome        string                `json:"outcome"`
	Code           string                `json:"code"`
	Error          string                `json:"error"`
	ClaudeChecking bool                  `json:"claude_checking"`
}

// How the update ended, beside the outcomes of a switch.
const (
	updateStarted = "started" // the command ended first

	codeNotCancelled = "not_cancelled" // no warden took the cancel
	codeRestarted    = "restarted"     // the update ended with the warden
	codeUnknownEnd   = "unknown_run"   // what became of it cannot be told
)

// updateFollower stays with one update.
type updateFollower struct {
	r      *console.Run
	c      console.Command
	data   json.RawMessage // the answer of update_run
	p      updateProgress  // as it was seen last
	told   []string        // the lines printed; a warden started again tells some again
	before string          // the id of the journal there was before
	was    api.VersionForm // the versions before
	result api.UpdateResult
}

// updateRun asks for an update of both programs and stays with it: it says each stage as
// it begins, by the journal of the switch, and how it ended.
func updateRun(r *console.Run, c console.Command, p console.Parsed) int {
	op, args, err := request(r, c, p)
	if err != nil {
		return r.Usage(&c, "%v", err)
	}
	f := &updateFollower{r: r, c: c}
	f.was, _ = f.versions()
	if j := f.journal(); j != nil {
		f.before = j.ID
	}
	resp, err := f.call(op.Name, args)
	if err != nil {
		return r.CallFailed(err)
	}
	r.Notices(resp)
	if !resp.OK {
		return r.Refused(resp)
	}
	f.data = resp.Data
	var said bytes.Buffer
	line := textfmt.New(&said, textfmt.Plain, 0)
	line.SetHints(textfmt.New(io.Discard, textfmt.Plain, 0)) // where the result shows: the command says it
	if err := c.Render(resp.Data, line); err != nil {
		return r.PrintError(&api.Error{Code: api.CodeInternal, Exit: api.ExitError, Message: "The reply could not be read: " + err.Error() + "."})
	}
	r.Say("%s", strings.TrimSpace(said.String()))
	r.Hear()
	if n := f.was.Nestbox; n != nil {
		f.result.From = n.Version
	}
	return f.prepared()
}

// asked is an answer of the warden, or why there is none.
type asked struct {
	resp api.Response
	err  error
}

// call sends one operation, whose reply comes as it is: the answer is made here.
func (f *updateFollower) call(op string, args any) (api.Response, error) {
	ask := *f.r // an answer that comes after the command has gone on writes to this run alone
	ask.Cmd = console.Command{}
	return ask.Call(op, args)
}

// versions asks how the versions stand; false where the warden does not say it.
func (f *updateFollower) versions() (v api.VersionForm, answered bool) {
	resp, err := f.call(opVersionShow, struct{}{})
	return v, err == nil && resp.OK && resp.DecodeData(&v) == nil && v.Nestbox != nil
}

// follows asks the warden for something newer than the state after, once pause is over.
func (f *updateFollower) follows(after int, pause time.Duration) <-chan asked {
	got := make(chan asked, 1)
	go func() { // left behind if a signal comes first: the command ends soon after
		if pause > 0 {
			<-f.r.Env.Clock.NewTimer(f.scaled(pause)).C()
		}
		resp, err := f.call(opUpdateFollow, map[string]int{"after": after})
		got <- asked{resp, err}
	}()
	return got
}

// prepared follows what comes before the switch, by what the warden says and by the
// journal, which is there from the download on.
func (f *updateFollower) prepared() int {
	var since time.Time // when the warden was found away; zero while it answers
	got := f.follows(-1, 0)
	for {
		poll := f.r.Env.Clock.NewTimer(f.scaled(followPoll))
		select {
		case <-poll.C():
		case s := <-f.r.Sig:
			poll.Stop()
			since = time.Time{}
			if code, over := f.interrupted(s); over {
				return code
			}
			got = f.follows(-1, 0)
			continue
		case a := <-got:
			poll.Stop()
			switch {
			case a.err != nil:
				now := f.r.Env.Clock.Now()
				if since.IsZero() {
					since = now
				}
				if !f.takenOver() && now.Sub(since) >= f.scaled(followAway) {
					return f.r.CallFailed(a.err)
				}
				f.waits(since)
				got = f.follows(-1, followAgain)
			case !a.resp.OK && a.resp.Error != nil && a.resp.Error.Code == api.CodeUnknownOp:
				return f.end(updateStarted, "", "The update goes on without this command.", api.ExitOK) // a warden that knows no following
			case !a.resp.OK:
				return f.r.Refused(a.resp)
			default:
				since = time.Time{}
				if code, over := f.see(a.resp); over {
					return code
				}
				got = f.follows(f.p.Seq, 0)
			}
		}
		j := f.journal()
		if j == nil || j.ID != f.p.Switch && !f.takenOver() {
			continue
		}
		f.p.Switch = j.ID
		if j.Changed() || j.Result != nil {
			f.lastWords(got)
			return f.switched()
		}
		f.stages(j)
	}
}

// lastWords prints what the warden still says of the update that the keeper has by now.
func (f *updateFollower) lastWords(got <-chan asked) {
	last := f.r.Env.Clock.NewTimer(f.scaled(lastWords))
	defer last.Stop()
	select {
	case a := <-got:
		var p updateProgress
		if a.err == nil && a.resp.OK && a.resp.DecodeData(&p) == nil {
			f.lines(p)
		}
	case <-last.C():
	}
}

// lines prints what is new in p, and keeps what the end of the update names.
func (f *updateFollower) lines(p updateProgress) {
	for _, l := range p.Lines {
		f.tell(l)
	}
	if len(p.Extensions) > 0 {
		f.p.Extensions = p.Extensions
	}
}

// see prints what is new and says whether the command is over.
func (f *updateFollower) see(resp api.Response) (code int, over bool) {
	var p updateProgress
	if err := resp.DecodeData(&p); err != nil {
		return f.r.PrintError(&api.Error{Code: api.CodeInternal, Exit: api.ExitError, Message: "The reply could not be read: " + err.Error() + "."}), true
	}
	was := f.p
	if f.p = p; len(p.Extensions) == 0 {
		f.p.Extensions = was.Extensions // told by the warden before a restart
	}
	switch p.State {
	case "checking", "going":
		f.lines(p)
		return 0, false
	case "none", "":
		f.lines(p)
		switch {
		case was.Begun:
			f.p.To = was.To
			return f.failed("", codeRestarted, "The update ended while nestbox restarted; 'nestbox version' shows how it stands."), true
		case p.State == "" && (was.State != "" || f.checks("nestbox")):
			f.p.To = was.To
			return f.failed("", codeRestarted, "nestbox restarted before the update began; run 'nestbox update run' to ask for it again."), true
		}
		return f.nothingNew(), true
	}
	if j := f.journal(); j != nil && j.ID == p.Switch {
		f.stages(j) // those before the end
	}
	f.lines(p)
	switch p.Outcome {
	case updateStarted:
		if f.p.Switch == "" { // a warden that does not say which
			return f.goesOn(), true
		}
		return f.switched(), true
	case switchlog.CodeCancelled:
		return f.cancelled(), true
	}
	return f.failed("", p.Code, p.Error), true
}

// switched follows the switch by its journal alone until it has ended.
func (f *updateFollower) switched() int {
	var stage stages.Clock
	env := f.r.Env
	seen, driven := env.Clock.Now(), env.Clock.Now()
	for {
		j, err := switchlog.Read(env.Layout.SwitchJournal())
		now := env.Clock.Now()
		switch {
		case err != nil || j == nil:
			if now.Sub(seen) >= f.scaled(followAway) {
				return f.failed("", codeUnknownEnd, "What became of the update cannot be read; 'nestbox version' shows which version runs.")
			}
		case j.ID != f.p.Switch:
			return f.replaced(j)
		default:
			seen = now
			f.stages(j)
			if j.Result != nil {
				return f.ended(j)
			}
			limit, over := stage.Over(j, now)
			if j.ToSettle() == "" {
				driven = now
			}
			switch {
			case over:
				return f.failed(j.Stage, codeUnknownEnd, fmt.Sprintf("The update does not end: %s has taken %s by now (%s). 'nestbox version' shows how it stands.", stages.Does(j.Stage), textfmt.Span(limit), j.Stage))
			case now.Sub(driven) >= f.scaled(followAway):
				return f.failed(j.Stage, codeUnknownEnd, "The update to nestbox "+j.To+" stands still ("+j.Stage+")"+j.ToSettle()+".")
			}
		}
		poll := env.Clock.NewTimer(f.scaled(followPoll))
		select {
		case <-poll.C():
		case s := <-f.r.Sig:
			poll.Stop()
			if s == syscall.SIGHUP {
				return api.ExitOK
			}
			return f.goesOn()
		}
	}
}

// replaced ends the command where the journal is another switch's: the keeper refused the
// update and has put that of the one that waits for idle folders back, which the warden
// says, or one came after it.
func (f *updateFollower) replaced(j *switchlog.Journal) int {
	select {
	case a := <-f.follows(-1, 0):
		var p updateProgress
		if a.err == nil && a.resp.OK && a.resp.DecodeData(&p) == nil && p.State == "ended" && p.Outcome == switchlog.OutcomeFailed {
			return f.failed("", p.Code, p.Error)
		}
	case s := <-f.r.Sig:
		if s == syscall.SIGHUP {
			return api.ExitOK
		}
	}
	return f.failed("", codeUnknownEnd, "Another switch, to nestbox "+j.To+", took the place of the update; 'nestbox version' shows how it stands.")
}

// stages says each stage of the switch that has begun, once, and the job it waits for.
func (f *updateFollower) stages(j *switchlog.Journal) {
	f.p.To = j.To
	for _, s := range stages.InOrder {
		if _, begun := j.Since[s]; !begun {
			continue
		}
		text := stages.UpdateBegins[s]
		if text == "" {
			text = stages.Begins[s]
		}
		f.tell(fmt.Sprintf(text, j.To))
	}
	if j.WaitingFor != nil && !j.WaitsIdle() { // an update that waited for idle folders does so no longer
		f.tell(stages.Waits(j))
	}
}

// ended says how the switch went.
func (f *updateFollower) ended(j *switchlog.Journal) int {
	r := j.Result
	f.result.From, f.p.To = j.From, j.To
	if len(j.Extensions) > 0 {
		f.p.Extensions = j.Extensions
	}
	if r.Outcome == switchlog.OutcomeDone {
		if form := j.EndedForm(f.r.Env.Layout); form != nil {
			f.result.Notes = form.Notes
		}
		return f.end(r.Outcome, "", fmt.Sprintf("nestbox is updated from %s to %s.", j.From, j.To), api.ExitOK)
	}
	if r.Code == switchlog.CodeCancelled {
		return f.cancelled()
	}
	why := strings.TrimRight(r.Detail, ". \n")
	if why == "" {
		why = strings.ReplaceAll(r.Code, "_", " ")
	}
	runs := " runs on."
	if r.Outcome == switchlog.OutcomeReturned {
		runs = " runs again."
	}
	f.result.Outcome, f.result.Detail = r.Outcome, why
	return f.failed(r.Stage, r.Code, fmt.Sprintf("nestbox was not updated to %s: %s failed (%s): %s. nestbox %s%s", j.To, stages.Does(r.Stage), r.Stage, why, j.From, runs))
}

// nothingNew says how nestbox stands where the update found nothing to go to.
func (f *updateFollower) nothingNew() int {
	now, answered := f.versions()
	n := now.Nestbox
	switch {
	case !answered || n == nil:
		return f.end(api.OutcomeUpToDate, "", "There is no newer nestbox.", api.ExitOK)
	case n.Outcome == api.OutcomeNotChecked: // the first line said why
		return f.end(n.Outcome, n.Reason, "", api.ExitOK)
	}
	return f.end(api.OutcomeUpToDate, "", standsText("nestbox", n.Version, n.KindVersions), api.ExitOK)
}

// standsText says how the versions of program stand, of which version is in use.
func standsText(program, version string, k api.KindVersions) string {
	name := strings.TrimSpace(program + " " + version)
	if k.Outcome == api.OutcomeUpToDate {
		return name + " is up to date."
	}
	return name + ": " + k.StandingOf(version).Text() + "."
}

// checks says whether the warden answered that the program of the part key,
// nestbox or claude, is being checked.
func (f *updateFollower) checks(key string) bool {
	parts := map[string]json.RawMessage{}
	var part struct {
		Checking bool `json:"checking"`
	}
	return json.Unmarshal(api.UpdateFields(f.data), &parts) == nil && json.Unmarshal(parts[key], &part) == nil && part.Checking
}

// interrupted ends the update on Ctrl+C while no service was stopped for it,
// and the command alone later; a terminal that closes ends the command alone.
// It is not over where the update turns out to have ended otherwise.
func (f *updateFollower) interrupted(sig os.Signal) (code int, over bool) {
	if sig == syscall.SIGHUP {
		return api.ExitOK, true
	}
	if !f.p.Begun {
		cancelled, reached := f.cancel()
		switch {
		case !reached && f.takenOver():
			return f.goesOn(), true
		case !reached:
			f.result.Outcome = updateStarted
			return f.finish("", codeNotCancelled, "The update could not be cancelled; it may go on.", api.ExitError), true
		case cancelled:
			return f.cancelled(), true
		}
		resp, err := f.call(opUpdateFollow, map[string]int{"after": -1})
		if err != nil {
			return f.goesOn(), true
		}
		var p updateProgress
		if resp.DecodeData(&p) == nil {
			switch {
			case p.State == "": // it ended with the warden, before it began
				return f.cancelled(), true
			case p.Outcome == updateStarted:
				return f.goesOn(), true
			}
		}
		if code, over := f.see(resp); over || !f.p.Begun {
			return code, over
		}
	}
	return f.goesOn(), true
}

// cancel asks the warden to end the update, and again for a while where it is
// away; reached is false where no warden took it.
func (f *updateFollower) cancel() (cancelled, reached bool) {
	last := f.r.Env.Clock.NewTimer(f.scaled(cancelAway))
	defer last.Stop()
	since := f.r.Env.Clock.Now()
	for {
		resp, err := f.call(opUpdateCancel, struct{}{})
		if err == nil {
			var a struct {
				Cancelled bool `json:"cancelled"`
			}
			return resp.DecodeData(&a) == nil && a.Cancelled, true
		}
		if f.takenOver() {
			return false, false
		}
		f.waits(since)
		again := f.r.Env.Clock.NewTimer(f.scaled(followAgain))
		select {
		case <-again.C():
		case <-last.C():
			again.Stop()
			return false, false
		case <-f.r.Sig: // asked to end once more
			again.Stop()
			return false, false
		}
	}
}

// waits says, once, that the command waits for the warden, which is away since
// then.
func (f *updateFollower) waits(since time.Time) {
	if f.r.Env.Clock.Now().Sub(since) >= f.scaled(awayTold) {
		f.tell("Waiting for nestbox to answer.")
	}
}

func (f *updateFollower) cancelled() int {
	said := "The update is cancelled; nestbox was not changed."
	if f.checks("claude") { // which goes on by itself
		said += " A new Claude Code is still taken."
	}
	f.result.Outcome = switchlog.OutcomeFailed
	return f.finish("", switchlog.CodeCancelled, said, api.ExitError)
}

func (f *updateFollower) goesOn() int {
	return f.finish(updateStarted, "", "The update goes on without this command.", api.ExitOK)
}

// tell prints a line of the update once.
func (f *updateFollower) tell(line string) {
	if line == "" || slices.Contains(f.told, line) {
		return
	}
	f.told = append(f.told, line)
	f.r.Say("%s", line)
}

func (f *updateFollower) journal() *switchlog.Journal {
	if f.r.Env.Layout.Data == "" {
		return nil
	}
	j, err := switchlog.Read(f.r.Env.Layout.SwitchJournal())
	if err != nil {
		return nil
	}
	return j
}

// takenOver says whether the journal has the switch of this update: the one that the
// warden named, or one to its version that has gone further than its check and is under
// way, or was not there before.
func (f *updateFollower) takenOver() bool {
	j := f.journal()
	if j == nil || !j.Changed() {
		return false
	}
	return j.ID == f.p.Switch || f.p.To != "" && j.To == f.p.To && (j.Stands() || j.ID != f.before)
}

func (f *updateFollower) scaled(d time.Duration) time.Duration {
	if s := f.r.Env.FollowScale; s > 0 {
		return time.Duration(float64(d) * s)
	}
	return d
}

// failed ends the command with why nestbox was not updated.
func (f *updateFollower) failed(stage, code, why string) int {
	if f.result.Outcome == "" {
		f.result.Outcome = switchlog.OutcomeFailed
	}
	f.result.Stage = stage
	if f.result.Detail == "" {
		f.result.Detail = strings.TrimSuffix(why, ".")
	}
	return f.end("", code, why, api.ExitError)
}

// end ends the command once it is known how Claude Code stands as well.
func (f *updateFollower) end(outcome, code, message string, exit int) int {
	failure := f.claude()
	if failure != "" && exit == api.ExitOK { // that of nestbox comes first
		if message != "" {
			f.r.Say("%s", message)
		}
		message, exit = failure, api.ExitError
	} else if failure != "" {
		f.r.Say("%s", failure)
	}
	return f.finish(outcome, code, message, exit)
}

// claude waits for the check of Claude Code that the command began, says how its versions
// stand, and gives that back instead where the check failed.
func (f *updateFollower) claude() (failure string) {
	c := &f.result.ClaudeCode
	if f.was.ClaudeCode != nil {
		c.From = f.was.ClaudeCode.Version
	}
	if !f.checks("claude") {
		return ""
	}
	began := f.r.Env.Clock.Now()
	answered := began
	for f.r.Env.Clock.Now().Sub(began) < f.scaled(claudeWait) && f.r.Env.Clock.Now().Sub(answered) < f.scaled(cancelAway) {
		var p updateProgress
		if resp, err := f.call(opUpdateFollow, map[string]int{"after": -1}); err == nil {
			answered = f.r.Env.Clock.Now()
			if !resp.OK || resp.DecodeData(&p) != nil || !p.ClaudeChecking {
				break
			}
		}
		poll := f.r.Env.Clock.NewTimer(f.scaled(followAgain))
		select {
		case <-poll.C():
			continue
		case <-f.r.Sig: // it goes on by itself
			poll.Stop()
			return ""
		}
	}
	now, ok := f.versions()
	k := now.ClaudeCode
	if !ok || k == nil || k.Version == "" {
		return ""
	}
	c.Outcome = k.Outcome
	switch {
	case k.Switch != nil:
		c.To = k.Switch.To
	case c.From != "" && k.Version != c.From:
		c.To, c.Outcome = k.Version, switchlog.OutcomeDone
	default:
		c.To = k.Available
	}
	text := standsText("Claude Code", k.Version, k.KindVersions)
	if k.Outcome == api.OutcomeCheckFailed || k.Outcome == api.OutcomeRefused && k.Reason != api.ReasonBelowMinimum {
		return text
	}
	f.tell(text)
	return ""
}

// finish prints the result: a line, that of a failure on standard error, or with --json
// the one object.
func (f *updateFollower) finish(outcome, code, message string, exit int) int {
	u := &f.result
	if outcome != "" {
		u.Outcome = outcome
	}
	u.To, u.Code, u.Message = f.p.To, code, message
	if u.Message == "" {
		u.Message = strings.Join(f.told, " ")
	}
	u.Extensions = []api.ResultExtension{}
	for _, x := range f.p.Extensions {
		u.Extensions = append(u.Extensions, api.ResultExtension{Name: x.Name, Version: x.Version, Reason: strings.Join(x.Problems, "; ")})
	}
	if u.Notes == nil {
		u.Notes = []string{}
	}
	switch {
	case message == "":
	case exit != api.ExitOK && code != switchlog.CodeCancelled:
		if !f.r.JSON {
			f.r.PrintError(&api.Error{Code: orCode(code), Message: message, Exit: exit})
		} else {
			f.r.Errf("%s", strings.TrimSuffix(message, "."))
		}
	default:
		f.r.Say("%s", message)
	}
	for _, n := range u.Notes {
		f.r.Say("%s", n)
	}
	if !f.r.JSON {
		return exit
	}
	b, err := json.Marshal(u)
	if err != nil {
		f.r.Errf("The reply could not be shown: %v.", err)
		return api.ExitError
	}
	if shown := f.r.Answer(f.c, b); shown != api.ExitOK {
		return shown
	}
	return exit
}

func orCode(code string) string {
	if code == "" {
		return api.CodeInternal
	}
	return code
}

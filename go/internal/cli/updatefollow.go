package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"syscall"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/cli/console"
	"nestbox/internal/clock"
	"nestbox/internal/decl"
	"nestbox/internal/switchlog"
)

// The operations of update run: the one that asks for the update, and those
// by which the command stays with it.
const (
	opUpdateNow    = "update_run"
	opUpdateFollow = "update_follow"
	opUpdateCancel = "update_cancel"
)

const (
	// followAgain is how often the warden is looked for while it is away, as
	// it is when all services restart for the update.
	followAgain = time.Second
	// followAway is how long it may be away.
	followAway = 5 * time.Minute
	// awayTold is how long it may be away before the command says what it
	// waits for.
	awayTold = 5 * time.Second
	// cancelAway is how long a cancel is tried while the warden is away: it
	// is back within moments where it only started again.
	cancelAway = 30 * time.Second
)

// updateProgress is where the update stands, as the warden says it.
type updateProgress struct {
	Seq        int             `json:"seq"`
	State      string          `json:"state"`
	Lines      []string        `json:"lines"`
	Begun      bool            `json:"begun"`
	To         string          `json:"to"`
	Extensions json.RawMessage `json:"extensions"`
	Interrupts []string        `json:"interrupts"`
	Outcome    string          `json:"outcome"`
	Code       string          `json:"code"`
	Error      string          `json:"error"`
}

// The outcomes the command gives itself where the warden cannot.
const (
	updateStarted   = "started"
	updateCancelled = "cancelled"
	updateFailed    = "failed"

	codeNotCancelled = "not_cancelled" // no warden took the cancel
	codeRestarted    = "restarted"     // the update ended with the warden
)

// updateFollower stays with one update.
type updateFollower struct {
	r      *console.Run
	data   json.RawMessage // the answer of update_run
	p      updateProgress  // as it was seen last
	told   []string        // the lines printed; a warden started again tells some again
	before string          // the id of the journal there was before
}

// updateRun prints what update run started and stays until it is known which
// update there is; with a conversion, until that is handed on. Without one it
// ends as soon as that is known.
func updateRun(r *console.Run, c console.Command, op decl.Op, data json.RawMessage) int {
	if !r.JSON {
		if code := show(r, c, op, data); code != api.ExitOK {
			return code
		}
	}
	r.Hear()
	f := &updateFollower{r: r, data: data}
	if j := f.journal(); j != nil {
		f.before = j.ID
	}
	return f.follow()
}

func (f *updateFollower) follow() int {
	after := -1
	var away clock.Timer // how long the warden may still be away; nil while it answers
	var since time.Time  // when it was found away
	back := func() {
		if away != nil {
			away.Stop()
			away = nil
		}
	}
	defer back()
	for {
		resp, err, sig := f.ask(after)
		switch {
		case sig != nil:
			back()
			if code, over := f.interrupted(sig); over {
				return code
			}
			after = -1
			continue
		case err != nil:
			if f.takenOver() {
				f.tell(handedOnLine(f.p.To))
				return f.end(updateStarted, "", "", api.ExitOK)
			}
			if away == nil {
				away, since = f.r.Env.Clock.NewTimer(f.scaled(followAway)), f.r.Env.Clock.Now()
			}
			f.waits(since)
			again := f.r.Env.Clock.NewTimer(f.scaled(followAgain))
			select {
			case <-again.C():
			case <-away.C():
				again.Stop()
				return f.r.CallFailed(err)
			case s := <-f.r.Sig:
				again.Stop()
				back()
				if code, over := f.interrupted(s); over {
					return code
				}
			}
			after = -1
			continue
		case !resp.OK && resp.Error != nil && resp.Error.Code == api.CodeUnknownOp:
			return f.end("", "", "", api.ExitOK) // a warden that knows no following
		case !resp.OK:
			return f.r.Refused(resp)
		}
		back()
		if code, over := f.see(resp); over {
			return code
		}
		after = f.p.Seq
	}
}

// ask waits for something newer than the state after, or for a signal.
func (f *updateFollower) ask(after int) (api.Response, error, os.Signal) {
	type answer struct {
		resp api.Response
		err  error
	}
	got := make(chan answer, 1)
	go func() { // left behind if a signal comes first: the command ends soon after
		resp, err := f.r.Call(opUpdateFollow, map[string]int{"after": after})
		got <- answer{resp, err}
	}()
	select {
	case a := <-got:
		return a.resp, a.err, nil
	case s := <-f.r.Sig:
		return api.Response{}, nil, s
	}
}

// see prints what is new and says whether the command is over.
func (f *updateFollower) see(resp api.Response) (code int, over bool) {
	var p updateProgress
	if err := resp.DecodeData(&p); err != nil {
		return f.r.PrintError(&api.Error{Code: api.CodeInternal, Exit: api.ExitError, Message: "The reply could not be read: " + err.Error() + "."}), true
	}
	was := f.p
	if p.Begun && len(p.Interrupts) == 0 {
		p.Interrupts = f.p.Interrupts // told by the warden before a restart
	}
	f.p = p
	for _, l := range p.Lines {
		f.tell(l)
	}
	switch p.State {
	case "checking", "going":
		return 0, false
	case "none", "":
		f.p.To = was.To
		switch {
		case was.Begun:
			return f.end(updateFailed, codeRestarted, "The update ended while nestbox restarted; 'nestbox update' shows how it stands.", api.ExitError), true
		case p.State == "" && (was.State != "" || f.checks("nestbox")):
			return f.end(updateFailed, codeRestarted, "nestbox restarted before the update began; run 'nestbox update run' to ask for it again.", api.ExitError), true
		}
		return f.end("", "", "", api.ExitOK), true
	}
	switch p.Outcome {
	case updateStarted:
		return f.end(p.Outcome, "", "", api.ExitOK), true
	case updateCancelled:
		return f.cancelled(), true
	}
	return f.end(updateFailed, p.Code, p.Error, api.ExitError), true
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
			f.tell("The update could not be cancelled; it may go on.")
			return f.end(updateFailed, codeNotCancelled, "", api.ExitError), true
		case cancelled:
			return f.cancelled(), true
		}
		resp, err := f.r.Call(opUpdateFollow, map[string]int{"after": -1})
		if err != nil {
			return f.goesOn(), true
		}
		var p updateProgress
		if resp.DecodeData(&p) == nil && p.State == "" { // it ended with the warden, before it began
			return f.cancelled(), true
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
		resp, err := f.r.Call(opUpdateCancel, struct{}{})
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
	f.tell(said)
	return f.end(updateCancelled, switchlog.CodeCancelled, "", api.ExitError)
}

func (f *updateFollower) goesOn() int {
	f.tell("The update goes on without this command.")
	return f.end(updateStarted, "", "", api.ExitOK)
}

// tell prints a line of the update once.
func (f *updateFollower) tell(line string) {
	if slices.Contains(f.told, line) {
		return
	}
	f.told = append(f.told, line)
	f.r.Say("%s", line)
}

// handedOnLine is the last line of an update that the keeper took, as the
// warden says it, for a warden that ended before it could.
func handedOnLine(to string) string {
	return fmt.Sprintf("nestbox updates to %s now and goes on without this command. Run 'nestbox version' to see which version runs.", to)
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

// takenOver says whether the journal has the switch of this update: one to
// its version that has gone further than its check and is under way, or was not there
// before.
func (f *updateFollower) takenOver() bool {
	j := f.journal()
	return j != nil && j.Changed() && f.p.To != "" && j.To == f.p.To && (j.Stands() || j.ID != f.before)
}

func (f *updateFollower) scaled(d time.Duration) time.Duration {
	if s := f.r.Env.FollowScale; s > 0 {
		return time.Duration(float64(d) * s)
	}
	return d
}

// end prints the failure, if there is one, and with --json the one object:
// the answer of update_run, with what became of a conversion.
func (f *updateFollower) end(outcome, code, failure string, exit int) int {
	if failure != "" && (!f.r.JSON || f.p.To == "") {
		return f.r.PrintError(&api.Error{Code: orCode(code), Message: failure, Exit: exit})
	}
	if !f.r.JSON {
		return exit
	}
	if failure != "" {
		f.r.Errf("%s", strings.TrimSuffix(failure, "."))
	}
	out := map[string]map[string]any{}
	if err := json.Unmarshal(api.UpdateFields(f.data), &out); err != nil {
		f.r.Errf("The reply could not be shown: %v.", err)
		return api.ExitError
	}
	if f.p.To != "" || exit != api.ExitOK { // also one ended while the release was being read
		n := out["nestbox"]
		if n == nil {
			n = map[string]any{}
			out["nestbox"] = n
		}
		n["outcome"], n["code"] = outcome, code
		if f.p.To != "" {
			rests := f.p.Extensions
			if len(rests) == 0 || string(rests) == "null" {
				rests = json.RawMessage("[]")
			}
			n["to"], n["extensions"], n["interrupts"] = f.p.To, rests, append([]string{}, f.p.Interrupts...)
		}
	}
	b, err := json.Marshal(out)
	if err != nil {
		f.r.Errf("The reply could not be shown: %v.", err)
		return api.ExitError
	}
	if shown := f.r.PrintJSON(b); shown != api.ExitOK {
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

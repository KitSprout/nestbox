package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/cli/console"
	"nestbox/internal/clock"
	"nestbox/internal/textfmt"
)

// created follows a command that made a change needing confirmation: it
// states the change and asks the yes/no question, and cancels the change
// unless the answer is yes.
func created(r *console.Run, p proposed) int {
	if !p.Ask {
		describe(r, p)
		r.Say("To confirm it, run: nestbox changes confirm %s", p.ID)
		return api.ExitOK
	}
	if p.Yes {
		for _, l := range strings.Split(strings.TrimRight(p.Statement, "\n"), "\n") {
			r.Prose().Line(0, 2, l)
		}
		return sendConfirm(r, p)
	}
	return ask(r, p, true)
}

// appliedAtOnce tells a change that needed no confirmation in one line:
// what is true now, as its kind says it.
func appliedAtOnce(r *console.Run, p proposed, reply json.RawMessage) int {
	line := appliedLine(p.Outcome)
	if p.State != "applied" {
		line = fmt.Sprintf("%s is %s; run 'nestbox changes show %s' to follow it.", p.ID, p.State, p.ID)
	}
	if r.JSON {
		return r.EmitResult(line, reply)
	}
	r.Say("%s", line)
	return api.ExitOK
}

const (
	// applyFollowWait is how long a confirmed change still being applied is
	// followed: the longest wait a change states for itself (a folder's add
	// waits up to 3 minutes for its service) and a margin. The wait the
	// change carries is not known to the command.
	applyFollowWait = 4 * time.Minute
	// applyFollowPoll is how often the change's state is read meanwhile.
	applyFollowPoll = time.Second
)

type idArgs struct {
	ID string `json:"id"`
}

type confirmArgs struct {
	ID  string `json:"id"`
	Yes bool   `json:"yes,omitempty"`
}

// describe prints a change's description; a line wrapped at the window
// continues under its own text, two cells in.
func describe(r *console.Run, p proposed) {
	r.Prose().Line(0, 2, strings.TrimRight(p.Description, "\n"))
}

// confirmCommand is nestbox changes confirm <id>: the warden shows the
// pending change, the command asks the yes/no question about it, and the
// change stays pending unless the answer is yes.
func confirmCommand(r *console.Run, _ console.Command, id string) int {
	resp, err := r.Call(opDisplay, idArgs{ID: id})
	if err != nil {
		return r.CallFailed(err)
	}
	r.Notices(resp)
	if !resp.OK {
		return r.Refused(resp)
	}
	var p proposed
	if err := resp.DecodeData(&p); err != nil || p.Statement == "" {
		return r.PrintError(&api.Error{Code: api.CodeInternal, Exit: api.ExitError,
			Message: "The warden showed the change without its statement."})
	}
	return ask(r, p, false)
}

// ask states a pending change and asks the yes/no question, default no: a
// statement of one line ends in [y/N], one of several is followed by the
// question on a line of its own. own: the command made the change,
// and any answer but yes, end of input, an interrupt or a hang-up cancel it;
// otherwise they leave it pending. Once the answer is yes the command sends
// the confirmation, and a signal after that changes nothing.
func ask(r *console.Run, p proposed, own bool) int {
	r.Hear()
	lines := strings.Split(strings.TrimRight(p.Statement, "\n"), "\n")
	if !own && p.Source != "" {
		source := p.Source
		if source == "terminal" {
			source = "the terminal"
		}
		asked := "Asked by " + source
		if !p.Created.IsZero() {
			asked += " at " + textfmt.Time(p.Created, r.Zone)
		}
		if !p.Expires.IsZero() {
			asked += "; expires " + textfmt.Time(p.Expires, r.Zone)
		}
		lines = append(lines, asked+".")
	}
	if len(lines) == 1 && strings.HasSuffix(lines[0], "?") {
		// A statement that is itself a question of one line is asked as it is.
		r.Prose().Question(lines[0])
	} else {
		// A statement of several lines (a diff, a note), or one that is not
		// a question, is read first; the question is a line of its own.
		for _, l := range lines {
			r.Prose().Line(0, 2, l)
		}
		r.Prose().Question(textfmt.Continue)
	}
	line, ok := r.ReadLine()
	if !ok || !api.IsYes(line) || r.Signalled() {
		if !ok {
			r.Prose().Break()
		}
		if own {
			return cancelOwn(r, p)
		}
		r.Say("The change is still pending.")
		return api.ExitOK
	}
	return sendConfirm(r, p)
}

// cancelOwn rejects the change the command made. It is told as cancelled
// only once it is sure: the rejection answered, or its reply lost and the
// change found rejected.
func cancelOwn(r *console.Run, p proposed) int {
	notCancelled := func() {
		r.Say("%s was not cancelled; run 'nestbox changes show %s' to see its state.", p.ID, p.ID)
		r.Say("Run 'nestbox changes reject %s' to cancel it while it is pending.", p.ID)
	}
	resp, err := r.Call(opReject, idArgs{ID: p.ID})
	if err != nil {
		var e *api.Error
		if errors.As(err, &e) {
			code := r.PrintError(e)
			notCancelled()
			return code
		}
		return cancelUnknown(r, p)
	}
	r.Notices(resp)
	if !resp.OK {
		r.Refused(resp)
		notCancelled()
		return api.ExitError
	}
	var s stateReply
	_ = resp.DecodeData(&s)
	if s.State != "rejected" {
		r.Say("Change %s was not cancelled.", p.ID)
		r.Say("%s", stateLine(s, r.Zone))
		return api.ExitError
	}
	r.Say("%s", r.Cancelled())
	return api.ExitOK
}

// cancelUnknown follows a rejection whose reply was lost: the change's
// state, read only.
func cancelUnknown(r *console.Run, p proposed) int {
	s, ok := lookup(r, p.ID)
	switch {
	case ok && s.State == "rejected":
		r.Say("%s", r.Cancelled())
		return api.ExitOK
	case !ok || s.State == "pending":
		r.Say("Not known whether %s was cancelled; run 'nestbox changes show %s' to see its state.", p.ID, p.ID)
		return api.ExitError
	}
	r.Say("Change %s was not cancelled.", p.ID)
	r.Say("%s", stateLine(s, r.Zone))
	return api.ExitError
}

// sendConfirm sends the confirmation once the answer was yes and waits for
// the warden's answer.
func sendConfirm(r *console.Run, p proposed) int {
	resp, err := r.Call(opConfirm, confirmArgs{ID: p.ID, Yes: p.Yes})
	if err != nil {
		var e *api.Error
		if errors.As(err, &e) {
			exit := r.PrintError(e)
			r.Say("The confirmation did not reach the warden; change %s is still pending. Run nestbox changes confirm %s.",
				p.ID, p.ID)
			return exit
		}
		return confirmUnknown(r, p)
	}
	r.Notices(resp)
	if !resp.OK {
		return r.Refused(resp)
	}
	var s stateReply
	if err := resp.DecodeData(&s); err != nil {
		return r.PrintError(&api.Error{Code: api.CodeInternal, Exit: api.ExitError,
			Message: "The warden's answer could not be read."})
	}
	return finishConfirmed(r, s, resp)
}

// finishConfirmed prints what became of a confirmed change; only an applied
// change is success. A change still being applied is followed until it ends
// or the wait is over; one still applying then is not a failure: the line
// says how to look.
func finishConfirmed(r *console.Run, s stateReply, resp api.Response) int {
	if s.State == "applying" {
		s, resp = followApply(r, s, resp)
	}
	code := api.ExitError
	if s.State == "applied" || s.State == "applying" {
		code = api.ExitOK
	}
	line := stateLine(s, r.Zone)
	switch {
	case s.State == "applied":
		line = appliedLine(s.Outcome)
	case s.State == "applying" && s.Outcome != "":
		line = s.Outcome
	case s.State == "applying":
		line = fmt.Sprintf("%s is still being applied; run 'nestbox changes show %s' to follow it.", s.ID, s.ID)
	}
	if r.JSON {
		if r.EmitResult(line, resp.Data) != api.ExitOK {
			return api.ExitError
		}
		return code
	}
	r.Say("%s", line)
	return code
}

// appliedLine is the result line of an applied change: what is true now of
// its target, as its kind says it, without the change's id (the ids are in
// nestbox changes).
func appliedLine(outcome string) string {
	if outcome != "" {
		return outcome
	}
	return "The change is applied."
}

// followApply reads a confirmed change's state, read only and printing
// nothing, until it is no longer applying or applyFollowWait has passed; it
// returns the last state read.
func followApply(r *console.Run, s stateReply, resp api.Response) (stateReply, api.Response) {
	wait := applyFollowWait
	if r.Env.FollowScale > 0 {
		wait = time.Duration(float64(wait) * r.Env.FollowScale)
	}
	ctx, cancel := clock.WithTimeout(context.Background(), r.Env.Clock, wait)
	defer cancel()
	for clock.Sleep(ctx, r.Env.Clock, applyFollowPoll) == nil {
		next, nresp, ok := lookupResp(r, s.ID)
		if !ok {
			continue
		}
		s, resp = next, nresp
		if s.State != "applying" {
			break
		}
	}
	return s, resp
}

// confirmUnknown follows a confirmation whose answer was lost: the change's
// state with the read-only operation, which never draws a new code. Pending
// may be the confirmation still on its way, so it and no answer are an
// unknown result.
func confirmUnknown(r *console.Run, p proposed) int {
	s, ok := lookup(r, p.ID)
	if !ok || s.State == "pending" {
		r.Say("Not known whether %s was applied; run 'nestbox changes show %s' to see its state.", p.ID, p.ID)
		return api.ExitError
	}
	r.Say("%s", stateLine(s, r.Zone))
	if s.State == "applied" {
		return api.ExitOK
	}
	return api.ExitError
}

// lookup reads a change's state, printing nothing; false when it could not
// be read.
func lookup(r *console.Run, id string) (stateReply, bool) {
	s, _, ok := lookupResp(r, id)
	return s, ok
}

// lookupResp is lookup with the warden's answer as well.
func lookupResp(r *console.Run, id string) (stateReply, api.Response, bool) {
	resp, err := r.Call(opStatus, idArgs{ID: id})
	var s stateReply
	if err != nil || !resp.OK || resp.DecodeData(&s) != nil || s.State == "" {
		return stateReply{}, api.Response{}, false
	}
	return s, resp, true
}

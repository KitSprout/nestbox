package cli

import (
	"bufio"
	"context"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/clock"
)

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
	ID string `json:"id"`
}

// hear starts hearing the interrupt and hang-up signals for a question:
// from here on they do not end the command, which decides what they mean.
func (r *run) hear() {
	if r.sig != nil {
		return
	}
	if r.env.Signals != nil {
		r.sig, r.stop = r.env.Signals()
		return
	}
	ch := make(chan os.Signal, 2)
	signal.Notify(ch, os.Interrupt, syscall.SIGHUP)
	r.sig, r.stop = ch, func() { signal.Stop(ch) }
}

// signalled reports, and takes, a signal heard and not yet taken.
func (r *run) signalled() bool {
	select {
	case <-r.sig:
		return true
	default:
		return false
	}
}

// readLine waits for one line typed at a prompt or a signal: the line and
// true, or false for end of input, a read error (a terminal that is gone), an
// interrupt or a hang-up. A line counts only once it ends with a newline.
func (r *run) readLine(in *bufio.Reader) (string, bool) {
	if r.signalled() {
		return "", false
	}
	type read struct {
		line string
		err  error
	}
	got := make(chan read, 1)
	go func() { // left blocked if a signal comes first: the command ends soon after
		line, err := in.ReadString('\n')
		got <- read{line, err}
	}()
	select {
	case g := <-got:
		if g.err != nil || r.signalled() {
			return "", false
		}
		return strings.TrimSuffix(g.line, "\n"), true
	case <-r.sig:
		return "", false
	}
}

// created follows a command that made a change needing confirmation: it
// states the change and asks the yes/no question, and cancels the change
// unless the answer is yes.
func (r *run) created(p proposed) int {
	if !p.Ask {
		r.describe(p)
		r.say("To confirm it, run: nestbox changes confirm %s", p.ID)
		return api.ExitOK
	}
	return r.ask(p, true)
}

// describe prints a change's description; a line wrapped at the window
// continues under its own text, two cells in.
func (r *run) describe(p proposed) {
	r.prose().Line(0, 2, strings.TrimRight(p.Description, "\n"))
}

// confirmCommand is nestbox changes confirm <id>: the warden shows the
// pending change, the command asks the yes/no question about it, and the
// change stays pending unless the answer is yes.
func (r *run) confirmCommand(_ command, id string) int {
	resp, err := r.call(opDisplay, idArgs{ID: id})
	if err != nil {
		return r.callFailed(err)
	}
	r.notices(resp)
	if !resp.OK {
		return r.refused(resp)
	}
	var p proposed
	if err := resp.DecodeData(&p); err != nil || p.Statement == "" {
		return r.printError(&api.Error{Code: api.CodeInternal, Exit: api.ExitError,
			Message: "The warden showed the change without its statement."})
	}
	return r.ask(p, false)
}

// question asks for the yes or no after a statement that is not itself a
// question of one line.
const question = "Continue?"

// nothingChanged is the line of a declined change whose command names no
// line of its own.
const nothingChanged = "Nothing was changed."

// ask states a pending change and asks the yes/no question, default no: a
// statement of one line ends in [y/N], one of several is followed by the
// question on a line of its own. own: the command made the change,
// and any answer but yes, end of input, an interrupt or a hang-up cancel it;
// otherwise they leave it pending. Once the answer is yes the command sends
// the confirmation, and a signal after that changes nothing.
func (r *run) ask(p proposed, own bool) int {
	r.hear()
	lines := strings.Split(strings.TrimRight(p.Statement, "\n"), "\n")
	if !own && p.Source != "" {
		source := p.Source
		if source == "terminal" {
			source = "the terminal"
		}
		asked := "Asked by " + source
		if !p.Created.IsZero() {
			asked += " at " + stamp(p.Created, r.zone)
		}
		if !p.Expires.IsZero() {
			asked += "; expires " + stamp(p.Expires, r.zone)
		}
		lines = append(lines, asked+".")
	}
	if len(lines) == 1 && strings.HasSuffix(lines[0], "?") {
		// A statement that is itself a question of one line is asked as it is.
		r.prose().Prompt(lines[0] + " [y/N] ")
	} else {
		// A statement of several lines (a diff, a note), or one that is not
		// a question, is read first; the question is a line of its own.
		for _, l := range lines {
			r.prose().Line(0, 2, l)
		}
		r.prose().Prompt(question + " [y/N] ")
	}
	line, ok := r.readLine(bufio.NewReader(r.env.Stdin))
	if !ok || !api.IsYes(line) || r.signalled() {
		if !ok {
			r.prose().Break()
		}
		if own {
			return r.cancelOwn(p)
		}
		r.say("The change is still pending.")
		return api.ExitOK
	}
	return r.sendConfirm(p)
}

// cancelOwn rejects the change the command made. It is told as cancelled
// only once it is sure: the rejection answered, or its reply lost and the
// change found rejected.
func (r *run) cancelOwn(p proposed) int {
	exit := func(code int) int { return code }
	notCancelled := func() {
		r.say("%s was not cancelled; run 'nestbox changes show %s' to see its state.", p.ID, p.ID)
		r.say("Run 'nestbox changes reject %s' to cancel it while it is pending.", p.ID)
	}
	resp, err := r.call(opReject, idArgs{ID: p.ID})
	if err != nil {
		var e *api.Error
		if asError(err, &e) {
			code := r.printError(e)
			notCancelled()
			return exit(code)
		}
		return exit(r.cancelUnknown(p))
	}
	r.notices(resp)
	if !resp.OK {
		r.refused(resp)
		notCancelled()
		return exit(api.ExitError)
	}
	var s stateReply
	_ = resp.DecodeData(&s)
	if s.State != "rejected" {
		r.say("Change %s was not cancelled.", p.ID)
		r.say("%s", stateLine(s, r.zone))
		return exit(api.ExitError)
	}
	r.say("%s", r.cancelled())
	return exit(api.ExitOK)
}

// cancelUnknown follows a rejection whose reply was lost: the change's
// state, read only.
func (r *run) cancelUnknown(p proposed) int {
	s, ok := r.lookup(p.ID)
	switch {
	case ok && s.State == "rejected":
		r.say("%s", r.cancelled())
		return api.ExitOK
	case !ok || s.State == "pending":
		r.say("Not known whether %s was cancelled; run 'nestbox changes show %s' to see its state.", p.ID, p.ID)
		return api.ExitError
	}
	r.say("Change %s was not cancelled.", p.ID)
	r.say("%s", stateLine(s, r.zone))
	return api.ExitError
}

// sendConfirm sends the confirmation once the answer was yes and waits for
// the warden's answer.
func (r *run) sendConfirm(p proposed) int {
	resp, err := r.call(opConfirm, confirmArgs{ID: p.ID})
	if err != nil {
		var e *api.Error
		if asError(err, &e) {
			exit := r.printError(e)
			r.say("The confirmation did not reach the warden; change %s is still pending. Run nestbox changes confirm %s.",
				p.ID, p.ID)
			return exit
		}
		return r.confirmUnknown(p)
	}
	r.notices(resp)
	if !resp.OK {
		return r.refused(resp)
	}
	var s stateReply
	if err := resp.DecodeData(&s); err != nil {
		return r.printError(&api.Error{Code: api.CodeInternal, Exit: api.ExitError,
			Message: "The warden's answer could not be read."})
	}
	return r.finishConfirmed(s, resp)
}

// finishConfirmed prints what became of a confirmed change; only an applied
// change is success. A change still being applied is followed until it ends
// or the wait is over; one still applying then is not a failure: the line
// says how to look.
func (r *run) finishConfirmed(s stateReply, resp api.Response) int {
	if s.State == "applying" {
		s, resp = r.followApply(s, resp)
	}
	code := api.ExitError
	if s.State == "applied" || s.State == "applying" {
		code = api.ExitOK
	}
	if r.json {
		if r.printJSON(resp.Data) != api.ExitOK {
			return api.ExitError
		}
		return code
	}
	switch {
	case s.State == "applied":
		r.say("%s", appliedLine(s.Outcome))
	case s.State == "applying" && s.Outcome != "":
		r.say("%s", s.Outcome)
	case s.State == "applying":
		r.say("%s is still being applied; run 'nestbox changes show %s' to follow it.", s.ID, s.ID)
	default:
		r.say("%s", stateLine(s, r.zone))
	}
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

// cancelled is the line of a change the command made and the answer did not
// confirm: the command's own ("Not added."), else that nothing changed.
func (r *run) cancelled() string {
	if r.cmd.Cancelled != "" {
		return r.cmd.Cancelled
	}
	return nothingChanged
}

// followApply reads a confirmed change's state, read only and printing
// nothing, until it is no longer applying or applyFollowWait has passed; it
// returns the last state read.
func (r *run) followApply(s stateReply, resp api.Response) (stateReply, api.Response) {
	wait := applyFollowWait
	if r.env.FollowScale > 0 {
		wait = time.Duration(float64(wait) * r.env.FollowScale)
	}
	ctx, cancel := clock.WithTimeout(context.Background(), r.env.Clock, wait)
	defer cancel()
	for clock.Sleep(ctx, r.env.Clock, applyFollowPoll) == nil {
		next, nresp, ok := r.lookupResp(s.ID)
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
func (r *run) confirmUnknown(p proposed) int {
	s, ok := r.lookup(p.ID)
	if !ok || s.State == "pending" {
		r.say("Not known whether %s was applied; run 'nestbox changes show %s' to see its state.", p.ID, p.ID)
		return api.ExitError
	}
	r.say("%s", stateLine(s, r.zone))
	if s.State == "applied" {
		return api.ExitOK
	}
	return api.ExitError
}

// lookup reads a change's state, printing nothing; false when it could not
// be read.
func (r *run) lookup(id string) (stateReply, bool) {
	s, _, ok := r.lookupResp(id)
	return s, ok
}

// lookupResp is lookup with the warden's answer as well.
func (r *run) lookupResp(id string) (stateReply, api.Response, bool) {
	resp, err := r.call(opStatus, idArgs{ID: id})
	var s stateReply
	if err != nil || !resp.OK || resp.DecodeData(&s) != nil || s.State == "" {
		return stateReply{}, api.Response{}, false
	}
	return s, resp, true
}

package extcmd

import (
	"encoding/json"
	"fmt"
	"strings"
	"syscall"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/cli/console"
)

// The operations by which a command has its change confirmed and follows it. The menu,
// or the question of the command, was the yes: the change is confirmed at once.
const (
	opReject = "changes_reject"
	opStatus = "changes_status"
)

type changeID struct {
	ID     string `json:"id"`
	Offset *int64 `json:"offset,omitempty"`
}

// standing is how a change stands.
type standing struct {
	ID       string `json:"id"`
	State    string `json:"state"`
	Reason   string `json:"reason"`
	Outcome  string `json:"outcome"`
	Stuck    bool   `json:"stuck"`
	Failures int    `json:"failures"`
	Printed  string `json:"printed"` // what a preparation printed since it was looked at last
	Offset   int64  `json:"offset"`
	Output   string `json:"output"` // the file with all of it

	said  string          // what is true now
	left  bool            // Ctrl+C came as it was applied: nothing more is waited for
	reply json.RawMessage // the answer that this is read of
}

const (
	// followWait is how long a confirmed change is followed that is still being applied.
	followWait = 4 * time.Minute
	// It is looked at soon at first, as most are applied at once, and then ever more
	// rarely, at last every followPoll.
	followFirst = 20 * time.Millisecond
	followPoll  = time.Second
)

// change has the change of the kind with the content made, which the user said yes to:
// it gives how the change stands, with the line that says what is true now, or why
// nothing was changed. beside, when
// set, is done once nestbox has taken the change and before it is confirmed, such as
// giving it what it does not hold itself.
func change(r *console.Run, kind string, content any, beside func(id string) *api.Error) (standing, *api.Error) {
	made, e := propose(r, kind, content)
	if e != nil {
		return standing{}, e
	}
	if n := len(made.Sessions); n > 0 {
		r.Say("This takes the place of %s, which a session proposed and which was not confirmed yet.", strings.Join(made.Sessions, ", "))
	}
	return confirmed(r, made, beside)
}

// asked is a change that was made and is not confirmed.
type asked struct {
	ID        string   `json:"id"`
	Statement string   `json:"statement"`
	Sessions  []string `json:"replaces_of_sessions"`
}

func propose(r *console.Run, kind string, content any) (made asked, e *api.Error) {
	b, err := json.Marshal(content)
	if err != nil {
		return made, failure("The change cannot be written: %v.", err)
	}
	return made, ask(r, kind, json.RawMessage(b), &made)
}

// confirmed confirms the change that was made, after beside, and follows it.
func confirmed(r *console.Run, made asked, beside func(id string) *api.Error) (standing, *api.Error) {
	if beside != nil {
		if e := beside(made.ID); e != nil {
			_ = ask(r, opReject, changeID{ID: made.ID}, nil) // else it expires
			return standing{}, e
		}
	}
	s, e := standingOf(r, opConfirm, changeID{ID: made.ID})
	if e != nil {
		if e.Exit != api.ExitWardenDown && e.Code != codeExtension {
			return standing{}, e
		}
		s = standing{ID: made.ID} // whether it arrived is not known
	}
	return follow(r, s)
}

// standingOf asks op about the change.
func standingOf(r *console.Run, op string, of changeID) (s standing, e *api.Error) {
	var reply json.RawMessage
	if e = ask(r, op, of, &reply); e == nil && json.Unmarshal(reply, &s) != nil {
		e = failure("The warden's answer could not be read.")
	}
	s.reply = reply
	return s, e
}

// follow waits for the end of a confirmed change, or for its first try to fail, after
// which nestbox tries again by itself. What a preparation prints is shown on standard
// error as it comes, and is waited for without a limit. Ctrl+C then ends the preparation;
// a terminal that is closed leaves it to nestbox.
func follow(r *console.Run, s standing) (standing, *api.Error) {
	wait := followWait
	if r.Env.FollowScale > 0 {
		wait = time.Duration(float64(wait) * r.Env.FollowScale)
	}
	r.Hear()
	left := false
	until, next, shown := r.Env.Clock.Now().Add(wait), followFirst, int64(0)
	for s.State == "applying" && !s.Stuck && s.Failures == 0 || s.State == "" {
		if !r.Env.Clock.Now().Before(until) {
			break
		}
		t := r.Env.Clock.NewTimer(next)
		select {
		case <-t.C():
		case sig := <-r.Sig:
			t.Stop()
			if sig == syscall.SIGHUP {
				return s, nil
			}
			_ = ask(r, opReject, changeID{ID: s.ID}, nil) // the change says how it ended
			left = true
		}
		next = min(2*next, followPoll)
		now, e := standingOf(r, opStatus, changeID{s.ID, &shown})
		if e != nil || now.State == "" {
			continue
		}
		if s = now; s.Printed != "" {
			fmt.Fprint(r.Env.Stderr, s.Printed)
			shown, next = s.Offset, followFirst
			until = r.Env.Clock.Now().Add(wait)
		}
		if s.Output != "" && s.State == "applying" {
			until = r.Env.Clock.Now().Add(wait) // a preparation has no limit of time
		}
	}
	for s.Output != "" { // the end of what it printed
		now, e := standingOf(r, opStatus, changeID{s.ID, &shown})
		if e != nil || now.Printed == "" {
			break
		}
		fmt.Fprint(r.Env.Stderr, now.Printed)
		shown = now.Offset
	}
	show := "run 'nestbox changes show " + s.ID + "' to follow it"
	switch {
	case s.State == "applied", s.State == "applying" && s.Outcome != "":
		s.said = s.Outcome
	case s.State == "applying" && s.Failures > 0:
		s.said = s.ID + " is not applied yet: " + strings.TrimSuffix(s.Reason, ".") + ". nestbox tries again; " + show + "."
	case s.State == "applying":
		s.said = s.ID + " is still being applied; " + show + "."
	case s.State == "", s.State == "pending":
		return s, failure("Not known whether %s was applied; %s.", s.ID, show)
	case s.Reason != "":
		return s, failure("%s", s.Reason)
	default:
		return s, failure("%s is %s.", s.ID, s.State)
	}
	s.left = left
	return s, nil
}

// notMade is e with what was not done, where nestbox could not be asked.
func notMade(e *api.Error, what string) *api.Error {
	if e.Exit != api.ExitWardenDown {
		return e
	}
	told := *e
	told.Message = strings.TrimSuffix(e.Message, ".") + "; " + what + "."
	return &told
}

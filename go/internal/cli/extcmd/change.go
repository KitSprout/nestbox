package extcmd

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/cli/console"
	"nestbox/internal/clock"
)

// The operations by which a command has its change confirmed and follows it. The menu,
// or the question of the command, was the yes: the change is confirmed at once.
const (
	opReject = "changes_reject"
	opStatus = "changes_status"
)

type changeID struct {
	ID string `json:"id"`
}

// standing is how a change stands.
type standing struct {
	ID       string `json:"id"`
	State    string `json:"state"`
	Reason   string `json:"reason"`
	Outcome  string `json:"outcome"`
	Stuck    bool   `json:"stuck"`
	Failures int    `json:"failures"`

	said  string          // what is true now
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
	b, err := json.Marshal(content)
	if err != nil {
		return standing{}, failure("The change cannot be written: %v.", err)
	}
	var made changeID
	if e := ask(r, kind, json.RawMessage(b), &made); e != nil {
		return standing{}, e
	}
	if beside != nil {
		if e := beside(made.ID); e != nil {
			_ = ask(r, opReject, made, nil) // else it expires
			return standing{}, e
		}
	}
	s, e := standingOf(r, opConfirm, made)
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
// which nestbox tries again by itself.
func follow(r *console.Run, s standing) (standing, *api.Error) {
	wait := followWait
	if r.Env.FollowScale > 0 {
		wait = time.Duration(float64(wait) * r.Env.FollowScale)
	}
	ctx, cancel := clock.WithTimeout(context.Background(), r.Env.Clock, wait)
	defer cancel()
	next := followFirst
	for (s.State == "applying" && !s.Stuck && s.Failures == 0 || s.State == "") && clock.Sleep(ctx, r.Env.Clock, next) == nil {
		next = min(2*next, followPoll)
		if now, e := standingOf(r, opStatus, changeID{s.ID}); e == nil && now.State != "" {
			s = now
		}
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
	return s, nil
}

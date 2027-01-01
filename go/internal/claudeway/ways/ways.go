// Package ways decides how a session of Claude Code can be asked to begin a turn: by the hook
// of nestbox's that waits there and wakes it, of which the user sees nothing, or where none
// waits by a line on its socket. It does nothing but answer, from what it is given.
package ways

import (
	"time"

	"nestbox/internal/core/reach"
)

// Session is what is known of a session.
type Session struct {
	// Version is of Claude Code; Line, Wake and Question are what is known of it.
	Version              string
	Line, Wake, Question Ability
	// Takes says that it takes a line on its Socket: by its mode, the settings in force and
	// the settings file its service runs with. Closed says that settings keep out what comes
	// from outside, a wake too; DontAsk that its mode denies a question.
	Takes, Closed, DontAsk bool
	Socket                 string
	// Hook says that a hook of nestbox's waits there; where none does, HookGone is since when.
	Hook     bool
	HookGone time.Time
	// Signalled is its newest hook signal.
	Signalled time.Time
	// NoRecord says that its version keeps no record of it that can be read.
	NoRecord bool
	Waits    Waits
}

// Ability is what is known of something a version can do. No with Tried says when it was last
// tried all the same.
type Ability struct {
	No    bool
	Tried time.Time
}

// Waits are the fixed times.
type Waits struct {
	Wake     time.Duration // how long a session is without a hook that waits before its line goes to its socket
	PassOver time.Duration // how long one that did not do what it was asked is passed over, and a version not tried
	Retry    time.Duration // how soon a socket that is not there is looked for again
	Socket   time.Duration // the same in a session that has just begun
}

// asked is one question to a session, with the answer as it grows.
type asked struct {
	Session
	reach.Ask
	out reach.Answer
}

// Can answers whether it can be asked for something.
func (s Session) Can(a reach.Ask) reach.Answer {
	q := &asked{s, a, reach.Answer{Version: s.Version}}
	if a.First {
		q.first()
	} else {
		q.any()
	}
	return q.out
}

func (q *asked) look(t time.Time) {
	if t.After(q.Now) && (q.out.Look.IsZero() || t.Before(q.out.Look)) {
		q.out.Look = t
	}
}

// tries says that what a version counts as without may be tried once more now.
func (q *asked) tries(a Ability) bool {
	if !a.No {
		return true
	}
	next := a.Tried.Add(q.Waits.PassOver)
	q.look(next)
	return !next.After(q.Now)
}

// byHook says that it is woken by the hook that waits, or will be in a moment: one that woke
// its session is followed by another, and none counts as missing for a while.
func (q *asked) byHook() (is, now bool) {
	if q.Wake.No && !q.tries(q.Wake) {
		return false, true
	}
	if q.Hook {
		return true, true
	}
	if end := q.HookGone.Add(q.Waits.Wake); end.After(q.Now) {
		return true, false
	}
	return false, true
}

// passed says that it did not do something at the time and is passed over since.
func (q *asked) passed(missed time.Time) bool {
	end := missed.Add(q.Waits.PassOver)
	if missed.IsZero() || q.Started.After(missed) || !end.After(q.Now) {
		return false
	}
	q.look(end)
	return true
}

func (q *asked) any() {
	hook, now := q.byHook()
	asks := q.Kind == reach.Question
	switch {
	case asks && q.DontAsk:
		q.out.Why = reach.Denied
	case q.Closed:
		q.out.Why = reach.KeptOut
	case !q.Takes && !hook:
		q.out.Why = reach.NoWay
	case !hook && (q.Shut || q.passed(q.Missed)), asks && q.passed(q.NoBox):
		q.out.Why = reach.PassedBy
	case q.NoRecord:
		q.out.Why = reach.NoRecord
	}
	q.out.May, q.out.Unseen, q.out.Denied = q.out.Why == "", hook, asks && q.DontAsk
	if lacks := q.Line.No && !hook || asks && q.Question.No; lacks {
		q.out.Why, q.out.Trial = reach.NoVersion, true
		q.out.May = q.out.May && (hook || q.tries(q.Line)) && (!asks || q.tries(q.Question))
	}
	q.out.Trial = q.out.Trial || hook && q.Wake.No
	q.ready(hook, now, q.HookGone)
}

func (q *asked) ready(hook, now bool, gone time.Time) {
	switch {
	case !now:
		q.out.At = gone.Add(q.Waits.Wake)
	case !hook && q.Socket == "":
		q.out.At = q.Now.Add(q.Waits.Retry)
		if q.First {
			q.out.At = q.Now.Add(q.Waits.Socket)
		}
	default:
		q.out.Ready = true
	}
}

// first is for a session that had no turn yet. It is idle until then, so where its hook waits
// nothing else is asked; and that comes a moment after the session.
func (q *asked) first() {
	for _, at := range []time.Time{q.Since, q.Signalled} {
		if at.After(q.HookGone) {
			q.HookGone = at
		}
	}
	hook, now := q.byHook()
	if q.Again {
		hook, now = false, true
	}
	if q.Closed {
		q.out.Why = reach.KeptOut
	}
	q.out.May, q.out.Unseen, q.out.Blind = q.out.Why == "", hook, hook || !now
	q.ready(hook, now, q.HookGone)
}

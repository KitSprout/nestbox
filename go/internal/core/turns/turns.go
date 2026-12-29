// Package turns is what the modules share of a session's turns: when each began, and
// when and how it ended. The module that keeps the sessions makes the list from the
// hooks' signals and stores it, so that it stands after a restart of the warden, and
// others go by it to say what became of something that a turn was given.
package turns

import (
	"slices"
	"time"

	"nestbox/internal/decl"
)

// End is how a turn ended.
type End string

// The ends.
const (
	Usual       End = "usual"     // the hook of a turn that ended as usual
	Failed      End = "failed"    // the hook of one that ended with an error
	Interrupted End = "interrupt" // the hook of one that was interrupted
	// Recorded is that no hook told an end and the session's transcript shows one. The
	// hook can still come, and says better how it was.
	Recorded End = "recorded"
	// Silent is that nothing told an end for so long that the turn counts as over.
	Silent End = "silent"
	// Cut is that the session's process ended in the turn, and that the session went on
	// with another one.
	Cut End = "cut"
)

// Turn is one turn of a session. Began is zero where nothing told its beginning, Ended
// while it runs.
type Turn struct {
	Began time.Time `json:"began,omitzero"`
	Ended time.Time `json:"ended,omitzero"`
	End   End       `json:"end,omitempty"`
	Class string    `json:"class,omitempty"` // of a failed one: what failed, in Claude Code's word
	// Left is when the session's process ended in the turn. The turn goes on once the
	// session does something in it, such as after the answer to a question that stood.
	Left time.Time `json:"left,omitzero"`
	// Waited says that the turn waited for the user then: its question can stand again, so
	// no time ends it.
	Waited bool `json:"waited,omitempty"`
}

// Runs says that the turn has not ended.
func (t Turn) Runs() bool { return t.Ended.IsZero() }

// kept is how many turns of a session are remembered: what a turn was given is judged at
// its end, and a signal overtakes another by moments.
const kept = 4

// List is a session's newest turns, the oldest first. Its functions give a new one.
type List []Turn

// Newest is the newest turn, the zero Turn where none is known.
func (l List) Newest() Turn {
	if len(l) == 0 {
		return Turn{}
	}
	return l[len(l)-1]
}

// At is the last turn that began by the time, and whether it still ran then.
func (l List) At(at time.Time) (Turn, bool) {
	for _, t := range slices.Backward(l) {
		if !t.Began.After(at) {
			return t, t.Runs() || !t.Ended.Before(at)
		}
	}
	return Turn{}, false
}

func (l List) with(t Turn) List {
	out := append(slices.Clone(l), t)
	return out[max(0, len(out)-kept):]
}

func (l List) set(i int, change func(*Turn)) List {
	out := slices.Clone(l)
	change(&out[i])
	return out
}

func ms(t time.Time) time.Time { return t.Truncate(time.Millisecond) }

// Begins takes a prompt. One that comes into a turn that runs belongs to it.
func (l List) Begins(at time.Time) List {
	at = ms(at)
	switch last := l.Newest(); {
	case len(l) == 0 || !last.Runs() && !at.Before(last.Ended):
		return l.with(Turn{Began: at})
	case last.Runs() && !last.Left.IsZero() && at.After(last.Left):
		return l.set(len(l)-1, func(t *Turn) { t.Ended, t.End = t.Left, Cut }).with(Turn{Began: at})
	}
	return l
}

// Goes takes a sign that the session is in a turn. Where the last one had ended, by a
// hook that another one kept from ending it, another goes on.
func (l List) Goes(at time.Time) List {
	at = ms(at)
	switch last := l.Newest(); {
	case len(l) == 0:
		return l
	case last.Runs() && !last.Left.IsZero() && at.After(last.Left):
		return l.set(len(l)-1, func(t *Turn) { t.Left, t.Waited = time.Time{}, false })
	case !last.Runs() && at.After(last.Ended):
		return l.with(Turn{Began: at})
	}
	return l
}

// Leaves notes that the session's process ended, waited while the turn waited for the user.
func (l List) Leaves(at time.Time, waited bool) List {
	if last := l.Newest(); len(l) == 0 || !last.Runs() || !last.Left.IsZero() {
		return l
	}
	return l.set(len(l)-1, func(t *Turn) { t.Left, t.Waited = ms(at), waited })
}

// Ends takes the end of a turn. prompt is the newest prompt: hooks run beside one
// another, so the one that begins a turn can be heard before the one that ended the turn
// before it.
func (l List) Ends(at time.Time, end End, class string, prompt time.Time) List {
	at, prompt = ms(at), ms(prompt)
	told := end == Usual || end == Failed || end == Interrupted
	if len(l) == 0 {
		return List{{Ended: at, End: end, Class: class}}
	}
	for i := len(l) - 1; i >= 0; i-- {
		t := l[i]
		if t.Began.After(at) {
			continue
		}
		switch {
		case t.Runs():
			l = l.set(i, func(t *Turn) { t.Ended, t.End, t.Class = at, end, class })
			if i == len(l)-1 && (prompt.After(at) || end == Interrupted && prompt.Equal(at) && prompt.After(t.Began)) {
				l = l.with(Turn{Began: prompt})
			}
		case told && t.End == Recorded:
			l = l.set(i, func(t *Turn) { t.End, t.Class = end, class })
		}
		return l
	}
	return l
}

// Overtaken is how long after a line of nestbox's an interrupt can be heard that came
// before it: a line that waited begins its turn some milliseconds after the interrupt.
const Overtaken = 100 * time.Millisecond

// Interrupts is when an interrupt ended its turn that was heard at the time, line being
// when nestbox's newest line was taken, if that was the newest prompt.
func Interrupts(at, line time.Time) time.Time {
	if since := at.Sub(line); !line.IsZero() && since >= 0 && since <= Overtaken {
		return line
	}
	return at
}

// ByHook is the end that a hook event tells; "" for one that ends no turn.
func ByHook(event string) End {
	switch event {
	case decl.HookStop:
		return Usual
	case decl.HookStopFailure:
		return Failed
	case decl.HookInterrupt:
		return Interrupted
	}
	return ""
}

// Hook takes a hook's signal of the session's own turn. mine is false for one of a
// subagent's; prompt is the newest prompt.
func (l List) Hook(event string, at time.Time, class string, mine bool, prompt time.Time) List {
	switch end := ByHook(event); {
	case end != "":
		return l.Ends(at, end, class, prompt)
	case event == decl.HookUserPromptSubmit:
		return l.Begins(at)
	case (event == decl.HookPreToolUse || event == decl.HookPostToolUse) && mine:
		return l.Goes(at)
	}
	return l
}

// Package waiters keeps the hooks of nestbox's that wait, one in each open session, for
// something that is to begin a turn there. Each holds a request open; the answer to it is
// the line that its session is woken with. All of it is in memory: when the warden starts
// again the hooks ask again.
package waiters

import (
	"time"

	"nestbox/internal/core"
	"nestbox/internal/decl"
	"nestbox/internal/proc"
)

// Op is the request that such a hook holds open (hook.OpWait).
const Op = "hook_wait"

// Args are its arguments.
type Args struct {
	Event        string `json:"event"`
	ID           string `json:"id"`
	LocalSession string `json:"session_id,omitempty"`
}

// Reply is its answer: the line, or none where another hook of the session waits already.
type Reply struct {
	Line string `json:"line,omitempty"`
}

// Declare declares the request.
func Declare(d *decl.Decl) {
	d.Op(decl.Op{Name: Op, Kind: decl.HookRequest, Args: Args{}, Reply: Reply{},
		Doc: "The hook that waits in a session asks for the line to wake it with; the answer comes once something is to begin a turn there."})
}

// List are the hooks that wait. It belongs to the warden's loop.
type List struct {
	c     core.Core
	begun time.Time
	held  map[string]waiter
	// gone is since when none has waited in a session, where one did or the session began
	// since the warden did.
	gone map[string]time.Time
	// parent is the process above one that runs, 0 for one that does not.
	parent func(pid int) int
	came   func()
}

type waiter struct {
	call  *core.Call
	above int // the session's process, which is gone when another stands there
}

// New serves the requests; came is called when a hook waits in a session where none did.
func New(c core.Core, parent func(pid int) int, came func()) *List {
	if parent == nil {
		parent = parentOf
	}
	l := &List{c: c, begun: c.Now(), held: map[string]waiter{}, gone: map[string]time.Time{}, parent: parent, came: came}
	c.Handle(Op, l.asked)
	return l
}

func parentOf(pid int) int {
	if i, err := proc.System().Get(pid); err == nil && !i.Ended {
		return i.PPID
	}
	return 0
}

func (l *List) asked(call *core.Call) {
	var a Args
	if !call.Decode(&a) {
		return
	}
	session, pid := call.Caller.Session, call.Caller.PID
	above := l.parent(pid)
	if h, is := l.held[session]; is && l.waits(session) {
		if h.call.Caller.PID != pid && h.above == above { // one hook is enough for a process of a session
			call.Reply(Reply{})
			return
		}
		l.drop(session) // it asks anew, or another process has the session now
	}
	call.Hold()
	l.held[session] = waiter{call, above}
	delete(l.gone, session)
	l.came()
}

// waits says whether the session's hook is there and below the session's own process: that
// of a session that was killed runs on below another for a moment.
func (l *List) waits(session string) bool {
	h, is := l.held[session]
	if !is {
		return false
	}
	if now := l.parent(h.call.Caller.PID); now == 0 || now != h.above {
		l.drop(session)
		l.gone[session] = l.c.Now()
		return false
	}
	return true
}

// drop ends the request of the session's hook without a line.
func (l *List) drop(session string) {
	h, is := l.held[session]
	if delete(l.held, session); is {
		h.call.Reply(Reply{})
	}
}

// In says whether a hook waits in the session, and where none does, since when.
func (l *List) In(session string) (waits bool, since time.Time) {
	if l.waits(session) {
		return true, time.Time{}
	}
	at, is := l.gone[session]
	if !is {
		at = l.begun
	}
	if now := l.c.Now(); at.After(now) { // the clock was set back since
		at, l.gone[session] = now, now
	}
	return false, at
}

// Wake answers the session's hook with the line, by which it is used up; false where none
// waits.
func (l *List) Wake(session, line string) bool {
	if !l.waits(session) {
		return false
	}
	h := l.held[session]
	delete(l.held, session)
	l.gone[session] = l.c.Now()
	h.call.Reply(Reply{Line: line})
	return true
}

// Begins notes that the session's process began: its hook comes in a moment.
func (l *List) Begins(session string) {
	if _, waits := l.held[session]; !waits {
		l.gone[session] = l.c.Now()
	}
}

// Forget drops what is known of a session that has ended.
func (l *List) Forget(session string) {
	l.drop(session)
	delete(l.gone, session)
}

package extensions

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"syscall"

	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/installed"
	"nestbox/internal/decl"
	"nestbox/internal/extensions/listing"
	"nestbox/internal/extform"
)

// toolLists gives each tool process its list of tools, and holds the request of
// one that has the list already until it is another: an extension was added, set,
// updated or removed, a folder was listed or taken off, or a session opened by hand
// makes a call from another folder. No process looks at intervals.
type toolLists struct {
	c    core.Core
	book *book
	held map[int]heldList // by the process that asks, which keeps one request open
	// alive says whether a process is there; one that ended is forgotten.
	alive func(pid int) bool
}

type heldList struct {
	call *core.Call
	mark string
}

func newToolLists(c core.Core, b *book) *toolLists {
	l := &toolLists{c: c, book: b, held: map[int]heldList{}, alive: func(pid int) bool { return syscall.Kill(pid, 0) != syscall.ESRCH }}
	c.Handle(extform.OpToolsList, func(call *core.Call) {
		call.Later()
		b.Fresh("", func() { l.asked(call) }) // one changed by hand since the last list is seen
	})
	c.On(core.OnNotify(installed.NotifyChanged, core.Observe, func(any) { l.look() }))
	c.On(core.OnFact(facts.FactEnabled, core.Observe, func(facts.Change) { l.look() })) // a folder came onto the list or left it
	c.On(core.OnService(facts.FactSpec, decl.HoldsSessions, core.Observe, func(facts.Change) { l.look() }))
	c.On(core.OnNotify(core.NotifyHandPlaced, core.Observe, func(data any) {
		if by, ok := data.(core.Caller); ok {
			l.moved(by)
		}
	}))
	return l
}

func (l *toolLists) asked(call *core.Call) {
	var a extform.ToolsListArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	for pid, h := range l.held { // one request to a process, and none for one that ended
		if pid == call.Caller.PID || !l.alive(pid) {
			delete(l.held, pid)
			h.call.Reply(extform.ToolsListReply{Mark: h.mark})
		}
	}
	now := l.listOf(call)
	if a.Mark != now.Mark {
		call.Reply(now)
		return
	}
	call.Hold()
	l.held[call.Caller.PID] = heldList{call, a.Mark}
}

// moved takes note of the folder that the session of the process by, opened by
// hand, runs in now: its request held came from the one before.
func (l *toolLists) moved(by core.Caller) {
	if h, ok := l.held[by.PID]; ok && h.call.Caller.Dir != by.Dir {
		h.call.Caller.Dir = by.Dir
		l.look()
	}
}

// look answers each request held whose list is another now.
func (l *toolLists) look() {
	for pid, h := range l.held {
		if now := l.listOf(h.call); now.Mark != h.mark {
			delete(l.held, pid)
			h.call.Reply(now)
		}
	}
}

func (l *toolLists) listOf(call *core.Call) extform.ToolsListReply {
	folder, place := call.Place()
	r := extform.ToolsListReply{Tools: listing.ToolsAt(l.c.Declarations(), l.book.list, folder, place)}
	b, _ := json.Marshal(r.Tools)
	sum := sha256.Sum256(b)
	r.Mark = hex.EncodeToString(sum[:8])
	return r
}

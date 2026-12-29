package extensions

import (
	"strconv"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/core/installed"
	"nestbox/internal/decl"
	"nestbox/internal/extension"
	"nestbox/internal/manifest"
	"nestbox/internal/store"
)

// runs answers who asks for the run of an extension's command: the command line and
// the tool process start what they are given, and nothing without an answer.
type runs struct {
	c        core.Core
	book     *book
	services *services
	begun    int // the runs answered so far
}

// movedWait is how long a command waits while the extension's data is moved, which
// takes a moment as a rule; one that waited as long is refused.
const movedWait = 5 * time.Second

func newRuns(c core.Core, b *book, s *services) {
	r := &runs{c: c, book: b, services: s}
	c.Handle(extension.OpRun, r.asked)
	c.Handle(extension.OpRunEnded, func(call *core.Call) {
		var a extension.RunEndedArgs
		if err := call.Args(&a); err != nil {
			call.FailErr(err)
			return
		}
		b.use.end(a.Extension, func(x *run) bool { return x.id == a.Run && x.pid == call.Caller.PID })
		call.Reply(struct{}{})
	})
}

// ordered is what the worker made of a request.
type ordered struct {
	reply   extension.RunReply
	refused *api.Error
	there   bool
}

func (r *runs) asked(call *core.Call) {
	var a extension.RunArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	who := r.caller(call)
	if call.Caller.Hand {
		r.c.Notify(core.NotifyHandPlaced, call.Caller)
		if dir := call.Caller.Dir; dir != "" {
			a.Dir = extension.Text(dir) // its tool process stays in the folder the session was opened in
		}
	}
	call.Later()
	r.services.whenOpen(a.Extension, movedWait, func() { r.order(call, a, who) })
}

// order answers with the run, once the extension's data is in its place or was waited
// for as long as may be.
func (r *runs) order(call *core.Call, a extension.RunArgs, who extension.RunCaller) {
	name, now, folders := a.Extension, r.c.Now(), r.c.Facts().Folders()
	reading(r.book, name, nil, nil, func(found []*extension.Installed, h manifest.Host) (o ordered) {
		if len(found) == 0 {
			return o
		}
		o.there = true
		h.LookPath = manifest.LookPathIn([]string{"PATH=" + string(a.Path)})
		o.reply, o.refused = found[0].Order(a, who, h, now, folders)
		return o
	}, func(o ordered, err error) {
		refused := r.verdict(a, who, o)
		if refused == nil {
			r.begun++
			o.reply.Run = strconv.Itoa(r.begun)
			if !r.book.use.begin(name, &run{id: o.reply.Run, what: "nestbox " + name + " " + a.Command, pid: call.Caller.PID}) {
				refused = extension.Changing(who, name)
			}
		}
		if refused == nil {
			if id := call.Caller.Session; id != "" {
				r.c.Notify(installed.NotifyCalled, installed.Called{Extension: name, Session: id})
			}
			call.Reply(o.reply)
			return
		}
		switch {
		case refused.Exit != api.ExitNotAllowed:
			call.Fail(refused)
		case who.Session && call.Caller.RunUnknown:
			call.Unplaced() // whether its folder may cannot be said yet
		default:
			call.Refuse(refused.Code, refused)
		}
	})
}

// verdict is why the run is refused all the same, now that the loop has it: what a
// later reading found counts, which may have ended first.
func (r *runs) verdict(a extension.RunArgs, who extension.RunCaller, o ordered) *api.Error {
	latest := r.book.of(a.Extension)
	switch {
	case !o.there || latest == nil:
		return extension.Gone(a.Extension, a.Command)
	case o.refused != nil:
		return o.refused
	}
	return latest.May(who, a.Command)
}

// caller is who asks, by what the system says of its process: a command with no
// Claude Code above it is a person's or a program's of the host, any other a
// session's.
func (r *runs) caller(call *core.Call) extension.RunCaller {
	if call.Caller.Class == decl.Terminal {
		return extension.RunCaller{OwnTerminal: call.TTY}
	}
	folder, place := call.Place()
	who := extension.RunCaller{Session: true, Tool: call.Caller.Class == decl.ToolProcess || call.Caller.Hand, Hand: place.Hand, Folder: folder,
		Unread: place.Hand && call.Caller.Dir == ""}
	if who.Tool {
		_ = r.c.Tx(func(tx *store.Tx) error {
			who.Address = core.SessionAddresses(r.c, tx)[call.Caller.Session]
			return nil
		})
	}
	return who
}

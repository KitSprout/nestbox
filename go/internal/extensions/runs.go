package extensions

import (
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
}

func newRuns(c core.Core, b *book, s *services) {
	r := &runs{c, b, s}
	c.Handle(extension.OpRun, r.asked)
}

// ordered is what the worker made of a request.
type ordered struct {
	reply   extension.RunReply
	refused *api.Error
	there   bool
	moving  bool // a command is at work on the extension's files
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
	name, now, lay, folders := a.Extension, r.c.Now(), r.c.Layout(), r.c.Facts().Folders()
	soon := r.services.changing[name]
	call.Later()
	reading(r.book, name, nil, nil, func(found []*extension.Installed, h manifest.Host) (o ordered) {
		if len(found) == 0 {
			return o
		}
		o.there = true
		if o.moving = extension.Moving(lay, name, now.Before(soon)); o.moving {
			return o
		}
		h.LookPath = manifest.LookPathIn([]string{"PATH=" + string(a.Path)})
		o.reply, o.refused = found[0].Order(a, who, h, now, folders)
		return o
	}, func(o ordered, err error) {
		refused := r.verdict(a, who, o, soon)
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
// later reading found counts, which may have ended first, and that a command began to
// change the extension since the request came, when soon was what was known of that.
func (r *runs) verdict(a extension.RunArgs, who extension.RunCaller, o ordered, soon time.Time) *api.Error {
	latest := r.book.of(a.Extension)
	since, changing := r.services.changing[a.Extension]
	switch {
	case !o.there || latest == nil:
		return extension.Gone(a.Extension, a.Command)
	case o.moving || changing && !since.Equal(soon):
		return extension.Changing(who, a.Extension)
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

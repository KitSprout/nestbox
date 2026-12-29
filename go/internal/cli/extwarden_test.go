package cli

import (
	"cmp"
	"errors"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/cli/console"
	"nestbox/internal/extension"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/manifest"
)

// listing is a warden that says of the extensions what their files say, as the real
// one does; it passes on to next, when there is one, what that knows.
type listing struct {
	lay  layout.Layout
	next console.Client
	list error // when set, the list of the extensions fails with it
	// who asks for a run; the zero value is whoever sits at the terminal.
	who extension.RunCaller
	run error // when set, the request for a run fails with it
	// answers changes the answer to one; stop is asked when a service is to be stopped.
	answers func(*extension.RunReply)
	stop    func(name string) *api.Error
}

func (w listing) Call(req api.Request) (api.Response, error) {
	switch req.Op {
	case extension.OpList:
		var refused *api.Error
		if errors.As(w.list, &refused) && refused.Exit != api.ExitWardenDown {
			return api.Fail(refused), nil // an answer, as a warden gives it
		}
		if w.list != nil {
			return api.Response{}, w.list
		}
		var a extension.ListArgs
		if err := req.DecodeArgs(&a); err != nil {
			return api.Response{}, err
		}
		h := manifest.ThisHost("0.3.0")
		list := extension.List(w.lay, h)
		if a.Extension != "" {
			x, err := extension.Open(w.lay, h, a.Extension)
			if list = nil; err == nil {
				list = []*extension.Installed{x}
			}
		}
		return api.Reply(extension.ListAll(list, h))
	case extension.OpRun:
		if w.run != nil {
			return api.Response{}, w.run
		}
		var a extension.RunArgs
		if err := req.DecodeArgs(&a); err != nil {
			return api.Response{}, err
		}
		who := w.who
		who.OwnTerminal = !who.Session && req.TTY
		h := manifest.ThisHost("0.3.0")
		x, err := extension.Open(w.lay, h, a.Extension)
		if err != nil {
			return api.Fail(extension.Gone(a.Extension, a.Command)), nil
		}
		reply, refused := x.Order(a, who, h, time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC), nil)
		if refused != nil {
			return api.Fail(refused), nil
		}
		if w.answers != nil {
			w.answers(&reply)
		}
		return api.Reply(reply)
	case extension.OpServiceStop:
		var a extension.ServiceArgs
		_ = req.DecodeArgs(&a)
		if w.stop != nil {
			if e := w.stop(a.Extension); e != nil {
				return api.Response{}, e
			}
			return api.Reply(struct{}{})
		}
		if w.next == nil {
			return api.Reply(struct{}{})
		}
	case extension.OpServiceLines:
		var a extension.ServiceArgs
		_ = req.DecodeArgs(&a)
		n := extension.ReadServiceNote(w.lay, a.Extension)
		if n.State == ipc.StateRunning || n.LastEnd == nil {
			return api.Reply(extension.ServiceLines{Lines: []string{}})
		}
		return api.Reply(extension.ServiceLines{Lines: n.LastEnd.Lines})
	}
	if w.next != nil {
		return w.next.Call(req)
	}
	return api.Response{}, &api.Error{Code: "no_warden", Exit: api.ExitError, Message: "The warden cannot be reached."}
}

// wardenDown is a warden that does not run.
func wardenDown(code string) error {
	return &api.Error{Code: cmp.Or(code, console.CodeWardenDown), Exit: api.ExitWardenDown, Message: "The nestbox warden is not running."}
}

package cli

import (
	"cmp"
	"errors"
	"sync"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/cli/console"
	"nestbox/internal/coretest"
	"nestbox/internal/extension"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/manifest"
)

// listing is a warden that says of the extensions what their files say, as the real
// one does; it passes on to next, when there is one, what that knows.
type listing struct {
	t    testing.TB
	lay  layout.Layout
	next console.Client
	list error // when set, the list of the extensions fails with it
	// who asks for a run; the zero value is whoever sits at the terminal.
	who extension.RunCaller
	run error // when set, the request for a run fails with it
	// answers changes the answer to one; stop is asked when a service is to be stopped.
	answers func(*extension.RunReply)
	stop    func(name string) *api.Error
	// lost loses the answer to that many writes, each written all the same.
	lost *int
}

// stands is how extensions stand by what the real warden knows beside their rows, by
// the data location and the name.
var stands sync.Map

// stand says how the extension name stands from now on.
func stand(lay layout.Layout, name string, s extension.Stand) {
	stands.Store(lay.Data+" "+name, s)
}

func (w listing) look(h manifest.Host, name string) (*extension.Installed, error) {
	x, err := coretest.OpenExtension(w.lay, h, name)
	if err == nil {
		if s, ok := stands.Load(w.lay.Data + " " + name); ok {
			x.Stand = s.(extension.Stand)
		}
	}
	return x, err
}

// installedIn is what the real command reads of the database.
func installedIn(lay layout.Layout) map[string]string {
	out := map[string]string{}
	for _, name := range coretest.ExtensionNames(lay) {
		r, _ := coretest.ExtensionRow(lay, name)
		out[name] = r.Source.Address
	}
	return out
}

// away is a warden that can be away, the list of the extensions apart.
type away interface{ isAway() bool }

func (w *messagesWarden) isAway() bool { return w.down }
func (w *reportWarden) isAway() bool   { return w.down }

func (w listing) Call(req api.Request) (api.Response, error) {
	if n, ok := w.next.(away); ok && n.isAway() && (req.Op == extension.OpRow || req.Op == extension.OpWrite) {
		return api.Response{}, wardenDown("")
	}
	if resp, ok := w.change(req); ok {
		return resp, nil
	}
	switch req.Op {
	case extension.OpRow:
		var a extension.RowArgs
		if err := req.DecodeArgs(&a); err != nil {
			return api.Response{}, err
		}
		r, ok := coretest.ExtensionRow(w.lay, a.Extension)
		if !ok {
			return api.Fail(&api.Error{Code: api.CodeNotFound, Exit: api.ExitError, Message: "none"}), nil
		}
		reply := extension.RowReply{Row: r}
		if x, err := w.look(manifest.ThisHost("0.3.0"), a.Extension); err == nil {
			reply.ReportReason = x.Stand.Report.Reason
		}
		return api.Reply(reply)
	case extension.OpWrite:
		var a extension.WriteArgs
		if err := req.DecodeArgs(&a); err != nil {
			return api.Response{}, err
		}
		if r, there := coretest.ExtensionRow(w.lay, a.Extension); a.Record == nil && !there || a.Record != nil && r.Revision == a.From+1 {
			return api.Reply(struct{}{}) // it is asked again
		} else if r.Revision != a.From {
			return api.Fail(&api.Error{Code: extension.CodeChanged, Exit: api.ExitError, Message: "changed"}), nil
		}
		err := error(nil)
		if a.Record == nil {
			err = coretest.RemoveExtension(w.lay, a.Extension)
		} else {
			if a.Record.Messages != nil { // the warden goes by the manifest
				a.Record.Messages.Subscribe, a.Record.Messages.Inbox = nil, nil
			}
			err = coretest.SaveExtension(w.lay, a.Extension, *a.Record)
		}
		if err != nil {
			return api.Response{}, err
		}
		if w.lost != nil && *w.lost > 0 {
			*w.lost--
			return api.Response{}, wardenDown("")
		}
		return api.Reply(struct{}{})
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
		var list []*extension.Installed
		for _, name := range coretest.ExtensionNames(w.lay) {
			if x, err := w.look(h, name); err == nil && (a.Extension == "" || name == a.Extension) {
				list = append(list, x)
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
		x, err := coretest.OpenExtension(w.lay, h, a.Extension)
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
		x, err := w.look(manifest.ThisHost("0.3.0"), a.Extension)
		if err != nil || x.Stand.Service.State == ipc.StateRunning || x.Stand.Service.LastEnd == nil {
			return api.Reply(extension.ServiceLines{Lines: []string{}})
		}
		return api.Reply(extension.ServiceLines{Lines: append([]string{}, x.Stand.Service.Lines...)})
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

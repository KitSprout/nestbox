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
	"nestbox/internal/extform"
	"nestbox/internal/extrun"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/manifest"
)

// extWarden is a warden that says of the extensions what their files say, as the real
// one does; it passes on to next, when there is one, what that knows.
type extWarden struct {
	t    testing.TB
	lay  layout.Layout
	next console.Client
	list error // when set, the list of the extensions fails with it
	// who asks for a run; the zero value is whoever sits at the terminal.
	who coretest.RunCaller
	run error // when set, the request for a run fails with it
	// answers changes the answer to one.
	answers func(*extrun.RunReply)
}

// stands is how extensions stand by what the real warden knows beside their rows, by
// the data location and the name.
var stands sync.Map

// stand says how the extension name stands from now on.
func stand(lay layout.Layout, name string, s extform.Stand) {
	stands.Store(lay.Data+" "+name, s)
}

func (w extWarden) look(h manifest.Host, name string) (*extform.Installed, error) {
	x, err := coretest.OpenExtension(w.lay, h, name)
	if err == nil {
		if s, ok := stands.Load(w.lay.Data + " " + name); ok {
			x.Stand = s.(extform.Stand)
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

func (w extWarden) Call(req api.Request) (api.Response, error) {
	if n, ok := w.next.(away); ok && n.isAway() && coretest.OfExtension(req.Op) {
		return api.Response{}, wardenDown("")
	}
	if resp, ok := w.change(req); ok {
		return resp, nil
	}
	switch req.Op {
	case extform.OpList:
		var refused *api.Error
		if errors.As(w.list, &refused) && refused.Exit != api.ExitWardenDown {
			return api.Fail(refused), nil // an answer, as a warden gives it
		}
		if w.list != nil {
			return api.Response{}, w.list
		}
		var a extform.ListArgs
		if err := req.DecodeArgs(&a); err != nil {
			return api.Response{}, err
		}
		h := manifest.ThisHost("0.3.0")
		var list []*extform.Installed
		for _, name := range coretest.ExtensionNames(w.lay) {
			if x, err := w.look(h, name); err == nil && (a.Extension == "" || name == a.Extension) {
				list = append(list, x)
			}
		}
		return api.Reply(coretest.ListExtensions(list, h))
	case extrun.OpRun:
		if w.run != nil {
			return api.Response{}, w.run
		}
		var a extrun.RunArgs
		if err := req.DecodeArgs(&a); err != nil {
			return api.Response{}, err
		}
		who := w.who
		who.OwnTerminal = !who.Session && req.TTY
		h := manifest.ThisHost("0.3.0")
		x, err := coretest.OpenExtension(w.lay, h, a.Extension)
		if err != nil {
			return api.Fail(coretest.RunGone(a.Extension, a.Command)), nil
		}
		reply, refused := coretest.OrderRun(w.lay, x, a, who, h, time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC))
		if refused != nil {
			return api.Fail(refused), nil
		}
		if w.answers != nil {
			w.answers(&reply)
		}
		return api.Reply(reply)
	case extform.OpServiceLines:
		var a extform.ServiceArgs
		_ = req.DecodeArgs(&a)
		x, err := w.look(manifest.ThisHost("0.3.0"), a.Extension)
		if err != nil || x.Stand.Service.State == ipc.StateRunning || x.Stand.Service.LastEnd == nil {
			return api.Reply(extform.ServiceLines{Lines: []string{}})
		}
		return api.Reply(extform.ServiceLines{Lines: append([]string{}, x.Stand.Service.Lines...)})
	}
	if w.next != nil {
		return w.next.Call(req)
	}
	return api.Response{}, &api.Error{Code: "no_warden", Exit: api.ExitError, Message: "The warden cannot be reached."}
}

// wardenDown is a warden that does not run.
func wardenDown(code string) error {
	return &api.Error{Code: cmp.Or(code, console.CodeWardenDown), Exit: api.ExitWardenDown, Message: "nestbox's background process is not running."}
}

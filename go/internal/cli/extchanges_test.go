package cli

import (
	"sync"

	"nestbox/internal/api"
	"nestbox/internal/coretest"
	"nestbox/internal/extension"
	"nestbox/internal/layout"
)

// changers are the wardens that make the changes of the extensions, by the data
// location. A command that no longer waits for an answer can ask while its test ends.
var changers sync.Map

func changer(lay layout.Layout) *coretest.ExtensionChanges {
	x, _ := changers.Load(lay.Data)
	of, _ := x.(*coretest.ExtensionChanges)
	return of
}

// change answers a request about a change of an extension; false for any other.
func (w extWarden) change(req api.Request) (api.Response, bool) {
	x := changer(w.lay)
	switch {
	case coretest.OfExtension(req.Op):
		if x == nil {
			x = coretest.NewExtensionChanges(w.t, w.lay, "0.3.0", "web", "docs")
			changers.Store(w.lay.Data, x)
			w.t.Cleanup(func() { changers.Delete(w.lay.Data) })
		}
	case req.Op != opConfirm && req.Op != opReject && req.Op != opStatus, x == nil, !x.Knows(req):
		return api.Response{}, false
	}
	resp := x.Answer(req)
	var l extension.LookReply
	if req.Op == extension.OpLook && resp.OK && resp.DecodeData(&l) == nil { // what the module of the reports says
		if s, ok := stands.Load(w.lay.Data + " " + l.Name); ok {
			l.ReportReason = s.(extension.Stand).Report.Reason
			resp, _ = api.Reply(l)
		}
	}
	return resp, true
}

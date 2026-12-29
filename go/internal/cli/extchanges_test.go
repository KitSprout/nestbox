package cli

import (
	"nestbox/internal/api"
	"nestbox/internal/coretest"
	"nestbox/internal/extension"
)

// changers are the wardens that make the changes of the extensions, by the data
// location; the tests that have one run one after the other.
var changers = map[string]*coretest.ExtensionChanges{}

// change answers a request about a change of an extension; false for any other.
func (w listing) change(req api.Request) (api.Response, bool) {
	x := changers[w.lay.Data]
	switch {
	case coretest.OfExtension(req.Op):
		if x == nil {
			x = coretest.NewExtensionChanges(w.t, w.lay, "0.3.0", "web", "docs")
			changers[w.lay.Data] = x
			w.t.Cleanup(func() { delete(changers, w.lay.Data) })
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

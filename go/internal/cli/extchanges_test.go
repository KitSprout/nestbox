package cli

import (
	"nestbox/internal/api"
	"nestbox/internal/coretest"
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
	return x.Answer(req), true
}

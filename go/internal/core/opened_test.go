package core_test

import (
	"strings"
	"testing"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/opened"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/ipc"
)

// A session that nestbox opened with an earlier version's plugin is told so itself: a
// restart of its folder's service would not renew it, so the folder is not marked, and
// one with the present plugin takes no mark away.
func TestTheOldPluginOfASessionThatNestboxOpenedIsNotItsFolders(t *testing.T) {
	h := coretest.New(t, coretest.Options{Folders: []string{"web"}, PluginProtocol: api.PluginProtocol + 5})
	send := func(background bool, pv int) api.Response {
		req, _ := api.NewRequest(coredecl.OpSignal, "", coredecl.SignalArgs{Event: "Stop"})
		req.PV = pv
		c := core.Caller{Class: decl.ToolProcess, Folder: "web", Session: "s", Background: background}
		var got api.Response
		req.Op = coredecl.OpToolCall
		h.W.Request(c, req, func(r api.Response) { got = r })
		h.Settle()
		return got
	}
	behind := func() bool { return h.W.Facts().PluginBehind(ipc.Folder("web")) }
	if r := send(true, api.PluginProtocol); r.OK || !strings.Contains(r.Error.Message, "opened with an earlier version") || behind() {
		t.Errorf("%+v, the folder is marked: %v", r.Error, behind())
	}
	send(false, api.PluginProtocol)
	send(true, api.PluginProtocol+5)
	if !behind() {
		t.Error("the mark of the service's session went with another's request")
	}
}

func TestWithoutAModuleThatOpensSessionsNoneIsOpened(t *testing.T) {
	var c core.Core
	h := coretest.New(t, coretest.Options{NoKeeper: true}, &testModule{name: "asks", start: func(cc core.Core) error { c = cc; return nil }})
	var err error
	core.OpenSession(c, opened.Request{Folder: "web"}, func(_ opened.Session, e error) { err = e })
	h.Settle()
	if err == nil {
		t.Error("no reason was given")
	}
}

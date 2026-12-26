package mcp

import (
	"strings"
	"testing"

	"nestbox/internal/api"
	"nestbox/internal/coretest"
	"nestbox/internal/switchlog"
)

func TestAToolSaysThatNestboxIsBeingUpdated(t *testing.T) {
	t.Parallel()
	lay := coretest.TempLayout(t)
	j := &switchlog.Journal{ID: "sw-1", Caller: switchlog.CallerUpdate, Kind: switchlog.KindConversion, From: "0.4.1", To: "0.5.0"}
	j.Begin(switchlog.StageConvert, t0)
	coretest.PlantJournal(t, lay, j)
	said := func() (string, string) {
		r := runMCP(t, lay, RoleFolder, callLine(1, "get_it", `{}`))
		res := r.byID(t, 1)["result"].(map[string]any)
		if res["isError"] != true {
			t.Errorf("%v", res)
		}
		return res["content"].([]any)[0].(map[string]any)["text"].(string), string(r.trace)
	}
	text, trace := said()
	if !strings.HasPrefix(text, "nestbox is updating to 0.5.0 (convert), so this request was not sent.") || !strings.Contains(trace, `"code":"warden_down"`) {
		t.Errorf("%q, trace %s", text, trace)
	}
	j.End(switchlog.OutcomeDone, "", "", t0)
	coretest.PlantJournal(t, lay, j)
	if text, _ := said(); strings.Contains(text, "updating") {
		t.Errorf("after it: %q", text)
	}

	// The warden ends with the request in hand: whether it was carried out is
	// not known, and why it ended is.
	j.Result = nil
	coretest.PlantJournal(t, lay, j)
	fakeWarden(t, lay, func(api.Request) (api.Response, bool) { return api.Response{}, false })
	if text, _ := said(); !strings.Contains(text, "not certain") || !strings.Contains(text, "nestbox is updating to 0.5.0") {
		t.Errorf("cut off: %q", text)
	}
}

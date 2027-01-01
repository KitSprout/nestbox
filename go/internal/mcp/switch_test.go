package mcp

import (
	"errors"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/clocktest"
	"nestbox/internal/coretest"
	"nestbox/internal/proc"
	"nestbox/internal/switchlog"
)

func TestAToolSaysThatNestboxIsBeingUpdated(t *testing.T) {
	t.Parallel()
	lay := coretest.TempLayout(t)
	j := &switchlog.Journal{ID: "sw-1", Caller: switchlog.CallerUpdate, Kind: switchlog.KindConversion, From: "0.4.1", To: "0.5.0"}
	self := switchlog.Self(proc.System())
	j.Driver = &self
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
	j.Driver = nil
	coretest.PlantJournal(t, lay, j)
	if text, _ := said(); text != "nestbox is updating to 0.5.0 (convert), and nothing drives it: run 'nestbox install' to settle it. This request was not sent." {
		t.Errorf("with nobody to drive it: %q", text)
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

func TestAToolNamesTheFolderThatIsAway(t *testing.T) {
	t.Parallel()
	lay := coretest.TempLayout(t)
	if err := errors.Join(os.MkdirAll(lay.Data, 0o700), os.Symlink("/nowhere/logs", lay.Logs())); err != nil {
		t.Fatal(err)
	}
	r := runMCP(t, lay, RoleFolder, callLine(1, "get_it", `{}`))
	text := r.byID(t, 1)["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	if want := "nestbox's background process is not running, so this request was not sent: " + lay.Logs() + " is a link to /nowhere/logs, which is not there."; !strings.HasPrefix(text, want) {
		t.Errorf("%q", text)
	}
}

func TestAToolSaysThatTheJournalCannotBeRead(t *testing.T) {
	t.Parallel()
	lay := coretest.TempLayout(t)
	coretest.PlantUnreadableJournal(t, lay)
	r := runMCP(t, lay, RoleFolder, callLine(1, "get_it", `{}`))
	text := r.byID(t, 1)["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.HasPrefix(text, "nestbox's background process is not running, so this request was not sent: the journal of the last switch of versions cannot be read for now: open ") ||
		strings.Contains(text, "by itself") {
		t.Errorf("%q", text)
	}
}

// What cannot begin during a switch of versions begins at its end: the tool
// asks again until then, and says what it waited for when that takes too long.
func TestAToolWaitsForTheJobThatStandsBeforeIt(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		waits int // how often it is told to wait
		step  time.Duration
		want  string
	}{"it ends": {2, api.AskAgain, "begun"}, "it does not end": {1 << 30, callTimeout, "not begun: it waits for the update on trial to end"}} {
		lay := coretest.TempLayout(t)
		n := 0
		fakeWarden(t, lay, func(api.Request) (api.Response, bool) {
			if n++; n <= c.waits {
				return api.Response{V: api.Version, OK: true, WaitingFor: "switch"}, true
			}
			return ok(t, "begun"), true
		})
		clk, done := clocktest.New(t0), make(chan result, 1)
		go func() { done <- relay{lay: lay, clk: clk}.call(t.Context(), "c", "get_it", nil) }()
		for res := (result{}); res.text == ""; {
			select {
			case res = <-done:
				if !strings.Contains(res.text, c.want) || res.isError != (c.waits > 2) {
					t.Errorf("%s: %+v", name, res)
				}
			default:
				if next, armed := clk.Next(); armed && next.Sub(clk.Now()) <= api.AskAgain { // it sleeps before it asks again
					clk.Advance(c.step)
				}
				runtime.Gosched()
			}
		}
	}
}

func TestAToolDoesNotTakeASwitchLeftBehindForAnUpdate(t *testing.T) {
	t.Parallel()
	lay := coretest.TempLayout(t)
	j := &switchlog.Journal{ID: "sw-1", Caller: switchlog.CallerInstall, Kind: switchlog.KindRolling, To: "0.5.0", Driver: &switchlog.Driver{}}
	j.Begin(switchlog.StageCheck, t0)
	coretest.PlantJournal(t, lay, j)
	if text, _ := callText(t, runMCP(t, lay, RoleFolder, callLine(1, "get_it", `{}`)), 1); !strings.Contains(text, "not running") {
		t.Errorf("%q", text)
	}
}

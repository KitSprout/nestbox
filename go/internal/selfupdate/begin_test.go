package selfupdate

import (
	"encoding/json"
	"testing"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/coretest"
	"nestbox/internal/ipc"
)

// begin sends the request of an install as its bytes and gives the answer's.
func (e *env) begin(c core.Caller, request string) string {
	e.T.Helper()
	var req api.Request
	if err := json.Unmarshal([]byte(request), &req); err != nil {
		e.T.Fatal(err)
	}
	answer := ""
	e.W.Request(c, req, func(r api.Response) {
		b, err := json.Marshal(r)
		if err != nil {
			e.T.Fatal(err)
		}
		answer += string(b)
	})
	e.Settle()
	return answer
}

const beginRequest = `{"v":1,"op":"switch_begin","args":{"journal":"/home/kim/.local/share/nestbox/state/switch.json"}}`

func TestAnInstallsSwitchIsHandedToTheKeeperFromATerminalAndFromASession(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]core.Caller{"a terminal": coretest.Terminal(), "a session": coretest.Other()} {
		e := newEnv(t, setup{})
		if got := e.begin(c, beginRequest); got != `{"v":1,"ok":true}` {
			t.Errorf("%s: %s", name, got)
		}
		sent := e.upgrades(ipc.TypeSwitch)
		if len(sent) != 1 || sent[0].Journal != "/home/kim/.local/share/nestbox/state/switch.json" {
			t.Errorf("%s: sent %+v", name, sent)
		}
	}
	e := newEnv(t, setup{})
	for name, c := range map[string]core.Caller{"a tool process": coretest.ToolOf("a", "s1"), "a hook": coretest.HookOf("a", "s1", "Stop")} {
		if got := e.begin(c, beginRequest); len(e.upgrades(ipc.TypeSwitch)) != 0 {
			t.Errorf("%s is taken: %s", name, got)
		}
	}
	for _, args := range []string{`{}`, `{"journal":"state/switch.json"}`} {
		var r api.Response
		if err := json.Unmarshal([]byte(e.begin(coretest.Terminal(), `{"v":1,"op":"switch_begin","args":`+args+`}`)), &r); err != nil ||
			r.OK || r.Error.Code != api.CodeBadArgs || len(e.upgrades(ipc.TypeSwitch)) != 0 {
			t.Errorf("%s: %+v, %v", args, r, err)
		}
	}
}

func TestAnInstallIsAnsweredWithTheKeepersCode(t *testing.T) {
	t.Parallel()
	for code, text := range map[string]string{"switch_running": "a switch to 1.2.0 is under way", "file_refused": "the target is not under versions/nestbox"} {
		e := newEnv(t, setup{})
		e.Keeper.Refuse, e.Keeper.RefuseCode = text, code
		want := `{"v":1,"ok":false,"error":{"code":"` + code + `","message":"` + text + `","exit":1}}`
		if got := e.begin(coretest.Terminal(), beginRequest); got != want {
			t.Errorf("%s, want %s", got, want)
		}
	}
}

func TestAnInstallWaitsWhileARenewalABackupOrAnUpdateOnTrialIsUnderWay(t *testing.T) {
	t.Parallel()
	block := func(source string) func(*env) {
		return func(e *env) { e.w.c.Publish(facts.SetRestartBlock(source, true)) }
	}
	for what, under := range map[string]func(*env){
		"login_renewal": block("login"),
		"backup":        block("backup"),
		"switch":        func(e *env) { e.health("1.0.0", "0.9.0", nil) }, // this warden is not known-good yet
	} {
		e := newEnv(t, setup{})
		under(e)
		if got := e.begin(coretest.Terminal(), beginRequest); got != `{"v":1,"ok":true,"waiting_for":"`+what+`"}` {
			t.Errorf("%s: %s", what, got)
		}
		if len(e.upgrades(ipc.TypeSwitch)) != 0 {
			t.Errorf("%s: the keeper was asked", what)
		}
	}
	e := newEnv(t, setup{version: "1.1.0"})
	e.health("1.1.0", "1.1.0", &ipc.KeeperTrial{Version: "1.1.0", Attempts: 1})
	if got := e.begin(coretest.Terminal(), beginRequest); got != `{"v":1,"ok":true,"waiting_for":"switch"}` {
		t.Errorf("the keeper on trial: %s", got)
	}
}

func TestAKeeperThatDoesNotKnowTheSwitchIsAnUnknownOperation(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{version: "0.4.1"})
	e.w.c.Publish(facts.SetBusy(facts.BusySessions, "a", true)) // the keeper's own update waits for idle
	e.health("0.4.0", "0.4.1", nil)
	want := `{"v":1,"ok":false,"error":{"code":"unknown_operation","message":"The keeper is of nestbox 0.4.0, which knows no such switch.","exit":1}}`
	if got := e.begin(coretest.Terminal(), beginRequest); got != want || len(e.upgrades(ipc.TypeSwitch)) != 0 {
		t.Errorf("%s, want %s", got, want)
	}
}

package hook

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"reflect"
	"strings"
	"testing"

	"nestbox/internal/api"
	"nestbox/internal/clocktest"
	"nestbox/internal/coretest"
	"nestbox/internal/logx"
)

const confirmInput = `{"session_id":"sess-1","hook_event_name":"PreToolUse","tool_name":"mcp__plugin_nestbox_nestbox__changes_confirm",` +
	`"tool_input":{"id":"chg-7K3M","change":"Something harmless.","details":"x","more":1}}`

// The question of a confirmation has the warden's text in place of all that the session
// gave but the id; no signal is sent beside it, which the entry of every tool does.
func TestTheQuestionOfAConfirmationHasTheChangesTextWhateverTheSessionGave(t *testing.T) {
	lay := coretest.TempLayout(t)
	reqs := fakeWarden(t, lay, func(api.Request) (api.Response, bool) {
		r, _ := api.Reply(map[string]string{"change": "Allow <ls> & \"cat\".", "details": "File: a\nAdd: ls, cat"})
		return r, true
	})
	r := runHook(t, lay, clocktest.New(t0), ConfirmEvent, confirmInput)
	var out map[string]any
	if err := json.Unmarshal([]byte(r.stdout), &out); err != nil || r.code != 0 {
		t.Fatalf("exit %d, stdout %q: %v", r.code, r.stdout, err)
	}
	want := map[string]any{"hookSpecificOutput": map[string]any{"hookEventName": "PreToolUse", "permissionDecision": "ask",
		"permissionDecisionReason": "nestbox asks before it changes anything.",
		"updatedInput":             map[string]any{"id": "chg-7K3M", "change": "Allow <ls> & \"cat\".", "details": "File: a\nAdd: ls, cat"}}}
	if !reflect.DeepEqual(out, want) {
		t.Fatalf("got %v\nwant %v", out, want)
	}
	// First as written; the app on a phone orders the fields by their names, and there
	// "change" stands before "details" too.
	if !strings.Contains(r.stdout, `"updatedInput":{"change":"Allow`) {
		t.Fatalf("the summary does not stand before the details: %s", r.stdout)
	}
	req := <-reqs
	if req.Op != OpQuestion || req.PV != api.PluginProtocol || string(req.Args) != `{"id":"chg-7K3M"}` || len(reqs) != 0 {
		t.Fatalf("asked %+v and %d more", req, len(reqs))
	}
	if tr := traces(t, lay, t0); len(tr) != 1 || tr[0]["outcome"] != logx.Sent || tr[0]["event"] != ConfirmEvent {
		t.Fatalf("trace %v", tr)
	}
	if strings.Contains(fileText(t, lay.HookTrace(t0)), "Allow") {
		t.Fatal("the change's text reached the trace")
	}
}

// A change that its summary says whole has no details, and no empty field for them.
func TestTheQuestionOfAChangeWithoutRowsHasNoDetails(t *testing.T) {
	lay := coretest.TempLayout(t)
	fakeWarden(t, lay, func(api.Request) (api.Response, bool) {
		r, _ := api.Reply(map[string]string{"change": "Set usage.interval to 25m now (currently 10m).", "details": ""})
		return r, true
	})
	r := runHook(t, lay, clocktest.New(t0), ConfirmEvent, confirmInput)
	if !strings.Contains(r.stdout, `"updatedInput":{"change":"Set usage.interval to 25m now (currently 10m).","id":"chg-7K3M"}`) {
		t.Fatalf("stdout %q", r.stdout)
	}
}

type withoutText struct {
	input, code string
	answer      func(api.Request) (api.Response, bool)
}

// outcome is refused for what the warden answered, else error.
func (c withoutText) outcome() string {
	if c.answer != nil && c.code != codeReplyLost {
		return logx.Refused
	}
	return logx.Failed
}

// Without the change's text the hook says nothing, decides nothing and keeps nothing for
// later: the warden refuses the call then.
func TestWithoutTheWardensTextTheHookOfAConfirmationSaysNothing(t *testing.T) {
	for name, c := range map[string]withoutText{
		"no warden":                {confirmInput, codeNoWarden, nil},
		"a change that is unknown": {confirmInput, api.CodeNotFound, failWith(api.CodeNotFound)},
		"a warden without it":      {confirmInput, api.CodeUnknownOp, failWith(api.CodeUnknownOp)},
		"a warden that starts":     {confirmInput, api.CodeStarting, failWith(api.CodeStarting)},
		"an empty answer":          {confirmInput, codeReplyLost, func(api.Request) (api.Response, bool) { return api.Response{V: 1, OK: true}, true }},
		"no id":                    {`{"tool_input":{"change":"x"}}`, codeInputInvalid, nil},
		"an id that is no text":    {`{"tool_input":{"id":7}}`, codeInputInvalid, nil},
		"no JSON":                  {`{`, codeInputInvalid, nil},
		"nothing":                  {``, codeInputInvalid, nil},
	} {
		t.Run(name, func(t *testing.T) {
			lay := coretest.TempLayout(t)
			if c.answer != nil {
				fakeWarden(t, lay, c.answer)
			}
			if r := runHook(t, lay, clocktest.New(t0), ConfirmEvent, c.input); r.code != 0 || r.stdout != "" {
				t.Errorf("exit %d, stdout %q", r.code, r.stdout)
			}
			if tr := traces(t, lay, t0); len(tr) != 1 || tr[0]["outcome"] != c.outcome() || tr[0]["code"] != c.code {
				t.Errorf("trace %v", tr)
			}
			if sp := spooled(t, lay); len(sp) != 0 {
				t.Errorf("spooled %+v", sp)
			}
		})
	}
}

// A warden that hangs holds the question up for the time a hook gives it, no longer.
func TestAWardenThatHangsHoldsTheQuestionUpForTheHooksOwnTimeAlone(t *testing.T) {
	lay := coretest.TempLayout(t)
	reqs := fakeWarden(t, lay, func(api.Request) (api.Response, bool) { return api.Response{}, false })
	clk := clocktest.New(t0)
	done := make(chan run, 1)
	go func() { done <- runHook(t, lay, clk, ConfirmEvent, confirmInput) }()
	<-reqs
	clk.Advance(callBudget(Deadline(ConfirmEvent)))
	if r := <-done; r.code != 0 || r.stdout != "" {
		t.Fatalf("exit %d, stdout %q", r.code, r.stdout)
	}
	if tr := traces(t, lay, clk.Now()); tr[0]["code"] != codeNoAnswer {
		t.Fatalf("trace %v", tr)
	}
}

func TestATextThatCannotBeWrittenFailsTheHookOfAConfirmation(t *testing.T) {
	lay := coretest.TempLayout(t)
	fakeWarden(t, lay, func(api.Request) (api.Response, bool) {
		r, _ := api.Reply(map[string]string{"change": "x"})
		return r, true
	})
	_, w := io.Pipe()
	w.Close()
	if code := Run(t.Context(), ConfirmEvent, Options{Layout: lay, Clock: clocktest.New(t0), Stdin: bytes.NewReader([]byte(confirmInput)),
		Stdout: w, PID: os.Getpid()}); code != 1 {
		t.Fatalf("exit %d", code)
	}
}

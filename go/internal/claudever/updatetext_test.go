package claudever

import (
	"strings"
	"testing"

	"nestbox/internal/core/coredecl"
	"nestbox/internal/coretest"
)

func TestTheUpdateStateNamesTheChannelTheModeAndTheLastCheck(t *testing.T) {
	e := newEnv(t, setup{})
	var u coredecl.UpdateReply
	e.Decode(e.Call(coretest.Terminal(), false, coredecl.OpUpdate, nil), &u)
	if len(u.Parts) != 1 {
		t.Fatalf("parts %+v", u.Parts)
	}
	for _, want := range []string{"in use; channel latest, update mode auto, "} {
		if !strings.Contains(u.Parts[0].Text, want) {
			t.Errorf("the text lacks %q: %q", want, u.Parts[0].Text)
		}
	}
}

func TestUpdateNowAnswersStableFieldsUnderClaude(t *testing.T) {
	e := newEnv(t, setup{})
	var u coredecl.UpdateReply
	e.Decode(e.Call(coretest.Terminal(), true, coredecl.OpUpdateNw, nil), &u)
	if len(u.Parts) != 1 || u.Parts[0].Key != "claude" {
		t.Fatalf("parts %+v", u.Parts)
	}
	st, ok := u.Parts[0].State.(map[string]any)
	if !ok || st["checking"] != true || st["channel"] == "" {
		t.Errorf("the fields: %+v", u.Parts[0].State)
	}
}

// update run --now switches a busy folder too, for the version it takes or
// finds being taken, and leaves the setting as it is.
func TestUpdateRunNowDoesNotWaitForABusyFolder(t *testing.T) {
	t.Parallel()
	for name, first := range map[string]bool{"a version it takes": false, "a rollout that waits": true} {
		e := newEnv(t, setup{world: func(w *world) { w.busy["b"] = true }})
		e.publish(newV)
		if first {
			e.updateNow()
			e.Signal("a", "c1", "SessionStart", nil)
			if e.exeOf("b") != e.Layout.ClaudeExe(oldV) {
				t.Fatalf("%s: b %q", name, e.exeOf("b"))
			}
		}
		if r := e.Call(coretest.Terminal(), true, coredecl.OpUpdateNw, coredecl.UpdateArgs{Now: true}); !r.OK {
			t.Fatalf("%s: %+v", name, r.Error)
		}
		e.Settle()
		for _, f := range []string{"a", "b"} {
			e.Signal(f, "c-"+f, "SessionStart", nil)
			e.Settle()
		}
		if e.exeOf("b") != e.Layout.ClaudeExe(newV) {
			t.Errorf("%s: the busy folder still waits: %+v", name, e.m.ro)
		}
	}
}

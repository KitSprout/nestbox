package claude

import (
	"strings"
	"testing"

	"nestbox/internal/core/coredecl"
	"nestbox/internal/coretest"
	"nestbox/internal/switchlog"
	"nestbox/internal/versions/items"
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
	if !ok || st["checking"] != true {
		t.Errorf("the fields: %+v", u.Parts[0].State)
	}
	// The channel is read with the check, so the answer cannot name it: it would
	// be that of the check before.
	if _, named := st["channel"]; named || u.Parts[0].Text != "Claude Code is being checked for a new version." {
		t.Errorf("the answer: %+v", u.Parts[0])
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

// nestbox's own update may replace the warden while it downloads the Claude
// Code version update run --now asked for: the next warden takes it up at
// once, still without waiting for idle, in off mode too.
func TestAVersionAskedForIsTakenUpByTheNextWardenWithItsOptions(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{world: func(w *world) { w.busy["b"], w.update = true, "claude = \"off\"\n" }})
	e.publish(newV)
	e.m.setVersion(newV, items.Downloading, "")
	e.m.taking.Store(true)
	if r := e.Call(coretest.Terminal(), true, coredecl.OpUpdateNw, coredecl.UpdateArgs{Now: true}); !r.OK {
		t.Fatalf("%+v", r.Error)
	}
	// The next warden is another process: it has what is stored only.
	e.m.vers, e.m.takeNow = map[string]*items.Item{}, false
	e.m.taking.Store(false)
	e.Restart()
	for _, f := range []string{"a", "b"} {
		e.Signal(f, "c-"+f, "SessionStart", nil)
		e.Settle()
	}
	if e.exeOf("b") != e.Layout.ClaudeExe(newV) {
		t.Fatalf("the busy folder runs %q; rollout %+v, version %+v", e.exeOf("b"), e.m.ro, e.m.vers[newV])
	}
	if v := e.m.vers[newV]; v.Asked != nil {
		t.Fatalf("the options stay with the version taken: %+v", v.Asked)
	}
	if by := e.m.last.By; by == nil || by.Type != switchlog.AskedByTerminal {
		t.Errorf("the last switch: %+v, asked for by %+v", e.m.last, by)
	}
}

func TestTheUpdateStateIsAllInItsDocumentedForm(t *testing.T) {
	e := newEnv(t, setup{})
	e.PartOfUpdate("claude")
}

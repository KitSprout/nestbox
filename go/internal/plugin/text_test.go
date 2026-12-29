package plugin_test

import (
	"strings"
	"testing"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/hooktext"
	"nestbox/internal/coretest"
	"nestbox/internal/ipc"
	"nestbox/internal/plugin"
)

func TestTheSessionStartTextHasNoEventAndStatusShowsIt(t *testing.T) {
	w := newWorld(t, nil, "web", "docs")
	w.emit(codeNeedsYou, "docs", "A folder needs the user.")
	w.s.c.Publish(facts.SetSession("c1", &facts.Session{ID: "c1", Folder: "web", Address: "box/web/1"}))
	for _, folder := range []string{"web", core.EntryFolder} {
		got := w.text(folder, "c1", plugin.OpSessionStartText)
		if strings.Contains(got.Context, "needs the user") || strings.Contains(got.Context, "open event") {
			t.Errorf("%s: an event is in the text:\n%s", folder, got.Context)
		}
	}
	if got := w.text("web", "c1", plugin.OpSessionStartText); got.Context != "This session's address in nestbox is box/web/1." {
		t.Errorf("the text is not the address alone:\n%s", got.Context)
	}
	if n := len(w.open("test_needs_you")); n != 1 {
		t.Errorf("the event is not open: %d", n)
	}
}

func TestTheTextIsComposedFromEveryContributorAndCutAtTheLimit(t *testing.T) {
	w := newWorld(t, nil, "web")
	w.piece["SessionStart"] = hooktext.Piece{Context: "This session's address is box/web/1.", Title: "web/1"}
	w.piece["UserPromptSubmit"] = hooktext.Piece{Context: strings.Repeat("x", 20000)}

	got := w.text("web", "c1", plugin.OpSessionStartText)
	if got.Context != "This session's address is box/web/1." || got.Title != "web/1" {
		t.Fatalf("%+v", got)
	}
	w.mu.Lock()
	req := w.asked[0]
	w.mu.Unlock()
	if req != (hooktext.Request{Event: "SessionStart", Folder: "web", Session: "c1", LocalSession: "s-c1", ID: "id1"}) {
		t.Fatalf("the contributors were asked %+v", req)
	}
	if turn := w.text("web", "c1", plugin.OpTurnText); len([]rune(turn.Context)) != 9000 {
		t.Fatalf("the turn text has %d characters", len([]rune(turn.Context)))
	}
}

func TestThereIsNoHelpToolAndTheHelpIsASkillOfThePlugin(t *testing.T) {
	for _, d := range core.Decls(plugin.New()) {
		for _, tool := range d.Tools() {
			if tool.Name == "help" {
				t.Fatalf("the module %s declares a help tool", d.Module())
			}
		}
	}
}

func TestTheTextHasTheSessionsAddressAndTitleFromWhatSessionsPublished(t *testing.T) {
	w := newWorld(t, nil, "web")
	w.s.c.Publish(facts.SetSession("c1", &facts.Session{ID: "c1", Folder: "web", Address: "box/web/3", HookTitle: "web/3 topic"}))
	got := w.text("web", "c1", plugin.OpSessionStartText)
	if got.Context != "This session's address in nestbox is box/web/3." || got.Title != "web/3 topic" {
		t.Fatalf("%+v", got)
	}
	if turn := w.text("web", "c1", plugin.OpTurnText); turn.Context != "" || turn.Title != "web/3 topic" {
		t.Fatalf("turn %+v", turn)
	}
	if answer := w.text("web", "c1", plugin.OpAnswerText); answer != (plugin.TextReply{}) {
		t.Fatalf("after an answer, where Claude Code takes no title: %+v", answer)
	}
}

func TestAPluginOlderThanServedGetsNoTextSoNoMessageIsDeliveredAndTheFolderIsMarked(t *testing.T) {
	w := newWorldAt(t, api.PluginProtocol+5, nil, nil, "web")
	w.piece["SessionStart"] = hooktext.Piece{Context: "a message for this session"}
	w.piece["UserPromptSubmit"] = hooktext.Piece{Context: "a message for this session"}
	for _, op := range []string{plugin.OpSessionStartText, plugin.OpTurnText} {
		event := "SessionStart"
		if op == plugin.OpTurnText {
			event = "UserPromptSubmit"
		}
		r := w.h.Call(coretest.HookOf("web", "c1", event), false, op, plugin.TextArgs{Event: event, ID: "id1", LocalSession: "s-c1"})
		if r.OK || r.Error.Code != api.CodePluginProtocol {
			t.Fatalf("%s: %+v", op, r)
		}
	}
	w.mu.Lock()
	asked := len(w.asked)
	w.mu.Unlock()
	if asked != 0 {
		t.Fatalf("the contributors were asked %d times", asked)
	}
	if !w.h.W.Facts().PluginBehind(ipc.Folder("web")) {
		t.Fatal("the folder is not marked as needing a restart")
	}
}

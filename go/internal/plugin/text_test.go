package plugin_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/hooktext"
	"nestbox/internal/coretest"
	"nestbox/internal/events"
	"nestbox/internal/plugin"
	"nestbox/internal/settings"
)

// subscribed is the settings of a host whose files hold the given text.
func subscribed(t *testing.T, host, folders string) *settings.Set {
	t.Helper()
	reg, err := settings.NewRegistry(events.KeyDefaults, events.KeyEntry, events.KeyFolder)
	if err != nil {
		t.Fatal(err)
	}
	set, rep := reg.Parse(map[settings.File][]byte{
		settings.HostFile:    []byte(string(settings.NewFile(settings.HostFile)) + host),
		settings.FoldersFile: []byte(string(settings.NewFile(settings.FoldersFile)) + folders),
	})
	if set == nil {
		t.Fatalf("settings: %v", rep.Problems)
	}
	return set
}

func TestWithNoSubscriptionTheSessionStartTextHasNoEventAndStatusShowsIt(t *testing.T) {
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

func TestTheFolderOrTheEntryThatSubscribesToEventsGetsOneLineOfTheOpenActionEvents(t *testing.T) {
	set := subscribed(t, "entry.subscribe = [\"events\"]\n",
		"[[folder]]\nshort = \"web\"\npath = \"/srv/web\"\nsubscribe = [\"events\"]\n\n[[folder]]\nshort = \"docs\"\npath = \"/srv/docs\"\n")
	w := newWorldWith(t, nil, set, "web", "docs")
	w.emit(codeNeedsYou, "docs", "A folder needs the user.")
	w.emit(codeOther, "", "Another matter.")
	w.emit(codeRecord, "", "Only for the record.")
	for _, folder := range []string{core.EntryFolder, "web"} {
		got := w.text(folder, "c1", plugin.OpSessionStartText).Context
		for _, want := range []string{"2 open events", "test_needs_you", "test_other", "relay these to the user in one line"} {
			if !strings.Contains(got, want) {
				t.Errorf("%s: the text lacks %q:\n%s", folder, want, got)
			}
		}
		if strings.Contains(got, "A folder needs the user.") || strings.Contains(got, "Only for the record") || strings.Contains(got, "\n") {
			t.Errorf("%s: more than one line, or a record in it:\n%s", folder, got)
		}
	}
	if got := w.text("docs", "c2", plugin.OpSessionStartText); got.Context != "" {
		t.Errorf("a folder that does not subscribe got:\n%s", got.Context)
	}
}

func TestADefaultSubscriptionAppliesToFoldersThatWriteNoneAndATableDeliversInFull(t *testing.T) {
	set := subscribed(t, "defaults.subscribe = [{ kind = \"event\", code = \"test_needs_you\", when = \"start\" }]\n",
		"[[folder]]\nshort = \"web\"\npath = \"/srv/web\"\n\n[[folder]]\nshort = \"docs\"\npath = \"/srv/docs\"\nsubscribe = []\n")
	w := newWorldWith(t, nil, set, "web", "docs")
	w.emit(codeNeedsYou, "docs", "A folder needs the user.")
	w.emit(codeOther, "", "Another matter.")
	got := w.text("web", "c1", plugin.OpSessionStartText).Context
	if !strings.Contains(got, "1 open event ") || !strings.Contains(got, "A folder needs the user.") ||
		strings.Contains(got, "Another matter.") || !strings.Contains(got, "events_list") {
		t.Errorf("the default's table was not applied in full:\n%s", got)
	}
	if got := w.text("docs", "c2", plugin.OpSessionStartText).Context; got != "" {
		t.Errorf("a folder writing an empty list got:\n%s", got)
	}
}

func TestAnEventClosedByItsCauseOrMarkedHandledIsNotBroughtIn(t *testing.T) {
	set := subscribed(t, "defaults.subscribe = [\"events\"]\n", "")
	w := newWorldWith(t, nil, set, "web")
	w.emit(codeNeedsYou, "", "Needs the user.")
	ev := w.open("test_needs_you")
	if len(ev) != 1 {
		t.Fatalf("%d events open", len(ev))
	}
	if err := w.s.c.Events().Ack(context.Background(), ev[0].ID, "terminal"); err != nil {
		t.Fatal(err)
	}
	if got := w.text("web", "c1", plugin.OpSessionStartText).Context; got != "" {
		t.Errorf("an acknowledged event was brought in:\n%s", got)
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
	if req != (hooktext.Request{Event: "SessionStart", Folder: "web", Session: "c1", LocalSession: "s-c1"}) {
		t.Fatalf("the contributors were asked %+v", req)
	}
	if turn := w.text("web", "c1", plugin.OpTurnText); len([]rune(turn.Context)) != 9000 {
		t.Fatalf("the turn text has %d characters", len([]rune(turn.Context)))
	}
}

func TestManyEventsAreListedAsFarAsTheyFitAndTheRestCounted(t *testing.T) {
	w := newWorldWith(t, nil, subscribed(t, "defaults.subscribe = [{ kind = \"event\", when = \"start\" }]\n", ""), "web")
	for i := 0; i < 80; i++ {
		w.emit(codeNeedsYou, "", fmt.Sprintf("Event number %d. %s", i, strings.Repeat("padding ", 40)))
	}
	got := w.text("web", "c1", plugin.OpSessionStartText)
	if n := len([]rune(got.Context)); n > 9000 || n < 4000 {
		t.Fatalf("%d characters", n)
	}
	if !strings.Contains(got.Context, "80 open events") || !strings.Contains(got.Context, "more events are not listed.") ||
		!strings.Contains(got.Context, "More: events_list.") {
		t.Fatalf("the count of the rest or the pointer is missing:\n%s", got.Context[len(got.Context)-300:])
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
	w.s.c.Publish(facts.SetSession("c2", &facts.Session{ID: "c2", Folder: "web", Address: "box/web/4", AskTitle: true}))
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
	ask := w.text("web", "c2", plugin.OpSessionStartText)
	if !strings.Contains(ask.Context, "box/web/4.") || !strings.Contains(ask.Context, `"web/4 <topic>"`) || ask.Title != "" {
		t.Fatalf("%+v", ask)
	}
}

func TestTheEventsPartWithItsNoticeLineStaysWithinItsOwnBound(t *testing.T) {
	subs := "defaults.subscribe = [{ kind = \"event\", when = \"start\", code = \"test_needs_you\", do = \"deliver\" }, " +
		"{ kind = \"event\", when = \"start\", code = \"test_other\", do = \"notice\" }]\n"
	w := newWorldWith(t, nil, subscribed(t, subs, ""), "web")
	for i := 0; i < 80; i++ {
		w.emit(codeNeedsYou, "", fmt.Sprintf("Event number %d. %s", i, strings.Repeat("padding ", 40)))
	}
	w.emit(codeOther, "", "Another one.")
	got := w.text("web", "c1", plugin.OpSessionStartText).Context
	if n := len([]rune(got)); n > hooktext.EventsTextMax {
		t.Fatalf("the events' part has %d characters, over %d", n, hooktext.EventsTextMax)
	}
	if !strings.Contains(got, "test_other") || !strings.Contains(got, "more events are not listed.") {
		t.Fatalf("the notice line or the count of the rest is missing:\n%s", got[len(got)-400:])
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
	if !w.h.W.Facts().PluginBehind("web") {
		t.Fatal("the folder is not marked as needing a restart")
	}
}

func TestAnEventHeldToATimeOfDayIsToldAtTheFirstStartAfterIt(t *testing.T) {
	clock := newWorld(t, nil).h.Clock.Now().Add(2 * time.Hour).In(time.Local).Format("15:04")
	w := newWorldWith(t, nil, subscribed(t, "defaults.subscribe = [{ kind = \"event\", when = \"start\", at = \""+clock+"\" }]\n", ""), "web")
	w.emit(codeNeedsYou, "", "Needs the user.")
	if got := w.text("web", "c1", plugin.OpSessionStartText).Context; got != "" {
		t.Errorf("before the time:\n%s", got)
	}
	w.h.Advance(2 * time.Hour)
	if got := w.text("web", "c1", plugin.OpSessionStartText).Context; !strings.Contains(got, "Needs the user.") {
		t.Errorf("after it:\n%s", got)
	}
}

func TestASessionsOwnItemsCountWithItsFoldersWhenItStartsAgain(t *testing.T) {
	w := newWorldWith(t, nil, subscribed(t, "", "[[folder]]\nshort = \"web\"\npath = \"/srv/web\"\nsubscribe = [\"events\"]\n"), "web", "docs")
	clock := w.h.Clock.Now().Add(2 * time.Hour).In(time.Local).Format("15:04")
	w.own = map[string][]any{"held": {map[string]any{"kind": "event", "at": clock}}, "asks": {"events"}}
	w.emit(codeNeedsYou, "", "Needs the user.")
	if got := w.text("web", "held", plugin.OpSessionStartText).Context; got != "" {
		t.Errorf("its own time does not hold the event:\n%s", got)
	}
	for folder, session := range map[string]string{"web": "other", "docs": "asks"} {
		if got := w.text(folder, session, plugin.OpSessionStartText).Context; !strings.Contains(got, "1 open event ") {
			t.Errorf("%s in %s:\n%s", session, folder, got)
		}
	}
}

package inbox_test

import (
	"regexp"
	"strings"
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/coretest"
	"nestbox/internal/inbox"
)

const asks12h = "inbox.waiting_notice_after = \"12h\"\ndefaults.subscribe = [\"messages\"]\n"

// askWorld has the sessions n1 of notes and w1 of web, idle, the user silent in
// notes for 13 hours, and the first look behind it.
func askWorld(t *testing.T, settings string) *world {
	t.Helper()
	w := newWorld(t, opt{settings: settings})
	w.idle("n1", "notes", "1", 13*time.Hour)
	w.idle("w1", "web", "1", 0)
	w.h.Advance(2 * time.Minute)
	return w
}

// idle opens a session in which the user last spoke that long ago.
func (w *world) idle(id, folder, seq string, ago time.Duration) {
	w.status[id] = "idle"
	w.said(id, ago)
	w.open(id, folder, seq)
}

func (w *world) said(id string, ago time.Duration) {
	w.talks[id] = core.Talk{Said: w.h.Clock.Now().Add(-ago), Signalled: w.h.Clock.Now().Add(-ago)}
}

// lineTaken has the session's hook take the newest line, which it gives the text of.
func (w *world) lineTaken(folder, session string) string {
	w.t.Helper()
	if len(w.lines) == 0 {
		w.t.Fatal("no line was written")
	}
	to, text, _ := strings.Cut(w.lines[len(w.lines)-1], " ")
	if to != session {
		w.t.Fatalf("the line went to %s, want %s", to, session)
	}
	w.status[session] = "busy"
	w.h.Signal(folder, session, "UserPromptSubmit", map[string]string{"prompt": text})
	return w.turn(folder, session)
}

func (w *world) box(folder, session string) {
	w.h.Signal(folder, session, "PreToolUse", map[string]string{"tool_name": "AskUserQuestion"})
	w.status[session] = "waiting"
}

// answer answers the box and gives what the hook brings with it; the turn then
// ends.
func (w *world) answer(folder, session, a string) string {
	w.said(session, 0)
	w.h.Signal(folder, session, "PostToolUse", map[string]any{"tool_name": "AskUserQuestion",
		"tool_response": map[string]any{"questions": []any{"Bring it in", "Later"}, "answers": map[string]string{"q": a}}})
	text := w.text(folder, session, "PostToolUse")
	if text != "" {
		w.h.Call(coretest.HookOf(folder, session, "PostToolUse"), false, inbox.OpDelivered, inbox.DeliveredArgs{Event: "PostToolUse"})
	}
	return text
}

func (w *world) turnEnds(folder, session string) {
	w.status[session] = "idle"
	w.h.Signal(folder, session, "Stop", map[string]any{"background_tasks": []any{}})
}

func TestASilentUserIsAskedAndTheAnswerBringsTheMessagesIn(t *testing.T) {
	t.Parallel()
	w := askWorld(t, asks12h)
	first := w.mustSend("w1", "notes", "the build is red")
	if len(w.lines) != 1 || !regexp.MustCompile(`^n1 nestbox: 1 message waits for this session; question \w+\. Without`).MatchString(w.lines[0]) {
		t.Fatalf("lines %q", w.lines)
	}
	text := w.lineTaken("notes", "n1")
	if !strings.Contains(text, `"notes: 1 message waiting, from box/web/1. No conversation here for 13 hours. Bring it in now?"`) ||
		strings.Contains(text, "the build is red") {
		t.Fatalf("the text that asks: %s", text)
	}
	w.box("notes", "n1")
	second := w.mustSend("w1", "notes", "and the docs")
	w.h.Advance(14 * time.Hour)
	if len(w.lines) != 1 || w.state(first) != "unread" {
		t.Fatalf("with the box up: lines %q, the message %s", w.lines, w.state(first))
	}
	got := w.answer("notes", "n1", "Bring it in")
	if !strings.Contains(got, "the build is red") || !strings.Contains(got, "and the docs") {
		t.Fatalf("the answer brings %q", got)
	}
	if w.state(first) != "read" || w.state(second) != "read" {
		t.Fatalf("%s, %s after the answer", w.state(first), w.state(second))
	}
}

func TestAnyAnswerButBringItInBringsNothingIn(t *testing.T) {
	t.Parallel()
	w := askWorld(t, asks12h)
	id := w.mustSend("w1", "notes", "the build is red")
	w.lineTaken("notes", "n1")
	w.box("notes", "n1")
	for _, a := range []string{"[No preference]", "look at the README first", "Later"} {
		if got := w.answer("notes", "n1", a); got != "" || w.state(id) != "unread" {
			t.Fatalf("%s brings %q, the message %s", a, got, w.state(id))
		}
	}
}

func TestLaterIsNotAskedAgainAndTheNextTurnBringsItIn(t *testing.T) {
	t.Parallel()
	w := askWorld(t, asks12h)
	id := w.mustSend("w1", "notes", "the build is red")
	w.lineTaken("notes", "n1")
	w.box("notes", "n1")
	w.answer("notes", "n1", "Later")
	// Sent by Claude Code when the service was restarted under the box.
	w.h.Signal("notes", "n1", "UserPromptSubmit", map[string]string{"prompt": ""})
	if got := w.turn("notes", "n1"); got != "" {
		t.Fatalf("the empty prompt brings %q", got)
	}
	w.turnEnds("notes", "n1")
	w.h.Advance(13 * time.Hour)
	if len(w.lines) != 1 || w.state(id) != "unread" {
		t.Fatalf("lines %q, the message %s", w.lines, w.state(id))
	}
	// A new one is asked about, and an answer now brings both in.
	w.mustSend("w1", "notes", "and the docs")
	if text := w.lineTaken("notes", "n1"); len(w.lines) != 2 || !strings.Contains(text, "2 messages waiting") {
		t.Fatalf("lines %q, text %s", w.lines, text)
	}
	w.box("notes", "n1")
	w.h.Signal("notes", "n1", "Interrupt", map[string]string{"source": "user"})
	w.h.Signal("notes", "n1", "UserPromptSubmit", map[string]string{"prompt": "what now?"})
	if got := w.turn("notes", "n1"); !strings.Contains(got, "the build is red") || !strings.Contains(got, "and the docs") {
		t.Fatalf("the user's next turn brings %q", got)
	}
}

func TestAnEmptyPromptOfTheUsersOwnBringsTheMessagesIn(t *testing.T) {
	t.Parallel()
	w := askWorld(t, asks12h)
	w.mustSend("w1", "notes", "the build is red")
	w.lineTaken("notes", "n1")
	w.box("notes", "n1")
	w.answer("notes", "n1", "Later")
	w.turnEnds("notes", "n1")
	w.h.Signal("notes", "n1", "UserPromptSubmit", map[string]string{"prompt": ""})
	if got := w.turn("notes", "n1"); !strings.Contains(got, "the build is red") {
		t.Fatalf("brings %q", got)
	}
}

func TestNothingIsAskedWithTheSettingOffOrWhereSendersOnlyAreShown(t *testing.T) {
	t.Parallel()
	w := askWorld(t, "defaults.subscribe = [\"messages\"]\n")
	w.mustSend("w1", "notes", "x")
	w.h.Advance(14 * time.Hour)
	if len(w.lines) != 0 {
		t.Fatalf("off: %q", w.lines)
	}
	w = askWorld(t, asks12h+"[entry]\nsender_only = true\n")
	w.idle("e1", core.EntryFolder, "1", 13*time.Hour)
	w.mustSend("w1", core.EntryFolder, "x")
	w.h.Advance(14 * time.Hour)
	if len(w.lines) != 0 {
		t.Fatalf("senders only: %q", w.lines)
	}
}

func TestALineThatComesTooLateAsksNothing(t *testing.T) {
	t.Parallel()
	for name, meanwhile := range map[string]func(*world, string){
		"the user has spoken":   func(w *world, _ string) { w.said("n1", 0) },
		"the message was taken": func(w *world, id string) { w.mark(id, "done") },
	} {
		w := askWorld(t, asks12h)
		id := w.mustSend("w1", "notes", "the build is red")
		meanwhile(w, id)
		if text := w.lineTaken("notes", "n1"); !strings.Contains(text, "ignore the line") || strings.Contains(text, "AskUserQuestion") {
			t.Errorf("%s: %q", name, text)
		}
	}
	// One of an earlier question, or not of nestbox's.
	w := askWorld(t, asks12h)
	w.mustSend("w1", "notes", "the build is red")
	w.lines = append(w.lines, "n1 nestbox: 1 message waits for this session; question old1. Without a note from nestbox, do nothing.")
	if text := w.lineTaken("notes", "n1"); !strings.Contains(text, "ignore the line") {
		t.Errorf("another question's line: %q", text)
	}
	w.lines = w.lines[:1]
	if text := w.lineTaken("notes", "n1"); !strings.Contains(text, "AskUserQuestion") {
		t.Errorf("the question's own line after it: %q", text)
	}
}

func TestALineNotTakenOrNotWrittenIsTriedAgain(t *testing.T) {
	t.Parallel()
	w := askWorld(t, asks12h)
	w.deaf = true
	w.mustSend("w1", "notes", "x")
	w.deaf = false
	w.h.Advance(2 * time.Minute)
	if len(w.lines) != 1 {
		t.Fatalf("not written at first: %d lines", len(w.lines))
	}
	w.h.Advance(11 * time.Hour)
	if len(w.lines) != 1 {
		t.Fatalf("not taken: asked again after 11 hours")
	}
	w.h.Advance(2 * time.Hour)
	if len(w.lines) != 2 {
		t.Fatalf("not taken: %d lines after 13 hours", len(w.lines))
	}
	// Its turn ends without the box: again after the set time.
	w.lineTaken("notes", "n1")
	w.turnEnds("notes", "n1")
	w.h.Advance(10 * time.Hour)
	if len(w.lines) != 2 {
		t.Fatal("no box: asked again before 12 hours since the line")
	}
	w.h.Advance(3 * time.Hour)
	if len(w.lines) != 3 {
		t.Fatalf("no box: %d lines later", len(w.lines))
	}
}

func TestABusySessionIsAskedOnceItIsIdle(t *testing.T) {
	t.Parallel()
	w := askWorld(t, asks12h)
	w.status["n1"] = "busy"
	w.mustSend("w1", "notes", "x")
	w.h.Advance(5 * time.Minute)
	if len(w.lines) != 0 {
		t.Fatal("a busy session was asked")
	}
	w.status["n1"] = "idle"
	w.h.Advance(2 * time.Minute)
	if len(w.lines) != 1 {
		t.Fatal("not asked once idle")
	}
}

func TestARestartOfTheWardenKeepsTheQuestion(t *testing.T) {
	t.Parallel()
	w := askWorld(t, asks12h)
	w.mustSend("w1", "notes", "the build is red")
	restart := func() {
		w.h.Restart()
		if _, err := w.c.SettingsFiles().Reload(); err != nil {
			t.Fatal(err)
		}
		w.h.Settle()
	}
	restart() // between the line and its hook
	if text := w.lineTaken("notes", "n1"); !strings.Contains(text, "AskUserQuestion") {
		t.Fatalf("after a restart the line's hook gets %q", text)
	}
	w.box("notes", "n1")
	restart()
	w.h.Advance(14 * time.Hour)
	if len(w.lines) != 1 {
		t.Fatalf("a second question: %q", w.lines)
	}
	if got := w.answer("notes", "n1", "Bring it in"); !strings.Contains(got, "the build is red") {
		t.Fatalf("the answer brings %q", got)
	}
}

func TestAMessageHandedOverMayBeAskedAboutWhereItGoes(t *testing.T) {
	t.Parallel()
	w := askWorld(t, asks12h)
	w.idle("e1", core.EntryFolder, "1", 0)
	id := w.mustSend("e1", "notes", "the build is red")
	w.lineTaken("notes", "n1")
	w.box("notes", "n1")
	w.answer("notes", "n1", "Later")
	w.turnEnds("notes", "n1")
	w.h.Advance(13 * time.Hour)
	if _, err := w.m.Reassign(id, "web", inbox.Source{}, true); err != nil {
		t.Fatal(err)
	}
	w.h.Settle()
	if len(w.lines) != 2 || !strings.HasPrefix(w.lines[1], "w1 ") {
		t.Fatalf("lines %q", w.lines)
	}
}

func TestAnAnswerWhoseMessagesWentElsewhereSaysSo(t *testing.T) {
	t.Parallel()
	w := askWorld(t, asks12h)
	w.idle("n2", "notes", "2", 14*time.Hour)
	w.talks["n2"] = core.Talk{Said: w.talks["n2"].Said, Signalled: w.talks["n2"].Said, Tokens: 9000}
	id := w.mustSend("w1", "notes", "the build is red")
	w.lineTaken("notes", "n1")
	w.box("notes", "n1")
	w.said("n2", 0)
	w.h.Signal("notes", "n2", "UserPromptSubmit", map[string]string{"prompt": "hello"})
	if got := w.turn("notes", "n2"); !strings.Contains(got, "the build is red") {
		t.Fatalf("the user's turn beside the box brings %q", got)
	}
	w.h.Call(coretest.HookOf("notes", "n2", "UserPromptSubmit"), false, inbox.OpDelivered, inbox.DeliveredArgs{Event: "UserPromptSubmit"})
	// The box stands on; a later message is asked about in the other session.
	w.h.Advance(time.Hour)
	later := w.mustSend("w1", "notes", "and the docs")
	w.h.Advance(12 * time.Hour)
	if len(w.lines) != 2 || !strings.HasPrefix(w.lines[1], "n2 ") {
		t.Fatalf("lines %q", w.lines)
	}
	w.mark(later, "done")
	if got := w.answer("notes", "n1", "Bring it in"); !strings.Contains(got, "elsewhere") || w.state(id) != "read" {
		t.Fatalf("the old box's answer brings %q", got)
	}
}

func TestTheAnswersSayWhetherAndWhenTheUserIsAsked(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{settings: "inbox.waiting_notice_after = \"12h\"\nentry.subscribe = [\"messages\"]\nentry.sender_only = true\n"})
	if got := w.c.SettingSays("inbox.waiting_notice_after", ""); got != "No folder subscribes to messages, so only a conversation that subscribed for itself is asked: set folder.subscribe." {
		t.Errorf("no subscriber: %q", got)
	}
	w = newWorld(t, opt{settings: "inbox.waiting_notice_after = \"12h\"\ndefaults.subscribe = [{ from = \"web\", at = \"18:00\" }]\n"})
	if got := w.c.SettingSays("inbox.waiting_notice_after", ""); got != "" {
		t.Errorf("a subscriber: %q", got)
	}
	if got := w.c.SettingSays("defaults.subscribe", ""); !strings.HasSuffix(got, " You are asked once you have been silent there for 12 hours.") {
		t.Errorf("a timed item with the setting on: %q", got)
	}
	w = newWorld(t, opt{settings: "defaults.subscribe = [{ kind = \"message\", when = \"start\", at = \"18:00\" }]\n"})
	if got := w.c.SettingSays("defaults.subscribe", ""); strings.Contains(got, "asks") {
		t.Errorf("an item for new sessions only: %q", got)
	}
}

func TestWhatIsAskedAboutIsWhatAnAnswerWouldBringInInFull(t *testing.T) {
	t.Parallel()
	const on = "inbox.waiting_notice_after = \"12h\"\n"
	hour := func(w *world, h time.Duration) string {
		return w.h.Clock.Now().Add(h * time.Hour).In(time.Local).Format("15:04")
	}
	for name, c := range map[string]struct {
		subs  func(*world) string
		lines int // after a day
	}{
		"in full at a turn":   {func(*world) string { return `["messages"]` }, 1},
		"one line at a turn":  {func(*world) string { return `[{ kind = "message", do = "notice" }]` }, 0},
		"at a new session":    {func(*world) string { return `[{ kind = "message", when = "start" }]` }, 0},
		"held back two hours": {func(w *world) string { return `[{ kind = "message", at = "` + hour(w, 2) + `" }]` }, 1},
	} {
		w := askWorld(t, on)
		w.settings(w.h.Layout.HostSettings, on+"defaults.subscribe = "+c.subs(w)+"\n")
		w.mustSend("w1", "notes", "x")
		if held := strings.HasPrefix(name, "held"); held {
			w.h.Advance(time.Hour)
			if len(w.lines) != 0 {
				t.Errorf("%s: asked before the time", name)
			}
		}
		w.h.Advance(4 * time.Hour)
		if len(w.lines) != c.lines {
			t.Errorf("%s: %d lines, want %d", name, len(w.lines), c.lines)
		}
	}
}

func TestASessionsOwnMessageIsAskedAboutInAnotherSession(t *testing.T) {
	t.Parallel()
	w := askWorld(t, asks12h)
	w.mustSend("n1", "notes", "x")
	w.h.Advance(time.Hour)
	if len(w.lines) != 0 {
		t.Fatalf("asked in the session that sent it: %q", w.lines)
	}
	w.idle("n2", "notes", "2", 14*time.Hour) // and opening one is enough to ask
	if len(w.lines) != 1 || !strings.HasPrefix(w.lines[0], "n2 ") {
		t.Fatalf("lines %q", w.lines)
	}
}

func TestASubscriptionOrTheSettingMadeLaterAsksAtOnce(t *testing.T) {
	t.Parallel()
	w := askWorld(t, "inbox.waiting_notice_after = \"12h\"\n")
	w.idle("n2", "notes", "2", 14*time.Hour)
	w.talks["n1"] = core.Talk{Said: w.talks["n1"].Said, Tokens: 9000}
	w.mustSend("w1", "notes", "x")
	if len(w.lines) != 0 {
		t.Fatal("asked without a subscription")
	}
	if _, err := w.tool("notes", "n1", inbox.OpSubscribe, inbox.SubscribeArgs{Items: []any{"messages"}}); err != nil {
		t.Fatal(err)
	}
	w.h.Settle()
	if len(w.lines) != 1 || !strings.HasPrefix(w.lines[0], "n1 ") {
		t.Fatalf("a session's own subscription: %q", w.lines)
	}
	w = askWorld(t, "defaults.subscribe = [\"messages\"]\n")
	w.mustSend("w1", "notes", "x")
	w.settings(w.h.Layout.HostSettings, asks12h)
	if len(w.lines) != 1 {
		t.Fatalf("the setting turned on: %q", w.lines)
	}
	// The session that subscribes itself goes before one with less context.
	w = askWorld(t, asks12h)
	w.idle("n2", "notes", "2", 14*time.Hour)
	w.talks["n1"] = core.Talk{Said: w.talks["n1"].Said, Tokens: 9000}
	if _, err := w.tool("notes", "n1", inbox.OpSubscribe, inbox.SubscribeArgs{Items: []any{map[string]any{"from": "web"}}}); err != nil {
		t.Fatal(err)
	}
	w.mustSend("w1", "notes", "x")
	if len(w.lines) != 1 || !strings.HasPrefix(w.lines[0], "n1 ") {
		t.Fatalf("beside one that does not: %q", w.lines)
	}
}

func TestNothingIsAskedInTheFirstMinuteOfTheWarden(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{settings: asks12h})
	w.idle("n1", "notes", "1", 13*time.Hour)
	w.idle("w1", "web", "1", 0)
	w.mustSend("w1", "notes", "x")
	if len(w.lines) != 0 {
		t.Fatal("asked before what the user said meanwhile was read")
	}
	w.h.Advance(2 * time.Minute)
	if len(w.lines) != 1 {
		t.Fatal("not asked after it")
	}
}

func TestALineIsWrittenOnlyWhileTheSessionIsStillIdle(t *testing.T) {
	t.Parallel()
	w := askWorld(t, asks12h)
	w.reads, w.turned = 0, "n1"
	w.mustSend("w1", "notes", "x")
	if w.reads != 2 || len(w.lines) != 0 {
		t.Fatalf("%d reads, lines %q", w.reads, w.lines)
	}
	w.turned = ""
	w.h.Advance(2 * time.Minute)
	if len(w.lines) != 1 {
		t.Fatal("not asked once idle again")
	}
}

func TestAnAnsweredMessageNamedAgainInAQuestionNotTakenStaysAnswered(t *testing.T) {
	t.Parallel()
	w := askWorld(t, asks12h)
	w.mustSend("w1", "notes", "the build is red")
	w.lineTaken("notes", "n1")
	w.box("notes", "n1")
	w.answer("notes", "n1", "Later")
	w.turnEnds("notes", "n1")
	w.h.Advance(13 * time.Hour)
	second := w.mustSend("w1", "notes", "and the docs")
	if len(w.lines) != 2 {
		t.Fatalf("lines %q", w.lines)
	}
	w.mark(second, "done")
	w.h.Advance(14 * time.Hour)
	if len(w.lines) != 2 {
		t.Fatalf("asked again about a message answered Later: %q", w.lines)
	}
}

func TestTheAnswersMessagesComeWhateverTheOrderOfTheHooks(t *testing.T) {
	t.Parallel()
	w := askWorld(t, asks12h)
	id := w.mustSend("w1", "notes", "the build is red")
	w.lineTaken("notes", "n1")
	w.box("notes", "n1")
	empty := func() { w.h.Signal("notes", "n1", "UserPromptSubmit", map[string]string{"prompt": ""}) }
	empty() // before the answer's own signal
	if got := w.turn("notes", "n1"); got != "" || w.state(id) != "unread" {
		t.Fatalf("the empty prompt brings %q", got)
	}
	w.h.Signal("notes", "n1", "PostToolUse", map[string]any{"tool_name": "AskUserQuestion", "tool_response": map[string]any{"answers": map[string]string{"q": "Bring it in"}}})
	empty() // between it and the request for its text
	if got := w.text("notes", "n1", "PostToolUse"); !strings.Contains(got, "the build is red") {
		t.Fatalf("the answer brings %q", got)
	}
}

func TestAQuestionOfClaudesOwnInALaterTurnAnswersNothing(t *testing.T) {
	t.Parallel()
	w := askWorld(t, asks12h)
	w.mustSend("w1", "notes", "x") // its line is not taken
	w.h.Signal("notes", "n1", "UserPromptSubmit", map[string]string{"prompt": "<task-notification>done</task-notification>"})
	w.box("notes", "n1")
	w.h.Signal("notes", "n1", "Interrupt", map[string]string{"source": "user"})
	w.turnEnds("notes", "n1")
	w.h.Advance(13 * time.Hour)
	if len(w.lines) != 2 {
		t.Fatalf("lines %q", w.lines)
	}
}

func TestAClosedBoxCountsAsLaterAndLetsTheNextBeAsked(t *testing.T) {
	t.Parallel()
	w := askWorld(t, asks12h)
	first := w.mustSend("w1", "notes", "x")
	w.lineTaken("notes", "n1")
	// Its tool call's signal was lost: the notification shows the box too.
	w.h.Signal("notes", "n1", "Notification", map[string]string{"notification_type": "permission_prompt"})
	w.status["n1"] = "waiting"
	w.h.Advance(13 * time.Hour)
	w.mustSend("w1", "notes", "y")
	if len(w.lines) != 1 {
		t.Fatalf("a second question beside the box: %q", w.lines)
	}
	w.h.Signal("notes", "n1", "Interrupt", map[string]string{"source": "user"})
	w.status["n1"] = "idle"
	w.h.Advance(2 * time.Minute)
	if len(w.lines) != 2 || w.state(first) != "unread" {
		t.Fatalf("after the box was closed: %q", w.lines)
	}
}

func TestAnExpiredMessageOrOneUnderwayWhenTheSettingIsTurnedOffIsNotAskedAbout(t *testing.T) {
	t.Parallel()
	w := askWorld(t, asks12h)
	w.mustSend("w1", "notes", "x")
	w.settings(w.h.Layout.HostSettings, "defaults.subscribe = [\"messages\"]\n")
	if text := w.lineTaken("notes", "n1"); !strings.Contains(text, "ignore the line") {
		t.Errorf("turned off while the line was under way: %q", text)
	}
	w = askWorld(t, asks12h)
	w.said("n1", 11*time.Hour)
	w.mustSend("w1", "notes", "x", func(d *inbox.Draft) { d.ExpiresAt = w.h.Clock.Now().Add(time.Hour) })
	w.h.Advance(3 * time.Hour)
	if len(w.lines) != 0 {
		t.Errorf("an expired message: %q", w.lines)
	}
}

func TestTheNotificationAloneShowsTheBox(t *testing.T) {
	t.Parallel()
	w := askWorld(t, asks12h)
	w.mustSend("w1", "notes", "x")
	w.lineTaken("notes", "n1")
	w.h.Signal("notes", "n1", "Notification", map[string]string{"notification_type": "permission_prompt"})
	w.turnEnds("notes", "n1") // the answer's own signal was lost
	w.h.Advance(13 * time.Hour)
	if len(w.lines) != 1 {
		t.Fatalf("asked again: %q", w.lines)
	}
}

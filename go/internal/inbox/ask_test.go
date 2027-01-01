package inbox_test

import (
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/hooktext"
	"nestbox/internal/core/question"
	"nestbox/internal/core/records"
	"nestbox/internal/coretest"
	"nestbox/internal/coretest/claudeways"
	"nestbox/internal/extform"
	"nestbox/internal/inbox"
	"nestbox/internal/store"
)

const (
	asksFirst = "defaults.deliver = [{way = \"ask_first\"}]\n"
	automatic = "defaults.deliver = [{way = \"automatic\"}]\n"
)

// lineWorld has the sessions n1 of notes and w1 of web, idle, and the first look behind
// it.
func lineWorld(t *testing.T, settings string) *world {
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
	w.talks[id] = records.Talk{Said: w.h.Clock.Now().Add(-ago), Signalled: w.h.Clock.Now().Add(-ago)}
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
	if w.woken {
		text = coretest.Woken(text)
	}
	w.h.Signal(folder, session, "UserPromptSubmit", map[string]string{"prompt": text})
	return w.turn(folder, session)
}

func (w *world) box(folder, session string) {
	w.h.Signal(folder, session, "PreToolUse", map[string]string{"tool_name": "AskUserQuestion"})
	w.status[session] = "waiting"
}

// answered is the hook's signal of an answer to the box.
func (w *world) answered(folder, session, a string) {
	w.answeredTo(question.Text(1, "web/1"), folder, session, a)
}

func (w *world) answeredTo(asked, folder, session, a string) {
	w.said(session, 0)
	w.h.Signal(folder, session, "PostToolUse", map[string]any{"tool_name": "AskUserQuestion",
		"tool_response": map[string]any{"questions": []any{"Bring it in", "Later"}, "answers": map[string]string{asked: a}}})
}

// answer answers the box and gives what the hook brings with it.
func (w *world) answer(folder, session, a string) string {
	w.answered(folder, session, a)
	text := w.text(folder, session, "PostToolUse")
	if text != "" {
		w.h.Call(coretest.HookOf(folder, session, "PostToolUse"), false, claudeways.OpDelivered, claudeways.DeliveredArgs{Event: "PostToolUse"})
	}
	return text
}

func (w *world) turnEnds(folder, session string) { w.endsBy(folder, session, "Stop") }

func (w *world) endsBy(folder, session, how string) {
	w.status[session] = "idle"
	w.h.Signal(folder, session, how, map[string]any{"background_tasks": []any{}})
}

// delivered has the turn of the newest line brought in and ended.
func (w *world) delivered(folder, session string) string {
	w.t.Helper()
	text := w.lineTaken(folder, session)
	w.ack(folder, session)
	w.turnEnds(folder, session)
	return text
}

func (w *world) restart() {
	w.h.Restart()
	w.h.Settle()
}

func (w *world) wantLines(n int, when string) {
	w.t.Helper()
	if len(w.lines) != n {
		w.t.Fatalf("%s: %d lines, want %d: %q", when, len(w.lines), n, w.lines)
	}
}

// A line that reaches the session in the words of a hook that woke it is taken as it is alone:
// the messages come in, and the question is asked.
func TestALineInTheWordsOfAHookThatWokeTheSessionIsTaken(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, asksFirst)
	w.woken = true
	id := w.mustSend("w1", "n1", "the build is red")
	if text := w.lineTaken("notes", "n1"); !strings.Contains(text, `"1 message from web/1 is waiting. Bring it in now?"`) {
		t.Fatalf("the text that asks: %s", text)
	}
	w.box("notes", "n1")
	if w.next(id) != "your_answer" {
		t.Errorf("next: %s", w.next(id))
	}

	w = lineWorld(t, automatic)
	w.woken = true
	id = w.mustSend("w1", "n1", "the build is red")
	if text := w.delivered("notes", "n1"); !strings.Contains(text, "the build is red") || w.state(id) != "read" {
		t.Errorf("the message is %s: %s", w.state(id), text)
	}
	if text := w.prompt("notes", "n1", "why this? "+coretest.Woken("nestbox: notice k3x.")); strings.Contains(text, "nestbox") {
		t.Errorf("a prompt of the user's that holds one: %s", text)
	}
}

func TestTheUserIsAskedAsSoonAsTheSessionIsIdleAndTheAnswerBringsTheMessagesIn(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, asksFirst)
	w.status["n1"] = "busy"
	first := w.mustSend("w1", "n1", "the build is red")
	w.h.Advance(5 * time.Minute)
	w.wantLines(0, "in a session at work")
	w.turnEnds("notes", "n1")
	if len(w.lines) != 1 || !regexp.MustCompile(`^n1 nestbox: 1 message waits for this session; question \w+\. Without`).MatchString(w.lines[0]) {
		t.Fatalf("lines %q", w.lines)
	}
	text := w.lineTaken("notes", "n1")
	if !strings.Contains(text, `"1 message from web/1 is waiting. Bring it in now?"`) || strings.Contains(text, "the build is red") {
		t.Fatalf("the text that asks: %s", text)
	}
	w.box("notes", "n1")
	if w.next(first) != "your_answer" {
		t.Fatalf("next: %s", w.next(first))
	}
	second := w.mustSend("w1", "n1", "and the docs")
	w.h.Advance(3 * time.Hour)
	w.wantLines(1, "with the box up")
	if w.state(first) != "unread" {
		t.Fatalf("the message %s", w.state(first))
	}
	got := w.answer("notes", "n1", "Bring it in")
	if !strings.Contains(got, "the build is red") || !strings.Contains(got, "and the docs") {
		t.Fatalf("the answer brings %q", got)
	}
	if w.state(first) != "read" || w.state(second) != "read" {
		t.Fatalf("%s, %s after the answer", w.state(first), w.state(second))
	}
}

func TestAnyAnswerButBringItInPutsTheMessagesOff(t *testing.T) {
	t.Parallel()
	for _, a := range []string{"[No preference]", "look at the README first", "Later"} {
		w := lineWorld(t, asksFirst)
		id := w.mustSend("w1", "n1", "the build is red")
		// What the user types there instead is the session's to do.
		contains(t, w.lineTaken("notes", "n1"), "Other words typed as the answer are the user's: do what they say.")
		w.box("notes", "n1")
		if got := w.answer("notes", "n1", a); got != "" || w.why(id) != "put_off" || w.read(id).Unclaimed.Session != "n1" {
			t.Fatalf("%s brings %q, the message is %s", a, got, w.why(id))
		}
		// Sent by Claude Code when the service was restarted under the box.
		if got := w.prompt("notes", "n1", ""); got != "" {
			t.Fatalf("the empty prompt brings %q", got)
		}
		w.turnEnds("notes", "n1")
		if got := w.prompt("notes", "n1", "what now?"); got != "" {
			t.Fatalf("%s: the user's next turn brings %q", a, got)
		}
		w.turnEnds("notes", "n1")
		later := w.mustSend("w1", "n1", "and the docs")
		w.h.Advance(13 * time.Hour)
		w.wantLines(1, "while one waits that was put off")
		if w.why(later) != "put_off" {
			t.Fatalf("a new one is %s, %s", w.state(later), w.why(later))
		}
		// Read in that session, they wait no longer, and the next is asked about.
		for _, x := range []string{id, later} {
			if _, e := w.tool("notes", "n1", inbox.OpRead, inbox.IDArgs{ID: x}); e != nil || w.state(x) != "read" {
				t.Fatalf("%s after it was read: %v", w.state(x), e)
			}
		}
		w.mustSend("w1", "n1", "a third")
		w.wantLines(2, "once none waits that was put off")
	}
}

func TestWordsOfTheUsersWhileTheBoxStandsPutTheMessagesOff(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, asksFirst)
	id := w.mustSend("w1", "n1", "the build is red")
	w.lineTaken("notes", "n1")
	w.box("notes", "n1")
	w.h.Advance(time.Minute)
	if got := w.prompt("notes", "n1", "look at the README first"); got != "" || w.why(id) != "put_off" {
		t.Fatalf("brings %q, %s", got, w.why(id))
	}
	// Closed with Esc: the turn ends, and no answer comes.
	w = lineWorld(t, asksFirst)
	id = w.mustSend("w1", "n1", "x")
	w.lineTaken("notes", "n1")
	w.h.Signal("notes", "n1", "Notification", map[string]string{"notification_type": "permission_prompt"})
	w.h.Advance(time.Minute)
	w.endsBy("notes", "n1", "Interrupt")
	if w.why(id) != "put_off" {
		t.Fatalf("closed: %s", w.why(id))
	}
}

func TestAUserWhoSpeaksBeforeTheQuestionGetsTheMessagesAtThatTurn(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, asksFirst)
	id := w.mustSend("w1", "n1", "the build is red")
	if got := w.prompt("notes", "n1", "hello"); !strings.Contains(got, "the build is red") {
		t.Fatalf("the turn brings %q", got)
	}
	w.ack("notes", "n1")
	if text := w.lineTaken("notes", "n1"); text != claudeways.Ignore || w.state(id) != "read" {
		t.Fatalf("the line that came after it: %q, %s", text, w.state(id))
	}
}

func TestALineThatIsNotTheLastOneOrForNothingAnyMoreIsIgnored(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, asksFirst)
	id := w.mustSend("w1", "n1", "x")
	w.mark(id, "read")
	if text := w.lineTaken("notes", "n1"); text != claudeways.Ignore {
		t.Errorf("the message was taken: %q", text)
	}
	w = lineWorld(t, asksFirst)
	w.mustSend("w1", "n1", "x")
	w.lines = append(w.lines, "n1 nestbox: 1 message waits for this session; question old1. Without a note from nestbox, do nothing.")
	if text := w.lineTaken("notes", "n1"); text != claudeways.Ignore {
		t.Errorf("another question's line: %q", text)
	}
	w.lines = w.lines[:1]
	if text := w.lineTaken("notes", "n1"); !strings.Contains(text, "AskUserQuestion") {
		t.Errorf("the question's own line after it: %q", text)
	}
	w = lineWorld(t, automatic)
	id = w.mustSend("w1", "n1", "x")
	w.lines[0] = "n1 nestbox: 1 message for this session; delivery old1. Without a note from nestbox, do nothing."
	if text := w.lineTaken("notes", "n1"); text != claudeways.NoDelivery || w.state(id) != "unread" {
		t.Fatalf("a delivery's: %q, the message %s", text, w.state(id))
	}
}

func TestALineThatCannotBeWrittenIsTriedAgainAndASessionThatDoesNotTakeItIsPassedOver(t *testing.T) {
	t.Parallel()
	for _, settings := range []string{asksFirst, automatic} {
		w := lineWorld(t, settings)
		w.deaf = true
		id := w.mustSend("w1", "n1", "x")
		w.deaf = false
		w.h.Advance(2 * time.Minute)
		w.wantLines(1, "not written at first")
		w.h.Advance(23 * time.Hour)
		w.wantLines(1, "not taken")
		if w.next(id) != "next_turn" {
			t.Fatalf("next: %s", w.next(id))
		}
		w.restart()
		w.h.Advance(30 * time.Minute)
		w.wantLines(1, "not taken, after a restart of the warden")
		if got := w.prompt("notes", "n1", "hello"); !strings.Contains(got, id) {
			t.Fatalf("the user's next turn brings %q", got)
		}
		w.ack("notes", "n1")
		w.turnEnds("notes", "n1")
		w.h.Advance(2 * time.Hour)
		w.mustSend("w1", "n1", "y")
		w.wantLines(2, "a day later")
	}
}

func TestATurnWithoutTheBoxHasTheSessionPassedOver(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, asksFirst)
	id := w.mustSend("w1", "n1", "x")
	w.lineTaken("notes", "n1")
	w.h.Advance(time.Second)
	w.turnEnds("notes", "n1")
	w.h.Advance(23 * time.Hour)
	w.wantLines(1, "no box")
	if w.state(id) != "unread" || w.next(id) != "next_turn" {
		t.Fatalf("%s, %s", w.state(id), w.next(id))
	}
	w.h.Advance(2 * time.Hour)
	w.wantLines(2, "a day later")
}

func TestARestartOfTheWardenKeepsAQuestionAtEachOfItsStages(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, asksFirst)
	id := w.mustSend("w1", "n1", "the build is red")
	w.restart() // between the line and its hook
	if text := w.lineTaken("notes", "n1"); !strings.Contains(text, "AskUserQuestion") {
		t.Fatalf("after a restart the line's hook gets %q", text)
	}
	w.restart() // before the box
	w.box("notes", "n1")
	w.restart()
	w.h.Advance(3 * time.Hour)
	w.wantLines(1, "with the box up")
	if got := w.answer("notes", "n1", "Bring it in"); !strings.Contains(got, "the build is red") {
		t.Fatalf("the answer brings %q", got)
	}
	w.turnEnds("notes", "n1")
	w.restart()
	w.h.Advance(3 * time.Hour)
	w.wantLines(1, "after the answer")
	if w.state(id) != "read" {
		t.Fatalf("the message is %s", w.state(id))
	}
}

// Whatever stage a delivery is at when the warden restarts, the message comes into its
// session once, or is told of as one that may have been received.
func TestARestartOfTheWardenAtEachStageOfADeliveryBringsNothingInTwice(t *testing.T) {
	t.Parallel()
	for _, at := range []string{"written", "given", "reported", "ended"} {
		w := lineWorld(t, automatic)
		id := w.mustSend("w1", "n1", "the build is red")
		w.wantLines(1, at)
		restart := func(stage string) {
			if stage == at {
				w.restart()
			}
		}
		restart("written")
		text := w.lineTaken("notes", "n1")
		if strings.Count(text, "the build is red") != 1 {
			t.Fatalf("%s: %q", at, text)
		}
		restart("given")
		if at != "given" {
			w.ack("notes", "n1")
		}
		restart("reported")
		w.h.Advance(time.Second)
		w.turnEnds("notes", "n1")
		restart("ended")
		w.h.Advance(2 * time.Hour)
		w.wantLines(1, at)
		want := map[bool]string{true: "unclaimed", false: "read"}[at == "given"]
		if w.state(id) != want || at == "given" && w.why(id) != "maybe_received" {
			t.Errorf("%s: the message is %s, %s", at, w.state(id), w.why(id))
		}
		if got := w.prompt("notes", "n1", "hello"); got != "" {
			t.Errorf("%s: again %q", at, got)
		}
	}
}

func TestAnAutomaticMessageBeginsATurnAtItsArrival(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, automatic)
	w.said("n1", time.Second) // the user has just spoken there
	id := w.mustSend("w1", "n1", "a question from another folder")
	if len(w.lines) != 1 || !regexp.MustCompile(`^n1 nestbox: 1 message for this session; delivery \w+\. Without a note from nestbox, do nothing\.$`).MatchString(w.lines[0]) {
		t.Fatalf("lines %q", w.lines)
	}
	text := w.lineTaken("notes", "n1")
	if !strings.HasPrefix(text, claudeways.Delivered+"\n[nestbox message ") || !strings.Contains(text, "a question from another folder") {
		t.Fatalf("the turn's text: %s", text)
	}
	w.ack("notes", "n1")
	if w.state(id) != "read" {
		t.Fatalf("the message is %s", w.state(id))
	}
	w.mustSend("w1", "n1", "one more")
	w.wantLines(2, "while its turn runs")
}

func TestThereIsNoLimitToTheTurnsInAnHourAndRepliesBeginThemToo(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, automatic)
	for i := range 25 {
		w.mustSend("w1", "n1", "message")
		w.wantLines(i+1, "in an hour")
		w.delivered("notes", "n1")
		w.h.Advance(time.Minute)
	}
	asked := w.mustSend("n1", "w1", "what do you think?")
	w.delivered("web", "w1")
	if _, err := w.m.WriteReply(inbox.Draft{Source: w.source("w1"), To: "n1", Body: "all well", ReplyTo: asked}); err != nil {
		t.Fatal(err)
	}
	w.h.Settle()
	contains(t, w.delivered("notes", "n1"), "all well")
}

func TestScheduledMessagesGatherAndComeInTogetherAtTheItemsTime(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, "defaults.deliver = [{way = \"scheduled\", timing = {every = \"30m\"}, session = \"notes/1\"}]\n")
	now := w.h.Clock.Now().In(time.Local)
	next := now.Truncate(time.Minute).Add(time.Duration(30-now.Minute()%30) * time.Minute) // by the zone's clock
	first := w.mustSend("w1", "notes", "first")
	if w.next(first) == "" || !strings.HasPrefix(w.next(first), "scheduled ") {
		t.Fatalf("next: %q", w.next(first))
	}
	w.h.Advance(next.Sub(now) / 2)
	w.mustSend("w1", "notes", "second")
	if got := w.prompt("notes", "n1", "hello"); got != "" {
		t.Fatalf("the user's turn before the time brings %q", got)
	}
	w.turnEnds("notes", "n1")
	w.h.Advance(next.Sub(w.h.Clock.Now()) - time.Second)
	w.wantLines(0, "before the time")
	w.h.Advance(time.Second)
	w.wantLines(1, "at the time")
	text := w.delivered("notes", "n1")
	contains(t, text, "first")
	contains(t, text, "second")
	w.h.Advance(time.Hour)
	w.wantLines(1, "with nothing waiting")
}

// A host's timer can fire a moment before the calendar has its time, and the time then comes
// while the plan is made.
func TestATimeThatComesWhileThePlanIsMadeIsNotPassedOver(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{hostClock: true, settings: "defaults.deliver = [{way = \"scheduled\", timing = {every = \"30m\"}, session = \"notes/1\"}]\n"})
	w.idle("n1", "notes", "1", 13*time.Hour)
	w.idle("w1", "web", "1", 0)
	w.h.Advance(2 * time.Minute)
	now := w.h.Clock.Now().In(time.Local)
	due := now.Truncate(time.Minute).Add(time.Duration(30-now.Minute()%30) * time.Minute)
	w.mustSend("w1", "notes", "first")
	w.h.Clock.SetBack(time.Millisecond) // the timer stands, and fires that much before the time
	crossed := false
	w.reading = func(*store.Tx) {
		if left := due.Sub(w.h.Clock.Now().Round(0)); left > 0 && left <= time.Millisecond {
			w.h.Clock.Sleep(2 * time.Millisecond)
			crossed = true
		}
	}
	w.h.Advance(due.Sub(w.h.Clock.Now().Round(0)) + time.Second)
	if !crossed {
		t.Fatal("no plan was made at the moment before the time")
	}
	w.wantLines(1, "a second after the time")
}

func TestATimePastWhileTheWardenWasDownBringsTheMessagesInOnce(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, "defaults.deliver = [{way = \"scheduled\", timing = {every = \"30m\"}}]\n")
	id := w.mustSend("w1", "n1", "x")
	w.h.Clock.Advance(3 * time.Hour) // nobody looks meanwhile
	w.restart()
	w.h.Advance(time.Minute)
	w.wantLines(1, "a minute after its start")
	contains(t, w.delivered("notes", "n1"), id)
	w.h.Advance(2 * time.Hour)
	w.wantLines(1, "later")
}

func TestASessionThatIsNotOpenIsWaitedForAndOneThatIsArchivedIsNot(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, automatic)
	w.stop("n1")
	id := w.mustSend("w1", "n1", "for later")
	w.h.Advance(3 * time.Hour)
	w.wantLines(0, "with the session closed")
	if w.next(id) != "when_open" {
		t.Fatalf("next: %s", w.next(id))
	}
	w.resume("n1")
	w.h.Advance(2 * time.Minute)
	w.wantLines(1, "once it is open")
	w.delivered("notes", "n1")

	id = w.mustSend("w1", "n1", "to one that goes")
	w.lines = nil
	w.end("n1")
	if w.state(id) != "unclaimed" || w.why(id) != "session_gone" || w.read(id).Session != "n1" {
		t.Fatalf("%s, %s", w.state(id), w.why(id))
	}
	w.idle("n2", "notes", "2", 0)
	w.h.Advance(time.Hour)
	w.wantLines(0, "into another session")
	// The user names another session in the item: what was sent to the one before stays.
	free := w.mustSend("w1", "notes", "for any")
	w.settings(w.h.Layout.HostSettings, "defaults.deliver = [{way = \"automatic\", session = \"notes/2\"}]\n")
	w.wantLines(1, "with another session named")
	if text := w.delivered("notes", "n2"); !strings.Contains(text, free) || strings.Contains(text, id) {
		t.Fatalf("brings %q", text)
	}
}

func TestAMessageWhoseTurnWasBrokenOffIsNotSentAgain(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"Interrupt", "StopFailure"} {
		w := lineWorld(t, automatic)
		id := w.mustSend("w1", "n1", "x")
		answered := w.mustSend("w1", "n1", "y")
		w.lineTaken("notes", "n1")
		w.ack("notes", "n1")
		if _, err := w.m.WriteReply(inbox.Draft{Source: w.source("n1"), To: "w1", Body: "done", ReplyTo: answered}); err != nil {
			t.Fatal(err)
		}
		w.h.Advance(time.Second)
		w.endsBy("notes", "n1", how)
		if w.state(id) != "unclaimed" || w.why(id) != "broken_off" || w.read(id).Unclaimed.Session != "n1" || w.state(answered) != "answered" {
			t.Fatalf("%s: %s, %s; the answered one %s", how, w.state(id), w.why(id), w.state(answered))
		}
		n := len(w.lines)
		w.h.Advance(3 * time.Hour)
		if got := w.prompt("notes", "n1", "go on"); got != "" || len(w.lines) != n {
			t.Fatalf("%s: brought in again: %q, %q", how, got, w.lines)
		}
	}
}

func TestNothingIsWrittenInTheFirstMinuteOfTheWarden(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{settings: automatic})
	w.idle("n1", "notes", "1", 13*time.Hour)
	w.idle("w1", "web", "1", 0)
	w.mustSend("w1", "n1", "x")
	w.wantLines(0, "before what the user said meanwhile was read")
	w.h.Advance(2 * time.Minute)
	w.wantLines(1, "after it")
}

// Between the look at the sessions and the writing a session can begin a turn: a question
// waits for its end, a delivery is taken up in it. One that waits for the user by then is
// given neither.
func TestALineIsWrittenOnlyWhileTheSessionTakesIt(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		settings, becomes string
		lines             int
	}{{asksFirst, "busy", 0}, {automatic, "busy", 1}, {automatic, "waiting", 0}, {asksFirst, "waiting", 0}} {
		w := lineWorld(t, c.settings)
		w.reads, w.turned, w.turnedTo = 0, "n1", c.becomes
		w.mustSend("w1", "n1", "x")
		if w.reads != 2 || len(w.lines) != c.lines {
			t.Fatalf("%s: %d reads, lines %q", c.becomes, w.reads, w.lines)
		}
		w.turned = ""
		w.h.Advance(2 * time.Minute)
		w.wantLines(1, "once idle again")
	}
}

func TestTheAnswersMessagesComeWhateverTheOrderOfTheHooks(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, asksFirst)
	id := w.mustSend("w1", "n1", "the build is red")
	w.lineTaken("notes", "n1")
	w.box("notes", "n1")
	if got := w.prompt("notes", "n1", ""); got != "" || w.why(id) != "" { // before the answer's own signal
		t.Fatalf("the empty prompt brings %q, %s", got, w.why(id))
	}
	w.answered("notes", "n1", "Bring it in")
	w.h.Signal("notes", "n1", "UserPromptSubmit", map[string]string{"prompt": ""}) // between it and the request for its text
	if got := w.text("notes", "n1", "PostToolUse"); !strings.Contains(got, "the build is red") {
		t.Fatalf("the answer brings %q", got)
	}
}

func TestAnAnswerWhoseMessagesWentElsewhereSaysSo(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, asksFirst)
	id := w.mustSend("w1", "n1", "x")
	w.lineTaken("notes", "n1")
	w.box("notes", "n1")
	w.mark(id, "read")
	if got := w.answer("notes", "n1", "Bring it in"); got != claudeways.Elsewhere {
		t.Fatalf("%q", got)
	}
}

func TestNoQuestionIsAskedWhereTheModeDeniesIt(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{settings: asksFirst, modes: map[string]string{"notes": "dontAsk"}})
	w.idle("n1", "notes", "1", 0)
	w.idle("w1", "web", "1", 0)
	w.h.Advance(2 * time.Minute)
	id := w.mustSend("w1", "n1", "x")
	w.h.Advance(time.Hour)
	w.wantLines(0, "in dontAsk")
	if w.next(id) != "next_turn" {
		t.Fatalf("next: %s", w.next(id))
	}
	contains(t, w.prompt("notes", "n1", "hello"), id)
}

func TestAMessageHandedOverGoesByTheListOfWhereItGoes(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, asksFirst)
	id := w.mustSend("w1", "n1", "the build is red")
	w.lineTaken("notes", "n1")
	w.box("notes", "n1")
	w.answer("notes", "n1", "Later")
	w.turnEnds("notes", "n1")
	out, err := w.m.Reassign(id, "w1", inbox.Source{}, true)
	if err != nil || out.Delivery != inbox.DeliverySubscribed || out.Next == nil || out.Next.What != extform.NextAsk {
		t.Fatalf("%+v %v", out, err)
	}
	w.h.Settle()
	if len(w.lines) != 2 || !strings.HasPrefix(w.lines[1], "w1 ") {
		t.Fatalf("lines %q", w.lines)
	}
}

func TestAMessageWhoseValidityEndsBeforeItsTimeExpiresAndTheListSaysSo(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{})
	w.open("a", "notes", "1")
	w.open("s", "web", "1")
	clock := w.h.Clock.Now().Add(2 * time.Hour).In(time.Local).Format("15:04")
	w.settings(w.h.Layout.HostSettings, "defaults.deliver = [{way = \"scheduled\", timing = {at = \""+clock+"\"}}]\n")
	id := w.mustSend("s", "a", "x", func(d *inbox.Draft) { d.ExpiresAt = w.h.Clock.Now().Add(time.Hour) })
	if got := w.next(id); got != "expires 1h0m0s" {
		t.Fatalf("next: %q", got)
	}
	w.h.Advance(time.Hour)
	if w.state(id) != "expired" {
		t.Fatalf("the message is %s", w.state(id))
	}
}

func TestAListThatIsSetAnewIsCheckedAgainstTheSessionsAndSaysWhatItDoes(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, "")
	w.idle("n2", "notes", "2", 0)
	w.end("n2")
	for value, want := range map[string]string{
		`[{way = "automatic", session = "notes/99"}]`:  "item 1: there is no session notes/99; it is one of notes/1, notes/new",
		`[{way = "automatic", session = "notes/2"}]`:   "item 1: there is no session notes/2; it is one of notes/1, notes/new",
		`[{way = "automatic", session = "notes/new"}]`: "",
		`[{way = "automatic", session = "docs/new"}]`:  `item 1: session names the folder "docs", which is not listed`,
		`[{way = "automatic", session = "notes/1"}]`:   "",
	} {
		err := core.SettingRefused(w.c, "folder.deliver", "notes", "[]", value)
		if err == nil && want != "" || err != nil && err.Error() != want {
			t.Errorf("%s: %v", value, err)
		}
	}
	if err := core.SettingRefused(w.c, "inbox.capacity", "", "1", `[{session = "notes/99"}]`); err != nil {
		t.Errorf("another setting: %v", err)
	}
	for range 2 {
		w.mustSend("w1", "notes", "x")
	}
	w.settings(w.h.Layout.HostSettings, "defaults.deliver = [{way = \"next_turn\", session = \"notes/1\"}]\n")
	got := w.c.SettingSays("defaults.deliver", "")
	if !strings.HasPrefix(got, "2 messages are waiting and come in by item 1, the oldest from ") || !strings.HasSuffix(got, "Once notes/1 is archived, its messages wait in the inbox until an item names another session. Nothing tells you of messages that wait so; 'nestbox settings set inbox.notice.way next_turn' has nestbox do it.") {
		t.Errorf("%q", got)
	}
	w.settings(w.h.Layout.HostSettings, "defaults.deliver = [{way = \"next_turn\", session = \"web/1\"}]\n")
	contains(t, w.c.SettingSays("defaults.deliver", ""), "What item 1 matches came into notes/1 until now.")
	if got := w.c.SettingSays("inbox.capacity", ""); got != "" {
		t.Errorf("another setting: %q", got)
	}
}

// Whatever happens to many messages, each is in one session at most, and in it once.
func TestNoMessageIsInTwoSessionsOrInOneTwice(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{folders: notes(`{from = "web", kind = "reply", way = "next_turn"}`, `{way = "automatic", session = "notes/2"}`, nextTurn)})
	w.idle("a", "notes", "1", 0)
	w.idle("b", "notes", "2", 0)
	w.idle("s", "web", "1", 0)
	w.h.Advance(2 * time.Minute)
	seen := map[string][]string{}
	note := func(session, text string) {
		for _, id := range regexp.MustCompile(`\[nestbox message (msg-\w+) `).FindAllStringSubmatch(text, -1) {
			seen[id[1]] = append(seen[id[1]], session)
		}
	}
	var sent []string
	taken := 0
	for i := range 40 {
		sent = append(sent, w.mustSend("s", []string{"a", "b", "notes"}[i%3], strings.Repeat("x", 100*i)))
		if len(w.lines) > taken && w.status["b"] == "idle" {
			taken = len(w.lines)
			note("b", w.lineTaken("notes", "b"))
			if i%7 != 0 {
				w.ack("notes", "b")
			}
		}
		switch i % 5 {
		case 1:
			note("a", w.prompt("notes", "a", "hello"))
			w.ack("notes", "a")
		case 2:
			w.restart()
		case 3:
			w.turnEnds("notes", "b")
			w.endsBy("notes", "a", []string{"Stop", "Interrupt"}[i%2])
		}
		w.h.Advance(20 * time.Second)
	}
	w.h.Advance(time.Hour)
	for _, id := range sent {
		if in := seen[id]; len(in) > 1 {
			t.Errorf("%s came into %q", id, in)
		}
		if row := w.read(id); row.Target.Address == "box/notes/1" && slices.Contains(seen[id], "b") {
			t.Errorf("%s was for the other session", id)
		}
	}
	if len(seen) < 20 {
		t.Errorf("only %d came in at all", len(seen))
	}
}

// A row that cannot be stored is tried again after a while, not at once and for ever.
func TestALineWhoseRowCannotBeStoredWaitsBeforeItIsTriedAgain(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, automatic)
	exec := func(q string) {
		if err := w.c.Tx(func(tx *store.Tx) error { _, err := tx.Exec(q); return err }); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE TRIGGER full BEFORE INSERT ON inbox_progress BEGIN SELECT RAISE(FAIL, 'full'); END`)
	w.reads = 0
	w.mustSend("w1", "n1", "x")
	if len(w.lines) != 0 || w.reads > 3 {
		t.Fatalf("%d reads, lines %q", w.reads, w.lines)
	}
	exec(`DROP TRIGGER full`)
	w.h.Advance(time.Minute)
	w.wantLines(1, "once it can be stored")
}

// The report of one text says nothing of another one that was handed over before it.
func TestAReportCountsForItsOwnTextAlone(t *testing.T) {
	t.Parallel()
	w := talking(t, nextTurn)
	ask := func(id string) string {
		return w.c.Text(hooktext.Request{Event: "UserPromptSubmit", Folder: "notes", Session: "a", ID: id, Login: true}).Context
	}
	first := w.mustSend("s", "a", "AAA")
	contains(t, ask("one"), "AAA")
	w.endsBy("notes", "a", "Interrupt")
	w.h.Advance(5 * time.Second)
	second := w.mustSend("s", "a", "BBB")
	w.h.Signal("notes", "a", "UserPromptSubmit", map[string]string{"prompt": "again"})
	if got := ask("two"); !strings.Contains(got, "BBB") || strings.Contains(got, "AAA") {
		t.Fatalf("the second text: %q", got)
	}
	w.h.Call(coretest.HookOf("notes", "a", "UserPromptSubmit"), false, claudeways.OpDelivered, claudeways.DeliveredArgs{Event: "UserPromptSubmit", ID: "two"})
	w.h.Advance(time.Minute)
	if w.state(second) != "read" || w.why(first) != "maybe_received" {
		t.Fatalf("the reported one is %s, the other %s, %s", w.state(second), w.state(first), w.why(first))
	}
}

func TestAMessageThatIsJustBeingGivenIsNoOtherSessions(t *testing.T) {
	t.Parallel()
	w := talking(t, `{way = "next_turn", session = "notes/1"}`)
	id := w.mustSend("s", "notes", "job")
	contains(t, w.turn("notes", "a"), id)
	if _, e := w.tool("notes", "b", inbox.OpRead, inbox.IDArgs{ID: id}); e != nil {
		t.Fatal(e)
	}
	w.ack("notes", "a")
	if r := w.read(id); r.State != "read" || r.Session != "a" || len(r.Looked) != 1 {
		t.Fatalf("%s with %s, looked at by %v", r.State, r.Session, r.Looked)
	}
}

// What the user agreed to and did not fit comes in at the next turn; no question
// follows at once.
func TestWhatDoesNotFitAfterTheAnswerIsNotAskedAboutAgainAtOnce(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, asksFirst)
	var sent []string
	for range 12 {
		sent = append(sent, w.mustSend("w1", "n1", strings.Repeat("x", 1400)))
		w.h.Clock.Advance(time.Millisecond)
	}
	w.lineTaken("notes", "n1")
	w.box("notes", "n1")
	got := w.answer("notes", "n1", "Bring it in")
	if strings.Contains(got, "[cut: ") || w.state(sent[0]) != "read" || w.state(sent[11]) != "unread" {
		t.Fatalf("%s, %s; %q", w.state(sent[0]), w.state(sent[11]), got)
	}
	w.turnEnds("notes", "n1")
	w.h.Advance(5 * time.Minute)
	w.wantLines(1, "after the answer")
	if got := w.prompt("notes", "n1", "go on"); strings.Count(got, "[nestbox message ") < 4 {
		t.Fatalf("the next turn brings %q", got)
	}
}

// A message whose note leaves it no room is named and counts as given, so that no turn
// follows another for it.
func TestAMessageWhoseNoteFillsTheTextIsNamedOnce(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, automatic)
	w.install("ci", extform.HandlingTask, strings.Repeat("w", 8900), "notes")
	got, e := w.apiSend(sent{From: "ci", To: "box/notes/1", Text: "red"})
	if e != nil {
		t.Fatal(e)
	}
	text := w.delivered("notes", "n1")
	contains(t, text, "[nestbox message "+got.ID+" from extension:ci: it does not fit here with its note; read it whole first, with inbox_read "+got.ID)
	w.h.Advance(time.Hour)
	w.wantLines(1, "after it")
}

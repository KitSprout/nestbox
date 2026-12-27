package inbox_test

import (
	"regexp"
	"strings"
	"testing"
	"time"

	"nestbox/internal/inbox"
	"nestbox/internal/inbox/asking"
)

const auto = "defaults.subscribe = [{when = \"auto\"}]\n"

var deliveryLine = regexp.MustCompile(`^n1 nestbox: \d+ messages? for this session; delivery \w+\. Without a note from nestbox, do nothing\.$`)

// autoWorld has the session n1 of notes, idle, the user last speaking there
// ago, and w1 of web, and the first look behind it.
func autoWorld(t *testing.T, settings string, ago time.Duration) *world {
	t.Helper()
	w := newWorld(t, opt{settings: settings})
	w.idle("n1", "notes", "1", ago)
	w.idle("w1", "web", "1", 0)
	w.h.Advance(2 * time.Minute)
	return w
}

// delivered has the turn of the newest line brought in and ended.
func (w *world) delivered(folder, session string) string {
	w.t.Helper()
	text := w.lineTaken(folder, session)
	w.ack(folder, session)
	w.turnEnds(folder, session)
	return text
}

func TestAnAutomaticSubscriptionBringsAMessageInATurnOfItsOwn(t *testing.T) {
	t.Parallel()
	w := autoWorld(t, auto, 10*time.Minute)
	id := w.mustSend("w1", "notes", "a question from another computer")
	if len(w.lines) != 1 || !deliveryLine.MatchString(w.lines[0]) {
		t.Fatalf("lines %q", w.lines)
	}
	text := w.delivered("notes", "n1")
	if !strings.HasPrefix(text, asking.Delivered) || !strings.Contains(text, "a question from another computer") {
		t.Fatalf("the turn's text: %s", text)
	}
	if w.state(id) != "read" {
		t.Fatalf("the message is %s", w.state(id))
	}
	w.h.Advance(time.Hour)
	if len(w.lines) != 1 {
		t.Fatalf("lines %q", w.lines)
	}
	// The turn was not the user speaking: a later one waits no longer.
	w.mustSend("w1", "notes", "one more")
	if len(w.lines) != 2 {
		t.Fatalf("lines %q", w.lines)
	}
}

func TestAnAutomaticTurnWaitsForTheUsersSilenceAndForABusySession(t *testing.T) {
	t.Parallel()
	w := autoWorld(t, auto, 2*time.Minute)
	w.mustSend("w1", "notes", "x")
	if len(w.lines) != 0 {
		t.Fatalf("while the user works there: %q", w.lines)
	}
	w.status["n1"] = "busy"
	w.h.Advance(4 * time.Minute)
	if len(w.lines) != 0 {
		t.Fatalf("in a busy session: %q", w.lines)
	}
	w.turnEnds("notes", "n1")
	w.h.Advance(time.Minute)
	if len(w.lines) != 1 || !deliveryLine.MatchString(w.lines[0]) {
		t.Fatalf("after the turn: %q", w.lines)
	}

	w = autoWorld(t, auto+"inbox.automatic_after = \"0\"\n", 0)
	w.mustSend("w1", "notes", "x")
	if len(w.lines) != 1 {
		t.Fatalf("with no wait: %q", w.lines)
	}
}

func TestNoAutomaticTurnWithoutAnOpenSessionThenTheNextTurnBringsItIn(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{settings: auto})
	w.idle("w1", "web", "1", 0)
	w.h.Advance(2 * time.Minute)
	w.mustSend("w1", "notes", "for later")
	w.h.Advance(time.Hour)
	if len(w.lines) != 0 {
		t.Fatalf("lines %q", w.lines)
	}
	w.open("n1", "notes", "1")
	if got := w.prompt("notes", "n1", "hello"); !strings.Contains(got, "for later") {
		t.Fatalf("the next turn brings %q", got)
	}
}

func TestRepliesAndMessagesLoweredToInformationStartNoTurnAndWaitForTheUser(t *testing.T) {
	t.Parallel()
	w := autoWorld(t, auto, time.Hour)
	low := w.mustSend("w1", "notes", "just so you know", func(d *inbox.Draft) { d.Handling = "data" })
	w.h.Advance(10 * time.Minute)
	if len(w.lines) != 0 {
		t.Fatalf("lines %q", w.lines)
	}
	// A turn that another message starts brings in that one only.
	w.mustSend("w1", "notes", "please look")
	text := w.delivered("notes", "n1")
	if !strings.Contains(text, "please look") || strings.Contains(text, "just so you know") {
		t.Fatalf("the turn's text: %s", text)
	}
	if w.state(low) != "unread" {
		t.Fatalf("the lowered one is %s", w.state(low))
	}
	if got := w.prompt("notes", "n1", "what is new?"); !strings.Contains(got, "just so you know") {
		t.Fatalf("the user's turn brings %q", got)
	}
}

func TestAutomaticTurnsAreLimitedToTwentyAnHourInAFolder(t *testing.T) {
	t.Parallel()
	w := autoWorld(t, auto, time.Hour)
	var last string
	for i := range 25 {
		last = w.mustSend("w1", "notes", "message")
		if i < asking.TurnsPerHour {
			w.delivered("notes", "n1")
		}
		w.h.Advance(time.Minute)
	}
	if len(w.lines) != asking.TurnsPerHour {
		t.Fatalf("%d turns started", len(w.lines))
	}
	var row inbox.Row
	for _, r := range w.list(inbox.ListArgs{}).Messages {
		if r.ID == last {
			row = r
		}
	}
	if row.Held != "hourly_limit" || row.HeldUntil == nil || row.Next == nil {
		t.Fatalf("the list says %+v", row)
	}
	w.h.Advance(40 * time.Minute)
	if len(w.lines) != asking.TurnsPerHour+1 {
		t.Fatalf("after the hour: %d turns", len(w.lines))
	}
	if text := w.delivered("notes", "n1"); strings.Count(text, "message") < 5 {
		t.Fatalf("the five that waited: %s", text)
	}
}

func TestEveryGathersWhatArrivesUntilTheNextMultipleFromMidnight(t *testing.T) {
	t.Parallel()
	w := autoWorld(t, "defaults.subscribe = [{when = \"auto\", every = \"30m\"}]\n", time.Hour)
	now := w.h.Clock.Now().In(time.Local)
	midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
	next := midnight
	for !next.After(now) {
		next = next.Add(30 * time.Minute)
	}
	w.mustSend("w1", "notes", "first")
	w.h.Advance(next.Sub(now) / 2)
	w.mustSend("w1", "notes", "second")
	w.h.Advance(next.Sub(w.h.Clock.Now()) - time.Second)
	if len(w.lines) != 0 {
		t.Fatalf("before the half hour: %q", w.lines)
	}
	w.h.Advance(time.Second)
	if len(w.lines) != 1 || !strings.Contains(w.lines[0], "2 messages") {
		t.Fatalf("at the half hour: %q", w.lines)
	}
	if text := w.delivered("notes", "n1"); !strings.Contains(text, "first") || !strings.Contains(text, "second") {
		t.Fatalf("the turn's text: %s", text)
	}
	w.h.Advance(30 * time.Minute)
	if len(w.lines) != 1 {
		t.Fatalf("with nothing waiting: %q", w.lines)
	}
}

func TestAskFirstAsksAtOnceWithTheSettingOffAndLaterLeavesItForTheNextTurn(t *testing.T) {
	t.Parallel()
	w := autoWorld(t, "defaults.subscribe = [{when = \"ask\"}]\n", 20*time.Minute)
	id := w.mustSend("w1", "notes", "the build is red")
	if len(w.lines) != 1 || !strings.Contains(w.lines[0], "1 message waits for this session; question") {
		t.Fatalf("lines %q", w.lines)
	}
	text := w.lineTaken("notes", "n1")
	if !strings.Contains(text, "No conversation here for 22 minutes") || strings.Contains(text, "the build is red") {
		t.Fatalf("the text that asks: %s", text)
	}
	w.box("notes", "n1")
	if got := w.answer("notes", "n1", "Later"); got != "" || w.state(id) != "unread" {
		t.Fatalf("Later brings %q, the message %s", got, w.state(id))
	}
	w.turnEnds("notes", "n1")
	w.h.Advance(2 * time.Hour)
	if len(w.lines) != 1 {
		t.Fatalf("asked again: %q", w.lines)
	}
	if got := w.prompt("notes", "n1", "hi"); !strings.Contains(got, "the build is red") {
		t.Fatalf("the next turn brings %q", got)
	}
}

func TestADeliveryLineThatIsNotTheLastOneSentBringsNothing(t *testing.T) {
	t.Parallel()
	w := autoWorld(t, auto, time.Hour)
	id := w.mustSend("w1", "notes", "x")
	w.lines[0] = "n1 nestbox: 1 message for this session; delivery old1. Without a note from nestbox, do nothing."
	if text := w.lineTaken("notes", "n1"); text != asking.NoDelivery || w.state(id) != "unread" {
		t.Fatalf("%q, the message %s", text, w.state(id))
	}
}

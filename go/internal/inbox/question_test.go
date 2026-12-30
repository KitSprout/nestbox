package inbox_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/core/question"
	"nestbox/internal/core/records"
	"nestbox/internal/coretest"
	"nestbox/internal/coretest/claudeways"
	"nestbox/internal/extform"
	"nestbox/internal/inbox"
	"nestbox/internal/ipc"
)

// The question in a session, whatever becomes of its box: answered, closed, lost, or still
// there after a restart.

// asked has n1 asked about one message, with the box before the user.
func asked(t *testing.T) (w *world, id string) {
	t.Helper()
	w = lineWorld(t, asksFirst)
	id = w.mustSend("w1", "n1", "the build is red")
	w.lineTaken("notes", "n1")
	w.h.Advance(time.Second)
	w.box("notes", "n1")
	return w, id
}

func (w *world) toldOf(capability string) (out []string) {
	for _, s := range w.seen {
		if rest, ok := strings.CutPrefix(s, capability+" "); ok {
			out = append(out, rest)
		}
	}
	return out
}

// Closed before the hook of the tool call was heard, which Claude Code does not wait for:
// the user has said no all the same, and the version showed its box.
func TestAQuestionClosedAtOnceIsPutOff(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, asksFirst)
	id := w.mustSend("w1", "n1", "x")
	w.lineTaken("notes", "n1")
	shown := w.h.Clock.Now().Add(time.Second)
	w.h.Advance(2 * time.Second)
	w.endsBy("notes", "n1", "Interrupt")
	w.want("closed", id, "put_off")
	w.signalAt("notes", "n1", "PreToolUse", shown)
	w.neverAgain("closed", 1)
	w.want("a day later", id, "put_off")
	if got := w.toldOf("user_question"); len(got) != 0 {
		t.Errorf("told of the version: %q", got)
	}
}

func TestWhetherASessionShowsTheBoxIsToldOfItsVersion(t *testing.T) {
	t.Parallel()
	w, _ := asked(t)
	if got := w.toldOf("user_question"); !slices.Equal(got, []string{"notes true"}) {
		t.Errorf("shown: %q", got)
	}
	for mode, want := range map[string][]string{"default": {"notes false"}, "dontAsk": nil} {
		w := lineWorld(t, asksFirst)
		id := w.mustSend("w1", "n1", "x")
		w.lineTaken("notes", "n1")
		w.talks["n1"] = records.Talk{Mode: mode}
		w.h.Advance(time.Second)
		w.turnEnds("notes", "n1")
		if got := w.toldOf("user_question"); !slices.Equal(got, want) {
			t.Errorf("a turn without it in %s: %q", mode, got)
		}
		w.h.Advance(time.Minute)
		if got := w.prompt("notes", "n1", "hello"); !strings.Contains(got, id) {
			t.Errorf("%s: the user's next turn brings %q", mode, got)
		}
	}
}

// Claude asks questions of its own with the same tool.
func TestAnAnswerToAQuestionOfClaudesOwnBringsNothingInAndPutsNothingOff(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, "defaults.deliver = ["+nextTurn+"]\n")
	w.atWork()
	id := w.mustSend("w1", "n1", "x")
	for _, a := range []string{"Bring it in", "Later"} {
		w.box("notes", "n1")
		w.h.Signal("notes", "n1", "PostToolUse", map[string]any{"tool_name": "AskUserQuestion",
			"tool_response": map[string]any{"answers": map[string]string{"What about the parcel?": a}}})
		if got := w.text("notes", "n1", "PostToolUse"); got != "" || w.state(id) != "unread" {
			t.Errorf("%s brings %q, the message is %s", a, got, w.state(id))
		}
	}
}

// The user said yes to what the box named: a list that was changed while it stood does not
// take that back.
func TestTheAnswerBringsInWhatTheQuestionNamedWhateverTheListSaysByThen(t *testing.T) {
	t.Parallel()
	for name, settings := range map[string]string{
		"no item":         "",
		"manual":          "defaults.deliver = [{way = \"manual\"}]\n",
		"another session": "defaults.deliver = [{way = \"ask_first\", session = \"notes/2\"}]\n",
	} {
		w := lineWorld(t, "defaults.deliver = [{way = \"ask_first\", session = \"notes/1\"}]\n")
		w.idle("n2", "notes", "2", 0)
		id := w.mustSend("w1", "notes", "the build is red")
		w.lineTaken("notes", "n1")
		w.h.Advance(time.Second)
		w.box("notes", "n1")
		w.deaf = true // nothing reaches notes/2 meanwhile
		w.settings(w.h.Layout.HostSettings, settings)
		later := w.mustSend("w1", "notes", "one more")
		w.h.Advance(time.Hour)
		if got := w.answer("notes", "n1", "Bring it in"); !strings.Contains(got, id) || strings.Contains(got, later) {
			t.Errorf("%s: the answer brings %q", name, got)
		}
		w.turnEnds("notes", "n1")
		w.want(name, id, "read")
		if r := w.read(id); r.Session != "n1" {
			t.Errorf("%s: it is with %q", name, r.Session)
		}
	}
}

// The box stands over a stop and a start of the service, and of the warden beside it: its
// answer counts, and no second one is shown.
func TestABoxStandsOverARestartAndItsAnswerCounts(t *testing.T) {
	t.Parallel()
	for _, a := range []string{"Bring it in", "Later", "words in the conversation"} {
		t.Run(a, func(t *testing.T) {
			t.Parallel()
			w, id := asked(t)
			w.h.Signal("notes", "n1", "SessionEnd", map[string]string{"reason": "other"})
			w.stop("n1")
			w.h.Advance(time.Minute)
			w.restart()
			if got := w.next(id); got != "your_answer" {
				t.Errorf("%s: stopped, next %s", a, got)
			}
			w.h.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("notes"), State: ipc.StateRunning, PID: 900, Start: w.h.Clock.Now()})
			w.h.Settle()
			w.resume("n1")
			w.h.Advance(5 * time.Hour)
			w.wantLines(1, "with the box up")
			if a == "words in the conversation" {
				if got := w.prompt("notes", "n1", a); got != "" {
					t.Errorf("%s bring %q", a, got)
				}
				w.want(a, id, "put_off")
				return
			}
			w.box("notes", "n1") // the tool's hook runs once more with the answer
			got := w.answer("notes", "n1", a)
			if empty := w.prompt("notes", "n1", ""); empty != "" {
				t.Errorf("%s: the empty prompt after it brings %q", a, empty)
			}
			w.h.Advance(time.Second)
			w.turnEnds("notes", "n1")
			if a == "Later" {
				w.want(a, id, "put_off")
			} else if w.want(a, id, "read"); !strings.Contains(got, "the build is red") {
				t.Errorf("the answer brings %q", got)
			}
			w.neverAgain(a, 1)
		})
	}
}

// A box in the words of the version before stands over the update: its answer counts.
func TestABoxInTheWordsOfTheVersionBeforeIsAnswered(t *testing.T) {
	t.Parallel()
	for a, state := range map[string]string{"Bring it in": "read", "Later": "put_off", "[No preference]": "put_off"} {
		w, id := asked(t)
		w.h.Advance(time.Second)
		w.box("notes", "n1")
		w.restart()
		w.answeredTo("notes: 1 message waiting, from web/1. Bring it in now?", "notes", "n1", a)
		if got := w.text("notes", "n1", "PostToolUse"); strings.Contains(got, "the build is red") != (state == "read") {
			t.Errorf("%s brings %q", a, got)
		}
		w.h.Call(coretest.HookOf("notes", "n1", "PostToolUse"), false, claudeways.OpDelivered, claudeways.DeliveredArgs{Event: "PostToolUse"})
		w.turnEnds("notes", "n1")
		w.want(a, id, state)
	}
}

// A service that is stopped before the box stood has lost it: nothing else of nestbox's is
// held up by it, and it is asked again after an hour.
func TestAQuestionLostBeforeItsBoxStoodIsAskedAgainOnce(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"stopped", "failed"} {
		w := lineWorld(t, "defaults.deliver = [{label = \"now\", way = \"automatic\"}, {way = \"ask_first\"}]\n")
		id := w.mustSend("w1", "n1", "x")
		w.lineTaken("notes", "n1")
		w.h.Advance(time.Second)
		if how == "failed" {
			w.fails("notes", "n1", "server_error")
		} else {
			w.h.Signal("notes", "n1", "SessionEnd", map[string]string{"reason": "other"})
			w.stop("n1")
			w.h.Advance(time.Minute)
			w.h.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("notes"), State: ipc.StateRunning, PID: 900, Start: w.h.Clock.Now()})
			w.h.Settle()
			w.status["n1"] = "idle"
			w.resume("n1")
		}
		w.want(how, id, "unread")
		w.mustSend("w1", "n1", "at once", func(d *inbox.Draft) { d.Labels = []string{"now"} })
		w.h.Advance(2 * time.Second)
		w.wantLines(2, how+": a message that comes in by itself")
		w.delivered("notes", "n1")
		w.h.Advance(57 * time.Minute)
		w.wantLines(2, how+", within the hour")
		for range 24 {
			if len(w.lines) < 3 {
				w.h.Advance(10 * time.Second)
			}
		}
		w.wantLines(3, how+", an hour later")
		contains(t, w.lineTaken("notes", "n1"), "AskUserQuestion")
	}
}

func TestTwoSessionsHaveABoxOfTheirOwnAndOneThatIsArchivedTakesItsOwnAlone(t *testing.T) {
	t.Parallel()
	w, first := asked(t)
	second := w.mustSend("n1", "w1", "and mine")
	w.lineTaken("web", "w1")
	w.h.Advance(time.Second)
	w.box("web", "w1")
	w.wantLines(2, "one for each")
	w.end("n1")
	w.want("archived", first, "session_gone")
	if got := w.next(second); got != "your_answer" {
		t.Errorf("the other one: next %s", got)
	}
	contains(t, w.answer("web", "w1", "Bring it in"), "and mine")
	w.want("archived, after the other's answer", first, "session_gone")
}

func TestAnAnswerThatComesAfterTheMessagesValidityBringsNothing(t *testing.T) {
	t.Parallel()
	for _, restart := range []bool{false, true} {
		w := lineWorld(t, asksFirst)
		id := w.mustSend("w1", "n1", "x", func(d *inbox.Draft) { d.ExpiresAt = w.h.Clock.Now().Add(time.Hour) })
		w.lineTaken("notes", "n1")
		w.h.Advance(time.Second)
		w.box("notes", "n1")
		w.h.Advance(2 * time.Hour)
		if restart {
			w.restart()
		}
		w.want("past its validity", id, "expired")
		if got := w.answer("notes", "n1", "Bring it in"); got != claudeways.Elsewhere {
			t.Errorf("restarted %v: the answer brings %q", restart, got)
		}
		w.wantLines(1, "in all")
	}
}

// ownQuestion has Claude ask a question of its own, and the user answer it.
func (w *world) ownQuestion(answer string) string {
	q := []any{map[string]any{"question": "Which database?", "options": []any{map[string]string{"label": "Postgres"}}}}
	w.h.Signal("notes", "n1", "PreToolUse", map[string]any{"tool_name": "AskUserQuestion", "tool_input": map[string]any{"questions": q}})
	w.h.Signal("notes", "n1", "PostToolUse", map[string]any{"tool_name": "AskUserQuestion",
		"tool_response": map[string]any{"questions": q, "answers": map[string]string{"Which database?": answer}}})
	return w.text("notes", "n1", "PostToolUse")
}

func TestAQuestionOfClaudesOwnAfterTheAnswerIsNotNestboxs(t *testing.T) {
	t.Parallel()
	w, id := asked(t)
	contains(t, w.answer("notes", "n1", "Bring it in"), id)
	later := w.mustSend("w1", "n1", "nobody was asked about this")
	if got := w.ownQuestion("Postgres"); got != "" || w.state(later) != "unread" {
		t.Errorf("its answer brings %q", got)
	}
	w.h.Advance(time.Second)
	w.turnEnds("notes", "n1")
	w.wantLines(2, "the next is asked about, though the first was just answered")
}

// Claude asks something else in place of nestbox's question.
func TestAQuestionOfClaudesOwnInPlaceOfNestboxsIsNoAnswerToIt(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, asksFirst)
	id := w.mustSend("w1", "n1", "x")
	w.lineTaken("notes", "n1")
	w.h.Advance(time.Second)
	if got := w.ownQuestion("Postgres"); got != "" {
		t.Errorf("its answer brings %q", got)
	}
	w.want("after its answer", id, "unread")
	w.turnEnds("notes", "n1")
	if got := w.toldOf("user_question"); !slices.Equal(got, []string{"notes false"}) {
		t.Errorf("told of the version: %q", got)
	}
}

// The user said yes, and the text with the messages never reached the session.
func TestAnAnswerWhoseTextWasLostIsNotAskedForAgainAtOnce(t *testing.T) {
	t.Parallel()
	for _, restart := range []bool{false, true} {
		w, id := asked(t)
		w.answered("notes", "n1", "Bring it in")
		if restart {
			w.restart()
		}
		w.h.Advance(time.Second)
		w.turnEnds("notes", "n1")
		w.h.Advance(50 * time.Minute)
		w.wantLines(1, "within the hour")
		w.want("within the hour", id, "unread")
		contains(t, w.prompt("notes", "n1", "hello"), id)
	}
}

// The service stopped before the hook of the box was heard, and the box stands again.
func TestABoxThatCountedAsLostIsStillAnswered(t *testing.T) {
	t.Parallel()
	for a, want := range map[string]string{"Later": "put_off", "Bring it in": "read"} {
		w := lineWorld(t, asksFirst)
		id := w.mustSend("w1", "n1", "x")
		w.lineTaken("notes", "n1")
		w.h.Advance(time.Second)
		w.h.Signal("notes", "n1", "SessionEnd", map[string]string{"reason": "other"})
		w.stop("n1")
		w.h.Advance(time.Minute)
		w.h.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("notes"), State: ipc.StateRunning, PID: 900, Start: w.h.Clock.Now()})
		w.h.Settle()
		w.status["n1"] = "waiting"
		w.resume("n1")
		w.h.Advance(time.Minute)
		w.answer("notes", "n1", a)
		w.want(a, id, want)
		w.h.Advance(time.Second)
		w.turnEnds("notes", "n1")
		w.neverAgain(a, 1)
	}
}

func TestWordsInPlaceOfAnAnswerAreKeptOverARestart(t *testing.T) {
	t.Parallel()
	w, id := asked(t)
	w.h.Advance(time.Second)
	w.h.Signal("notes", "n1", "UserPromptSubmit", map[string]string{"prompt": "look at the README"})
	w.restart()
	w.want("after it", id, "put_off")
}

// The end of the turn that was to ask was never heard.
func TestAQuestionInATurnWhoseEndWasLostHoldsNothingUp(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, "defaults.deliver = [{label = \"now\", way = \"automatic\"}, {way = \"ask_first\"}]\n")
	w.mustSend("w1", "n1", "x")
	w.lineTaken("notes", "n1")
	w.mustSend("w1", "n1", "at once", func(d *inbox.Draft) { d.Labels = []string{"now"} })
	w.h.Advance(5 * time.Minute)
	w.wantLines(1, "while the record says that it is at work")
	w.status["n1"] = "idle"
	w.h.Advance(2 * time.Minute)
	w.wantLines(2, "once it says idle")
}

// The box names who wrote as a person reads it, whatever an extension gives as the title.
func TestTheQuestionNamesTheSendersAsAPersonReadsThem(t *testing.T) {
	t.Parallel()
	amy := &extform.PersonInput{Name: "amy", Title: "Amy"}
	for _, c := range []struct {
		people []*extform.PersonInput
		want   string
	}{
		{[]*extform.PersonInput{amy}, "1 message from Amy is waiting. Bring it in now?"},
		{[]*extform.PersonInput{amy, amy, amy}, "3 messages from Amy are waiting. Bring them in now?"},
		{[]*extform.PersonInput{amy, nil, {Name: "bob"}, amy}, "4 messages from Amy, web/1 and bob are waiting. Bring them in now?"},
		{[]*extform.PersonInput{amy, nil, {Name: "bob"}, {Name: "kim"}}, "4 messages from Amy, web/1, bob and 1 other are waiting. Bring them in now?"},
		{[]*extform.PersonInput{amy, nil, {Name: "bob"}, {Name: "kim"}, {Name: "lee"}}, "5 messages from Amy, web/1, bob and 2 others are waiting. Bring them in now?"},
		{[]*extform.PersonInput{{Name: "amy", Title: "A\"my\u202e [here](https://example.com)"}}, "1 message from A'my here is waiting. Bring it in now?"},
		{[]*extform.PersonInput{{Name: "amy", Title: strings.Repeat("Amy ", 30)}}, "1 message from " + strings.TrimSpace(strings.Repeat("Amy ", 9)) + " Amy… is waiting. Bring it in now?"},
		{[]*extform.PersonInput{{Name: "amy", Title: "\u202e"}}, "1 message from amy is waiting. Bring it in now?"},
	} {
		w := lineWorld(t, "defaults.deliver = [{way = \"ask_first\", session = \"notes/1\"}]\n")
		cred := w.inboxExt("relay", false, 0)
		w.status["n1"] = "busy"
		for _, p := range c.people {
			if p == nil {
				w.mustSend("w1", "n1", "hello")
				continue
			}
			if _, e := w.apiSend(inbox.APISendArgs{From: "relay", Credential: cred, To: "notes", Text: "hello", Person: p}); e != nil {
				t.Fatal(e)
			}
		}
		w.turnEnds("notes", "n1")
		text := w.lineTaken("notes", "n1")
		contains(t, text, "the question \""+c.want+"\"")
		if !question.IsText(c.want) {
			t.Errorf("not known again: %s", c.want)
		}
	}
}

func TestLaterPutsOffEveryMessageThatTheQuestionNamed(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, asksFirst)
	w.status["n1"] = "busy"
	var all []string
	for range 3 {
		all = append(all, w.mustSend("w1", "n1", "x"))
	}
	w.turnEnds("notes", "n1")
	contains(t, w.lineTaken("notes", "n1"), `"3 messages from web/1 are waiting. Bring them in now?"`)
	w.h.Advance(time.Second)
	w.box("notes", "n1")
	w.h.Signal("notes", "n1", "PostToolUse", map[string]any{"tool_name": "AskUserQuestion",
		"tool_response": map[string]any{"answers": map[string]string{question.Text(3, "web/1"): "Later"}}})
	for _, id := range all {
		w.want("Later", id, "put_off")
	}
}

package inbox_test

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/opened"
	"nestbox/internal/core/records"
	"nestbox/internal/inbox"
	"nestbox/internal/inbox/asking"
	"nestbox/internal/ipc"
	"nestbox/internal/logx"
	"nestbox/internal/store"
)

// A message that an item gives a new session: when one is asked for, what it is given, and
// that no message is lost or brought in twice, whatever becomes of the session.

// newSession is a session that the inbox asked for.
type newSession struct {
	folder, words, line string
	name                opened.Name
	done                func(opened.Session, error)
}

// opener stands in for the module that opens sessions.
func (w *world) opener(r opened.Request, done func(opened.Session, error)) {
	open := func() {
		if w.cannot != nil {
			done(opened.Session{}, w.cannot)
			return
		}
		began, n := w.c.Now(), 11+len(w.asks)
		s := &newSession{folder: r.Folder, words: r.Words, line: r.Line(began), done: done,
			name: opened.Name{Seq: n, Address: fmt.Sprintf("box/%s/%d", r.Folder, n)}}
		if err := w.c.Tx(func(tx *store.Tx) error { return r.Named(tx, s.name, began) }); err != nil {
			done(opened.Session{}, err)
			return
		}
		w.asks = append(w.asks, s)
	}
	if w.holds != nil {
		w.holds(open)
		return
	}
	open()
}

func (s *newSession) id() string { return fmt.Sprint("o", s.name.Seq) }

// comesUp has the session be there, before it has its first prompt.
func (w *world) comesUp(s *newSession) {
	w.t.Helper()
	w.status[s.id()] = "busy"
	w.talks[s.id()] = records.Talk{Signalled: w.h.Clock.Now()}
	w.sessions = append(w.sessions, records.SessionRecord{ID: s.id(), LocalID: s.id(), Address: s.name.Address, Folder: s.folder, State: "active", Active: true,
		Kind: opened.Kind, Claude: "2.1.358"})
	w.c.Publish(facts.SetSession(s.id(), &facts.Session{ID: s.id(), Folder: s.folder, Address: s.name.Address}))
	s.done(opened.Session{ID: s.id(), Folder: s.folder, Address: s.name.Address, Seq: s.name.Seq}, nil)
	w.h.Settle()
}

// begins has it be there and take its first prompt, and gives the text of that.
func (w *world) begins(s *newSession) string {
	w.t.Helper()
	w.comesUp(s)
	return w.prompt(s.folder, s.id(), s.line)
}

// notOpen is what the module that opens sessions says of one that did not come.
func (w *world) notOpen(s *newSession) {
	w.c.Notify(core.NotifySessionGone, opened.Ended{Address: s.name.Address})
	w.h.Settle()
}

// gone ends the process of a session that nestbox opened.
func (w *world) gone(s *newSession) {
	w.runs(s.id(), false)
	w.c.Notify(core.NotifySessionGone, opened.Ended{ID: s.id(), Address: s.name.Address})
	w.h.Settle()
}

func (w *world) wantAsked(n int, when string) {
	w.t.Helper()
	if len(w.asks) != n {
		w.t.Fatalf("%s: %d sessions were asked for, want %d", when, len(w.asks), n)
	}
}

// answers has w1 answer the message that the session had sent it.
func (w *world) answers(id string, s *newSession, body string) string {
	w.t.Helper()
	r, err := w.m.WriteReply(inbox.Draft{Source: w.source("w1"), To: s.id(), Body: body, ReplyTo: id})
	if err != nil {
		w.t.Fatal(err)
	}
	w.h.Settle()
	return r.ID
}

const intoNew = "defaults.deliver = [{way = \"automatic\", session = \"notes/new\"}]\n"

func TestEachMessageGetsASessionOfItsOwnAsFarAsTheirNumberGoes(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, intoNew)
	var ids []string
	for i := range 5 {
		ids = append(ids, w.mustSend("w1", "notes", fmt.Sprint("number ", i+1)))
		w.h.Advance(time.Second)
	}
	w.wantAsked(3, "at first")
	for i, s := range w.asks {
		if s.folder != "notes" || s.words != fmt.Sprint("number ", i+1) || !strings.HasPrefix(s.line, "nestbox: 1 message for this session; delivery ") {
			t.Errorf("asked for %+v", s)
		}
	}
	for i, want := range []string{"new_session", "new_session", "new_session", "new_session", "new_session"} {
		if got := w.next(ids[i]); got != want {
			t.Errorf("message %d: %s, want %s", i+1, got, want)
		}
	}
	for i, s := range w.asks {
		text := w.begins(s)
		if !strings.HasPrefix(text, asking.Opened+"\n") || !strings.Contains(text, fmt.Sprint("number ", i+1)) || strings.Count(text, "[nestbox message ") != 1 {
			t.Fatalf("the text of the first turn: %s", text)
		}
		w.ack("notes", s.id())
		w.want("given", ids[i], "read")
	}
	w.h.Advance(10 * time.Minute)
	w.wantAsked(3, "while they work")
	if in := w.host("inbox").(map[string]any); asJSON(in["new_sessions"]) != `{"waiting":2,"working":3}` {
		t.Errorf("the status: %s", asJSON(in["new_sessions"]))
	}
	w.endsBy("notes", w.asks[1].id(), "Stop")
	w.h.Advance(time.Second)
	w.wantAsked(4, "once one is done")

	// An answer to one goes there, as long as it runs.
	s := w.asks[1]
	asked := w.mustSend(s.id(), "w1", "which one?")
	reply := w.answers(asked, s, "the red one")
	w.wantLines(1, "the answer")
	contains(t, w.lineTaken("notes", s.id()), "the red one")
	w.ack("notes", s.id())
	w.turnEnds("notes", s.id())
	w.want("the answer", reply, "read")
	w.wantAsked(4, "for the answer")
	w.gone(s)
	late := w.answers(asked, s, "or the blue one")
	w.want("an answer to one that has ended", late, "session_gone")
	if len(w.seen) != 1 || w.seen[0] != "session_line notes true" {
		t.Errorf("seen of Claude Code: %q", w.seen) // by the answer's line, and not by a first prompt
	}
}

func TestWhatWaitedWhenTheItemWasSetGoesIntoOneNewSession(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, "")
	var ids []string
	for i := range 5 {
		ids = append(ids, w.mustSend("w1", "notes", fmt.Sprint(i, strings.Repeat(" word", 700))))
	}
	w.h.Advance(time.Second)
	w.settings(w.h.Layout.HostSettings, intoNew)
	w.wantAsked(1, "for five")
	s := w.asks[0]
	if !strings.HasPrefix(s.line, "nestbox: 5 messages for this session; ") {
		t.Errorf("the line: %s", s.line)
	}
	text := w.begins(s)
	n := strings.Count(text, "[nestbox message ")
	if n == 0 || n == 5 {
		t.Fatalf("%d messages fit; the test wants some that do not", n)
	}
	w.wantLines(0, "while the text is given")
	w.ack("notes", s.id())
	w.h.Advance(time.Second)
	w.wantAsked(1, "for the rest")
	w.wantLines(1, "for the rest")
	if text := w.lineTaken("notes", s.id()); strings.Count(text, "[nestbox message ") != 5-n {
		t.Errorf("the rest: %s", text)
	}
	w.ack("notes", s.id())
	w.turnEnds("notes", s.id())
	for _, id := range ids {
		w.want("at the end", id, "read")
	}
	w.mustSend("w1", "notes", "the next")
	w.wantAsked(2, "for the next")
}

func TestASessionThatDoesNotOpenLeavesItsMessageForWhoeverAsks(t *testing.T) {
	t.Parallel()
	open := func(w *world) *newSession { return w.asks[0] }
	for name, fails := range map[string]func(*world){
		"the command failed": func(w *world) { w.notOpen(open(w)) },
		"no sign of it":      func(w *world) { w.h.Advance(30 * time.Second) },
		"no first prompt":    func(w *world) { w.h.Advance(20 * time.Second); w.comesUp(open(w)); w.h.Advance(30 * time.Second) },
		"archived before it": func(w *world) { w.comesUp(open(w)); w.end(open(w).id()) },
		"it ended before it": func(w *world) { w.comesUp(open(w)); w.gone(open(w)) },
		"while no warden ran": func(w *world) {
			w.h.Clock.Advance(time.Minute)
			w.restart()
		},
	} {
		w := lineWorld(t, intoNew)
		id := w.mustSend("w1", "notes", "x")
		w.wantAsked(1, name)
		fails(w)
		w.want(name, id, "open_failed")
		other := w.mustSend("w1", "notes", "the next")
		for range 60 { // after a start nothing is begun at once
			if len(w.asks) < 2 {
				w.h.Advance(time.Second)
			}
		}
		w.wantAsked(2, name+", the next")
		contains(t, w.begins(w.asks[1]), "the next")
		w.ack("notes", w.asks[1].id())
		w.turnEnds("notes", w.asks[1].id())
		w.want(name+", the next", other, "read")
		w.restart()
		w.h.Advance(24 * time.Hour)
		w.wantAsked(2, name+", a day later")
		w.want(name+", a day later", id, "open_failed")

		// Asked for in a session it is there, and an item that is set anew takes it.
		w.settings(w.h.Layout.HostSettings, "")
		w.h.Advance(time.Second)
		w.settings(w.h.Layout.HostSettings, intoNew)
		w.wantAsked(3, name+", the item set anew")
		contains(t, w.begins(w.asks[2]), "x")
	}
}

// One that comes up only after it was given up is told to do nothing, and its message is
// in no session twice.
func TestASessionThatComesTooLateIsGivenNothing(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, intoNew)
	id := w.mustSend("w1", "notes", "x")
	w.notOpen(w.asks[0])
	if text := w.begins(w.asks[0]); text != asking.NoDelivery {
		t.Errorf("the text: %s", text)
	}
	w.want("after it", id, "open_failed")
	w.wantAsked(1, "after it")
}

// A warden that ends between asking and the session's first hook is followed by one that
// goes on with the same session.
func TestTheNextWardenAsksForNoSecondSession(t *testing.T) {
	t.Parallel()
	for name, when := range map[string]func(*world){
		"before it is there": func(w *world) { w.restart(); w.comesUp(w.asks[0]) },
		"after it is there":  func(w *world) { w.comesUp(w.asks[0]); w.restart() },
	} {
		w := lineWorld(t, intoNew)
		id := w.mustSend("w1", "notes", "x")
		when(w)
		s := w.asks[0]
		contains(t, w.prompt("notes", s.id(), s.line), "x")
		w.ack("notes", s.id())
		w.restart()
		w.h.Advance(time.Hour)
		w.want(name, id, "read")
		w.turnEnds("notes", s.id())
		w.wantAsked(1, name)
		w.wantLines(0, name)
	}
}

// What passes by itself is waited for.
func TestAMessageWaitsWhereNoSessionCanBeOpenedForNow(t *testing.T) {
	t.Parallel()
	for _, code := range []string{"not_now", "claude_unavailable"} {
		w := lineWorld(t, intoNew)
		w.cannot = logx.Code(errors.New("no"), code)
		id := w.mustSend("w1", "notes", "x")
		w.h.Advance(5 * time.Minute)
		if w.why(id) != "" || w.next(id) != "new_session" {
			t.Errorf("%s: %s, %s", code, w.why(id), w.next(id))
		}
		w.cannot = nil
		w.h.Advance(time.Minute)
		w.wantAsked(1, code)
	}
	w := lineWorld(t, intoNew)
	w.cannot = logx.Code(errors.New("no"), "no_background_session")
	id := w.mustSend("w1", "notes", "x")
	w.want("a Claude Code that opens none", id, "open_failed")

	w = lineWorld(t, intoNew)
	w.h.SetEnabled("notes", false)
	id = w.mustSend("w1", "notes", "x")
	w.h.Advance(time.Hour)
	w.wantAsked(0, "disabled")
	w.h.SetEnabled("notes", true)
	w.h.Advance(time.Second)
	w.wantAsked(1, "enabled again")

	w = lineWorld(t, intoNew)
	w.limit = records.UsageLimit{Met: true, Since: w.h.Clock.Now(), Reset: w.h.Clock.Now().Add(time.Hour)}
	w.mustSend("w1", "notes", "x")
	w.h.Advance(50 * time.Minute)
	w.wantAsked(0, "at the usage limit")
	w.limit = records.UsageLimit{}
	w.h.Advance(11 * time.Minute)
	w.wantAsked(1, "after the reset")
}

// Until the opening is recorded it can still be called off, and nothing else is asked for.
func TestAnOpeningIsCalledOffOnceItsMessageIsTaken(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, intoNew)
	var held []func()
	w.holds = func(open func()) { held = append(held, open) }
	id := w.mustSend("w1", "notes", "x")
	w.mustSend("w1", "notes", "y")
	w.h.Advance(5 * time.Minute)
	if len(held) != 1 {
		t.Fatalf("%d were asked for at once", len(held))
	}
	if _, err := w.tool("notes", "n1", inbox.OpClaim, inbox.IDArgs{ID: id}); err != nil {
		t.Fatal(err)
	}
	w.holds = nil
	held[0]()
	w.h.Settle()
	w.h.Advance(time.Second)
	w.wantAsked(1, "for the other")
	if w.asks[0].words != "y" {
		t.Errorf("opened for %q", w.asks[0].words)
	}
	w.want("the one that was taken", id, "read")
}

func TestNewWithoutAFolderIsOneOfTheMessagesOwn(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, "inbox.new_sessions = \"off\"\ndefaults.deliver = [{way = \"automatic\", session = \"new\"}]\n")
	var folders []string
	for _, to := range []string{"notes", "notes", "web", "notes", "web"} {
		w.mustSend("n1", to, "x")
	}
	for _, s := range w.asks {
		folders = append(folders, s.folder)
	}
	if !slices.Equal(folders, []string{"notes", "notes", "web", "notes", "web"}) {
		t.Errorf("without a bound: %q", folders)
	}
}

func TestTheTitleOfTheEntrysSessionSaysNothingOfTheMessageWhereItSeesSendersOnly(t *testing.T) {
	t.Parallel()
	for set, words := range map[string]string{"": "the plan", "entry.sender_only = true\n": ""} {
		w := lineWorld(t, "defaults.deliver = [{way = \"automatic\", session = \"entry/new\"}]\n"+set)
		id := w.mustSend("w1", "entry", "the plan")
		w.wantAsked(1, set)
		if w.asks[0].words != words {
			t.Errorf("%q: the title has %q", set, w.asks[0].words)
		}
		text := w.begins(w.asks[0])
		if strings.Contains(text, "the plan") != (words != "") {
			t.Errorf("%q: the text: %s", set, text)
		}
		w.ack("entry", w.asks[0].id())
		w.turnEnds("entry", w.asks[0].id())
		w.h.Advance(time.Hour)
		w.wantAsked(1, set+" later")
		if words == "" {
			w.want("told of alone", id, "unread")
		}
	}
}

// Where all of them wait for the user, a message that waits for a place says so.
func TestAMessageSaysThatTheNewSessionsWaitForTheUser(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, "inbox.new_sessions = 1\n"+intoNew)
	w.mustSend("w1", "notes", "x")
	w.begins(w.asks[0])
	w.ack("notes", w.asks[0].id())
	id := w.mustSend("w1", "notes", "y")
	if got := w.read(id).Why; got != "" {
		t.Errorf("while it works: %q", got)
	}
	talk := w.talks[w.asks[0].id()]
	talk.Waits = true
	w.talks[w.asks[0].id()] = talk
	contains(t, w.read(id).Why, "waits for an answer from you: notes/11;")
	w.wantAsked(1, "meanwhile")
}

// The service of the folder starts again: a line that a new session has is not lost by it.
func TestAStartOfTheServiceTouchesNoNewSession(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, intoNew)
	w.mustSend("w1", "notes", "x")
	s := w.asks[0]
	w.begins(s)
	w.ack("notes", s.id())
	asked := w.mustSend(s.id(), "w1", "which one?")
	w.answers(asked, s, "the red one")
	w.wantLines(1, "at work")
	w.h.Advance(time.Second)
	w.h.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("notes"), State: ipc.StateRunning, PID: 900, Start: w.h.Clock.Now()})
	w.h.Advance(10 * time.Minute)
	w.wantLines(1, "after the service's start")
	contains(t, w.lineTaken("notes", s.id()), "the red one")
}

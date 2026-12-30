package inbox_test

import (
	"errors"
	"fmt"
	"nestbox/internal/coretest/claudeways"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/opened"
	"nestbox/internal/core/records"
	"nestbox/internal/coretest"
	"nestbox/internal/inbox"
	"nestbox/internal/ipc"
	"nestbox/internal/logx"
	"nestbox/internal/store"
)

// A message that an item gives a new session: when one is asked for, what it is given, and
// that no message is lost or brought in twice, whatever becomes of the session.

// newSession is a session that the inbox asked for.
type newSession struct {
	folder, words string
	line          string // that it was woken with
	prompted      bool   // it was asked for with a prompt
	name          opened.Name
	done          func(opened.Session, error)
	up, over      bool
}

// tells has the table of such sessions say how far one is.
func (w *world) tells(s *newSession) {
	of := opened.Session{ID: s.id(), Folder: s.folder, Address: s.name.Address, Seq: s.name.Seq, PID: 5000 + s.name.Seq}
	switch t := core.Opened(w.c); {
	case s.over:
		t.GiveUp(s.name.Address)
		t.Gone(of)
	case s.up:
		t.Known(of)
	default:
		t.Begin(s.name.Address, "/"+s.folder)
	}
}

// opener stands in for the module that opens sessions.
func (w *world) opener(r opened.Request, done func(opened.Session, error)) {
	open := func() {
		if w.cannot != nil && (w.never == "" || w.never == r.Folder) {
			done(opened.Session{}, w.cannot)
			return
		}
		began, n := w.c.Now(), 11+len(w.asks)
		s := &newSession{folder: r.Folder, words: r.Words, prompted: r.Line != nil, done: done,
			name: opened.Name{Seq: n, Address: fmt.Sprintf("box/%s/%d", r.Folder, n)}}
		if err := w.c.Tx(func(tx *store.Tx) error { return r.Named(tx, s.name, began) }); err != nil {
			done(opened.Session{}, err)
			return
		}
		w.asks = append(w.asks, s)
		w.tells(s)
	}
	if w.holds != nil {
		w.holds(open)
		return
	}
	open()
}

func (s *newSession) id() string { return fmt.Sprint("o", s.name.Seq) }

// comesUp has the session be there, idle: it has no prompt yet, and its hook does not wait.
func (w *world) comesUp(s *newSession) {
	w.t.Helper()
	s.up, s.over = true, false
	w.tells(s)
	w.status[s.id()] = "idle"
	w.talks[s.id()] = records.Talk{Signalled: w.h.Clock.Now()}
	w.sessions = append(w.sessions, records.SessionRecord{ID: s.id(), LocalID: s.id(), Address: s.name.Address, Folder: s.folder, State: "active", Active: true,
		Kind: opened.Kind, Claude: "2.1.358"})
	w.c.Publish(facts.SetSession(s.id(), &facts.Session{ID: s.id(), Folder: s.folder, Address: s.name.Address}))
	s.done(opened.Session{ID: s.id(), Folder: s.folder, Address: s.name.Address, Seq: s.name.Seq}, nil)
	w.h.Settle()
}

// begins has it be there with its hook waiting, and gives the text of the turn that it is
// woken for; "" where it is not.
func (w *world) begins(s *newSession) string {
	w.t.Helper()
	w.comesUp(s)
	return w.firstTurn(s)
}

func (w *world) firstTurn(s *newSession) string {
	w.t.Helper()
	if !w.arms(s) {
		return ""
	}
	w.status[s.id()] = "busy"
	return w.prompt(s.folder, s.id(), coretest.Woken(s.line))
}

// arms has its hook wait, and says whether it is woken.
func (w *world) arms(s *newSession) bool {
	w.t.Helper()
	was := len(w.wakes)
	w.waits(s.folder, s.id(), 7000+s.name.Seq, 5000+s.name.Seq)
	for i := 0; i < 2 && len(w.wakes) == was; i++ {
		w.h.Advance(time.Millisecond)
	}
	if len(w.wakes) == was {
		return false
	}
	to, line, _ := strings.Cut(w.wakes[len(w.wakes)-1], " ")
	if to != s.id() {
		w.t.Fatalf("%s was woken", to)
	}
	s.line = line
	return true
}

// notOpen is what the module that opens sessions says of one that did not come.
func (w *world) notOpen(s *newSession) {
	s.over = true
	w.tells(s)
	w.c.Notify(core.NotifySessionGone, opened.Ended{Address: s.name.Address})
	w.h.Settle()
}

// gone ends the process of a session that nestbox opened.
func (w *world) gone(s *newSession) {
	s.over = true
	w.tells(s)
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
		if s.folder != "notes" || s.words != fmt.Sprint("number ", i+1) || s.prompted {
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
		if !strings.HasPrefix(text, claudeways.Opened+"\n") || !strings.Contains(text, fmt.Sprint("number ", i+1)) || strings.Count(text, "[nestbox message ") != 1 {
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
	if got := w.toldOf("session_line"); len(got) != 1 || got[0] != "notes true" || slices.Contains(w.toldOf("session_wake"), "notes false") {
		t.Errorf("seen of Claude Code: %q", w.seen) // by the answer's line, since no hook waits there by then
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
	text := w.begins(s)
	if !strings.HasPrefix(s.line, "nestbox: 5 messages for this session; ") {
		t.Errorf("the line: %s", s.line)
	}
	n := strings.Count(text, "[nestbox message ")
	if n == 0 || n == 5 {
		t.Fatalf("%d messages fit; the test wants some that do not", n)
	}
	w.wantLines(0, "while the text is given")
	w.ack("notes", s.id())
	w.h.Advance(31 * time.Second) // no other hook waits there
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
		"no first prompt":    func(w *world) { w.h.Advance(20 * time.Second); w.comesUp(open(w)); w.h.Advance(60 * time.Second) },
		"archived before it": func(w *world) { w.comesUp(open(w)); w.end(open(w).id()) },
		"it ended before it": func(w *world) { w.comesUp(open(w)); w.gone(open(w)) },
		"while no warden ran": func(w *world) {
			w.h.Clock.Advance(time.Minute)
			w.restart()
			w.h.Advance(time.Minute) // what its hooks told meanwhile is read by then
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := lineWorld(t, intoNew)
			id := w.mustSend("w1", "notes", "x")
			w.wantAsked(1, name)
			fails(w)
			open(w).over = true
			w.tells(open(w))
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
		})
	}
}

// A new session that began its first turn, whose hook got no text, and that has ended
// since is over for its message: the user can have it wait anew, and once a session has it
// it is deleted when its time comes.
func TestWhatANewSessionNeverGotIsNotBoundToItOnceItHasEnded(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, intoNew)
	again, taken := w.mustSend("w1", "notes", "the first"), w.mustSend("w1", "notes", "the second")
	for _, s := range w.asks {
		w.comesUp(s)
		w.arms(s)
		w.h.Signal(s.folder, s.id(), "UserPromptSubmit", map[string]string{"prompt": s.line}) // the warden gives no text
	}
	if w.why(again) != "" {
		t.Errorf("while its session is open: %s", w.why(again))
	}
	for _, s := range w.asks {
		w.gone(s)
	}
	w.want("ended", again, "session_gone")
	w.restart()
	w.h.Advance(24 * time.Hour)
	w.want("a day later", again, "session_gone")
	w.wantAsked(2, "for messages whose session has ended")

	w.mark(again, "unread")
	w.wantAsked(3, "marked unread")
	contains(t, w.begins(w.asks[2]), "the first")

	if _, e := w.tool("web", "w1", inbox.OpClaim, inbox.IDArgs{ID: taken}); e != nil {
		t.Fatal(e)
	}
	w.turnEnds("web", "w1")
	w.want("claimed", taken, "read")
	w.c.Notify(core.NotifySweep, sweepAt(w, 40*24*time.Hour))
	w.h.Settle()
	for _, r := range w.list(inbox.ListArgs{All: true}).Messages {
		if r.ID == taken {
			t.Errorf("still there after 40 days: %+v", r)
		}
	}
}

// One that comes up only after it was given up is not woken, and its message is in no
// session twice.
func TestASessionThatComesTooLateIsGivenNothing(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, intoNew)
	id := w.mustSend("w1", "notes", "x")
	w.notOpen(w.asks[0])
	if text := w.begins(w.asks[0]); text != "" || len(w.seen) != 0 {
		t.Errorf("the text: %s; seen of Claude Code: %q", text, w.seen)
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
		if w.arms(s) {
			t.Errorf("%s: woken right after a start, when what the user said meanwhile is not read yet", name)
		}
		w.h.Advance(61 * time.Second)
		if len(w.wakes) != 1 {
			t.Fatalf("%s: woken %q", name, w.wakes)
		}
		_, line, _ := strings.Cut(w.wakes[0], " ")
		contains(t, w.prompt("notes", s.id(), coretest.Woken(line)), "x")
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

func TestTheTitleSaysNothingOfAMessageThatIsToldOfInOneLine(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ folder, item, set, words string }{
		{"entry", "", "", "the plan"},
		{"entry", "", "entry.sender_only = true\n", ""},
		{"notes", "", "entry.sender_only = true\n", "the plan"},
		{"notes", ", content = \"one_line\"", "", ""},
	} {
		name := c.folder + c.item + c.set
		w := lineWorld(t, "defaults.deliver = [{way = \"automatic\", session = \""+c.folder+"/new\""+c.item+"}]\n"+c.set)
		id := w.mustSend("w1", c.folder, "the plan")
		w.wantAsked(1, name)
		if w.asks[0].words != c.words {
			t.Errorf("%q: the title has %q", name, w.asks[0].words)
		}
		text := w.begins(w.asks[0])
		if strings.Contains(text, "the plan") != (c.words != "") {
			t.Errorf("%q: the text: %s", name, text)
		}
		w.ack(c.folder, w.asks[0].id())
		w.turnEnds(c.folder, w.asks[0].id())
		w.h.Advance(time.Hour)
		w.wantAsked(1, name+" later")
		if c.words == "" {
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
	w.h.Advance(31 * time.Second) // no other hook waits there
	w.wantLines(1, "at work")
	w.h.Advance(time.Second)
	w.h.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("notes"), State: ipc.StateRunning, PID: 900, Start: w.h.Clock.Now()})
	w.h.Advance(10 * time.Minute)
	w.wantLines(1, "after the service's start")
	contains(t, w.lineTaken("notes", s.id()), "the red one")
}

// A session holds its place until the turn is over in which it was given its messages,
// whatever becomes of these meanwhile.
func TestANewSessionHoldsItsPlaceUntilItsTurnIsOver(t *testing.T) {
	t.Parallel()
	const oneLine = "defaults.deliver = [{way = \"automatic\", session = \"notes/new\", content = \"one_line\"}]\n"
	for name, c := range map[string]struct {
		list string
		does func(w *world, id string)
	}{
		"answered": {intoNew, func(w *world, id string) {
			if _, err := w.m.WriteReply(inbox.Draft{Source: w.source(w.asks[0].id()), To: "w1", Body: "it will be", ReplyTo: id}); err != nil {
				t.Fatal(err)
			}
		}},
		"marked read":       {intoNew, func(w *world, id string) { w.mark(id, "read") }},
		"told in one line":  {oneLine, func(*world, string) {}},
		"the warden anew":   {oneLine, func(w *world, _ string) { w.restart() }},
		"waits for an okay": {intoNew, func(w *world, _ string) { w.status[w.asks[0].id()] = "waiting" }},
	} {
		w := lineWorld(t, "inbox.new_sessions = 1\n"+c.list)
		id := w.mustSend("w1", "notes", "x")
		w.mustSend("w1", "notes", "y")
		s := w.asks[0]
		w.begins(s)
		w.ack("notes", s.id())
		c.does(w, id)
		w.h.Advance(10 * time.Minute)
		w.wantAsked(1, name+", in the turn")
		w.turnEnds("notes", s.id())
		w.h.Advance(time.Minute)
		w.wantAsked(2, name+", after it")
	}

	// A turn that the user begins there is none of its messages'.
	w := lineWorld(t, "inbox.new_sessions = 1\n"+intoNew)
	w.mustSend("w1", "notes", "x")
	s := w.asks[0]
	w.begins(s)
	w.ack("notes", s.id())
	w.turnEnds("notes", s.id())
	w.h.Advance(time.Second)
	w.prompt("notes", s.id(), "and now something else")
	w.mustSend("w1", "notes", "y")
	w.wantAsked(2, "in a turn of the user's")
}

// While its session is being opened a message is in no other's way: marked read or unread
// it brings no second session.
func TestAMessageThatIsMarkedWhileItsSessionOpensBringsNoSecond(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, "inbox.new_sessions = 1\n"+intoNew)
	w.mark(w.mustSend("w1", "notes", "x"), "read")
	w.mustSend("w1", "notes", "y")
	w.h.Advance(time.Second)
	w.wantAsked(1, "marked read")

	w = lineWorld(t, intoNew)
	id := w.mustSend("w1", "notes", "x")
	if _, err := w.tool("notes", "n1", inbox.OpClaim, inbox.IDArgs{ID: id}); err != nil {
		t.Fatal(err)
	}
	if text := w.begins(w.asks[0]); text != "" {
		t.Errorf("claimed, and its session was woken: %s", text)
	}
	if got := w.read(id); got.Session != "n1" || got.State != "read" {
		t.Errorf("claimed: %s of %s", got.State, got.Session)
	}

	w = lineWorld(t, intoNew)
	id = w.mustSend("w1", "notes", "x")
	w.mark(id, "unread")
	w.h.Advance(time.Second)
	w.wantAsked(1, "marked unread")
	contains(t, w.begins(w.asks[0]), "x")
	w.ack("notes", w.asks[0].id())
	w.want("given", id, "read")
}

// Its first prompt came in time, and was heard of only by the next warden.
func TestAFirstPromptThatCameWithoutAWardenCounts(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, intoNew)
	id := w.mustSend("w1", "notes", "the build is red")
	s := w.asks[0]
	w.comesUp(s)
	at := w.h.Clock.Now().Add(2 * time.Second)
	w.h.Clock.Advance(time.Minute)
	w.restart()
	w.h.Signal("notes", s.id(), "SessionStart", nil)
	w.signalAt("notes", s.id(), "UserPromptSubmit", at)
	w.signalAt("notes", s.id(), "Stop", at.Add(time.Second))
	w.status[s.id()] = "idle"
	w.h.Advance(61 * time.Second)
	w.wantAsked(1, "after the start")
	w.wantLines(1, "after the start")
	contains(t, w.lineTaken("notes", s.id()), "the build is red")
	w.ack("notes", s.id())
	w.want("given", id, "read")
}

func TestAnItemOfNewSessionsAloneHasNoTurnBegunInAnother(t *testing.T) {
	t.Parallel()
	for set, newOnly := range map[string]bool{
		intoNew: true,
		intoNew + "inbox.notice.way = \"automatic\"\ninbox.notice.show_in = \"notes/1\"\n": false,
	} {
		w := lineWorld(t, set)
		if d := records.DeliveryOf(w.c, "notes"); !d.Turns || d.NewOnly != newOnly {
			t.Errorf("%s: %+v", set, d)
		}
	}
}

func TestAFolderWhereNoneOpensHoldsUpNoOther(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, "inbox.new_sessions = 1\ndefaults.deliver = [{way = \"automatic\", session = \"new\"}]\n")
	w.cannot, w.never = logx.Code(errors.New("no"), "folder_not_listed"), "notes"
	first := w.mustSend("n1", "notes", "x")
	w.mustSend("n1", "web", "y")
	w.h.Advance(time.Second)
	w.wantAsked(1, "for web")
	if w.asks[0].folder != "web" || w.why(first) != "" {
		t.Errorf("opened in %s; the other is %s", w.asks[0].folder, w.why(first))
	}
}

// It runs the version that opened it, whatever the service of its folder runs since.
func TestANewSessionTakesItsLinesByItsOwnVersion(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, intoNew)
	w.mustSend("w1", "notes", "x")
	s := w.asks[0]
	w.begins(s)
	w.ack("notes", s.id())
	w.turnEnds("notes", s.id())
	asked := w.mustSend(s.id(), "w1", "which?")
	w.c.Publish(facts.SetClaudeVersion(ipc.Folder("notes"), "2.1.400"))
	w.spent = "2.1.400"
	w.closed["notes"] = true // nor do its settings count
	w.answers(asked, s, "red")
	w.h.Advance(time.Minute)
	w.wantLines(1, "its own version takes one")
}

// A Claude Code that opens no session in the background is offered none.
func TestNewIsRefusedWhereClaudeCodeOpensNone(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, "")
	w.lacks["background_session"] = time.Time{}
	err := core.SettingRefused(w.c, "folder.deliver", "notes", "[]", `[{way = "automatic", session = "notes/new"}]`)
	if err == nil || err.Error() != "item 1: the Claude Code in use opens no new session for messages" {
		t.Errorf("%v", err)
	}
	w.lacks = map[string]time.Time{}
	if err := core.SettingRefused(w.c, "inbox.notice.show_in", "", `""`, `"notes/99"`); err == nil || strings.Contains(err.Error(), "notes/new") {
		t.Errorf("a notice in a new session: %v", err)
	}
}

// A session that was given nothing is ended once its one turn is over, and no other: none
// that has a message, or had one, or for which one waits, none in which the user wrote, and
// none that somebody else opened.
func TestANewSessionThatWasGivenNothingIsEnded(t *testing.T) {
	t.Parallel()
	taken := func(w *world, id string) {
		if _, err := w.tool("notes", "n1", inbox.OpClaim, inbox.IDArgs{ID: id}); err != nil {
			t.Fatal(err)
		}
	}
	over := func(w *world) { w.turnEnds("notes", w.asks[0].id()) }
	for name, c := range map[string]struct {
		does func(w *world, id string)
		ends bool
	}{
		"its message was taken": {func(w *world, id string) { taken(w, id); w.begins(w.asks[0]); over(w) }, true},
		"it came too late":      {func(w *world, _ string) { w.notOpen(w.asks[0]); w.begins(w.asks[0]); over(w) }, true},
		"its turn failed": {func(w *world, id string) {
			taken(w, id)
			w.begins(w.asks[0])
			w.fails("notes", w.asks[0].id(), "server_error")
		}, true},
		"over a start of the warden": {func(w *world, id string) {
			taken(w, id)
			w.begins(w.asks[0])
			over(w)
			w.restart()
			w.h.Advance(time.Minute)
		}, true},
		"its turn runs": {func(w *world, id string) {
			w.comesUp(w.asks[0])
			w.arms(w.asks[0])
			taken(w, id)
			w.status[w.asks[0].id()] = "busy"
			if text := w.prompt("notes", w.asks[0].id(), coretest.Woken(w.asks[0].line)); text != claudeways.NoDelivery {
				t.Errorf("taken as it was woken: %s", text)
			}
		}, false},
		"it waits for the user": {func(w *world, id string) {
			taken(w, id)
			w.begins(w.asks[0])
			over(w)
			w.status[w.asks[0].id()] = "waiting"
		}, false},
		"it has its message": {func(w *world, _ string) { w.begins(w.asks[0]); w.ack("notes", w.asks[0].id()); over(w) }, false},
		"its message was deleted since": {func(w *world, id string) {
			w.begins(w.asks[0])
			w.ack("notes", w.asks[0].id())
			over(w)
			w.h.Confirm("", w.deletes(id))
		}, false},
		"its text was never reported": {func(w *world, _ string) { w.begins(w.asks[0]); over(w) }, false},
		"it took another message": {func(w *world, id string) {
			taken(w, id)
			other := w.mustSend("w1", "n1", "y")
			w.begins(w.asks[0])
			if _, err := w.tool("notes", w.asks[0].id(), inbox.OpClaim, inbox.IDArgs{ID: other}); err != nil {
				t.Fatal(err)
			}
			w.h.Advance(time.Second)
			over(w)
		}, false},
		"the user wrote there": {func(w *world, id string) {
			taken(w, id)
			w.begins(w.asks[0])
			over(w)
			w.prompt("notes", w.asks[0].id(), "since you are here")
			over(w)
		}, false},
		"the user wrote in its turn": {func(w *world, id string) {
			taken(w, id)
			w.begins(w.asks[0])
			w.said(w.asks[0].id(), 0)
			over(w)
		}, false},
		"it was at work since": {func(w *world, id string) {
			taken(w, id)
			w.begins(w.asks[0])
			over(w)
			w.h.Advance(time.Second)
			w.prompt("notes", w.asks[0].id(), "<task-notification>done</task-notification>")
			over(w)
		}, false},
		"nobody asked for it": {func(w *world, id string) {
			taken(w, id)
			w.begins(w.asks[0])
			w.ack("notes", w.asks[0].id())
			w.gone(w.asks[0])
			s := &newSession{folder: "notes", line: "hello", name: opened.Name{Seq: 40, Address: "box/notes/40"}, done: func(opened.Session, error) {}}
			w.begins(s)
			w.turnEnds("notes", s.id())
		}, false},
	} {
		w := lineWorld(t, intoNew)
		id := w.mustSend("w1", "notes", "x")
		c.does(w, id)
		w.h.Advance(20 * time.Second)
		if len(w.stopped) != 0 && !strings.Contains(name, "warden") {
			t.Errorf("%s: ended at once: %q", name, w.stopped)
		}
		w.h.Advance(time.Minute)
		w.mustSend("n1", "w1", "something else") // which has the plan made anew
		w.h.Advance(time.Hour)
		if want := map[bool][]string{true: {"o11"}}[c.ends]; !slices.Equal(w.stopped, want) {
			t.Errorf("%s: ended %q, want %q", name, w.stopped, want)
		}
	}
}

// deletes asks for a message's deletion and gives the change's id.
func (w *world) deletes(id string) string {
	w.t.Helper()
	p, err := w.c.Changes().Propose(change.Proposal{Kind: inbox.KindDelete, Content: []byte(`{"id":"` + id + `"}`), Caller: coretest.Terminal()})
	if err != nil {
		w.t.Fatal(err)
	}
	return p.ID
}

// A new session whose hook does not come gets its line on its socket after a while; one whose
// version of Claude Code takes no wake at once.
func TestANewSessionWithoutAHookIsBegunByTheLine(t *testing.T) {
	t.Parallel()
	for name, lacks := range map[string]bool{"no hook": false, "no wake": true} {
		w := lineWorld(t, intoNew)
		if lacks {
			w.lacks["session_wake"] = w.h.Clock.Now()
		}
		id := w.mustSend("w1", "notes", "the build is red")
		s := w.asks[0]
		w.comesUp(s)
		if !lacks {
			w.h.Advance(29 * time.Second)
			w.wantWakes(0, 0, name+", while it can come")
			w.h.Advance(2 * time.Second)
		}
		w.h.Advance(time.Second)
		w.wantWakes(0, 1, name)
		contains(t, w.lineTaken("notes", s.id()), "the build is red")
		w.ack("notes", s.id())
		w.turnEnds("notes", s.id())
		w.want(name, id, "read")
		w.h.Advance(time.Hour)
		w.wantWakes(0, 1, name+", in the end")
	}
}

// The first wake of a new session that is lost is followed by the line on its socket, once.
func TestANewSessionWhoseWakeIsLostIsBegunByTheLine(t *testing.T) {
	t.Parallel()
	for name, comes := range map[string]bool{"the line is taken": true, "nor is the line": false} {
		w := lineWorld(t, intoNew)
		id := w.mustSend("w1", "notes", "the build is red")
		s := w.asks[0]
		w.comesUp(s)
		if !w.arms(s) {
			t.Fatalf("%s: not woken", name)
		}
		for range 120 {
			if len(w.lines) == 0 {
				w.h.Advance(time.Second)
			}
		}
		w.wantWakes(1, 1, name)
		if got := w.toldOf("session_wake"); len(got) != 1 || got[0] != "notes false" {
			t.Errorf("%s: told of the version: %q", name, w.seen)
		}
		state := "open_failed"
		if comes {
			state = "read"
			contains(t, w.lineTaken("notes", s.id()), "the build is red")
			w.ack("notes", s.id())
			w.turnEnds("notes", s.id())
		}
		w.h.Advance(time.Hour)
		w.want(name, id, state)
		w.wantWakes(1, 1, name+", in the end")
		w.wantAsked(1, name)
	}
}

// Where Claude Code's settings keep out what comes from outside no session is opened for a
// message, since nothing would begin its turn; it waits, and says why.
func TestNoSessionIsOpenedWhereNothingMayBeginItsTurn(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, intoNew)
	w.shut["notes"] = true
	id := w.mustSend("w1", "notes", "x")
	w.h.Advance(time.Hour)
	w.wantAsked(0, "kept out")
	w.want("kept out", id, "unread")
	contains(t, w.read(id).Why, "crossSessionInbound")
	delete(w.shut, "notes")
	w.h.Advance(time.Minute)
	w.mustSend("w1", "notes", "y")
	w.wantAsked(2, "let in again")
}

package inbox_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/installed"
	"nestbox/internal/coretest"
	"nestbox/internal/events"
	"nestbox/internal/extform"
	"nestbox/internal/inbox"
	"nestbox/internal/inbox/handover"
	"nestbox/internal/inbox/outgoing"
	"nestbox/internal/manifest/envelope"
	"nestbox/internal/store"
	"nestbox/internal/textfmt"
)

// Codes of other modules, which have the names that a manifest can ask for.
var (
	codeDown = events.Define("folder_down", events.Action, events.PerFolder(), events.Brief("down: {how}"),
		events.Says("", "Not online ({how}).", "Look at its log."), events.Doc("A test's event of a folder."))
	codeDisk = events.Define("disk_low", events.Action, events.Brief("{free}% free"),
		events.Says("", "Free disk {free}%.", "Free some space."), events.Doc("A test's event of the host."))
)

func (w *world) down(folder string) {
	w.t.Helper()
	w.c.Emit(codeDown, events.Occurrence{Folder: folder, Fields: map[string]string{"how": "exit 1"}})
	w.h.Settle()
}

func (w *world) up(folder string) {
	w.t.Helper()
	w.c.Resolve(codeDown, folder, "")
	w.h.Settle()
}

// ackAll marks every open event handled, as the user does.
func (w *world) ackAll() {
	w.t.Helper()
	for _, e := range w.h.Events(false) {
		if err := w.c.Events().Ack(w.t.Context(), e.ID, "terminal"); err != nil {
			w.t.Fatal(err)
		}
	}
	w.h.Settle()
}

// wantGiven holds the items of events that were handed over since it was asked last, each as
// extension, code, folder and state.
func (w *world) wantGiven(when string, want ...string) {
	w.t.Helper()
	var got []string
	for _, h := range w.handed {
		if e := h.Item.Event; e != nil {
			got = append(got, strings.Join(strings.Fields(h.Extension+" "+e.Code+" "+e.Folder+" "+e.State), " "))
		}
	}
	if !slices.Equal(got, want) {
		w.t.Errorf("%s: given %q, want %q", when, got, want)
	}
	w.handed = nil
}

const (
	bothEnds = `event,"code": ["folder_down", "disk_low"], "state": ["open", "closed"]`
	opening  = `event,"code": "folder_down"`
	ending   = `event,"code": "folder_down", "state": "closed"`
)

// away has every try end with the outside being away until back is called, which then has what
// waits tried at once.
func (w *world) away(names ...string) (back func()) {
	w.ends = func(handover.Task) extform.Outcome { return extform.Outcome{Reason: "offline"} }
	return func() {
		w.ends, w.handed = nil, nil
		for _, n := range names {
			w.changed(n)
		}
	}
}

func TestAnExtensionIsGivenTheOpeningAndTheEndOfAnEvent(t *testing.T) {
	t.Parallel()
	w := started(t, opt{})
	w.programs()
	x := w.contract("alarm", "", bothEnds)
	x.program(`cat >> "$NESTBOX_EXT_DATA/items"; echo "$NESTBOX_EXT_ITEM_KIND $NESTBOX_EXT_ITEM_CODE $NESTBOX_EXT_ITEM_STATE $NESTBOX_EXT_ITEM_FOLDER" >> "$NESTBOX_EXT_DATA/env"`)
	opened := w.c.Now()
	w.down("notes")
	w.down("notes") // an occurrence more is no other event
	w.h.Advance(10 * time.Minute)
	w.ackAll() // which is not its end
	w.wantGiven("open, and acknowledged", "alarm folder_down notes open")
	w.h.Advance(10 * time.Minute)
	w.down("notes")
	closed := w.c.Now()
	w.up("notes")
	w.wantGiven("ended", "alarm folder_down notes closed")
	w.c.Emit(codeDisk, events.Occurrence{Fields: map[string]string{"free": "4"}})
	w.h.Settle()

	b, err := os.ReadFile(filepath.Join(w.c.Layout().ExtensionData("alarm"), "items"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) != 3 {
		t.Fatalf("%d items:\n%s", len(lines), b)
	}
	since := textfmt.Time(opened, time.Local)
	for i, want := range []string{
		`"kind":"event","created_at":` + asJSON(opened) + `,"text":"box, folder notes: Not online (exit 1): look at its log.","event":{"id":"evt-2","code":"folder_down","folder":"notes","state":"open","created_at":` + asJSON(opened) + `}}`,
		`"kind":"event","created_at":` + asJSON(closed) + `,"text":"box, folder notes: ended (down: exit 1). It had been open since ` + since + `.","event":{"id":"evt-2","code":"folder_down","folder":"notes","state":"closed","created_at":` + asJSON(opened) + `,"closed_at":` + asJSON(closed) + `}}`,
		`"text":"box: Free disk 4%: free some space.","event":{"id":"evt-3","code":"disk_low","state":"open","created_at":` + asJSON(closed) + `}}`,
	} {
		if !strings.HasSuffix(lines[i], want) {
			t.Errorf("item %d:\n%s\nwant at its end:\n%s", i+1, lines[i], want)
		}
		e, err := envelope.DecodeOwn([]byte(lines[i]))
		if err != nil {
			t.Errorf("item %d does not read by the contract: %v %+v", i+1, err, e)
		}
	}
	env, _ := os.ReadFile(filepath.Join(w.c.Layout().ExtensionData("alarm"), "env"))
	if want := "event folder_down open notes\nevent folder_down closed notes\nevent disk_low open \n"; string(env) != want {
		t.Errorf("the variables:\n%s", env)
	}
}

// Only what an entry asks for is given, and what an acknowledgement alone would close has no end.
func TestAnEntryIsGivenTheStatesOfTheCodesThatItNames(t *testing.T) {
	t.Parallel()
	w := started(t, opt{})
	w.contract("opens", "", opening)
	w.contract("ends", "", ending)
	w.contract("mail", "", "message")
	w.down("notes")
	w.wantGiven("open", "opens folder_down notes open")
	w.ackAll()
	w.wantGiven("acknowledged")
	w.up("notes")
	w.wantGiven("ended", "ends folder_down notes closed")
	w.c.Emit(codeDisk, events.Occurrence{Fields: map[string]string{"free": "4"}})
	w.c.Emit(codeAction, events.Occurrence{What: "of no contract"})
	w.h.Settle()
	w.wantGiven("codes that nobody asks for")
}

// An event that ended while its opening waits: nothing is told of it, but to whom asks for the
// end alone.
func TestAnEventThatEndedWhileItsOpeningWaitsIsNotToldOf(t *testing.T) {
	t.Parallel()
	for entry, again := range map[string][]string{
		bothEnds: {"alarm folder_down notes open", "alarm folder_down notes closed"},
		opening:  {"alarm folder_down notes open"},
	} {
		w := started(t, opt{})
		w.contract("alarm", "", entry)
		back := w.away("alarm")
		w.down("notes")
		w.down("web")
		w.up("notes")
		if n := len(w.items("unread")); n != 1 {
			t.Errorf("%d items wait", n)
		}
		back()
		w.wantGiven("back", "alarm folder_down web open")
		// Opened again, it is another event.
		w.down("notes")
		w.up("notes")
		w.wantGiven("again", again...)
	}
	w := started(t, opt{})
	w.contract("ends", "", ending)
	back := w.away("ends")
	w.down("notes")
	w.up("notes")
	back()
	w.wantGiven("the end alone", "ends folder_down notes closed")
}

// The opening is with the program when the event ends: the end follows it where the program
// takes it, and both go where it does not.
func TestAnEventThatEndsWhileItsOpeningIsBeingHandedOver(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		end  extform.Outcome
		want []string
	}{
		"taken":     {extform.Outcome{End: extform.Done}, []string{"alarm folder_down notes open", "alarm folder_down notes closed"}},
		"not taken": {extform.Outcome{Reason: "offline"}, []string{"alarm folder_down notes open"}},
	} {
		w := started(t, opt{takes: 10 * time.Second})
		w.contract("alarm", "", bothEnds)
		w.ends = func(handover.Task) extform.Outcome { return c.end }
		w.down("notes")
		w.h.Advance(time.Second)
		w.up("notes")
		if n := len(w.items("unread")); n != 2 {
			t.Errorf("%s: %d items while its program runs", name, n)
		}
		w.h.Advance(10 * time.Second)
		w.ends = nil
		w.h.Advance(time.Hour)
		w.wantGiven(name, c.want...)
		if n := len(w.items("unread")); n != 0 {
			t.Errorf("%s: %d items still wait", name, n)
		}
	}
}

// Of two extensions one waits with the opening and the other is being given it when the event
// ends: only what waits goes.
func TestTheEndOfAnEventLeavesWhatAnotherExtensionIsBeingGiven(t *testing.T) {
	t.Parallel()
	w := started(t, opt{takes: 10 * time.Second})
	w.contract("alarm", "", bothEnds)
	w.contract("bell", "", bothEnds)
	w.ends = func(tk handover.Task) extform.Outcome {
		if tk.Extension == "bell" {
			return extform.Outcome{Reason: "offline"}
		}
		return extform.Outcome{End: extform.Done}
	}
	w.down("web")
	w.h.Advance(time.Second)
	w.down("notes")
	w.h.Advance(11 * time.Second) // the first of alarm's is taken, that of bell's holds up the second
	w.up("notes")
	if n := len(w.items("unread")); n != 3 { // web for bell, and both of notes for alarm
		t.Errorf("%d items wait", n)
	}
	w.handed = nil
	w.h.Advance(30 * time.Second)
	w.wantGiven("after the end", "alarm folder_down notes open", "alarm folder_down notes closed")
}

// What opens or ends while no inbox runs is there after the start, once.
func TestWhatHappensBeforeTheInboxBeginsIsHandedOutAtItsStart(t *testing.T) {
	t.Parallel()
	w := started(t, opt{})
	w.contract("alarm", "", bothEnds)
	w.before = func(c core.Core) {
		c.Emit(codeDown, events.Occurrence{Folder: "web", Fields: map[string]string{"how": "exit 1"}})
	}
	w.h.Restart()
	w.before = nil
	w.h.Advance(time.Minute)
	w.wantGiven("opened before the start", "alarm folder_down web open")
	w.h.Restart()
	w.h.Advance(time.Minute)
	w.wantGiven("another start")
	w.before = func(c core.Core) { c.Resolve(codeDown, "web", "") }
	w.h.Restart()
	w.before = nil
	w.h.Advance(time.Minute)
	w.wantGiven("ended before the start", "alarm folder_down web closed")
	// Opened and ended before anybody could be told.
	w.before = func(c core.Core) {
		c.Emit(codeDown, events.Occurrence{Folder: "notes", Fields: map[string]string{"how": "exit 1"}})
		c.Resolve(codeDown, "notes", "")
	}
	w.h.Restart()
	w.before = nil
	w.h.Advance(time.Minute)
	w.wantGiven("over before the start")
}

// Many at once come in the order in which they opened, each once.
func TestManyEventsInAMomentAreEachGivenOnceAndInOrder(t *testing.T) {
	t.Parallel()
	w := started(t, opt{})
	w.contract("alarm", "", bothEnds)
	back := w.away("alarm")
	var want []string
	for i := range 10 {
		folder := fmt.Sprintf("f%d", 9-i)
		w.c.Emit(codeDown, events.Occurrence{Folder: folder, Fields: map[string]string{"how": "exit 1"}})
		want = append(want, "alarm folder_down "+folder+" open")
	}
	w.h.Settle()
	w.h.Restart()
	back()
	w.h.Advance(time.Minute)
	w.wantGiven("ten", want...)
}

// An extension is told of nothing from before it was added, or before the event was turned on,
// but for the end of what is open.
func TestAnExtensionIsGivenWhatHappensFromThenOn(t *testing.T) {
	t.Parallel()
	w := started(t, opt{})
	w.down("notes")
	w.down("web")
	w.up("web")
	x := w.contract("alarm", "", bothEnds)
	w.wantGiven("added")
	w.up("notes")
	w.wantGiven("the end of one that was open", "alarm folder_down notes closed")
	// Turned off, nothing comes; what waited goes.
	back := w.away("alarm")
	w.down("notes")
	x.events(map[string]bool{"folder_down": false})
	if n := len(w.items("unread")); n != 0 {
		t.Errorf("%d items wait of an event that is off", n)
	}
	w.down("web")
	back()
	w.wantGiven("turned off")
	w.c.Emit(codeDisk, events.Occurrence{Fields: map[string]string{"free": "4"}})
	w.h.Settle()
	w.wantGiven("the other is on", "alarm disk_low open")
	x.events(map[string]bool{"folder_down": true})
	w.wantGiven("turned on")
	w.up("notes")
	w.wantGiven("the end of one that was open, once more", "alarm folder_down notes closed")
	// An entry that is agreed to no more.
	back = w.away("alarm")
	w.down("notes")
	x.kinds = []string{`event,"code": "disk_low"`}
	x.taken()
	if n := len(w.items("unread")) + len(w.items("failed")); n != 0 {
		t.Errorf("%d items are left of an entry that is gone", n)
	}
	back()
	w.wantGiven("without the entry")
}

// events writes what the user chose of the events that the extension takes.
func (x *contract) events(on map[string]bool) {
	x.w.t.Helper()
	if err := coretest.ChangeExtension(x.w.c.Layout(), x.name, func(r *extform.Row) {
		m := *r.Messages
		m.Events = on
		r.Messages = &m
	}); err != nil {
		x.w.t.Fatal(err)
	}
	x.w.changed(x.name)
}

// items are the messages for extensions in a state, those that no list has among them.
func (w *world) items(state string) []string {
	w.t.Helper()
	var ids string
	if err := w.c.Tx(func(tx *store.Tx) error {
		return tx.QueryRow(`SELECT coalesce(group_concat(m.id, ' '), '') FROM inbox_messages m JOIN inbox_history h ON h.msg_id = m.id
			WHERE m.target_type = 'extension' AND h.state = ?`, state).Scan(&ids)
	}); err != nil {
		w.t.Fatal(err)
	}
	return strings.Fields(ids)
}

// ofKind are the messages for extensions of a kind, whatever became of them.
func (w *world) ofKind(kind string) (out []inbox.Row) {
	w.t.Helper()
	for _, state := range []string{"unread", "read", "expired", "failed"} {
		for _, id := range w.items(state) {
			if r := w.read(id); r.Kind == kind {
				out = append(out, r)
			}
		}
	}
	return out
}

// Nestbox's own word to an extension is in no list of the inbox until it failed, and counts
// nowhere as a message that waits; its failure opens no event, and so no item of its own.
func TestAnEventsItemIsListedOnlyOnceItFailed(t *testing.T) {
	t.Parallel()
	w := started(t, opt{})
	w.contract("alarm", "", bothEnds)
	w.ends = func(handover.Task) extform.Outcome {
		return extform.Outcome{End: extform.Fault, Reason: "no such number"}
	}
	w.down("notes")
	if got := w.list(inbox.ListArgs{All: true}); len(got.Messages) != 0 || got.Total != 0 {
		t.Errorf("listed while it waits: %+v", got)
	}
	host := func() string { b, _ := json.Marshal(w.host("inbox")); return string(b) }
	if h := host(); !strings.Contains(h, `"failed":0`) || !strings.Contains(h, `"unread":0`) {
		t.Errorf("the status counts it: %s", h)
	}
	w.h.Advance(time.Minute)
	l := w.list(inbox.ListArgs{})
	if len(l.Messages) != 1 || l.Messages[0].State != "failed" || l.Messages[0].Kind != "event" || !strings.Contains(host(), `"failed":1`) {
		t.Fatalf("failed: %+v, %s", l, host())
	}
	id := l.Messages[0].ID
	if n := len(w.h.EventsOf("folder_down")); n != 1 || len(w.items("unread")) != 0 {
		t.Errorf("%d events, %v wait", n, w.items("unread"))
	}
	if _, err := w.m.Reassign(id, "extension:alarm", inbox.Source{}, true); err == nil || !strings.Contains(err.Error(), "tells an extension of an event; it is handed to no other") {
		t.Errorf("handed to another: %v", err)
	}
	// The user can hand it to a folder, where it is a message as any other.
	other := started(t, opt{})
	other.contract("alarm", "", bothEnds)
	other.ends = w.ends
	other.down("notes")
	other.h.Advance(time.Minute)
	moved := other.list(inbox.ListArgs{}).Messages[0].ID
	if _, err := other.m.Reassign(moved, "web", inbox.Source{}, true); err != nil {
		t.Fatal(err)
	}
	other.up("notes")
	other.h.Advance(time.Hour)
	if r := other.read(moved); r.State != "unclaimed" || r.To != "box/web" || len(other.list(inbox.ListArgs{}).Messages) != 2 {
		t.Errorf("handed to a folder: %+v", r)
	}
	w.up("notes")
	w.handed = nil
	if r := w.h.Call(coretest.Terminal(), false, inbox.OpMark, inbox.MarkArgs{ID: id, State: "unread"}); r.OK || !strings.Contains(r.Error.Message, "of an event that has ended since") {
		t.Errorf("the opening of one that ended is handed over again: %+v", r)
	}
	w.down("notes")
	w.h.Advance(3 * time.Minute)                          // behind the end of the one before, which fails first
	for _, m := range w.list(inbox.ListArgs{}).Messages { // the newest, whose event is open
		id = m.ID
	}
	// Made unread by the user it is tried at once, and once it was taken no list has it.
	w.ends = nil
	w.mark(id, "unread")
	if w.state(id) != "read" || slices.Contains(ids(w.list(inbox.ListArgs{All: true})), id) {
		t.Errorf("%s, listed %+v", w.state(id), w.list(inbox.ListArgs{All: true}))
	}
}

// An extension that takes the event of a full inbox does not fill it with what it is told of it.
func TestTheEventOfAFullInboxIsGivenOnce(t *testing.T) {
	t.Parallel()
	w := started(t, opt{settings: "[inbox]\ncapacity = 2\n"})
	w.contract("alarm", "", `event,"code": "inbox_full", "state": ["open", "closed"]`)
	w.open("a", "notes", "1")
	w.open("b", "web", "1")
	var last string
	for i := range 4 {
		if r, err := w.send("a", "web", fmt.Sprintf("message %d", i)); err == nil {
			last = r.ID
		}
	}
	w.wantGiven("full", "alarm inbox_full open")
	w.h.Advance(time.Hour)
	w.wantGiven("an hour later")
	w.claim("web", "b", last)
	w.h.Advance(24 * time.Hour)
	if n := len(w.h.EventsOf("inbox_full")); n != 1 {
		t.Errorf("%d events", n)
	}
}

func TestARemovedExtensionIsGivenNoEvent(t *testing.T) {
	t.Parallel()
	w := started(t, opt{})
	w.contract("alarm", "", bothEnds)
	back := w.away("alarm")
	w.down("notes")
	if err := coretest.RemoveExtension(w.c.Layout(), "alarm"); err != nil {
		t.Fatal(err)
	}
	w.changed("alarm")
	if n := len(w.items("unread")) + len(w.items("failed")); n != 0 {
		t.Errorf("%d items are left", n)
	}
	w.contract("alarm", "", bothEnds)
	back()
	w.wantGiven("added again")
	w.up("notes")
	w.wantGiven("its end", "alarm folder_down notes closed")
}

// What was agreed to is of a number that this nestbox does not serve, as after going back from
// a later one: what it asks for is kept for it, and what waits stays.
func TestEventsWaitWhileTheAgreedManifestIsNotRunHere(t *testing.T) {
	t.Parallel()
	// Of one whose messages have a form that is not known here, what waits stays as well.
	unread := started(t, opt{})
	alarm := unread.contract("alarm", "", bothEnds)
	unread.away("alarm")
	unread.down("notes")
	if err := coretest.ChangeExtension(unread.c.Layout(), alarm.name, func(r *extform.Row) { r.Manifest = `{"interface": 9, "messages": {"events": "all"}}` }); err != nil {
		t.Fatal(err)
	}
	unread.changed("alarm")
	if n := len(unread.items("unread")); n != 1 {
		t.Errorf("a form that is not known: %d items wait", n)
	}
	w := started(t, opt{})
	w.programs()
	x := w.contract("alarm", "", bothEnds)
	x.program("exit 7")
	w.down("notes")
	file := filepath.Join(x.dir, "nestbox-extension.json")
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	agreed := func(text string) {
		t.Helper()
		write(t, file, text)
		if err := coretest.ChangeExtension(w.c.Layout(), "alarm", func(r *extform.Row) { r.Manifest = text }); err != nil {
			t.Fatal(err)
		}
		w.changed("alarm")
	}
	agreed(strings.Replace(string(b), `"interface": 2`, `"interface": 3`, 1))
	w.down("web")
	w.h.Restart()
	if n := len(w.items("unread")); n != 2 {
		t.Errorf("%d items wait", n)
	}
	x.program("exit 0")
	w.handed = nil
	agreed(string(b))
	w.h.Advance(time.Minute)
	w.wantGiven("once it runs", "alarm folder_down notes open", "alarm folder_down web open")
	if n := len(w.items("read")); n != 2 {
		t.Errorf("%d were taken", n)
	}
}

// Nothing is marked while it cannot be said which extensions there are, nor where an item
// could not be written, which is tried again.
func TestNothingIsMarkedWhereNoItemCouldBeWritten(t *testing.T) {
	t.Parallel()
	w := started(t, opt{})
	w.contract("alarm", "", bothEnds)
	exec := func(q string) {
		t.Helper()
		if err := w.c.Tx(func(tx *store.Tx) error { _, err := tx.Exec(q); return err }); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE TRIGGER no_room BEFORE INSERT ON inbox_messages BEGIN SELECT RAISE(ABORT, 'no room'); END`)
	w.down("notes")
	w.wantGiven("while nothing can be written")
	if err := w.c.Tx(func(tx *store.Tx) error {
		changed, known, err := outgoing.HandOut(t.Context(), tx, w.c.Now(), w.c.Events(), notRead{core.Extensions(w.c)}, nil)
		if due, _ := w.c.Events().Due(t.Context(), tx); changed || known || len(due) != 1 {
			t.Errorf("not read yet: %v %v, %d due", changed, known, len(due))
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	exec(`DROP TRIGGER no_room`)
	w.h.Advance(time.Minute)
	w.wantGiven("once it can be", "alarm folder_down notes open")
}

type notRead struct{ installed.Known }

func (notRead) Read() bool { return false }

// The opening was with the program, the event ended, and then the warden: it counts as never
// given, and both go.
func TestAnEventThatEndedBeforeAStopOfTheWardenIsNotToldOfAfterIt(t *testing.T) {
	t.Parallel()
	w := started(t, opt{takes: 10 * time.Second})
	w.contract("alarm", "", bothEnds)
	w.down("notes")
	w.h.Advance(time.Second)
	w.up("notes")
	w.h.Restart()
	w.h.Advance(time.Hour)
	w.wantGiven("after the start")
}

// What waits for an extension of events takes no room from the messages.
func TestEventsTakeNoRoomInTheInbox(t *testing.T) {
	t.Parallel()
	w := started(t, opt{settings: "[inbox]\ncapacity = 2\n"})
	w.contract("alarm", "", bothEnds)
	w.away("alarm")
	w.open("a", "notes", "1")
	w.down("notes")
	w.down("web")
	w.mustSend("a", "web", "one")
	last := w.mustSend("a", "web", "two")
	if _, err := w.send("a", "web", "three"); err == nil {
		t.Error("a third message is taken")
	}
	w.mark(last, "read")
	if e := w.h.EventsOf("inbox_full"); len(e) != 1 || e[0].State != events.Closed {
		t.Errorf("with room again: %+v", e)
	}
	w.mustSend("a", "web", "three")
}

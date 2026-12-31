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
	"nestbox/internal/coretest"
	"nestbox/internal/extform"
	"nestbox/internal/ipc"
)

// talker is an extension whose background service has a channel, and what its program was
// given there. Its entries have a run where runs says so.
type talker struct {
	*contract
	svc    ipc.Service
	window int
	runs   bool
	bare   bool // it has no service
	off    bool // the user keeps its service off
	read   int  // of the lines for all extensions, how many were looked at
}

func newTalker(w *world, name string, window int, runs bool) *talker {
	w.t.Helper()
	x := &talker{contract: &contract{w: w, name: name, dir: w.t.TempDir(), kinds: []string{"message"}, from: extform.Allowed{All: true}},
		svc: ipc.Extension(name), window: window, runs: runs}
	x.program("exit 0")
	x.agreed()
	return x
}

// file writes the manifest as it is now; a window of 0 is no channel.
func (x *talker) file() {
	x.w.t.Helper()
	var entries []string
	for _, k := range x.kinds {
		kind, more, _ := strings.Cut(k, ",")
		e := `{"kind": "` + kind + `"`
		if more != "" {
			e += ", " + more
		}
		if x.runs {
			e += `, "run": ["./take.sh"]`
		}
		entries = append(entries, e+"}")
	}
	service := `, "service": {"run": ["./take.sh"]}`
	if x.window > 0 {
		service = fmt.Sprintf(`, "service": {"run": ["./take.sh"], "channel": "stdio", "window": %d}`, x.window)
	}
	if x.bare {
		service = ""
	}
	write(x.w.t, filepath.Join(x.dir, "nestbox-extension.json"), `{"interface": 2, "name": "`+x.name+`", "version": "1.0.0", "brief": "b",
		"messages": {"subscribe": [`+strings.Join(entries, ", ")+`]}`+service+x.rest+`}`)
}

// agreed is that the user agreed to it as it is now.
func (x *talker) agreed() {
	x.w.t.Helper()
	x.file()
	lay := x.w.c.Layout()
	hash := ""
	if row, there := coretest.ExtensionRow(lay, x.name); there && row.Messages != nil {
		hash = row.Messages.Credential
	} else {
		var err error
		if hash, err = coretest.IssueCredential(lay, x.name); err != nil {
			x.w.t.Fatal(err)
		}
	}
	if err := coretest.SaveExtension(lay, x.name, extform.Record{Source: extform.Source{Kind: extform.FromFolder, Address: x.dir}, ServiceAsked: true, ServiceOff: x.off,
		Messages: &extform.Sending{Credential: hash, Folders: []string{"notes", "web"}, From: x.from}}); err != nil {
		x.w.t.Fatal(err)
	}
	x.w.changed(x.name)
}

// heard are the lines that its program was given since the last call: the types, an item by
// its text.
func (x *talker) heard() (out []string) {
	x.w.t.Helper()
	out = []string{}
	all := x.w.h.Keeper.Sent(ipc.TypeChannelIn)
	for _, m := range all[x.read:] {
		var line struct{ Type, Text, What string }
		if err := json.Unmarshal([]byte(m.Line), &line); err != nil {
			x.w.t.Fatal(err)
		}
		if m.Service == x.svc {
			out = append(out, strings.TrimSpace(line.Type+" "+line.Text+line.What))
		}
	}
	x.read = len(all)
	return out
}

func (x *talker) wants(when string, want ...string) {
	x.w.t.Helper()
	if got := x.heard(); !slices.Equal(got, want) {
		x.w.t.Errorf("%s: its program got %q, want %q", when, got, want)
	}
}

func (x *talker) writes(lines ...string) {
	x.w.h.Keeper.Wrote(x.svc, lines...)
	x.w.h.Settle()
}

func line(kind, id, more string) string {
	return fmt.Sprintf(`{"protocol":2,"type":%q,"id":%q%s}`, kind, id, more)
}

// opens answers the last hello.
func (x *talker) opens() {
	x.w.t.Helper()
	id := ""
	for _, m := range x.w.h.Keeper.Sent(ipc.TypeChannelIn) {
		var e struct{ Type, ID string }
		if _ = json.Unmarshal([]byte(m.Line), &e); m.Service == x.svc && e.Type == "hello" {
			id = e.ID
		}
	}
	if id == "" {
		x.w.t.Fatal("no hello came")
	}
	x.writes(line("hello", id, ""))
}

func (x *talker) acks(id, outcome string) {
	x.writes(line("ack", id, `,"outcome":"`+outcome+`","reason":"said so"`))
}

// sends has a session send the texts, each a second after the other, and gives the ids by
// the texts.
func (x *talker) sends(texts ...string) map[string]string {
	x.w.t.Helper()
	out := map[string]string{}
	for _, s := range texts {
		out[s] = x.w.mustSend("a", "extension:"+x.name, s)
		x.w.h.Advance(time.Second)
	}
	return out
}

func newChannelled(t *testing.T) *world {
	t.Helper()
	w := newWorld(t, opt{extensions: true})
	w.programs()
	w.h.Advance(time.Minute)
	w.open("a", "notes", "1")
	return w
}

func (w *world) stands(ids map[string]string, texts string) string {
	var out []string
	for _, s := range strings.Fields(texts) {
		out = append(out, s+":"+w.state(ids[s])+strings.TrimSuffix(" "+w.next(ids[s]), " "))
	}
	return strings.Join(out, ", ")
}

// As many as the window has go at once, in their order, and are acknowledged in any; after
// a later nothing new goes until that one was taken.
func TestItemsGoOverAChannelInOrderAsManyAsItsWindowHas(t *testing.T) {
	t.Parallel()
	w := newChannelled(t)
	x := newTalker(w, "mail", 3, false)
	id := x.sends("a1", "a2")
	x.wants("before it has answered", "hello")
	x.opens()
	x.wants("once it is open", "item a1", "item a2")
	for k, v := range x.sends("a3", "a4", "a5", "a6") {
		id[k] = v
	}
	x.wants("the window is full", "item a3")
	x.acks(id["a3"], "done")
	x.wants("one was taken, not the first", "item a4")
	x.acks(id["a2"], "later")
	x.acks(id["a1"], "done")
	x.wants("one is to come again later")
	if got := w.stands(id, "a1 a2 a3 a4 a5"); got != "a1:read, a2:unread retry 1m0s, a3:read, a4:unread queued, a5:unread queued" {
		t.Error(got)
	}
	x.acks(id["a4"], "done")
	x.wants("the others were taken")
	w.h.Advance(time.Minute)
	x.wants("its time has come, and nothing new goes with it", "item a2")
	x.acks(id["a2"], "done")
	x.wants("it was taken", "item a5", "item a6")
	x.acks(id["a6"], "failed")
	x.acks(id["a5"], "done")
	w.h.Advance(time.Minute)
	x.wants("once more after a failure", "item a6")
	x.acks(id["a6"], "failed")
	if r := w.read(id["a6"]); r.State != "failed" || r.Why != "said so" {
		t.Errorf("failed twice: %+v", r)
	}
	x.acks(id["a6"], "failed")
	x.acks("msg-none", "done")
	x.wants("words that change nothing are not answered")
}

// A program that never says what became of its items is given each twice, holds up itself
// alone, and its state says why.
func TestAProgramThatNeverAcknowledgesHoldsUpItselfAlone(t *testing.T) {
	t.Parallel()
	w := newChannelled(t)
	mute, well := newTalker(w, "mute", 2, false), newTalker(w, "well", 1, false)
	mute.opens()
	well.opens()
	mute.heard()
	well.heard()
	id := mute.sends("m1", "m2", "m3")
	mute.wants("at first", "item m1", "item m2")
	for i := range 5 { // more than run at a time of programs
		s := fmt.Sprint("w", i)
		of := well.sends(s)
		well.wants("beside it", "item "+s)
		well.acks(of[s], "done")
	}
	mute.heard()
	w.h.Advance(2 * time.Minute)
	if got := w.stands(id, "m1 m2 m3"); !strings.HasPrefix(got, "m1:unread retry ") || !strings.HasSuffix(got, "m2:unread queued, m3:unread queued") {
		t.Errorf("after their time: %s", got)
	}
	w.h.Advance(time.Minute)
	mute.acks(id["m1"], "done") // now it is with it again
	if got := w.state(id["m1"]); got != "read" {
		t.Errorf("a word at last: %s", got)
	}
	w.h.Advance(10 * time.Minute)
	if got := asJSON(w.read(id["m2"])); w.state(id["m2"]) != "failed" || !strings.Contains(got, "its background service did not say what became of it within 2m0s") {
		t.Errorf("the second: %s", got)
	}
	if got := core.Extensions(w.c).Failing(); !slices.Equal(got, []string{"mute"}) {
		t.Errorf("failing: %v", got)
	}
}

// After a restart of the warden what was not acknowledged comes again with the same id, in
// order and once; what the program had acknowledged meanwhile does not.
func TestWhatWasNotAcknowledgedComesAgainAfterARestartOfTheWarden(t *testing.T) {
	t.Parallel()
	w := newChannelled(t)
	x := newTalker(w, "mail", 3, false)
	x.opens()
	id := x.sends("a1", "a2", "a3", "a4")
	x.wants("at first", "hello", "item a1", "item a2", "item a3")
	w.h.Restart()
	x.wants("a new hello", "hello")
	x.acks(id["a2"], "done") // it wrote that while no warden was there
	if got := w.state(id["a2"]); got != "read" {
		t.Fatalf("a word for the warden before: %s", got)
	}
	x.opens()
	x.wants("in order, and once", "item a1", "item a3", "item a4")
	w.h.Advance(time.Minute)
	x.acks(id["a1"], "done")
	x.acks(id["a3"], "done")
	x.acks(id["a4"], "done")
	x.wants("no more")
	if got := w.stands(id, "a1 a2 a3 a4"); got != "a1:read, a2:read, a3:read, a4:read" {
		t.Error(got)
	}
	w.h.Restart()
	x.acks(id["a4"], "done") // said again, since it did not hear that it was taken
	x.opens()
	x.wants("nothing is left", "hello")
}

// A service that ends with items: the oldest failed once, the others count as never given.
func TestAServiceThatEndsWithItemsDoesNotHoldUpTheRest(t *testing.T) {
	t.Parallel()
	w := newChannelled(t)
	x := newTalker(w, "mail", 2, false)
	x.opens()
	id := x.sends("a1", "a2", "a3")
	x.wants("at first", "hello", "item a1", "item a2")
	w.h.Keeper.ExitOf(x.svc, 1)
	w.h.Settle()
	x.wants("it runs again", "hello")
	x.opens()
	x.wants("again at once", "item a1", "item a2")
	was := w.h.Keeper.PIDOf(x.svc)
	w.h.Keeper.ExitOf(x.svc, 1)
	w.h.Settle()
	if got := w.stands(id, "a1 a2 a3"); got != "a1:failed, a2:unread queued, a3:unread queued" {
		t.Errorf("after the second end: %s", got)
	}
	// What the run that has ended wrote counts where it took an item, and else says nothing.
	w.h.Keeper.Channel(x.svc, was, ipc.Message{Line: line("ack", id["a2"], `,"outcome":"done"`)}, ipc.Message{Line: line("ack", id["a3"], `,"outcome":"failed"`)})
	w.h.Settle()
	if got := w.stands(id, "a2 a3"); got != "a2:read, a3:unread queued" {
		t.Errorf("the words of the run that ended: %s", got)
	}
	x.opens()
	x.wants("the next ones", "hello", "item a3")
	x.acks(id["a3"], "done")
	if got := w.state(id["a2"]) + " " + w.state(id["a3"]); got != "read read" {
		t.Error(got)
	}
}

// The user turns the service off and on again, with items on their way: the program that run
// names serves while it is off, nothing is lost and nothing goes out of order.
func TestAProgramServesWhileTheUserKeepsTheServiceOff(t *testing.T) {
	t.Parallel()
	w := newChannelled(t)
	x := newTalker(w, "mail", 2, true)
	x.opens()
	id := x.sends("a1", "a2", "a3")
	x.wants("on", "hello", "item a1", "item a2")
	w.h.Restart()
	x.wants("after a restart", "hello")
	x.opens()
	x.wants("after a restart", "item a1", "item a2")
	if len(w.handed) > 0 {
		t.Fatalf("a program was run beside the channel: %v", w.handed)
	}
	x.off = true
	x.agreed()
	x.wants("turned off", "notice config_changed", "notice stopping")
	var texts []string
	for _, h := range w.handed {
		texts = append(texts, h.Item.Text)
	}
	if got := w.stands(id, "a1 a2 a3"); got != "a1:read, a2:read, a3:read" || !slices.Equal(texts, []string{"a1", "a2", "a3"}) {
		t.Errorf("while it is off: %s, run for %v", got, texts)
	}
	x.off = false
	x.agreed()
	id = x.sends("b1")
	x.opens()
	x.wants("on again", "hello", "item b1")
	x.acks(id["b1"], "done")
	// Without a program they wait, and do not hold up those that have one.
	x.runs, x.off = false, true
	x.agreed()
	id = x.sends("c1", "c2")
	w.h.Advance(time.Hour)
	if got := w.stands(id, "c1 c2"); got != "c1:unread queued, c2:unread queued" {
		t.Errorf("off and without a program: %s", got)
	}
	x.kinds = []string{`message, "label": "urgent", "run": ["./take.sh"]`, "message"}
	x.agreed()
	if got := w.state(w.mustSend("a", "extension:mail", "c3", labelled("urgent"))); got != "read" {
		t.Errorf("off, with a program, behind those without: %s", got)
	}
	x.off = false
	x.agreed()
	x.opens()
	x.wants("on at last", "notice config_changed", "notice stopping", "hello", "item c1", "item c2")
}

// The manifest changes while items are with the program: no channel any more, a smaller
// window, an entry that is gone and comes back. No item stays with nobody.
func TestAChangedManifestLeavesNoItemWithNobody(t *testing.T) {
	t.Parallel()
	w := newChannelled(t)
	x := newTalker(w, "mail", 3, true)
	x.opens()
	id := x.sends("a1", "a2", "a3", "a4")
	x.wants("window 3", "hello", "item a1", "item a2", "item a3")
	x.window = 1
	x.agreed()
	x.heard()
	x.acks(id["a1"], "done")
	x.acks(id["a2"], "done")
	x.wants("a smaller window, which is full")
	x.acks(id["a3"], "done")
	x.wants("room again", "item a4")
	x.window = 0
	x.agreed() // it is started anew, by another launch spec
	if got := w.state(id["a4"]); got != "read" || len(w.handed) != 1 {
		t.Errorf("the channel is gone: %s, run for %d", got, len(w.handed))
	}
	x.window = 2
	x.agreed()
	x.heard()
	x.opens()
	id = x.sends("b1", "b2")
	x.wants("a channel again", "item b1", "item b2")
	x.kinds = []string{"reply"}
	x.file()
	core.Extensions(w.c).Fresh("", func() {})
	w.h.Settle()
	x.acks(id["b1"], "later") // the entry is gone in the folder alone
	w.h.Advance(2 * time.Minute)
	if got := w.state(id["b1"]); got != "unread" {
		t.Errorf("an entry taken out by hand: %s", got)
	}
	x.agreed()
	w.h.Advance(5 * time.Minute)
	if a, b := w.read(id["b1"]), w.read(id["b2"]); a.State != "failed" || b.State != "failed" {
		t.Errorf("an entry taken out: %s, %s", a.State, b.State)
	}
}

// What ends while the program has it stays as it ended, but one that it took after its
// validity is read; the next goes on.
func TestAnItemThatEndsWhileAProgramHasIt(t *testing.T) {
	t.Parallel()
	w := newChannelled(t)
	x := newTalker(w, "mail", 1, false)
	x.opens()
	id := x.sends("gone")
	id["b"] = w.mustSend("a", "extension:mail", "b")
	w.delete(id["gone"])
	x.wants("deleted", "hello", "item gone")
	x.acks(id["gone"], "done")
	x.wants("the next", "item b")
	x.acks(id["b"], "done")
	text, e := w.tool("notes", "a", "inbox_send", map[string]any{"to": "extension:mail", "text": "short", "expires": "1m"})
	if e != nil {
		t.Fatal(e)
	}
	w.h.Advance(90 * time.Second)
	short := idOf(t, text)
	if got := w.state(short); got != "expired" {
		t.Fatalf("past its validity: %s", got)
	}
	x.acks(short, "done")
	if got := w.state(short); got != "read" {
		t.Errorf("taken all the same: %s", got)
	}
	// The extension is removed with an item.
	id = x.sends("last")
	if err := coretest.RemoveExtension(w.c.Layout(), "mail"); err != nil {
		t.Fatal(err)
	}
	w.changed("mail")
	if got := w.state(id["last"]); got != "failed" {
		t.Errorf("removed: %s", got)
	}
}

// While its folder is away, or its service is being stopped, an item waits with no program run
// for it, and goes over the channel by itself once that is over.
func TestAnItemWaitsWhileItsExtensionCannotTakeIt(t *testing.T) {
	t.Parallel()
	w := newChannelled(t)
	x := newTalker(w, "mail", 2, true)
	x.opens()
	x.heard()
	away := x.dir + ".away"
	if err := os.Rename(x.dir, away); err != nil {
		t.Fatal(err)
	}
	core.Extensions(w.c).Fresh("", func() {})
	w.h.Settle()
	id := x.sends("a1", "a2")
	w.h.Advance(5 * time.Minute)
	if got := w.stands(id, "a1 a2"); !strings.HasPrefix(got, "a1:unread retry ") || !strings.HasSuffix(got, "a2:unread queued") {
		t.Errorf("while its folder is away: %s", got)
	}
	x.wants("while its folder is away")
	if err := os.Rename(away, x.dir); err != nil {
		t.Fatal(err)
	}
	w.h.Advance(30 * time.Second)
	x.wants("it is there again", "item a1")
	x.acks(id["a1"], "done")
	x.wants("the other after it, since the first was put off", "item a2")
	x.acks(id["a2"], "done")
	w.h.Keeper.Refusals = map[string]*ipc.Message{ipc.TypeStop: {Code: ipc.CodeNoKeeper, Error: "not now"}}
	x.off = true
	x.agreed()
	if err := coretest.ChangeExtension(w.c.Layout(), "mail", func(r *extform.Row) { r.ServiceOff = false }); err != nil {
		t.Fatal(err)
	}
	core.Extensions(w.c).Fresh("", func() {})
	w.h.Settle()
	id = x.sends("b1")
	x.wants("it is about to be stopped", "notice config_changed", "notice stopping")
	if got := w.stands(id, "b1"); got != "b1:unread queued" {
		t.Errorf("while it is about to be stopped: %s", got)
	}
	x.off = false
	x.agreed()
	x.wants("it goes on", "notice config_changed", "item b1")
}

// While the keeper cannot be reached nothing counts as tried, and all goes on in its order; a
// window made wider in the folder alone is not used before the program is told.
func TestTheAbsenceOfTheKeeperCostsAnItemNothing(t *testing.T) {
	t.Parallel()
	w := newChannelled(t)
	x := newTalker(w, "mail", 2, false)
	x.opens()
	x.heard()
	x.window = 3
	x.file()
	core.Extensions(w.c).Fresh("", func() {})
	w.h.Settle()
	w.h.Keeper.Refusals = map[string]*ipc.Message{ipc.TypeChannelIn: {Code: ipc.CodeNotSent, Error: "away"}}
	id := x.sends("a1", "a2", "a3")
	if got := w.stands(id, "a1 a2 a3"); got != "a1:unread queued, a2:unread queued, a3:unread queued" {
		t.Errorf("while it is away: %s", got)
	}
	x.heard()
	w.h.Keeper.Refusals = nil
	w.h.Advance(10 * time.Second)
	x.wants("it is there again", "item a1", "item a2")
	x.acks(id["a2"], "done")
	x.wants("and nothing was put off", "item a3")
}

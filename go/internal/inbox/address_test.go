package inbox_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/core/change"
	"nestbox/internal/core/records"
	"nestbox/internal/coretest"
	"nestbox/internal/extform"
	"nestbox/internal/inbox"
	"nestbox/internal/inbox/messaging"
	"nestbox/internal/manifest"
)

// This host was called oldbox when its session web/1 began, and is box since.
func ofOldbox(t *testing.T) *world {
	t.Helper()
	w := newWorld(t, opt{})
	w.open("a", "web", "1")
	w.sessions[0].Address = "oldbox/web/1"
	w.open("b", "web", "2")
	w.open("c", "notes", "1")
	return w
}

func TestTheMessagesOfOneSenderAreFoundWithAnyNameOfTheHostOrNone(t *testing.T) {
	t.Parallel()
	w := ofOldbox(t)
	first, second := w.mustSend("a", "notes", "one"), w.mustSend("b", "notes", "two")
	both := []string{first, second}
	for name, want := range map[string][]string{
		"web/1": {first}, "box/web/1": {first}, "oldbox/web/1": {first}, "a": {first},
		"web/2": {second}, "box/web/2": {second}, "oldbox/web/2": {second},
		"web": both, "box/web": both, "oldbox/web": both,
		"shed/web/1": nil, "shed/web": nil, "web/3": nil, "notes": nil,
	} {
		got := ids(w.list(inbox.ListArgs{From: name, Folder: "*"}))
		slices.Sort(got)
		want = slices.Sorted(slices.Values(want))
		if !slices.Equal(got, want) {
			t.Errorf("from %s: %v, want %v", name, got, want)
		}
		text, e := w.tool("notes", "c", inbox.ToolList, inbox.ListArgs{From: name})
		if e != nil {
			t.Fatalf("the tool, %s: %+v", name, e)
		}
		for _, id := range both {
			if slices.Contains(want, id) {
				contains(t, text, id)
			} else {
				lacks(t, text, id)
			}
		}
	}
}

func TestAMessageIsWrittenAndHandedOverToASessionWithAnyNameOfTheHostOrNone(t *testing.T) {
	t.Parallel()
	w := ofOldbox(t)
	for name, want := range map[string]string{
		"web/1": "oldbox/web/1", "box/web/1": "oldbox/web/1", "oldbox/web/1": "oldbox/web/1",
		"web/2": "box/web/2", "box/web/2": "box/web/2", "oldbox/web/2": "box/web/2",
	} {
		text, e := w.send2("notes", "c", name, "x")
		if e != nil {
			t.Errorf("sent to %s: %v", name, e)
		}
		sent := w.list(inbox.ListArgs{From: "c", Folder: "*", All: true}).Messages
		if !slices.ContainsFunc(sent, func(r inbox.Row) bool { return strings.Contains(text, r.ID) && r.Target.Address == want }) {
			t.Errorf("sent to %s: %+v", name, sent)
		}
		id := w.mustSend("nestbox", "notes", "to hand over")
		if _, e := w.tool("notes", "c", inbox.OpReassign, inbox.ReassignArgs{ID: id, To: name}); e != nil {
			t.Errorf("handed over to %s: %+v", name, e)
		}
		if got := w.read(id).Target.Address; got != want {
			t.Errorf("handed over to %s: %s, want %s", name, got, want)
		}
	}
}

// A folder can have the name of its host: box/1 is its first session, as web/1 is that of web.
func TestASessionOfAFolderWithTheHostsNameIsReachedWithoutTheHost(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{folders: folderOf("notes", "") + folderOf("box", "") + folderOf("oldbox", "")})
	w.open("c", "notes", "1")
	w.open("p", "box", "1")
	w.open("q", "oldbox", "1")
	cred := w.install("ci", extform.HandlingData, "", "box", "oldbox")
	for name, want := range map[string]string{
		"box/1": "box/box/1", "box/box/1": "box/box/1", "oldbox/box/1": "box/box/1",
		"oldbox/1": "box/oldbox/1", "box/oldbox/1": "box/oldbox/1", "box/oldbox": "box/oldbox", "oldbox/box": "box/box",
	} {
		r, err := w.send("c", name, "x")
		if err != nil || r.NotSupported || w.read(r.ID).Target.Address != want {
			t.Errorf("sent to %s: %v %+v", name, err, r)
		}
		got, e := w.apiSend(inbox.APISendArgs{From: "ci", Credential: cred, To: name, Text: "built"})
		if e != nil || w.read(got.ID).Target.Address != want {
			t.Errorf("an extension sends to %s: %v", name, e)
		}
	}
	if _, err := w.send("c", "box/2", "x"); err == nil {
		t.Error("sent to a session that is not there")
	}
}

func TestOneSendersMessagesAreStillNarrowedByStateAndFolder(t *testing.T) {
	t.Parallel()
	w := ofOldbox(t)
	id := w.mustSend("a", "notes", "one")
	for _, a := range []inbox.ListArgs{{From: "web/1", Folder: "web"}, {From: "web/1", Folder: "*", State: "answered"}, {From: "a", Folder: "web"}} {
		if got := ids(w.list(a)); len(got) != 0 {
			t.Errorf("%+v: %v", a, got)
		}
	}
	if got := ids(w.list(inbox.ListArgs{From: "web/1", Folder: "notes", State: "unclaimed"})); !slices.Equal(got, []string{id}) {
		t.Errorf("its own: %v", got)
	}
}

// Whom a setting's from names: a is web/1.
var fromNames = map[string]bool{"web/1": true, "box/web/1": true, "shed/web/1": false}

func TestADispatchRuleNamesItsSenderWithAnyNameOfTheHostOrNone(t *testing.T) {
	t.Parallel()
	w := ofOldbox(t)
	for name, is := range fromNames {
		w.settings(w.h.Layout.RulesSettings, "[[dispatch]]\nfrom = \""+name+"\"\nto = \"notes\"\n")
		want := map[bool]string{true: "notes (untargeted)", false: "entry (untargeted)"}[is]
		if to := w.read(w.mustSend("a", "", "x")).To; to != want {
			t.Errorf("from %s: %s, want %s", name, to, want)
		}
	}
}

func TestAnExtensionNamesWhoseMessagesItTakesWithAnyNameOfTheHostOrNone(t *testing.T) {
	t.Parallel()
	w := ofOldbox(t)
	for name, is := range fromNames {
		w.takes("ci", []string{"message"})
		if err := coretest.ChangeExtension(w.c.Layout(), "ci", func(r *extform.Row) {
			r.Manifest = manifest.TakenText([]manifest.Take{{Kind: "message", From: []string{name}, Run: []string{"./take.sh"}}}, nil)
		}); err != nil {
			t.Fatal(err)
		}
		w.changed("ci")
		w.handed = nil
		_, err := w.send("a", "extension:ci", "x")
		if (err == nil) != is || (len(w.handed) == 1) != is {
			t.Errorf("from %s: %v, handed over %d", name, err, len(w.handed))
		}
	}
}

func TestADeliveryItemTakesAnEarlierNameOfTheHost(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{folders: folderOf("notes", `{from = "oldbox/web/1", way = "automatic", session = "oldbox/notes/1"}`) + folderOf("web", "")})
	w.open("a", "web", "1")
	w.open("b", "web", "2")
	w.open("c", "notes", "1")
	if !records.DeliveryOf(w.c, "notes").Turns {
		t.Error("oldbox/notes/1 is not known to be given messages at its turns")
	}
	w.mustSend("a", "notes", "from the first")
	w.mustSend("b", "notes", "from the second")
	text := w.prompt("notes", "c", "hello")
	contains(t, text, "from the first")
	lacks(t, text, "from the second")
}

// Whatever a session or the user reads names a session of this host without the host,
// also one that began under an earlier name; what is recorded has the whole address.
func TestEveryTextOfAMessageNamesASessionWithoutItsHost(t *testing.T) {
	t.Parallel()
	w := ofOldbox(t)
	id := w.mustSend("a", "notes/1", "build the docs")
	texts := map[string]string{}
	for name, args := range map[string]any{inbox.ToolList: inbox.ListArgs{All: true}, inbox.OpRead: inbox.IDArgs{ID: id}, "inbox_reply": messaging.ReplyArgs{ID: id, Text: "done"}} {
		text, e := w.tool("notes", "c", name, args)
		if e != nil {
			t.Fatalf("%s: %+v", name, e)
		}
		texts[name] = text
	}
	texts["inbox_sent_status"], _ = w.tool("web", "a", "inbox_sent_status", messaging.StatusArgs{})
	var p change.Proposed
	w.h.Decode(w.h.Call(coretest.Terminal(), true, inbox.KindDelete, inbox.IDArgs{ID: id}), &p)
	texts["the question of a deletion"] = p.Statement
	for what, text := range texts {
		if strings.Contains(text, "box/") || !strings.Contains(text, "web/1") && !strings.Contains(text, "notes/1") {
			t.Errorf("%s: %s", what, text)
		}
	}
	if r := w.read(id); r.From != "oldbox/web/1" || r.To != "box/notes/1" {
		t.Errorf("the answer in JSON is from %s to %s", r.From, r.To)
	}
}

// An event's sentence is short and its fields are whole, and an address of another host
// is whole in both.
func TestARefusalIsToldWithoutTheHostAndRecordedWithIt(t *testing.T) {
	t.Parallel()
	w := ofOldbox(t)
	for _, c := range []struct{ to, field, shown string }{{"nowhere", "box/nowhere", "nowhere"}, {"box/web/9", "box/web/9", "web/9"}, {"web/9", "box/web/9", "web/9"}, {"oldbox/7", "box/oldbox/7", "oldbox/7"}, {"box/gone", "box/gone", "gone"}, {"shed/web/1/x", "shed/web/1/x", "shed/web/1/x"}} {
		if _, err := w.send("a", c.to, "x"); err == nil {
			t.Fatalf("sent to %s", c.to)
		}
		evs := w.rejected()
		ev := evs[len(evs)-1]
		if want := "Message from web/1 to " + c.shown + " refused (target_unknown)."; ev.What != want {
			t.Errorf("%q, want %q", ev.What, want)
		}
		if ev.Fields["sender"] != "oldbox/web/1" || ev.Fields["target"] != c.field {
			t.Errorf("the fields: %v", ev.Fields)
		}
	}
}

func TestAnAddressOfAnotherHostIsShownWhole(t *testing.T) {
	t.Parallel()
	w := ofOldbox(t)
	id := w.mustSend("nestbox", "shed/web", "for the other host")
	text, e := w.tool("entry", "e", inbox.OpRead, inbox.IDArgs{ID: id})
	if e != nil {
		t.Fatal(e)
	}
	contains(t, text, " shed/web\n")
}

// What a session looked at, took and handed over, and a reply to it, are told by short
// addresses; the note of the hand-over is recorded with the whole ones.
func TestTheHistoryOfAMessageIsToldWithoutTheHostAndRecordedWithIt(t *testing.T) {
	t.Parallel()
	w := ofOldbox(t)
	id := w.mustSend("a", "notes", "build the docs")
	if _, e := w.tool("notes", "c", inbox.OpReassign, inbox.ReassignArgs{ID: id, To: "web"}); e != nil {
		t.Fatal(e)
	}
	if _, e := w.tool("web", "b", inbox.OpRead, inbox.IDArgs{ID: id}); e != nil {
		t.Fatal(e)
	}
	looked, _ := w.tool("web", "a", inbox.OpRead, inbox.IDArgs{ID: id})
	contains(t, looked, "Looked at by:  web/2 (")
	lacks(t, looked, "box/")
	for _, step := range []struct {
		name string
		args any
	}{{inbox.OpClaim, inbox.IDArgs{ID: id}}, {"inbox_reply", messaging.ReplyArgs{ID: id, Text: "built"}}} {
		if _, e := w.tool("web", "b", step.name, step.args); e != nil {
			t.Fatalf("%s: %+v", step.name, e)
		}
	}
	text, e := w.tool("web", "b", inbox.OpRead, inbox.IDArgs{ID: id})
	if e != nil {
		t.Fatal(e)
	}
	lacks(t, text, "box/")
	for _, want := range []string{" web/1\n", "  web/2  built", "handed over by notes/1: notes -> web\n"} {
		contains(t, text, want)
	}
	contains(t, asJSON(w.read(id).Steps), "box/notes -\\u003e box/web")
}

func TestASessionThatBrokeOffIsNamedWithoutTheHost(t *testing.T) {
	t.Parallel()
	w := ofOldbox(t)
	id := w.mustSend("c", "web/2", "x")
	if _, e := w.tool("web", "b", inbox.OpClaim, inbox.IDArgs{ID: id}); e != nil {
		t.Fatal(e)
	}
	w.end("b")
	w.h.Advance(time.Minute)
	text, e := w.tool("web", "a", inbox.OpRead, inbox.IDArgs{ID: id})
	if e != nil {
		t.Fatal(e)
	}
	contains(t, text, "may be done (web/2, since ")
	lacks(t, text, "box/")
}

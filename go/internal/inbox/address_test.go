package inbox_test

import (
	"slices"
	"strings"
	"testing"

	"nestbox/internal/core/records"
	"nestbox/internal/coretest"
	"nestbox/internal/extension"
	"nestbox/internal/inbox"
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
	cred := w.install("ci", extension.HandlingData, "", "box", "oldbox")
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

// Whom a setting's from names, as a list's does: a is web/1.
var fromNames = map[string]bool{
	"web/1": true, "box/web/1": true, "oldbox/web/1": true, "web": true, "box/web": true, "oldbox/web": true, "a": true,
	"web/2": false, "shed/web/1": false, "shed/web": false, "notes": false,
}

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
		if err := coretest.ChangeExtension(w.c.Layout(), "ci", func(r *extension.Row) {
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

func TestADeliveryItemNamesItsSenderWithAnyNameOfTheHostOrNone(t *testing.T) {
	t.Parallel()
	for _, host := range []string{"", "box/", "oldbox/"} {
		w := newWorld(t, opt{folders: folderOf("notes", `{from = "`+host+`web/1", way = "automatic", session = "`+host+`notes/1"}`) + folderOf("web", "")})
		w.open("a", "web", "1")
		w.open("b", "web", "2")
		w.open("c", "notes", "1")
		if !records.DeliveryOf(w.c, "notes").Turns {
			t.Errorf("%snotes/1 is not known to be given messages at its turns", host)
		}
		w.mustSend("a", "notes", "from the first")
		w.mustSend("b", "notes", "from the second")
		text := w.prompt("notes", "c", "hello")
		contains(t, text, "from the first")
		lacks(t, text, "from the second")
	}
}

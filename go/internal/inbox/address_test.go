package inbox_test

import (
	"slices"
	"strings"
	"testing"

	"nestbox/internal/inbox"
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

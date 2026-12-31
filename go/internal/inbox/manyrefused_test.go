package inbox_test

import (
	"fmt"
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/installed"
	"nestbox/internal/inbox"
	"nestbox/internal/manifest/envelope"
)

// refusedOf is how many refused messages of each sender have an event of their own, and how many
// more the events count.
func (w *world) refusedOf() (recorded map[string]int, more map[string]string) {
	recorded, more = map[string]int{}, map[string]string{}
	for _, e := range w.rejected() {
		if n := e.Fields["more"]; n != "" {
			more[e.Fields["sender"]] += n + ";"
			continue
		}
		recorded[e.Fields["sender"]]++
	}
	return recorded, more
}

// Of one sender the first 20 refused messages in a minute are kept and recorded, and each of
// the rest is refused all the same; one event at the minute's end says how many they were.
// Another sender has 20 of its own, and the next minute has them again.
func TestOfASenderWhoseMessagesAreAllRefusedSomeAreKeptAndTheRestIsCounted(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{keep: true})
	w.open("c1", "notes", "1")
	w.open("c2", "notes", "2")
	refuse := func(session string, n int) {
		t.Helper()
		for range n {
			_, err := w.send(session, "box/nowhere", "again")
			if r, ok := err.(*inbox.Refusal); !ok || r.Reason != inbox.ReasonTargetUnknown {
				t.Fatalf("not refused as before: %v", err)
			}
		}
	}
	refuse("c1", 500)
	refuse("c2", 21)
	recorded, more := w.refusedOf()
	if len(w.kept) != 40 || recorded["box/notes/1"] != 20 || recorded["box/notes/2"] != 20 || len(more) != 0 {
		t.Fatalf("kept %d, recorded %v, told %v", len(w.kept), recorded, more)
	}
	w.h.Advance(time.Minute)
	if _, more = w.refusedOf(); more["box/notes/1"] != "480;" || more["box/notes/2"] != "1;" {
		t.Fatalf("told at the end of the minute: %v", more)
	}
	var says []string
	for _, e := range w.rejected()[40:] {
		says = append(says, e.What)
	}
	if got := fmt.Sprintf("%q", says); got != `["480 more messages from notes/1 were refused within that minute; they were only counted." `+
		`"One more message from notes/2 was refused within that minute; it was only counted."]` {
		t.Errorf("it says %s", got)
	}
	refuse("c1", 20)
	w.h.Advance(2 * time.Minute)
	if recorded, more = w.refusedOf(); len(w.kept) != 60 || recorded["box/notes/1"] != 40 || more["box/notes/1"] != "480;" {
		t.Errorf("a minute with 20: kept %d, recorded %v, told %v", len(w.kept), recorded, more)
	}
	text, e := w.tool("notes", "c1", "inbox_sent_status", map[string]any{})
	if e != nil {
		t.Fatal(e)
	}
	contains(t, text, "... 20 more refused (a higher limit shows them)\n... 480 more refused, too many in a minute to be recorded one by one\n")
}

// What an extension writes in the name of its targets counts as its own, whatever names it
// gives, and what comes without its credential takes none of its room.
func TestTheRefusedMessagesOfAnExtensionAndItsTargetsCountTogether(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{keep: true})
	w.inboxExt("relay", true, 0)
	nobody := core.Extensions(w.c).(interface{ Messages() installed.Messages }).Messages()
	for i := range 30 {
		nobody.Refused([]string{"relay", fmt.Sprint("made-up-", i)}[i%2], envelope.Envelope{Type: envelope.TypeSend.Name, ID: fmt.Sprint("n", i), Body: &envelope.Send{To: "web", Text: "x"}})
	}
	for i := range 30 {
		if err := w.h.SendAs(w.c, "relay", envelope.Send{From: fmt.Sprint("person:p", i), To: "nowhere", Text: "x"}); err == nil {
			t.Fatal("it was taken")
		}
	}
	w.h.Advance(time.Minute)
	source, other := 0, 0
	for _, r := range w.kept {
		if r.Reason == "source" {
			source++
		} else {
			other++
		}
	}
	if _, more := w.refusedOf(); source != 20 || other != 20 || more["extension:relay"] != "10;" || more["an unknown extension"] != "10;" {
		t.Errorf("kept %d without its credential and %d with it, told %v", source, other, more)
	}
}

// A warden that ends within the minute tells what it had counted until then.
func TestWhatWasRefusedIsToldBeforeTheWardenEnds(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{keep: true})
	w.open("c1", "notes", "1")
	for range 25 {
		_, _ = w.send("c1", "box/nowhere", "again")
	}
	w.c.Notify(core.NotifyEnding, nil)
	w.h.Settle()
	w.h.Advance(2 * time.Minute)
	if _, more := w.refusedOf(); more["box/notes/1"] != "5;" {
		t.Errorf("told %v", more)
	}
}

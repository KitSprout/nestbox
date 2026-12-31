package ack

import (
	"slices"
	"testing"
)

func TestTheFirstWordOnAThingCountsAndOnlyOfTheExtensionThatHasIt(t *testing.T) {
	var got []string
	d := NewDesk[string]()
	give := func(extension, id string) {
		d.Give(extension, id, func(o string) { got = append(got, extension+" "+id+" "+o) })
	}
	known := func(extension, id, o string, want bool) {
		t.Helper()
		if d.Said(extension, id, o) != want {
			t.Errorf("%s of %s by %s: known is not %v", o, id, extension, want)
		}
	}
	known("mail", "1", "done", false)
	give("mail", "1")
	give("chat", "1") // the same thing, given to another since
	known("chat", "2", "done", false)
	known("mail", "1", "later", true)
	known("mail", "1", "done", true)
	d.End("mail", "1", "failed")
	known("mail", "1", "done", true) // asked again, the answer being lost
	d.End("chat", "1", "failed")
	known("chat", "1", "done", false) // its program has ended without a word
	give("mail", "1")                 // once more, after its wait
	known("mail", "1", "done", true)
	d.End("mail", "1", "failed")
	d.End("mail", "1", "failed")
	if want := []string{"mail 1 later", "chat 1 failed", "mail 1 done"}; !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
}

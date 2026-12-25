package extcmd

import (
	"testing"
	"time"

	"nestbox/internal/extension"
)

func TestTheAnswerToAnExtensionsMessageSaysWhatHappensNextWithIt(t *testing.T) {
	at := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	zone := time.FixedZone("here", 8*3600)
	for _, c := range []struct {
		next *extension.Next
		want string
	}{
		{nil, "it waits in the inbox until it is asked for, or until a conversation that subscribes to it is open again"},
		{&extension.Next{What: extension.NextTurn}, "it comes into a conversation at your next turn there"},
		{&extension.Next{What: extension.NextSession}, "it comes into the next new conversation"},
		{&extension.Next{What: extension.NextAfter, At: &at}, "it is held back until 2026-12-24 18:00 and comes in after that"},
		{&extension.Next{What: extension.NextExpires, At: &at}, "it is held back and expires before it comes in, at 2026-12-24 18:00"},
	} {
		if got := nextWords(c.next, zone); got != c.want {
			t.Errorf("%+v: %q, want %q", c.next, got, c.want)
		}
	}
}

package extform

import (
	"testing"
	"time"
)

func TestEachNextStepWithAMessageHasItsWords(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	zone := time.FixedZone("here", 8*3600)
	for _, c := range []struct {
		next *Next
		want string
	}{
		{nil, "it comes in only when the user asks for it in a session"},
		{&Next{What: NextManual}, "it comes in only when the user asks for it in a session"},
		{&Next{What: NextTurn}, "it comes in with the user's next message in its session"},
		{&Next{What: NextNow}, "it comes in as soon as its session can take it"},
		{&Next{What: NextAt, At: &at}, "it comes in at 2026-12-24 18:00"},
		{&Next{What: NextExpires, At: &at}, "its validity ends at 2026-12-24 18:00, before it comes in"},
		{&Next{What: NextRetry, At: &at}, "it is handed to its extension again at 2026-12-24 18:00"},
		{&Next{What: NextWhenOpen}, "it comes in once its session is open"},
	} {
		if got := c.next.Says(zone); got != c.want {
			t.Errorf("%+v: %q, want %q", c.next, got, c.want)
		}
	}
	for what, want := range map[string]string{
		NextTurn:       "it comes in with your next message in its session",
		NextAsk:        "you are asked about it as soon as its session is idle",
		NextYourAnswer: "it comes in once you have answered in its session",
		NextManual:     "it comes in only when you ask for it in a session",
	} {
		if got := (&Next{What: what}).Tells(zone); got != want {
			t.Errorf("%s: the user reads %q, want %q", what, got, want)
		}
	}
}

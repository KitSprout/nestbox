package extension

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
		{nil, "it waits in the inbox until somebody takes it"},
		{&Next{What: NextManual}, "it waits in the inbox until somebody takes it"},
		{&Next{What: NextTurn}, "it comes in at the user's next turn in its session"},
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
}

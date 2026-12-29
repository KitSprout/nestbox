package convert

import (
	"testing"
	"time"
)

func TestTheTextOnMessagesKeptForGoodGoesByTheirNumber(t *testing.T) {
	t.Parallel()
	until := time.Date(2027, 1, 28, 12, 0, 0, 0, time.Local)
	for n, want := range map[int]string{
		1: "One message that a session had read or claimed was kept until you marked it done. Read messages are deleted after 30 days now (a.b): this one on 2027-01-28.",
		2: "2 messages that sessions had read or claimed were kept until you marked them done. Read messages are deleted after 30 days now (a.b): these on 2027-01-28.",
	} {
		if got := keptText(n, "30 days", "a.b", until); got != want {
			t.Errorf("%q\nwant %q", got, want)
		}
	}
}

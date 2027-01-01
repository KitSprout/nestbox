package messaging

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"nestbox/internal/extform"
)

func TestAnEntryOfTheSentStatusHasEveryFieldOfItsForm(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 29, 9, 0, 0, 0, time.UTC)
	base := Entry{ID: "msg-1", To: "box/web", Title: "The plan", Excerpt: "please", CreatedAt: at, ChangedAt: at, State: "unread"}
	row := func(change func(*Entry)) string {
		e := base
		change(&e)
		b, err := json.Marshal(e.row())
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	const head = `{"id":"msg-1","to":"box/web","title":"The plan","excerpt":"please","created_at":"2026-12-29T09:00:00Z",`
	const tail = `"remote":null,"state_changed_at":"2026-12-29T09:00:00Z"}`
	for want, change := range map[string]func(*Entry){
		`"state":"unread","reason":null,"unclaimed":null,"next":{"what":"next_turn"},"session":null,"replies":[],`: func(e *Entry) {
			e.Next = &extform.Next{What: extform.NextTurn}
		},
		`"state":"unread","reason":null,"unclaimed":null,"next":{"what":"automatic"},"session":"box/web/1","replies":[],`: func(e *Entry) {
			e.Next, e.For, e.Addresses = &extform.Next{What: extform.NextNow}, "s", map[string]string{"s": "box/web/1"}
		},
		`"state":"unclaimed","reason":null,"unclaimed":{"reason":"needs_session"},"next":null,"session":null,"replies":[],`: func(e *Entry) {
			e.State, e.Unclaimed = "unclaimed", &Unclaimed{Reason: "needs_session"}
		},
		`"state":"answered","reason":null,"unclaimed":null,"next":null,"session":"box/web/1","replies":[{"id":"msg-2"}],`: func(e *Entry) {
			e.State, e.Session, e.Addresses, e.Replies = "answered", "s", map[string]string{"s": "box/web/1"}, []string{"msg-2"}
		},
		`"state":"failed","reason":"not_supported","unclaimed":null,"next":null,"session":null,"replies":[],`: func(e *Entry) {
			e.State, e.NotSupported = "failed", true
		},
		`"state":"unclaimed","reason":"target_removed","unclaimed":{"reason":"needs_session"},"next":null,"session":null,"replies":[],`: func(e *Entry) {
			e.State, e.TargetRemoved, e.Unclaimed = "unclaimed", true, &Unclaimed{Reason: "needs_session"}
		},
	} {
		if got := row(change); got != head+want+tail {
			t.Errorf("got\n%s\nwant\n%s", got, head+want+tail)
		}
	}
}

func TestRefusalsThatAreLeftOutAreCounted(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 29, 9, 0, 0, 0, time.UTC)
	got := statusText(StatusReply{Refused: []Refused{{At: at, To: "box/web", Reason: "scope"}}, refused: 6}, func(a string) string { return a })
	if !strings.HasSuffix(got, ": scope\n... 5 more refused (a higher limit shows them)\n") {
		t.Errorf("%q", got)
	}
}

func TestASessionsTitleIsOneLineAndNoneWhereItOnlyRepeatsTheAddress(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("\u4e09", 80)
	for _, c := range [][3]string{{"web/1", "web/1", ""}, {"box/web/1", "web/1", ""}, {"web/1", "", ""}, {"web/1", " \n", ""},
		{"web/1", "Fix the\n build", "Fix the build"}, {"web/11", "1", "1"}, {"web/1", "web/2", "web/2"},
		{"web/1", long, long}, {"web/1", long + "x", strings.Repeat("\u4e09", 77) + "..."}} {
		if got := SessionTitle(c[0], c[1]); got != c[2] {
			t.Errorf("%s titled %q has the title %q, want %q", c[0], c[1], got, c[2])
		}
	}
}

// A reason of nestbox's own is a code, which the texts have in words, also where an earlier
// version kept the words; what an extension said stays as it is.
func TestWhyAMessageFailedIsACodeOrWhatTheExtensionSaid(t *testing.T) {
	for kept, c := range map[string][2]string{
		"no_longer_taken":           {"no_longer_taken", "the extension takes no such message any more"},
		"the extension was removed": {"extension_removed", "the extension was removed"},
		"no route":                  {"no route", "no route"},
	} {
		e := Entry{State: "failed", Reason: FailedCode(kept)}
		if r := e.row(); r.Reason == nil || *r.Reason != c[0] {
			t.Errorf("%s: the reason is %v", kept, r.Reason)
		}
		if got := stateText(e, func(a string) string { return a }); got != "failed, the extension could not take it: "+c[1] {
			t.Errorf("%s: %s", kept, got)
		}
	}
}

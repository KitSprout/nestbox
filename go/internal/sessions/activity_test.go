package sessions

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

func step(tr track, event string, sec int, input string) track {
	at := t0.Add(time.Duration(sec) * time.Second)
	return apply(tr, readSignal(event, at, json.RawMessage(input)), at)
}

func TestAWaitForTheUserEndsByItsNotificationAndATurnByInterrupt(t *testing.T) {
	t.Parallel()
	tr := step(track{}, "UserPromptSubmit", 0, `{"prompt":"x"}`)
	tr = step(tr, "Notification", 1, `{"notification_type":"elicitation_dialog"}`)
	if tr.Activity != Waiting {
		t.Fatalf("got %s, want waiting", tr.Activity)
	}
	tr = step(tr, "Notification", 2, `{"notification_type":"elicitation_response"}`)
	if tr.Activity != Turn {
		t.Fatalf("got %s after the answer, want turn", tr.Activity)
	}
	tr = step(tr, "Interrupt", 3, `{}`)
	if tr.Activity != Idle {
		t.Fatalf("got %s after the interrupt, want idle", tr.Activity)
	}
}

func TestStopEndsATurnOnlyWithNoBackgroundWorkLeft(t *testing.T) {
	t.Parallel()
	tr := step(track{}, "UserPromptSubmit", 0, `{}`)
	tr = step(tr, "SubagentStart", 1, `{"agent_id":"a1"}`)
	tr = step(tr, "Stop", 2, `{"background_tasks":[{"id":"a1","status":"running"}]}`)
	if tr.Activity != Background || !busyActivity(tr.Activity) {
		t.Fatalf("got %s, want background", tr.Activity)
	}
	tr = step(tr, "SubagentStop", 3, `{"agent_id":"a1"}`)
	if tr.Activity != Idle {
		t.Fatalf("got %s once the work ended, want idle", tr.Activity)
	}
	// A late copy of an older signal does not undo a newer one.
	tr = step(tr, "PreToolUse", 1, `{"tool_name":"Bash"}`)
	if tr.Activity != Idle {
		t.Fatalf("a late signal changed the activity to %s", tr.Activity)
	}
}

func TestTheFirstWordsOfAMessageAreCutAtAWordWithinTheLimit(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		"short":                                       "short",
		"  spaced   out\nwords ":                      "spaced out words",
		"abcdefghij abcdefghij abcdefghij abc":        "abcdefghij abcdefghij abcdefghij abc",
		"abcdefghij abcdefghij abcdefghij abcdefghij": "abcdefghij abcdefghij abcdefghij",
	}
	cases[strings.Repeat("\u00e9", 45)] = strings.Repeat("\u00e9", 40) // counted in characters, not bytes
	for in, want := range cases {
		if got := firstWords(in, titleFirstWords); got != want {
			t.Errorf("firstWords(%q) = %q, want %q", in, got, want)
		}
	}
}

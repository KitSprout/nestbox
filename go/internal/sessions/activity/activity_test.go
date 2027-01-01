package activity

import (
	"encoding/json"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

func step(tr Track, event string, sec int, input string) Track {
	at := t0.Add(time.Duration(sec) * time.Second)
	return Apply(tr, ReadSignal(event, at, json.RawMessage(input)), at)
}

func TestAWaitForTheUserEndsByItsNotificationAndATurnByInterrupt(t *testing.T) {
	t.Parallel()
	tr := step(Track{}, "UserPromptSubmit", 0, `{"prompt":"x"}`)
	tr = step(tr, "Notification", 1, `{"notification_type":"elicitation_dialog"}`)
	if tr.Activity != Waiting {
		t.Fatalf("got %s, want waiting", tr.Activity)
	}
	tr = step(tr, "Notification", 2, `{"notification_type":"elicitation_response"}`)
	if tr.Activity != Working {
		t.Fatalf("got %s after the answer, want turn", tr.Activity)
	}
	tr = step(tr, "Interrupt", 3, `{}`)
	if tr.Activity != Idle {
		t.Fatalf("got %s after the interrupt, want idle", tr.Activity)
	}
}

func TestStopEndsATurnOnlyWithNoBackgroundWorkLeft(t *testing.T) {
	t.Parallel()
	tr := step(Track{}, "UserPromptSubmit", 0, `{}`)
	tr = step(tr, "SubagentStart", 1, `{"agent_id":"a1"}`)
	tr = step(tr, "Stop", 2, `{"background_tasks":[{"id":"a1","status":"running"}]}`)
	if tr.Activity != Background || !BusyActivity(tr.Activity) {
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

// A row as the version before the split of the package wrote it is read as
// it was, and a row written now has the same field names in the same order.
func TestARowWrittenBeforeTheSplitIsReadAndWrittenAsItWas(t *testing.T) {
	t.Parallel()
	const written = `{"Activity":"waiting","Since":"2026-12-01T09:00:00Z","LastSignal":"Notification","LastSignalAt":"2026-12-01T09:00:01Z","Tasks":{"b1":{"running":true,"at":"2026-12-01T09:00:00Z"}},"Turns":3,"FirstTurnAt":"2026-12-01T08:00:00Z","HandPID":4242,"HandRun":"run-1","HandClaude":"2.1.350","Context":{"Used":12345,"Model":"claude-x","At":"2026-12-01T09:00:00Z","TTL":300000000000},"ContextFor":"2026-12-01T09:00:00Z","ActivityAt":"2026-12-01T09:00:00Z","ActivityBy":"Notification","PromptAt":"2026-12-01T09:00:00Z","RunEndedAt":"2026-12-01T09:01:00Z","Box":"shown","SaidAt":"2026-12-01T09:00:00Z","AnsweredAt":"2026-12-01T09:00:02Z","HeardAt":"2026-12-01T09:00:00Z","LineAt":"2026-12-01T09:00:03Z","Mode":"plan"}`
	var tr Track
	if err := json.Unmarshal([]byte(written), &tr); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	if tr.Activity != Waiting || !tr.Since.Equal(at) || tr.LastSignal != "Notification" || !tr.LastSignalAt.Equal(at.Add(time.Second)) ||
		!tr.Tasks["b1"].Running || !tr.Tasks["b1"].At.Equal(at) || tr.Turns != 3 || !tr.FirstTurnAt.Equal(at.Add(-time.Hour)) ||
		tr.HandPID != 4242 || tr.HandRun != "run-1" || tr.HandClaude != "2.1.350" ||
		tr.Context == nil || tr.Context.Used != 12345 || tr.Context.Model != "claude-x" || tr.Context.TTL != 5*time.Minute ||
		!tr.ContextFor.Equal(at) || !tr.ActivityAt.Equal(at) || tr.ActivityBy != "Notification" || !tr.PromptAt.Equal(at) ||
		!tr.RunEndedAt.Equal(at.Add(time.Minute)) || tr.Box != BoxShown || !tr.SaidAt.Equal(at) ||
		!tr.AnsweredAt.Equal(at.Add(2*time.Second)) || !tr.HeardAt.Equal(at) || !tr.LineAt.Equal(at.Add(3*time.Second)) || tr.Mode != "plan" {
		t.Fatalf("read as %+v", tr)
	}
	back, err := json.Marshal(tr)
	if err != nil {
		t.Fatal(err)
	}
	if string(back) != written {
		t.Errorf("written now:\n%s\nwritten before:\n%s", back, written)
	}
}

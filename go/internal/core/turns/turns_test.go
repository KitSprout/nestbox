package turns_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	. "nestbox/internal/core/turns"
)

var noon = time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)

func at(s int) time.Time { return noon.Add(time.Duration(s) * time.Second) }

// told is a list in one line: each turn's seconds after noon, and how it ended.
func told(l List) string {
	sec := func(t time.Time) string {
		if t.IsZero() {
			return "?"
		}
		return fmt.Sprint(t.Sub(noon).Seconds())
	}
	var out []string
	for _, t := range l {
		s := sec(t.Began) + "-"
		if !t.Runs() {
			s += sec(t.Ended) + " " + string(t.End)
		}
		if !t.Left.IsZero() && t.Runs() {
			s += " left " + sec(t.Left)
		}
		out = append(out, strings.TrimSpace(s+" "+t.Class))
	}
	return strings.Join(out, "; ")
}

func TestATurnBeginsWithItsPromptAndEndsAsItsHookSays(t *testing.T) {
	prompt := func(l List, s int) List { return l.Hook("UserPromptSubmit", at(s), "", true, at(s)) }
	hook := func(l List, event string, s int, newest int) List { return l.Hook(event, at(s), "", true, at(newest)) }
	for _, c := range []struct {
		what, want string
		list       List
	}{
		{"it runs", "0-", prompt(nil, 0)},
		{"a prompt comes into it", "0-", prompt(prompt(nil, 0), 5)},
		{"as usual", "0-5 usual", hook(prompt(nil, 0), "Stop", 5, 0)},
		{"interrupted", "0-5 interrupt", hook(prompt(nil, 0), "Interrupt", 5, 0)},
		{"failed", "0-5 failed rate_limit", prompt(nil, 0).Hook("StopFailure", at(5), "rate_limit", true, at(0))},
		{"and the next", "0-5 usual; 6-", prompt(hook(prompt(nil, 0), "Stop", 5, 0), 6)},
		{"its beginning is not known", "?-5 usual", hook(nil, "Stop", 5, 0)},
		// The prompt that a line began right after the interrupt is heard first.
		{"the end is heard after the next prompt", "0-5 interrupt; 6-", hook(prompt(prompt(nil, 0), 6), "Interrupt", 5, 6)},
		{"and after that turn too", "0-5 interrupt; 6-", hook(prompt(hook(prompt(nil, 0), "Interrupt", 5, 0), 6), "Interrupt", 5, 6)},
		{"a second end says nothing", "0-5 usual", hook(hook(prompt(nil, 0), "Stop", 5, 0), "Interrupt", 7, 0)},
		{"by the transcript", "0-5 recorded", prompt(nil, 0).Ends(at(5), Recorded, "", at(0))},
		{"which a hook knows better", "0-5 interrupt", hook(prompt(nil, 0).Ends(at(5), Recorded, "", at(0)), "Interrupt", 4, 0)},
		{"by the time", "0-5 silent", prompt(nil, 0).Ends(at(5), Silent, "", at(0))},
		{"which no hook takes back", "0-5 silent", hook(prompt(nil, 0).Ends(at(5), Silent, "", at(0)), "Stop", 6, 0)},
		{"another hook kept it from ending", "0-5 usual; 6-", hook(hook(prompt(nil, 0), "Stop", 5, 0), "PreToolUse", 6, 0)},
		{"a tool call heard late", "0-5 usual", hook(hook(prompt(nil, 0), "Stop", 5, 0), "PreToolUse", 4, 0)},
		{"a subagent's call after it", "0-5 usual", hook(prompt(nil, 0), "Stop", 5, 0).Hook("PreToolUse", at(6), "", false, at(0))},
		{"its process ended", "0- left 5", prompt(nil, 0).Leaves(at(5), false).Leaves(at(7), false)},
		{"it goes on after a resume", "0-", hook(prompt(nil, 0).Leaves(at(5), false), "PostToolUse", 9, 0)},
		{"another begins after a resume", "0-5 cut; 9-", prompt(prompt(nil, 0).Leaves(at(5), false), 9)},
		{"both in one millisecond", "0-5 interrupt; 5-", hook(prompt(prompt(nil, 0), 5), "Interrupt", 5, 5)},
		{"interrupted as it began", "0-0 interrupt", hook(prompt(nil, 0), "Interrupt", 0, 0)},
		{"it had ended before its process", "0-3 usual", hook(prompt(nil, 0), "Stop", 3, 0).Leaves(at(5), false)},
	} {
		if got := told(c.list); got != c.want {
			t.Errorf("%s: %s, want %s", c.what, got, c.want)
		}
		var back List
		if b, err := json.Marshal(c.list); err != nil || json.Unmarshal(b, &back) != nil || told(back) != c.want {
			t.Errorf("%s: stored as %s", c.what, told(back))
		}
	}
}

func TestTheTurnAtATimeIsTheLastThatBeganByThen(t *testing.T) {
	var l List
	for i := range 6 {
		l = l.Begins(at(i*10)).Ends(at(i*10+5), Usual, "", at(i*10))
	}
	l = l.Begins(at(60))
	if len(l) != 4 {
		t.Fatalf("%d turns are kept", len(l))
	}
	for sec, want := range map[int]string{41: "40 true", 46: "40 false", 50: "50 true", 55: "50 true", 70: "60 true"} {
		got, ran := l.At(at(sec))
		if s := fmt.Sprint(got.Began.Sub(noon).Seconds(), ran); s != want {
			t.Errorf("at %d: %s, want %s", sec, s, want)
		}
	}
	if got, ran := l.At(at(1)); ran || got != (Turn{}) {
		t.Errorf("before all that is kept: %+v, %v", got, ran)
	}
}

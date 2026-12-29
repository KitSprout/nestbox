package plan_test

import (
	"testing"
	"time"

	. "nestbox/internal/inbox/plan"
	"nestbox/internal/schedule"
)

// Whatever is begun again and again with nothing told to have come of it ends by itself.
func TestNothingIsBegunWithoutEnd(t *testing.T) {
	for name, c := range map[string]struct {
		in    func() Input
		tries func(Plan) (Kind, string, []string)
	}{
		"a delivery": {func() Input { return world(table{"way": "automatic"}) }, nil},
		"a question": {func() Input { return world(table{"way": "ask_first"}) }, nil},
		"a new session": {func() Input { return world(table{"way": "automatic", "session": "git/new"}) }, func(p Plan) (Kind, string, []string) {
			if len(p.Openings) == 0 {
				return "", "", nil
			}
			return KindNew, "", p.Openings[0].Messages
		}},
		"a notice at once": {func() Input {
			in := world()
			in.Notices.Inbox = Notice{Automatic: true, ShowIn: "git/3"}
			return in
		}, nil},
		"a notice at a time": {func() Input {
			in := world()
			in.Notices.Inbox = Notice{Scheduled: true, ShowIn: "git/3", Timing: schedule.Schedule{At: []int{12 * 60}}, Since: noon.Add(-time.Hour)}
			return in
		}, nil},
	} {
		in := c.in()
		in.WaitingAfter = 0
		to := "git/3"
		if c.tries != nil || in.Notices.Inbox.ShowIn != "" {
			to = ""
		}
		in.Messages = []Message{msg("m", to, noon.Add(-time.Minute))}
		var at []time.Duration
		for in.Now = noon; in.Now.Before(noon.AddDate(0, 0, 1)); in.Now = in.Now.Add(10 * time.Second) {
			p := New(in).Plan()
			kind, session, what := Kind(""), "", []string(nil)
			if c.tries != nil {
				kind, session, what = c.tries(p)
			} else if len(p.Lines) > 0 {
				kind, session, what = p.Lines[0].Kind, p.Lines[0].Session, p.Lines[0].Tries()
			}
			for _, w := range what {
				at = append(at, in.Now.Sub(noon))
				times := 1
				for i, x := range in.Tried {
					if x.What == w {
						if !x.Over(in.Now, in.Waits.Retry) {
							times = x.Times + 1
						}
						in.Tried = append(in.Tried[:i:i], in.Tried[i+1:]...)
						break
					}
				}
				in.Tried = append(in.Tried, Tried{Kind: kind, What: w, Session: session, Times: times, At: in.Now})
			}
		}
		if len(at) < 2 || len(at) > 7 || at[1] < time.Minute || len(at) > 2 && at[2] < 4*at[1] { // a notice's time has passed by then
			t.Errorf("%s: begun %d times, at %v", name, len(at), at)
		}
	}
}

func TestATryOfAnotherTimeOrSessionHoldsNothingBack(t *testing.T) {
	in := world(table{"way": "automatic"})
	in.Messages = []Message{msg("m", "git/3", noon)}
	for name, c := range map[string]struct {
		tried Tried
		line  bool
	}{
		"just now":              {Tried{KindDelivery, "m", "git/3", 1, noon.Add(-59 * time.Second)}, false},
		"a while ago":           {Tried{KindDelivery, "m", "git/3", 1, noon.Add(-time.Minute)}, true},
		"twice":                 {Tried{KindDelivery, "m", "git/3", 2, noon.Add(-3 * time.Minute)}, false},
		"too often":             {Tried{KindDelivery, "m", "git/3", 9, noon.AddDate(-1, 0, 0)}, false},
		"the clock is set back": {Tried{KindDelivery, "m", "git/3", 1, noon.AddDate(1, 0, 0)}, true},
		"another session":       {Tried{KindDelivery, "m", "git/1", 9, noon}, true},
		"another kind":          {Tried{KindQuestion, "m", "git/3", 9, noon}, true},
	} {
		in.Tried = []Tried{c.tried}
		if got := len(New(in).Plan().Lines) == 1; got != c.line {
			t.Errorf("%s: a line: %v", name, got)
		}
	}
	in.Tried = []Tried{{KindDelivery, "m", "git/3", 9, noon}}
	in.Messages = append(in.Messages, msg("new", "git/3", noon))
	want(t, "with another beside it", lines(New(in).Plan()), "delivery git/3: m new")
}

package ways

import (
	"testing"
	"time"

	"nestbox/internal/core/reach"
)

var noon = time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)

// at is how a session answers that takes everything, with its hook gone for long.
func at(a reach.Ask, change func(*Session)) reach.Answer {
	s := Session{Version: "2.1.0", Takes: true, Socket: "/s", Waits: Waits{Wake: 30 * time.Second, PassOver: 24 * time.Hour, Retry: time.Minute, Socket: 3 * time.Second}}
	if change != nil {
		change(&s)
	}
	a.Now = noon
	return s.Can(a)
}

func lacks(tried time.Time) Ability { return Ability{No: true, Tried: tried} }

func TestTheWayIntoASession(t *testing.T) {
	t.Parallel()
	delivery, question := reach.Ask{Kind: reach.Delivery}, reach.Ask{Kind: reach.Question}
	hook := func(s *Session) { s.Hook = true }
	yes := func(a reach.Answer) reach.Answer { a.Version, a.May, a.Ready = "2.1.0", true, true; return a }
	for name, c := range map[string]struct {
		ask    reach.Ask
		change func(*Session)
		want   reach.Answer
	}{
		"by the hook":           {delivery, hook, yes(reach.Answer{Unseen: true})},
		"by the socket":         {delivery, nil, yes(reach.Answer{})},
		"its hook just gone":    {delivery, func(s *Session) { s.HookGone = noon.Add(-10 * time.Second) }, reach.Answer{Version: "2.1.0", May: true, Unseen: true, At: noon.Add(20 * time.Second)}},
		"no socket":             {delivery, func(s *Session) { s.Socket = "" }, reach.Answer{Version: "2.1.0", May: true, At: noon.Add(time.Minute)}},
		"takes no line":         {delivery, func(s *Session) { s.Takes = false }, reach.Answer{Version: "2.1.0", Why: reach.NoWay, Ready: true}},
		"takes a wake":          {delivery, func(s *Session) { s.Takes, s.Hook = false, true }, yes(reach.Answer{Unseen: true})},
		"kept out with a hook":  {delivery, func(s *Session) { s.Closed, s.Hook = true, true }, reach.Answer{Version: "2.1.0", Why: reach.KeptOut, Ready: true, Unseen: true}},
		"a socket that refused": {reach.Ask{Kind: reach.Delivery, Shut: true}, nil, reach.Answer{Version: "2.1.0", Why: reach.PassedBy, Ready: true}},
		"a hook beside it":      {reach.Ask{Kind: reach.Delivery, Shut: true}, hook, yes(reach.Answer{Unseen: true})},
		// One session at a time tries what the version counts as without, once a day.
		"wakes were lost a day ago":   {delivery, func(s *Session) { s.Hook, s.Wake = true, lacks(noon.AddDate(0, 0, -1)) }, yes(reach.Answer{Unseen: true, Trial: true})},
		"wakes were lost an hour ago": {delivery, func(s *Session) { s.Hook, s.Wake = true, lacks(noon.Add(-time.Hour)) }, yes(reach.Answer{Look: noon.Add(23 * time.Hour)})},
		"lines were lost a day ago":   {delivery, func(s *Session) { s.Line = lacks(noon.AddDate(0, 0, -1)) }, yes(reach.Answer{Why: reach.NoVersion, Trial: true})},
		"lines were lost an hour ago": {delivery, func(s *Session) { s.Line = lacks(noon.Add(-time.Hour)) }, reach.Answer{Version: "2.1.0", Why: reach.NoVersion, Trial: true, Ready: true, Look: noon.Add(23 * time.Hour)}},
		// That its mode denies the question is told also where its version counts for the reason.
		"denied":                    {question, func(s *Session) { s.DontAsk = true }, reach.Answer{Version: "2.1.0", Why: reach.Denied, Ready: true, Denied: true}},
		"denied, and takes no line": {question, func(s *Session) { s.DontAsk, s.Line = true, lacks(noon.AddDate(0, 0, -1)) }, reach.Answer{Version: "2.1.0", Why: reach.NoVersion, Trial: true, Ready: true, Denied: true}},
		// A session that had no turn yet.
		"first, its hook waits":        {reach.Ask{First: true, Since: noon}, hook, yes(reach.Answer{Unseen: true, Blind: true})},
		"first, before its hook comes": {reach.Ask{First: true, Since: noon.Add(-10 * time.Second)}, nil, reach.Answer{Version: "2.1.0", May: true, Unseen: true, Blind: true, At: noon.Add(20 * time.Second)}},
		"first, no hook came":          {reach.Ask{First: true, Since: noon.Add(-time.Minute)}, nil, yes(reach.Answer{})},
		"first, no socket yet":         {reach.Ask{First: true, Since: noon.Add(-time.Minute)}, func(s *Session) { s.Socket = "" }, reach.Answer{Version: "2.1.0", May: true, At: noon.Add(3 * time.Second)}},
		"first, after a lost wake":     {reach.Ask{First: true, Again: true, Since: noon}, hook, yes(reach.Answer{})},
	} {
		if got := at(c.ask, c.change); got != c.want {
			t.Errorf("%s:\n%+v\nwant\n%+v", name, got, c.want)
		}
	}
}

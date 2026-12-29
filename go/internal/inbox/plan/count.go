package plan

import "nestbox/internal/inbox/items"

// NewSessions is how many new sessions are in the turn of their messages, and how many
// messages wait until one is opened for them.
func (p *Planner) NewSessions() (working, waiting int) {
	for _, m := range p.in.Messages {
		if _, under := p.deliver[m.ID]; under {
			continue
		}
		if d := p.decisions[m.ID]; d.Next != nil && d.Next.Action == NewSession {
			waiting++
		}
	}
	return p.working, waiting
}

// ItemsWithoutSession is how many items of the delivery lists bring messages in and
// name no session: what is sent to a folder alone waits all the same.
func (in Input) ItemsWithoutSession() int {
	n := 0
	count := func(l List) {
		for _, it := range l.Items {
			if it.Way != items.Manual && !it.Session.Named() {
				n++
			}
		}
	}
	count(in.Default)
	for _, l := range in.Lists {
		count(l)
	}
	return n
}

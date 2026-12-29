package plan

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

// ItemsWithoutSession is how many items of the delivery lists name a session that is
// archived, gone or never was: they bring nothing in until they name another.
func (p *Planner) ItemsWithoutSession() int {
	n := 0
	count := func(l List) {
		for _, it := range l.Items {
			if it.Session.Address != "" && p.gone(it.Session.Address) {
				n++
			}
		}
	}
	count(p.in.Default)
	for _, l := range p.in.Lists {
		count(l)
	}
	return n
}

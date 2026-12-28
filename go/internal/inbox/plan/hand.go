package plan

// hand plans the hand-over to the extensions: the items of one go in order, one
// after the other, and one that is tried again later holds back those behind it.
func (p *Planner) hand() {
	rows := map[string]Row{}
	for _, r := range p.in.Rows {
		if r.Kind == KindItem {
			rows[r.Message] = r
		}
	}
	busy := len(p.in.Handing.Running)
	seen := map[string]bool{}
	for _, m := range p.msgs {
		if m.Extension == "" || m.Read {
			continue
		}
		step := &Step{Action: Queued}
		next := rows[m.ID].Next
		switch first := !seen[m.Extension] && p.in.Handing.Running[m.Extension] == ""; {
		case first && next.After(p.in.Now):
			step = &Step{Action: Retry, At: next}
			p.look(next)
		case first && busy < p.in.Handing.Parallel:
			p.plan.Hand = append(p.plan.Hand, m.ID)
			busy++
		}
		seen[m.Extension] = true
		if !p.other(m.Account) {
			p.decisions[m.ID] = p.waitedItem(m, step)
		}
	}
}

func (p *Planner) waitedItem(m Message, s *Step) Decision {
	d := p.waited(m, Decision{Item: -1, Next: s})
	d.Unclaimed = "" // it is its extension's
	return d
}

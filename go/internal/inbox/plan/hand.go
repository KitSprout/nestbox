package plan

// handed is how far the messages of one extension are, for a plan.
type handed struct {
	programs, channel int  // how many are with it
	held              bool // one that goes first waits
	heldAsked         bool // the same of those that it asks for
}

// hand plans the hand-over to the extensions. The messages of one go in order: one after the
// other to its program, as many at a time as it may have over its channel; one that is tried
// again later holds back those behind it, and one that the extension could not take before
// until it has. Those that its own program asks for have an order of their own, since nobody
// knows when it does.
func (p *Planner) hand() {
	rows := map[string]Row{}
	for _, r := range p.in.Rows {
		if r.Kind == KindItem {
			rows[r.Message] = r
		}
	}
	busy, of := 0, map[string]*handed{}
	to := func(extension string) *handed {
		if of[extension] == nil {
			of[extension] = &handed{}
		}
		return of[extension]
	}
	for item, way := range p.in.Handing.With {
		switch way {
		case ByProgram:
			busy++
			to(item.Extension).programs++
		case ByChannel:
			to(item.Extension).channel++
		}
	}
	p.plan.Asked = map[string][]string{}
	for _, m := range p.msgs {
		if m.Extension == "" || m.Read {
			continue
		}
		step, row, x := &Step{Action: Queued}, rows[m.ID], to(m.Extension)
		way, with := p.in.Handing.With[Item{m.Extension, m.ID}]
		held := &x.held
		if m.Way == WhenAsked {
			held = &x.heldAsked
		}
		switch {
		case with && way != WhenAsked:
			*held = *held || row.PutOff
		case m.Way == NoWay || *held:
		case row.Next.After(p.in.Now):
			step, *held = &Step{Action: Retry, At: row.Next}, true
			p.look(row.Next)
		case m.Way == WhenAsked:
			p.plan.Asked[m.Extension] = append(p.plan.Asked[m.Extension], m.ID)
			*held = row.PutOff
		case m.Way == ByChannel && x.programs == 0 && x.channel < p.in.Handing.Room[m.Extension]:
			p.plan.Hand = append(p.plan.Hand, m.ID)
			x.channel++
			*held = row.PutOff
		case m.Way == ByProgram && x.programs+x.channel == 0 && busy < p.in.Handing.Parallel:
			p.plan.Hand = append(p.plan.Hand, m.ID)
			x.programs++
			busy++
		default: // what follows waits behind it
			*held = true
		}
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

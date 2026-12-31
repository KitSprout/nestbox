package handover

import (
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/installed"
	"nestbox/internal/extform"
	"nestbox/internal/manifest"
	"nestbox/internal/manifest/ack"
	"nestbox/internal/manifest/envelope"
)

// Extensions is the part of the Side that the installed extensions give.
type Extensions struct{ Extensions installed.Extensions }

func (x Extensions) Taking(name string) (installed.Taking, bool) { return x.Extensions.Taking(name) }

func (x Extensions) Carry(t Task, done func(extform.Outcome)) bool {
	return x.Extensions.Carry(t.Extension, t.ID, func(int) (envelope.Envelope, error) { return t.Item.Envelope(), nil }, func(m *manifest.Manifest) time.Duration {
		_, limit, _ := t.entry(m)
		return limit
	}, done)
}

func (x Extensions) Fresh(then func()) { x.Extensions.Fresh("", then) }

func (x Extensions) AcknowledgedBy(take func(name, id string, said ack.Said) (bool, error)) {
	x.Extensions.AcknowledgedBy(take)
}

// Follow has the service follow what the extensions tell: that one's channel is open, and
// that its program asks for items.
func (s *Service) Follow() {
	s.c.On(core.OnNotify(installed.NotifyOpened, core.Act, func(v any) {
		name, _ := v.(string)
		s.Opened(name)
	}))
	core.Extensions(s.c).PolledBy(s.Poll)
}

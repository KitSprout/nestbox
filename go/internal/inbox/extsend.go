package inbox

// Messages from extensions. An installed extension whose manifest has messages sends with
// the credential it was given at install: who it is comes from the credential, never from
// its own claim. It reaches the folders the user chose for it and their sessions, the
// session whose reply it answers, and an open session that called one of its tools. What it
// asks is answered by package program.

import (
	"slices"

	"nestbox/internal/core/installed"
	"nestbox/internal/extform"
)

// OpDelivery and its forms are of the package that the command line shares.
const OpDelivery = extform.OpDelivery

type (
	DeliveryArgs  = extform.DeliveryArgs
	DeliveryEdit  = extform.DeliveryEdit
	DeliveryReply = extform.DeliveryReply
	DeliveryShown = extform.DeliveryShown
	DeliveryWay   = extform.DeliveryWay
)

func (m *Module) onExtensionCalled(data any) {
	c, ok := data.(installed.Called)
	if !ok || c.Extension == "" || c.Session == "" || slices.Contains(m.called[c.Extension], c.Session) {
		return
	}
	m.called[c.Extension] = append(m.called[c.Extension], c.Session)
}

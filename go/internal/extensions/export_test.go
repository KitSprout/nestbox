package extensions

import (
	"nestbox/internal/core"
	"nestbox/internal/events"
)

// TellFormer leaves the event of a name that a nestbox before left open, for a version
// that waited.
func TellFormer(c core.Core, extension string) {
	c.Emit(codeNameClash, events.Occurrence{Key: c.Host(), Fields: map[string]string{"extension": extension, "version": "0.6.0"}})
}

// StopService stops the background service of the extension name as a change of it does.
func (m *Module) StopService(name string, done func(error)) { m.services.StopService(name, done) }

// Quiet is what a change of it waits for then.
func (m *Module) Quiet(name string, done func(error)) { m.services.Quiet(name, done) }

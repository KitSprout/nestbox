package extensions

// StopService stops the background service of the extension name as a change of it does.
func (m *Module) StopService(name string, done func(error)) { m.services.StopService(name, done) }

// Quiet is what a change of it waits for then.
func (m *Module) Quiet(name string, done func(error)) { m.services.Quiet(name, done) }

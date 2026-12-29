package backup

// WithBeforeRetain runs f in the retention worker of the sweep before it
// looks at the destination.
func WithBeforeRetain(f func()) Option { return func(m *Module) { m.beforeRetain = f } }

// WithAtRestore runs f at each point of a restore's worker (applyRestore).
func WithAtRestore(f func(point string)) Option { return func(m *Module) { m.atRestore = f } }

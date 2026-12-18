package backup

// WithBeforeRetain runs f in the retention worker of the sweep before it
// looks at the destination.
func WithBeforeRetain(f func()) Option { return func(m *Module) { m.beforeRetain = f } }

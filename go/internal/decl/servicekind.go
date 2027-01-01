package decl

// ServiceKind is one kind of service, a process that the keeper holds. What
// only some kinds have is asked of it, never of a service's name; what every
// kind has (a launch spec, restart delays, holds) is not said here.
type ServiceKind struct {
	Name string // the kind's name in every message about a service of it
	Doc  string // what a service of it runs, in one sentence
	// Sessions says that sessions of the user run in it, so that a hook or a
	// tool of one is placed by its process.
	Sessions bool
	// Online says that it is judged online or not.
	Online bool
	// Idle says that it can be busy or idle, so that an action can wait until
	// it is idle.
	Idle bool
	// ClaudeCode says that its program is Claude Code, of a version that
	// nestbox chose.
	ClaudeCode bool
	// SpecAtOnce says that a changed launch spec replaces the running service at
	// once; the module that owns the kind says when nothing of the service's own
	// changed. Without it the core holds the spec aside until the service's next
	// restart or start, and looks again when its process ends.
	SpecAtOnce bool
	// StatusField is the host's field of the status that has, under "services", a
	// row for each service of the kind; "" for one whose services are the folders'
	// rows.
	StatusField string
}

// The questions a caller asks of a service's kind: each says for a kind whether
// its services are among those the caller means.

func HoldsSessions(k ServiceKind) bool  { return k.Sessions }
func JudgedOnline(k ServiceKind) bool   { return k.Online }
func RunsClaudeCode(k ServiceKind) bool { return k.ClaudeCode }

// OfKind is the question for the services of one kind alone, asked by the
// module that owns the kind.
func OfKind(name string) func(ServiceKind) bool {
	return func(k ServiceKind) bool { return k.Name == name }
}

// ServiceKinds are the declared kinds of service by their names.
type ServiceKinds map[string]ServiceKind

// ServiceKindsOf collects the kinds of service that decls declare.
func ServiceKindsOf(decls []*Decl) ServiceKinds {
	out := ServiceKinds{}
	for _, d := range decls {
		for _, k := range d.serviceKinds {
			out[k.Name] = k
		}
	}
	return out
}

// Is reports whether the kind of this name is declared and which says yes to it.
func (ks ServiceKinds) Is(name string, which func(ServiceKind) bool) bool {
	k, ok := ks[name]
	return ok && which(k)
}

// Are is Is for one question, asked of many services by the names of their kinds.
func (ks ServiceKinds) Are(which func(ServiceKind) bool) func(name string) bool {
	return func(name string) bool { return ks.Is(name, which) }
}

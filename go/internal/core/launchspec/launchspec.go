// Package launchspec is the one way to a service's launch spec, for every kind of
// service: the draft that the modules fill in, in the order they start, and what
// it waits for as long as it cannot be built.
package launchspec

import (
	"time"

	"nestbox/internal/core/keeperlink"
	"nestbox/internal/decl"
	"nestbox/internal/ipc"
)

// Retry is how soon a launch spec that cannot be built is tried again, unless what
// it waits for is reported done before.
//
//nestbox:fixed spec_retry
const Retry = 30 * time.Second

// What a launch spec waits for: the reason of the service's state `starting`.
const (
	WaitsForClaude      = "claude_unavailable"  // a usable Claude Code; only of a kind whose program that is
	WaitsForEnvironment = "waiting_environment" // the environment that services inherit
	WaitsForPreparation = "waiting_preparation" // an extension that is not ready to run
	WaitsForSettings    = "waiting_settings"    // a copy of the settings in force, or the service's settings file
)

// NoExecutable is Missing where no module gave the program.
const NoExecutable = "no executable"

// Draft is one service's launch spec while the modules fill it in. It begins with
// the environment that services inherit, where that is known. A module that cannot
// give its part yet says so (WaitFor); the keeper then keeps the spec it holds
// (Running), so one that is not ready never stops a service. Running is nil when
// the keeper holds none.
type Draft struct {
	ipc.LaunchSpec
	// Missing says in words what cannot be given yet, "" when nothing is, and
	// Reason what that is, one of the WaitsFor codes. Missing alone is of Claude
	// Code.
	Missing, Reason string
	Running         *ipc.LaunchSpec
	// Sending says the spec being built goes to the keeper if it differs
	// from the one held: the keeper holds none, the service is not running, or
	// a restart or an apply is being carried out for it. A module that puts a
	// file in place for its part of the spec does it then, and only then;
	// otherwise the running service's files stay as they are.
	Sending bool
	// KeepsEnvironment says whether the Claude Code of Exe can keep a
	// service's environment without a first session; nil while it is not
	// known. The module that gives Exe sets it.
	KeepsEnvironment *bool
	// Keep has the keeper keep the spec it holds, whatever a new one would be. It
	// is for a kind whose changed spec is sent at once (decl.ServiceKind): nothing
	// of the service's own changed, and an environment that did restarts nothing.
	Keep bool
	// Outdated says that the service itself changed since the spec the keeper holds
	// was built: a service that does not run waits for the new one and is not
	// started from the old.
	Outdated bool
	// Taken, when not nil, is called when the built spec goes to the keeper.
	Taken func()
}

// WaitFor says that the spec cannot be built yet, for one of the WaitsFor codes,
// and in words for the log. What was said first stays.
func (d *Draft) WaitFor(reason, missing string) {
	if d.Missing == "" {
		d.Reason, d.Missing = reason, missing
	}
}

// Ready reports whether the spec was built.
func (d *Draft) Ready() bool { return !d.Keep && d.Missing == "" }

type part struct {
	of func(decl.ServiceKind) bool
	fn func(ipc.Service, *Draft)
}

// Builder builds the launch specs from the parts that the modules contribute.
type Builder struct {
	parts []part
	lists []func() []ipc.Service
}

// Add adds a module's part of the specs of the services whose kind of answers yes to.
func (b *Builder) Add(of func(decl.ServiceKind) bool, fn func(ipc.Service, *Draft)) {
	b.parts = append(b.parts, part{of, fn})
}

// AddServices adds the services that a module has beside the folders'.
func (b *Builder) AddServices(fn func() []ipc.Service) { b.lists = append(b.lists, fn) }

// Services lists the services that are no folder's.
func (b *Builder) Services() []ipc.Service {
	var out []ipc.Service
	for _, fn := range b.lists {
		out = append(out, fn()...)
	}
	return out
}

// Build fills d in for a service of kind. run runs one part, so that a panic in it
// is the part's alone.
func (b *Builder) Build(d *Draft, kind decl.ServiceKind, run func(func())) {
	of := d.Service
	d.Restart, d.StopGrace = ipc.DefaultRestart(), ipc.Duration(ipc.StopGrace)
	for _, p := range b.parts {
		if p.of(kind) {
			run(func() { p.fn(of, d) })
		}
	}
	switch {
	case d.Keep && d.Running != nil:
		d.Missing, d.Reason = "", ""
		return
	case d.Missing == "" && d.Exe == "":
		d.Missing = NoExecutable
	}
	d.Keep = false
	if d.Missing != "" {
		if d.Reason == "" && kind.ClaudeCode {
			d.Reason = WaitsForClaude
		}
		return
	}
	d.Service = of
	d.Env = keeperlink.SortedEnv(d.Env)
	d.LaunchSpec = d.WithID()
}

// Package launchspec is the one way to a service's launch spec, for every kind of
// service: the draft that the modules fill in, in the order they start, and what
// it waits for as long as it cannot be built.
package launchspec

import (
	"time"

	"nestbox/internal/core/keeperlink"
	"nestbox/internal/decl"
	"nestbox/internal/ipc"
	"nestbox/internal/settings"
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
	WaitsForSettings    = "waiting_settings"    // a copy of the settings in force, the service's settings file, or what its Claude Code can do of what they ask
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
	// Settings are those the spec is built from: the ones in force or, for a
	// comparison, those that a change would bring.
	Settings *settings.Set
	// Comparing says that the spec is built only to be held against another
	// (Reached). A part then writes nothing, starts nothing and has nothing read
	// again, but for what a Claude Code version can do, which any question about it
	// may have found out; it gives all that it can: what is not known counts as the same on both
	// sides, unless it depends on the settings, and then the part says so (WaitFor).
	Comparing bool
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
	// ClaudeVersion is the version of the Claude Code that Exe is, by which what it
	// can do is asked. The module that gives Exe sets it.
	ClaudeVersion string
	// Keep has the keeper keep the spec it holds, whatever a new one would be. It
	// is for a kind whose changed spec is sent at once (decl.ServiceKind): nothing
	// of the service's own changed, and an environment that did restarts nothing. In a
	// comparison it says that no setting changes what the service starts with.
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

// Reached is a service that starts otherwise with other settings, or may.
type Reached struct {
	Service ipc.Service
	// Restarts says that it has to restart to take them: it runs with what it
	// started with, or is about to. Enabled says that it is to run at all.
	Restarts, Enabled bool
	// Runs says that it runs with that already, as after a change that was undone
	// before the service restarted for it.
	Runs bool
	// Unsure is why it cannot be told now whether it starts otherwise, "" where it
	// surely does.
	Unsure string
}

// Differ says whether two drafts of a service that were built for a comparison start
// it otherwise, or why that cannot be told now. What both wait for is the same in
// both and hides nothing else.
func Differ(a, b *Draft) (differs bool, unsure string) {
	switch {
	case a.Keep && b.Keep:
		return false, ""
	case a.Missing != b.Missing && a.Missing != "":
		return false, a.Missing
	case a.Missing != b.Missing:
		return false, b.Missing
	}
	return a.WithID().SpecID != b.WithID().SpecID, ""
}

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
	case d.Keep && (d.Running != nil || d.Comparing):
		d.Missing, d.Reason = "", ""
		return
	case d.Missing == "" && d.Exe == "":
		d.Missing = NoExecutable
	}
	d.Keep = false
	d.Service, d.Env = of, keeperlink.SortedEnv(d.Env)
	if d.Missing != "" {
		if d.Reason == "" && kind.ClaudeCode {
			d.Reason = WaitsForClaude
		}
		return
	}
	d.LaunchSpec = d.WithID()
}

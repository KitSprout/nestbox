package coretest

import (
	"strings"
	"sync"

	"nestbox/internal/core"
	"nestbox/internal/decl"
	"nestbox/internal/fakeclaude"
)

// SignalLog is a module that records the hook signals of the events it
// subscribes to, in the order the warden hands them out, so a test of the
// hook program can see what reached the warden's subscribers.
type SignalLog struct {
	events []string
	mu     sync.Mutex
	got    []core.Signal
}

// NewSignalLog subscribes to each of events.
func NewSignalLog(events ...string) *SignalLog { return &SignalLog{events: events} }

func (s *SignalLog) Name() string       { return "signal_log" }
func (s *SignalLog) Declare(*decl.Decl) {}
func (s *SignalLog) Start(c core.Core) error {
	for _, ev := range s.events {
		c.On(core.OnSignal(ev, core.Observe, func(sig core.Signal) {
			s.mu.Lock()
			s.got = append(s.got, sig)
			s.mu.Unlock()
		}))
	}
	return nil
}

// Got lists the signals recorded so far.
func (s *SignalLog) Got() []core.Signal {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]core.Signal(nil), s.got...)
}

// Launcher is a module that gives every folder a launch spec running exe,
// so the fake keeper starts a service for each and the warden knows its pid.
func Launcher(exe string) core.Module { return launcher(exe) }

type launcher string

func (l launcher) Name() string       { return "launcher" }
func (l launcher) Declare(*decl.Decl) {}
func (l launcher) Start(c core.Core) error {
	c.Contribute(core.SpecPart(func(folder string, d *core.SpecDraft) {
		d.Exe, d.Cwd, d.Args = string(l), "/srv/"+folder, []string{"remote-control", "--name", folder}
	}))
	return nil
}

// Woken is a prompt by which a hook that wrote said wakes its session, in Claude Code's
// words.
func Woken(said string) string {
	for _, s := range fakeclaude.Samples() {
		if s.Name == "hook_feedback" {
			return strings.NewReplacer("{{command}}", "Stop", "{{text}}", said).Replace(s.Text)
		}
	}
	panic("no sample of it")
}

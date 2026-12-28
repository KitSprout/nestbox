package serverholder

import (
	"nestbox/internal/core/facts"
	"nestbox/internal/ipc"
)

// Servers is how the server of a folder is asked about and ordered, whoever holds it.
// The warden's loop alone uses it.
type Servers struct {
	facts  *facts.Facts
	keeper Keeper
	other  Other // nil: the keeper holds every server
	held   func(ipc.Service) bool
	first  func() bool
	// asked is what another holder was asked of a server and has not told of yet.
	asked map[string]request
	// open: this warden has said its hello. Until then another holder is asked for
	// nothing, as the keeper is, and what was asked waits in early.
	open  bool
	early []func()
	// post runs a function in the warden's loop.
	post func(func())
}

type request int

const (
	toStart request = iota + 1
	toStop
)

// OfKeeper reports whether the keeper holds the folder's server. Only what a switch of
// versions and a trial do to the keeper's own services depends on it.
func (s *Servers) OfKeeper(folder string) bool { return s.other == nil || !s.other.Holds(folder) }

// KeeperIdle reports whether every enabled folder whose server the keeper holds is
// idle, so that the keeper can end, and its services with it, without cutting a turn.
func (s *Servers) KeeperIdle() bool {
	for _, folder := range s.facts.Folders() {
		if en, _ := s.facts.Enabled(folder); en && s.OfKeeper(folder) && s.facts.Busy(ipc.Folder(folder)) {
			return false
		}
	}
	return true
}

// State is the last that the holder told of the server: its state and its process.
// False while it has told nothing.
func (s *Servers) State(folder string) (ipc.ServiceProc, bool) {
	return s.facts.Service(ipc.Folder(folder))
}

// StateOf is State, and SpecOf Spec, for a service of any kind, for what goes over
// several of them.
func (s *Servers) StateOf(of ipc.Service) (ipc.ServiceProc, bool) { return s.facts.Service(of) }
func (s *Servers) SpecOf(of ipc.Service) (ipc.LaunchSpec, bool)   { return s.facts.Spec(of) }

// Spec is the launch spec that the server runs with, or starts with next: its program,
// its environment, its options with its settings file. False while there is none.
func (s *Servers) Spec(folder string) (ipc.LaunchSpec, bool) { return s.facts.Spec(ipc.Folder(folder)) }

// SpecID is the id of that spec, "" while there is none.
func (s *Servers) SpecID(folder string) string { return s.facts.SpecID(ipc.Folder(folder)) }

// Start has the server started if it does not run, unless the folder is disabled or
// held, or has no launch spec yet.
func (s *Servers) Start(folder string) {
	spec, has := s.spec(folder)
	switch {
	case s.OfKeeper(folder):
		s.keeper.Start(spec) // it knows the holds
	case s.waits(func() { s.Start(folder) }):
	case has && !s.runs(folder) && s.may(folder) && !s.first():
		s.start(spec)
	}
}

// Stop has the server end as a normal stop does. What keeps it from starting again is
// a hold, which is placed first.
func (s *Servers) Stop(folder string) {
	switch {
	case s.OfKeeper(folder):
		s.keeper.Stop(folder)
	case s.waits(func() { s.Stop(folder) }):
	case s.runs(folder) && s.asked[folder] != toStop:
		s.asked[folder] = toStop
		s.other.Stop(folder)
	}
}

// Restart has the server started anew with the spec it has. One that is disabled or
// held ends and is not started.
func (s *Servers) Restart(folder string) {
	spec, _ := s.spec(folder)
	switch {
	case s.OfKeeper(folder):
		s.keeper.Restart(spec)
	case s.waits(func() { s.Restart(folder) }):
	case !s.runs(folder):
		s.Start(folder)
	default:
		s.replace(spec)
	}
}

// Output gives done what the server printed, once.
func (s *Servers) Output(folder string, done func(Output)) {
	if s.OfKeeper(folder) {
		s.keeper.Output(folder, done)
		return
	}
	s.other.Output(folder, func(out Output) { s.post(func() { done(out) }) })
}

// waits reports whether nothing is asked of another holder yet; do then follows once
// it is.
func (s *Servers) waits(do func()) bool {
	if !s.open {
		s.early = append(s.early, do)
	}
	return !s.open
}

func (s *Servers) spec(folder string) (ipc.LaunchSpec, bool) {
	spec, has := s.Spec(folder)
	spec.Service = ipc.Folder(folder)
	return spec, has
}

// may reports whether nothing keeps the server of another holder off: the folder is
// enabled, and no hold is on it.
func (s *Servers) may(folder string) bool {
	enabled, _ := s.facts.Enabled(folder)
	return enabled && !s.held(ipc.Folder(folder))
}

// runs reports whether another holder runs the server, or is about to: it was asked to,
// or starts one again that ended by itself.
func (s *Servers) runs(folder string) bool {
	if s.asked[folder] == toStart {
		return true
	}
	p, told := s.State(folder)
	return told && p.State != ipc.StateStopped && p.State != ipc.StateHeld
}

func (s *Servers) start(spec ipc.LaunchSpec) {
	s.asked[spec.Name] = toStart
	s.other.Start(spec)
}

func (s *Servers) replace(spec ipc.LaunchSpec) {
	if !s.may(spec.Name) {
		s.Stop(spec.Name)
		return
	}
	if s.asked[spec.Name] != toStop { // else it is started once it has ended
		s.other.Restart(spec)
	}
}

// Desk is Servers with what the core alone does. Its orders name a service of any kind:
// one that is no folder's is the keeper's.
type Desk struct{ Servers }

// Options are what a Desk is given by the core.
type Options struct {
	Facts  *facts.Facts
	Keeper Keeper
	// Other holds the servers of some folders in the keeper's place; nil: of none.
	Other Other
	// Held reports whether a hold keeps the service from starting.
	Held func(ipc.Service) bool
	// First reports whether one service of the keeper's starts first, after a switch of
	// versions: until it is judged the servers of another holder are left as they are.
	First func() bool
	// Post runs a function in the warden's loop; any goroutine may call it.
	Post func(func())
}

// New is a Desk over the holders.
func New(o Options) *Desk {
	return &Desk{Servers{facts: o.Facts, keeper: o.Keeper, other: o.Other, held: o.Held, first: o.First, post: o.Post, asked: map[string]request{}}}
}

// Connect connects the holder beside the keeper and gives what it holds already.
func (d *Desk) Connect(tell func(ipc.ServiceProc)) []Held {
	if d.other == nil {
		return nil
	}
	return d.other.Connect(tell)
}

// Open says that this warden has said its hello, and asks what waited for it. It reports
// whether there is a holder beside the keeper, for which the desired state is looked at
// again.
func (d *Desk) Open() bool {
	early := d.early
	d.open, d.early = true, nil
	for _, do := range early {
		do()
	}
	return d.other != nil
}

// Told notes what the holder beside the keeper tells of a server. A stop that it was
// asked for is done once the server is stopped, a start once it is anything else: what
// it told before it was asked can arrive after. Told reports whether the server is its.
func (d *Desk) Told(p ipc.ServiceProc) bool {
	folder, ok := p.Service.Folder()
	if !ok || d.OfKeeper(folder) {
		return false
	}
	if stopped := p.State == ipc.StateStopped; stopped == (d.asked[folder] == toStop) {
		delete(d.asked, folder)
	}
	return true
}

// KeeperHolds reports whether the service is one of the keeper's: any that is no
// folder's is.
func (d *Desk) KeeperHolds(of ipc.Service) bool {
	folder, ok := of.Folder()
	return !ok || d.OfKeeper(folder)
}

// StopOf is Stop, RestartOf Restart and OutputOf Output for a service of any kind.
func (d *Desk) StopOf(of ipc.Service) {
	if folder, ok := of.Folder(); ok {
		d.Stop(folder)
		return
	}
	d.keeper.stop(of)
}

func (d *Desk) RestartOf(of ipc.Service) {
	if folder, ok := of.Folder(); ok {
		d.Restart(folder)
		return
	}
	d.keeper.restart(of)
}

func (d *Desk) OutputOf(of ipc.Service, done func(Output)) {
	if folder, ok := of.Folder(); ok {
		d.Output(folder, done)
		return
	}
	d.keeper.output(of, done)
}

// Parent reports whether the process pid is one whose children the servers are. Any
// goroutine may ask.
func (s *Servers) Parent(pid int) bool {
	return pid > 0 && (pid == s.keeper.Parent() || s.other != nil && pid == s.other.Parent())
}

// Want brings the servers of the holder beside the keeper to what the warden wants of
// them, as the keeper does with the desired state: one that may run is started from its
// spec, one whose spec is another now is replaced, and one of a folder that is
// disabled, or no longer listed, ends. A hold ends none that runs, but one that has ended
// by itself is not to be started again by its holder. The facts still have the specs of
// before. It reports false, and does nothing, before this warden's hello and while the
// first service after a switch is awaited.
func (d *Desk) Want(specs []ipc.LaunchSpec, gone []string) bool {
	if !d.open || d.first() {
		return false
	}
	for _, spec := range specs {
		enabled, _ := d.facts.Enabled(spec.Name)
		switch runs := d.runs(spec.Name); {
		case !runs && d.may(spec.Name):
			d.start(spec)
		case runs && !enabled, runs && !d.may(spec.Name) && d.ended(spec.Name):
			d.Stop(spec.Name)
		case runs && spec.SpecID != d.SpecID(spec.Name):
			d.replace(spec)
		}
	}
	for _, folder := range gone {
		d.Stop(folder)
	}
	return true
}

// ended reports whether the server ended by itself, and its holder is to start it again.
func (d *Desk) ended(folder string) bool {
	p, _ := d.State(folder)
	return p.State == ipc.StateExited || p.State == ipc.StateBackoff
}

package extensions

import (
	"slices"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/clock"
	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/decl"
	"nestbox/internal/extension"
	"nestbox/internal/fsx"
	"nestbox/internal/ipc"
	"nestbox/internal/logx"
	"nestbox/internal/manifest"
)

// updateWait is how long a service stopped for an update stays stopped when
// the update's end never comes (the command was interrupted): then it is
// started again.
const updateWait = 10 * time.Minute

// run is a run of a background service under way: its process, and when
// the warden heard it began.
type run struct {
	pid   int
	began time.Time
}

// wanted is what the keeper is to run for one extension's background service.
type wanted struct {
	spec *ipc.LaunchSpec // nil: none could be built now
	// keep: while none can be built, the spec the keeper holds stays; an
	// extension without a service any more has none.
	keep bool
	// held is why it is not to run: the reason of this module's hold; "" when
	// it is.
	held string
	// record is the digest of the extension's record the spec was built
	// from.
	record string
}

// The reasons of the holds on a background service. The user's choice ends them,
// or the end of the service: the extension is removed or has none any more.
const (
	holdOff        = "off"         // the user turned it off
	holdNotAllowed = "not_allowed" // its folder gained it, and the user has not allowed it yet
)

// heldFor is why the background service of x is not to run, and "" when it is.
// now is what it is held for, which stays where the extension does not say: its
// record does not read, or its manifest does not and nobody has allowed the
// service. A record that reads says by itself whether the user turned it off.
func heldFor(x *extension.Installed, now string) string {
	switch {
	case x.Dir == "": // the record does not read
		return now
	case x.Record.ServiceOff:
		return holdOff
	case x.ServiceHeld():
		return holdNotAllowed
	case x.Manifest == nil && now == holdNotAllowed && !x.Record.ServiceAsked:
		return now
	}
	return ""
}

// stopAgain is after how long a stop that the keeper did not take is sent again.
const stopAgain = 30 * time.Second

// services runs the extensions' background services under the keeper,
// beside the folders' services. It keeps, beside each extension's record,
// how its service stands and how its last run that ended by itself ended. The
// maps go by the extension's name.
type services struct {
	c      core.Core
	want   map[string]wanted
	notes  map[string]extension.ServiceNote
	runs   map[string]run // the run under way
	stable map[string]*core.Timer
	stops  map[string][]*core.Call // stops waiting for the end of a service
	// fresh are the extensions that changed: their newly built spec goes to
	// the keeper. Any other keeps the spec the keeper holds while its record is
	// the one that spec was built from, so that a change of a folder's
	// environment, or of another extension, restarts no service.
	fresh map[string]bool
	// updating are the services stopped for an update, until its end.
	updating map[string]*core.Timer
}

func newServices(c core.Core) *services {
	s := &services{c: c, want: map[string]wanted{}, notes: map[string]extension.ServiceNote{},
		runs: map[string]run{}, stable: map[string]*core.Timer{}, stops: map[string][]*core.Call{}, fresh: map[string]bool{},
		updating: map[string]*core.Timer{}}
	c.Contribute(core.ExtensionServices(s.desired))
	c.Handle(extension.OpServiceStop, s.stopOp)
	c.Handle(extension.OpServiceLines, s.linesOp)
	c.On(core.OnNotify(core.NotifyExtensionChanged, core.Act, func(v any) {
		name, _ := v.(string)
		s.changed(name)
	}))
	c.On(core.OnService(facts.FactService, decl.OfKind(ipc.KindExtension), core.Observe, s.state))
	c.On(core.OnService(facts.FactSpec, decl.RunsClaudeCode, core.Act, func(ch facts.Change) {
		if ch.New != nil && ch.Old == nil {
			s.look() // the first environment to run a service in
		}
	}))
	s.look()
	return s
}

// look builds every extension's service again and has the desired state
// sent when it differs.
func (s *services) look() {
	env, known := core.ServiceEnviron(s.c)
	host := manifest.ThisHost(s.c.Version())
	if known {
		host.LookPath = manifest.LookPathIn(env)
	}
	holds := s.c.Services().OwnHolds(ipc.KindExtension)
	held := map[string]string{}
	for _, h := range holds {
		held[h.Service.Name] = h.Reason
	}
	want := map[string]wanted{}
	for _, x := range extension.List(s.c.Layout(), host) {
		if x.Manifest != nil && x.Manifest.Service == nil {
			continue
		}
		w := wanted{keep: true, held: heldFor(x, held[x.Name]), record: extension.RecordDigest(s.c.Layout(), x.Name)}
		why := "no folder's service has an environment yet"
		if known {
			var spec ipc.LaunchSpec
			if spec, why = x.ServiceSpec(env); why == "" {
				if err := fsx.EnsureDir(s.c.Layout().ExtensionData(x.Name)); err != nil {
					why = err.Error()
				} else {
					w.spec = &spec
				}
			}
		}
		if why != "" {
			s.c.Log().Debug("extensions.service", "no launch spec for a background service yet", "extension", x.Name, "missing", why)
		}
		want[x.Name] = w
	}
	s.want = want
	s.hold(holds)
	s.c.Services().InvalidateSpecs()
}

// hold brings the holds in line with what is wanted; holds are those of before. A
// hold stops nothing that runs, so a service that is held now is stopped too;
// should the warden end before, state does it.
func (s *services) hold(holds []core.Hold) {
	for _, name := range sortedKeys(s.want) {
		why := s.want[name].held
		same := func(h core.Hold) bool { return h.Service.Name == name && h.Reason == why }
		if why != "" && !slices.ContainsFunc(holds, same) {
			s.c.Services().Hold(ipc.Extension(name), why)
			if sp, ok := s.c.Facts().Service(ipc.Extension(name)); ok && sp.State == ipc.StateRunning {
				s.stop(name)
			}
		}
	}
	for _, h := range holds {
		if s.want[h.Service.Name].held != h.Reason {
			s.c.Services().Release(h.Service, h.Reason)
		}
	}
}

// stop ends the run of a service that is held, and asks again while the keeper
// refuses: a run that goes on is not reported a second time.
func (s *services) stop(name string) {
	of := ipc.Extension(name)
	s.c.Services().Keeper(ipc.Message{Type: ipc.TypeStop, Service: of, Mode: ipc.StopGraceful}, func(ack ipc.Message) {
		if !ack.Refused() {
			return
		}
		s.c.At(s.c.Now().Add(stopAgain), core.Act, "extensions.service_stop_again", func() {
			if sp, ok := s.c.Facts().Service(of); ok && sp.State == ipc.StateRunning && s.want[name].held != "" {
				s.stop(name)
			}
		})
	})
}

// desired is the services' part of the keeper's desired state.
func (s *services) desired() []ipc.LaunchSpec {
	var specs []ipc.LaunchSpec
	for _, name := range sortedKeys(s.want) {
		w := s.want[name]
		held, has := s.c.Facts().Spec(ipc.Extension(name))
		n := s.note(name)
		spec := w.spec
		switch {
		case spec != nil && (s.fresh[name] || !has || n.Record != w.record):
			delete(s.fresh, name)
			if n.Record != w.record {
				n.Record = w.record
				s.keep(name, n)
			}
		case has && w.keep:
			spec = &held
		}
		if spec != nil {
			specs = append(specs, *spec)
		}
	}
	return specs
}

func sortedKeys(m map[string]wanted) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// changed follows an extension that was added, set, updated or removed: its
// service is built again, and the problem of its ends cleared; one that was
// on and runs the same spec is restarted, so that saving its settings
// restarts it and an update's stop ends.
func (s *services) changed(name string) {
	before, had := s.want[name]
	s.updating[name].Stop()
	delete(s.updating, name)
	s.fresh[name] = true
	s.look()
	now, has := s.want[name]
	if !has {
		delete(s.fresh, name)
		s.stable[name].Stop()
		delete(s.notes, name)
		delete(s.runs, name)
		delete(s.stable, name)
		return
	}
	// Its ends so far are those of what it was: the problem they made is
	// not shown again unless it keeps ending as it is now.
	if n := s.note(name); n.Ends > 0 {
		n.Ends = 0
		s.keep(name, n)
	}
	held, ok := s.c.Facts().Spec(ipc.Extension(name))
	if !had || before.held != "" || now.held != "" || now.spec == nil || !ok || held.SpecID != now.spec.SpecID {
		return // the desired state starts, stops or replaces it
	}
	s.c.Services().Keeper(ipc.Message{Type: ipc.TypeRestart, Service: ipc.Extension(name), Mode: ipc.StopGraceful}, nil)
}

// note is what is kept of the extension's service.
func (s *services) note(name string) extension.ServiceNote {
	n, ok := s.notes[name]
	if !ok {
		n = extension.ReadServiceNote(s.c.Layout(), name)
	}
	return n
}

func (s *services) keep(name string, n extension.ServiceNote) {
	s.notes[name] = n
	if err := extension.NoteService(s.c.Layout(), name, n); err != nil {
		s.c.Log().WarnErr("extensions.service", logx.Code(err, "file_write"), "a background service's state could not be recorded",
			"extension", name)
	}
}

// state follows the keeper's report of a background service.
func (s *services) state(ch facts.Change) {
	sp, ok := ch.New.(ipc.ServiceProc)
	name := ch.Service.Name
	if !ok {
		return
	}
	n := s.note(name)
	n.State, n.Since = sp.State, sp.Since
	if n.Since.IsZero() {
		n.Since = clock.Calendar(s.c.Now())
	}
	stable := time.Duration(ipc.DefaultRestart().StableAfter)
	switch sp.State {
	case ipc.StateRunning:
		if s.want[name].held != "" {
			s.stop(name) // it was started before the hold reached the keeper, or ran on without a warden
		}
		if r, ok := s.runs[name]; ok && r.pid == sp.PID {
			break // the same run, told again
		}
		s.runs[name] = run{pid: sp.PID, began: s.c.Now()}
		s.stable[name].Stop()
		s.stable[name] = s.c.At(s.c.Now().Add(stable), core.Act, "extensions.service_stable", func() { s.steady(name, sp.PID) })
	case ipc.StateExited:
		ended, had := s.runs[name]
		delete(s.runs, name)
		s.stable[name].Stop()
		if sp.Asked {
			break
		}
		// A run that reached the stable time is not one of the ends in a
		// row: its end starts the count again at 0, not at 1.
		if had && s.c.Now().Sub(ended.began) >= stable {
			n.Ends = 0
		} else {
			n.Ends++
		}
		end := &extension.ServiceEnd{At: n.Since, ExitCode: sp.ExitCode}
		n.LastEnd = end
		if end.Refused() {
			break // it printed nothing; what the keeper holds is an earlier run's
		}
		s.c.Services().Keeper(ipc.Message{Type: ipc.TypeGetOutput, Service: sp.Service}, func(out ipc.Message) {
			if out.Type != ipc.TypeOutput {
				return
			}
			now := s.note(name)
			if now.LastEnd == nil || !now.LastEnd.At.Equal(end.At) {
				return
			}
			kept := *now.LastEnd
			kept.Lines = extension.Lines(ipc.OutputEnd(out, ended.pid))
			now.LastEnd = &kept
			s.keep(name, now)
		})
	case ipc.StateStopped, ipc.StateHeld:
		delete(s.runs, name)
		s.stable[name].Stop()
		s.stopped(name)
		// Stopped while it is neither held nor stopped for an update: it is
		// started again.
		if w, ok := s.want[name]; ok && w.held == "" && s.updating[name] == nil {
			s.c.Services().Keeper(ipc.Message{Type: ipc.TypeStart, Service: sp.Service}, nil)
		}
	}
	s.keep(name, n)
}

// steady takes back the ends counted once a run reached the keeper's stable
// time.
func (s *services) steady(name string, pid int) {
	if r, ok := s.runs[name]; !ok || r.pid != pid {
		return
	}
	if n := s.note(name); n.Ends > 0 {
		n.Ends = 0
		s.keep(name, n)
	}
}

// stopOp stops an extension's background service and answers once it has
// ended, before an update copies or swaps its data; the next change of the
// extension starts it again.
func (s *services) stopOp(call *core.Call) {
	var a extension.ServiceArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	name := a.Extension
	sp, ok := s.c.Facts().Service(ipc.Extension(name))
	if !ok || sp.State == ipc.StateStopped || sp.State == ipc.StateHeld {
		call.Reply(struct{}{})
		return
	}
	call.Later()
	s.stops[name] = append(s.stops[name], call)
	s.updating[name].Stop()
	s.updating[name] = s.c.At(s.c.Now().Add(updateWait), core.Act, "extensions.service_update", func() {
		delete(s.updating, name)
		s.c.Services().Keeper(ipc.Message{Type: ipc.TypeStart, Service: ipc.Extension(name)}, nil)
	})
	s.c.At(s.c.Now().Add(extension.ServiceStopWait), core.Act, "extensions.service_stop", func() {
		s.answer(name, call, &api.Error{Code: "service_running", Exit: api.ExitError, Message: "its background service did not end"})
	})
	s.c.Services().Keeper(ipc.Message{Type: ipc.TypeStop, Service: ipc.Extension(name), Mode: ipc.StopGraceful}, func(ack ipc.Message) {
		if ack.Refused() { // the keeper has no such service
			s.answer(name, call, nil)
		}
	})
}

// stopped answers the stops that wait for the service of the extension name.
func (s *services) stopped(name string) {
	for _, call := range slices.Clone(s.stops[name]) {
		s.answer(name, call, nil)
	}
}

// answer answers one stop that waits, once: with failed, when not nil.
func (s *services) answer(name string, call *core.Call, failed *api.Error) {
	i := slices.Index(s.stops[name], call)
	if i < 0 {
		return
	}
	s.stops[name] = slices.Delete(s.stops[name], i, i+1)
	if len(s.stops[name]) == 0 {
		delete(s.stops, name)
	}
	if failed != nil {
		call.Fail(failed)
		return
	}
	call.Reply(struct{}{})
}

// linesOp answers the last lines of a running background service, from the
// keeper's buffer.
func (s *services) linesOp(call *core.Call) {
	var a extension.ServiceArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	call.Later()
	s.c.Services().Keeper(ipc.Message{Type: ipc.TypeGetOutput, Service: ipc.Extension(a.Extension)}, func(out ipc.Message) {
		lines := []string{}
		if out.Type == ipc.TypeOutput {
			all := extension.Lines(ipc.OutputEnd(out, 0))
			lines = append(lines, all[max(0, len(all)-extension.ServiceLinesShown):]...)
		}
		call.Reply(extension.ServiceLines{Lines: lines})
	})
}

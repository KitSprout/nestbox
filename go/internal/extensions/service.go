package extensions

import (
	"slices"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/clock"
	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/installed"
	"nestbox/internal/core/launchspec"
	"nestbox/internal/decl"
	"nestbox/internal/extension"
	"nestbox/internal/fsx"
	"nestbox/internal/ipc"
	"nestbox/internal/logx"
)

// updateWait is how long a service stopped for an update stays stopped when
// the update's end never comes (the command was interrupted): then it is
// started again.
const updateWait = 10 * time.Minute

// lockTaken is how long after the stop of its service a command takes at most to hold
// the locks it moves an extension's data under.
const lockTaken = 10 * time.Second

// run is a run of a background service under way: its process, and when
// the warden heard it began.
type run struct {
	pid   int
	began time.Time
}

// wanted is what is known of one extension's background service.
type wanted struct {
	// held is why it is not to run: the reason of this module's hold; "" when
	// it is.
	held string
	// record is the digest of the extension's record.
	record string
}

// The reasons of the holds on a background service. The user's choice ends the
// first two, or the end of the service: the extension is removed or has none any
// more. The third ends with a manifest that this nestbox runs whole.
const (
	holdOff        = ipc.HoldOff   // the user turned it off
	holdNotAllowed = "not_allowed" // its folder gained it, and the user has not allowed it yet
	holdNotRun     = "not_run"     // its manifest is one of which this nestbox runs nothing (Rests)
)

// heldFor is why the background service of x is not to run, and "" when it is.
// now is what it is held for, which stays where the extension does not say: its
// record does not read, or its manifest does not and nobody has allowed the
// service or its last one was not to run. A record that reads says by itself whether the user turned it off.
func heldFor(x *extension.Installed, now string) string {
	switch {
	case x.Dir == "": // the record does not read
		return now
	case x.Record.ServiceOff:
		return holdOff
	case x.Rests:
		return holdNotRun
	case x.ServiceHeld():
		return holdNotAllowed
	case x.Manifest == nil && (now == holdNotAllowed && !x.Record.ServiceAsked || now == holdNotRun):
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
	book   *book
	want   map[string]wanted
	notes  map[string]extension.ServiceNote
	runs   map[string]run // the run under way
	stable map[string]*core.Timer
	stops  map[string][]*core.Call // stops waiting for the end of a service
	// fresh are the extensions that changed: their newly built spec goes to
	// the keeper. Any other keeps the spec the keeper holds while its record is
	// the one that spec was built from, so that a change of the environment, or of
	// another extension, restarts no service.
	fresh map[string]bool
	// again are those of them that ran and are to be started anew also when the
	// spec is the same.
	again map[string]bool
	// looking is the look that is due (lookSoon).
	looking *core.Timer
	// updating are the services stopped for an update, until its end.
	updating map[string]*core.Timer
	// changing are the extensions whose files a command is about to change, since its
	// stop of the service: until when it has surely taken the locks that say so from
	// then on, or was cut off.
	changing map[string]time.Time
}

func newServices(c core.Core, b *book) *services {
	s := &services{c: c, book: b, want: map[string]wanted{}, notes: map[string]extension.ServiceNote{},
		runs: map[string]run{}, stable: map[string]*core.Timer{}, stops: map[string][]*core.Call{}, fresh: map[string]bool{},
		again: map[string]bool{}, updating: map[string]*core.Timer{}, changing: map[string]time.Time{}}
	c.Contribute(core.ServicesBeside(s.services))
	c.Contribute(core.SpecPartOf(decl.OfKind(ipc.KindExtension), s.spec))
	c.Handle(extension.OpServiceStop, s.stopOp)
	c.Handle(extension.OpServiceLines, s.linesOp)
	c.On(core.OnNotify(installed.NotifyChanged, core.Act, func(v any) {
		name, _ := v.(string)
		s.changed(name)
	}))
	c.On(core.OnService(facts.FactService, decl.OfKind(ipc.KindExtension), core.Observe, s.state))
	c.On(core.OnService(facts.FactWaitsFor, decl.OfKind(ipc.KindExtension), core.Observe, func(ch facts.Change) {
		if _, still := s.want[ch.Service.Name]; still {
			n := s.note(ch.Service.Name)
			n.WaitsFor, _ = ch.New.(string)
			s.keep(ch.Service.Name, n)
		}
	}))
	s.look()
	return s
}

// look goes through every extension as it was read last, brings the holds in line
// and has the desired state sent when it differs.
func (s *services) look() {
	holds := s.c.Services().OwnHolds(ipc.KindExtension)
	held := map[string]string{}
	for _, h := range holds {
		held[h.Service.Name] = h.Reason
	}
	want := map[string]wanted{}
	for _, x := range s.book.list {
		if x.Manifest != nil && x.Manifest.Service == nil {
			continue
		}
		s.notes[x.Name] = s.note(x.Name) // read at a change, not when it is asked for
		want[x.Name] = wanted{held: heldFor(x, held[x.Name]), record: extension.RecordDigest(s.c.Layout(), x.Name)}
	}
	s.want = want
	s.hold(holds)
	s.c.Services().InvalidateSpecs()
}

// lookSoon reads the extensions again and looks at them after the current message.
func (s *services) lookSoon() {
	if s.looking == nil {
		s.looking = s.c.At(s.c.Now(), core.Act, "extensions.look", func() {
			s.looking = nil
			s.book.readNow()
			s.look()
		})
	}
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
			if w, still := s.want[h.Service.Name]; still && w.held == "" {
				s.c.Services().OnPurpose(h.Service) // turned on, or allowed
			}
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

// services lists the background services the keeper is to hold.
func (s *services) services() []ipc.Service {
	var out []ipc.Service
	for _, name := range sortedKeys(s.want) {
		out = append(out, ipc.Extension(name))
	}
	return out
}

// spec gives the launch spec of a background service: its program in its data
// folder, with what the extension gets beside the inherited environment. The one
// the keeper holds stays unless the extension changed, or the keeper has not run
// the service since it started itself. The extension is read again each time, since
// what it waits for may be there by now.
func (s *services) spec(of ipc.Service, d *core.SpecDraft) {
	name := of.Name
	if d.Comparing { // no setting of nestbox's restarts it, and an environment that one changed does neither
		d.Keep = true
		return
	}
	_, reported := s.c.Facts().Service(of)
	if d.Running != nil && reported && !s.fresh[name] && s.note(name).Record == s.want[name].record {
		d.Keep = true
		return
	}
	env, known := s.c.Facts().Environ()
	if !known {
		d.WaitFor(launchspec.WaitsForEnvironment, "the login shell's environment is not read yet")
		return
	}
	record := extension.RecordDigest(s.c.Layout(), name)
	x, err := extension.Open(s.c.Layout(), s.book.host(env), name)
	why := ""
	if err != nil {
		why = err.Error()
	} else if held := s.want[name].held; heldFor(x, held) != held || x.Manifest != nil && x.Manifest.Service == nil {
		// It reads otherwise than when it was looked at last, as a manifest that did
		// not read then and has gained a service: the hold comes first.
		why = "it changed since it was looked at"
		s.lookSoon()
	} else if why = x.ServiceSpec(env, &d.LaunchSpec); why == "" {
		if err := fsx.EnsureDir(s.c.Layout().ExtensionData(name)); err != nil {
			why = err.Error()
		}
	}
	if why != "" {
		// Where its manifest does not read, what the keeper holds is all there is.
		d.Outdated = err == nil && x.Manifest != nil
		d.WaitFor(launchspec.WaitsForPreparation, why)
		return
	}
	d.Taken = func() { s.taken(d, record) }
}

// taken notes that the keeper gets the spec built for a background service from the
// record of the digest record. A service that is to start anew and has the same spec
// is restarted: the desired state replaces only one whose spec differs.
func (s *services) taken(d *core.SpecDraft, record string) {
	name := d.Name
	again := s.again[name]
	delete(s.fresh, name)
	delete(s.again, name)
	if w := s.want[name]; w.record != record {
		w.record = record
		s.want[name] = w
	}
	if n := s.note(name); n.Record != record {
		n.Record = record
		s.keep(name, n)
		if d.Running == nil || d.Running.SpecID != d.SpecID {
			s.c.Services().OnPurpose(d.Service) // also where the user changed it while no warden ran
		}
	}
	if again && d.Running != nil && d.Running.SpecID == d.SpecID {
		s.c.Services().Keeper(ipc.Message{Type: ipc.TypeRestart, Service: d.Service, Mode: ipc.StopGraceful}, nil)
	}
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
	delete(s.changing, name)
	s.fresh[name] = true
	s.look()
	now, has := s.want[name]
	if !has {
		delete(s.fresh, name)
		delete(s.again, name)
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
	if now.held == "" {
		s.c.Services().OnPurpose(ipc.Extension(name))
	}
	// Where it was held or is now, the desired state starts or stops it.
	s.again[name] = had && before.held == "" && now.held == ""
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
		n.WaitsFor = "" // also what a warden before noted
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
		end := &extension.ServiceEnd{RunEnd: extension.RunEnd{At: n.Since, ExitCode: sp.ExitCode}}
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
		// One without a spec waits for that.
		_, has := s.c.Facts().Spec(sp.Service)
		if w, ok := s.want[name]; ok && has && w.held == "" && s.updating[name] == nil {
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
// extension starts it again. None of its commands is run from now on until then.
func (s *services) stopOp(call *core.Call) {
	var a extension.ServiceArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	name := a.Extension
	s.changing[name] = s.c.Now().Add(extension.ServiceStopWait + lockTaken)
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

// linesOp answers the last lines of a background service: of the run under way from
// the keeper's buffer, else of the last one that ended by itself.
func (s *services) linesOp(call *core.Call) {
	var a extension.ServiceArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	if n := s.notes[a.Extension]; n.State != ipc.StateRunning {
		lines := []string{}
		if n.LastEnd != nil {
			lines = append(lines, n.LastEnd.Lines...)
		}
		call.Reply(extension.ServiceLines{Lines: lines})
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

package extensions

import (
	"slices"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/extension"
	"nestbox/internal/fsx"
	"nestbox/internal/ipc"
	"nestbox/internal/logx"
)

// stopWait bounds how long a stop before an update waits for the service to
// end: its grace, then a little for the keeper to say so.
const stopWait = ipc.StopGrace + 10*time.Second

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
	off  bool
}

// services runs the extensions' background services under the keeper,
// beside the folders' services and apart from them: their keys are
// ipc.ExtensionKey's, their facts FactExtService and FactExtSpec. It keeps, beside each
// extension's record, how its service stands and how its last run that ended
// by itself ended.
type services struct {
	c      core.Core
	want   map[string]wanted // by key
	notes  map[string]extension.ServiceNote
	runs   map[string]run // the run under way, by key
	stable map[string]*core.Timer
	stops  map[string][]*core.Call // stops waiting for the end of a service
}

func newServices(c core.Core) *services {
	s := &services{c: c, want: map[string]wanted{}, notes: map[string]extension.ServiceNote{},
		runs: map[string]run{}, stable: map[string]*core.Timer{}, stops: map[string][]*core.Call{}}
	c.Contribute(core.ExtensionServices(s.desired))
	c.Handle(extension.OpServiceStop, s.stopOp)
	c.Handle(extension.OpServiceLines, s.linesOp)
	c.On(core.OnNotify(core.NotifyExtensionChanged, core.Act, func(v any) {
		name, _ := v.(string)
		s.changed(name)
	}))
	c.On(core.OnFact(facts.FactExtService, core.Observe, s.state))
	c.On(core.OnFact(facts.FactSpec, core.Act, func(ch facts.Change) {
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
	host := extension.ThisHost(s.c.Version())
	if known {
		host.LookPath = extension.LookPathIn(env)
	}
	want := map[string]wanted{}
	for _, x := range extension.List(s.c.Layout(), host) {
		if x.Manifest != nil && x.Manifest.Service == nil {
			continue
		}
		w := wanted{keep: true, off: x.Record.ServiceOff}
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
		want[ipc.ExtensionKey(x.Name)] = w
	}
	s.want = want
	s.c.Services().InvalidateSpecs()
}

// desired is the services' part of the keeper's desired state.
func (s *services) desired() (specs []ipc.LaunchSpec, off []string) {
	for _, key := range sortedKeys(s.want) {
		w := s.want[key]
		spec := w.spec
		if spec == nil && w.keep {
			if held, ok := s.c.Facts().ExtSpec(key); ok {
				spec = &held
			}
		}
		if spec == nil {
			continue
		}
		specs = append(specs, *spec)
		if w.off {
			off = append(off, key)
		}
	}
	return specs, off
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
// service is built again; one that was on and runs the same spec is
// restarted, so that saving its settings restarts it and an update's stop
// ends.
func (s *services) changed(name string) {
	key := ipc.ExtensionKey(name)
	before, had := s.want[key]
	s.look()
	now, has := s.want[key]
	if !has {
		s.stable[key].Stop()
		delete(s.notes, name)
		delete(s.runs, key)
		delete(s.stable, key)
		return
	}
	held, ok := s.c.Facts().ExtSpec(key)
	if !had || before.off || now.off || now.spec == nil || !ok || held.SpecID != now.spec.SpecID {
		return // the desired state starts, stops or replaces it
	}
	s.c.Services().Keeper(ipc.Message{Type: ipc.TypeRestart, Folder: key, Mode: ipc.StopGraceful}, nil)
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
	name, ext := ipc.ExtensionOf(ch.Key)
	if !ok || !ext {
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
		if r, ok := s.runs[ch.Key]; ok && r.pid == sp.PID {
			break // the same run, told again
		}
		s.runs[ch.Key] = run{pid: sp.PID, began: s.c.Now()}
		s.stable[ch.Key].Stop()
		s.stable[ch.Key] = s.c.At(s.c.Now().Add(stable), core.Act, "extensions.service_stable", func() { s.steady(ch.Key, sp.PID) })
	case ipc.StateExited:
		ended, had := s.runs[ch.Key]
		delete(s.runs, ch.Key)
		s.stable[ch.Key].Stop()
		if sp.Asked {
			break
		}
		if had && s.c.Now().Sub(ended.began) >= stable {
			n.Ends = 0
		} else {
			n.Ends++
		}
		end := &extension.ServiceEnd{At: n.Since, ExitCode: sp.ExitCode}
		n.LastEnd = end
		s.c.Services().Keeper(ipc.Message{Type: ipc.TypeGetOutput, Folder: ch.Key}, func(out ipc.Message) {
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
		delete(s.runs, ch.Key)
		s.stable[ch.Key].Stop()
		s.stopped(ch.Key)
	}
	s.keep(name, n)
}

// steady takes back the ends counted once a run reached the keeper's stable
// time.
func (s *services) steady(key string, pid int) {
	name, _ := ipc.ExtensionOf(key)
	if r, ok := s.runs[key]; !ok || r.pid != pid {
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
	key := ipc.ExtensionKey(a.Extension)
	sp, ok := s.c.Facts().ExtService(key)
	if !ok || sp.State == ipc.StateStopped || sp.State == ipc.StateHeld {
		call.Reply(struct{}{})
		return
	}
	call.Later()
	s.stops[key] = append(s.stops[key], call)
	s.c.At(s.c.Now().Add(stopWait), core.Act, "extensions.service_stop", func() { s.answer(key, call) })
	s.c.Services().Keeper(ipc.Message{Type: ipc.TypeStop, Folder: key, Mode: ipc.StopGraceful}, func(ack ipc.Message) {
		if ack.Error != "" {
			s.answer(key, call)
		}
	})
}

// stopped answers the stops that wait for the service of key.
func (s *services) stopped(key string) {
	for _, call := range slices.Clone(s.stops[key]) {
		s.answer(key, call)
	}
}

// answer answers one stop that waits, once.
func (s *services) answer(key string, call *core.Call) {
	i := slices.Index(s.stops[key], call)
	if i < 0 {
		return
	}
	s.stops[key] = slices.Delete(s.stops[key], i, i+1)
	if len(s.stops[key]) == 0 {
		delete(s.stops, key)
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
	s.c.Services().Keeper(ipc.Message{Type: ipc.TypeGetOutput, Folder: ipc.ExtensionKey(a.Extension)}, func(out ipc.Message) {
		lines := []string{}
		if out.Type == ipc.TypeOutput {
			all := extension.Lines(ipc.OutputEnd(out, 0))
			lines = append(lines, all[max(0, len(all)-extension.ServiceLinesShown):]...)
		}
		call.Reply(extension.ServiceLines{Lines: lines})
	})
}

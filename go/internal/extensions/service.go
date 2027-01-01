package extensions

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/installed"
	"nestbox/internal/core/launchspec"
	servicelog "nestbox/internal/core/services"
	"nestbox/internal/decl"
	"nestbox/internal/extensions/channel"
	"nestbox/internal/extensions/disk"
	"nestbox/internal/extensions/programs"
	"nestbox/internal/extform"
	"nestbox/internal/fsx"
	"nestbox/internal/ipc"
	"nestbox/internal/manifest"
)

// runsWait is how long an update waits for the commands of the extension that run when
// its data is to be moved, and runsLook how often it looks.
const (
	runsWait = ServiceStopWait
	runsLook = 200 * time.Millisecond
)

// wanted is what is known of one extension's background service.
type wanted struct {
	// held is why it is not to run: the reason of this module's hold; "" when
	// it is.
	held string
	// revision is that of the extension's row.
	revision int64
}

// The reasons of the holds on a background service. The user's choice ends the
// first two, or the end of the service: the extension is removed or has none any
// more. The third ends with a manifest that this nestbox runs whole.
const (
	holdOff        = ipc.HoldOff            // the user turned it off
	holdNotAllowed = extform.HoldNotAllowed // its folder gained it, and the user has not allowed it yet
	holdNotRun     = "not_run"              // its manifest is one of which this nestbox runs nothing (Rests)
)

// heldFor is why the background service of x is not to run, and "" when it is.
// now is what it is held for, which stays where the extension does not say: its
// record does not read, or its manifest does not and nobody has allowed the
// service or its last one was not to run. A record that reads says by itself whether the user turned it off.
func heldFor(x *extform.Installed, now string) string {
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
// beside the folders' services. The maps go by the extension's name.
type services struct {
	c     core.Core
	book  *book
	want  map[string]wanted
	stops map[string][]*stop // stops waiting for the end of a service
	// fresh are the extensions that changed: their newly built spec goes to
	// the keeper. Any other keeps the spec the keeper holds while its row is of
	// the revision that spec was built from, so that a change of the environment, or of
	// another extension, restarts no service.
	fresh map[string]bool
	// again are those of them that ran and are to be started anew also when the
	// spec is the same.
	again map[string]bool
	// anew are those of which the code was taken up anew (Renewed), and kept the revision
	// of the row for which a service with a channel goes on with the spec it runs by.
	anew map[string]bool
	kept map[string]int64
	// channels are the channels of those that have one.
	channels *channel.Channels
	// looking is the look that is due (lookSoon).
	looking *core.Timer
	// resting is the next one at those whose services rest (watch).
	resting *core.Timer
	// waits are who waits for an extension that may not be run now (whenOpen).
	waits map[string][]*waiter
}

func newServices(c core.Core, b *book, channels *channel.Channels) *services {
	s := &services{c: c, book: b, want: map[string]wanted{}, stops: map[string][]*stop{}, fresh: map[string]bool{},
		again: map[string]bool{}, waits: map[string][]*waiter{}, anew: map[string]bool{}, kept: map[string]int64{}, channels: channels}
	c.Contribute(core.ServicesBeside(s.services))
	c.Contribute(core.SpecPartOf(decl.OfKind(ipc.KindExtension), s.spec))
	c.Handle(extform.OpServiceLines, s.linesOp)
	c.On(core.OnNotify(installed.NotifyChanged, core.Act, func(v any) {
		name, _ := v.(string)
		s.changed(name)
	}))
	c.On(core.OnService(facts.FactService, decl.OfKind(ipc.KindExtension), core.Observe, s.state))
	for name, r := range *b.rows.Load() {
		if r.Moving != "" {
			b.use.close(name) // until the change that was cut off is settled
		}
	}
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
		want[x.Name] = wanted{held: heldFor(x, held[x.Name]), revision: x.Revision}
	}
	s.want = want
	s.hold(holds)
	s.c.Services().InvalidateSpecs()
	s.watch()
}

// restLook is how often the folders are read again of extensions whose services rest for
// what stands in their manifests, or whose manifests do not read while nothing tells of a
// service: their author corrects it, and tells nobody.
const restLook = 30 * time.Second

// watch has them read again.
func (s *services) watch() {
	resting := slices.DeleteFunc(sortedKeys(s.want), func(name string) bool {
		x := s.book.of(name)
		return x == nil || x.Unread || x.Record.Source.Kind != extform.FromFolder || s.want[name].held != holdNotRun && (x.Manifest != nil || s.tells(x))
	})
	if s.resting != nil || len(resting) == 0 {
		return
	}
	s.resting = s.c.At(s.c.Now().Add(restLook), core.Act, "extensions.rest_look", func() {
		s.resting = nil
		s.book.readNow()
		for _, name := range resting {
			if x := s.book.of(name); x != nil && !x.Rests && x.Manifest != nil {
				s.book.Changed(name)
			}
		}
		s.watch()
	})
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
	s.channels.Stopping(name)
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
		if x := s.book.of(name); x == nil || x.Manifest != nil || s.tells(x) {
			out = append(out, ipc.Extension(name))
		}
	}
	return out
}

// tells says whether anything tells of a background service of an extension whose record
// or manifest does not read: its manifest, where that rests, or as it was last taken up,
// a hold, the record of the service's runs, or the keeper. The hold on what nestbox runs
// nothing of tells of none: it is there whether there is a service or not.
func (s *services) tells(x *extform.Installed) bool {
	of := ipc.Extension(x.Name)
	row, _ := s.book.row(x.Name)
	if x.Asks != nil && x.Asks.Service != nil {
		return true
	}
	if m, err := manifest.Parse([]byte(row.Manifest), s.c.Version()); err == nil && m.Service != nil {
		return true
	}
	_, ran := s.c.Services().Record(of)
	_, held := s.c.Facts().Spec(of)
	_, reported := s.c.Facts().Service(of)
	return ran || held || reported ||
		slices.ContainsFunc(s.c.Services().Holds(of), func(h core.Hold) bool { return h.Reason != holdNotRun })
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
	row, installed := s.book.row(name)
	if d.Running != nil && reported && !s.fresh[name] && (row.BuiltFrom == s.want[name].revision || s.goesOn(name) && s.kept[name] == row.Revision) {
		d.Keep = true
		return
	}
	if d.Running != nil && s.book.use.isClosed(name) { // another spec would start it in the middle of a change
		d.Keep = true
		return
	}
	env, known := s.c.Facts().Environ()
	if !known {
		d.WaitFor(launchspec.WaitsForEnvironment, "the login shell's environment is not read yet")
		return
	}
	x := &extform.Installed{Name: name}
	why := ""
	if installed && row.Moving != "" {
		why = "its data is being moved"
	} else if !installed {
		why = "it is not installed"
	} else if x = disk.Look(s.c.Layout(), s.book.host(env), name, row); x.Problem != "" && row.Unsettled != "" {
		why = x.Problem
	} else if held := s.want[name].held; heldFor(x, held) != held || x.Manifest != nil && x.Manifest.Service == nil {
		// It reads otherwise than when it was looked at last, as a manifest that did
		// not read then and has gained a service: the hold comes first.
		why = "it changed since it was looked at"
		s.lookSoon()
	} else if why = programs.ServiceSpec(s.c.Layout(), x, env, &d.LaunchSpec); why == "" {
		if err := fsx.EnsureDir(s.c.Layout().ExtensionData(name)); err != nil {
			why = err.Error()
		}
	}
	if why == "" && !s.again[name] && s.goesOn(name) && d.Running != nil && sameProgram(*d.Running, d.LaunchSpec) {
		// Its program is told what was chosen; it is started with it the next time.
		delete(s.fresh, name)
		s.kept[name], d.Keep = row.Revision, true
		return
	}
	if why != "" {
		// Where its manifest does not read, what the keeper holds is all there is.
		d.Outdated = installed && x.Manifest != nil
		d.WaitFor(launchspec.WaitsForPreparation, why)
		return
	}
	d.Taken = func() { s.taken(d, row.Revision) }
}

// goesOn says whether the service of the extension name has a channel and runs, or the
// keeper starts it at once.
func (s *services) goesOn(name string) bool {
	of := ipc.Extension(name)
	sp, _ := s.c.Facts().Service(of)
	spec, _ := s.c.Facts().Spec(of)
	return spec.Channel != "" && (sp.State == ipc.StateRunning || sp.State == ipc.StateExited)
}

// sameProgram says whether two launch specs of an extension's service run the same: the
// program and its arguments, of the same code. What was chosen for the extension is in
// its variables alone, and a program without a path can lie elsewhere in another PATH.
func sameProgram(a, b ipc.LaunchSpec) bool {
	return a.Channel == b.Channel && a.Cwd == b.Cwd && slices.Equal(a.Args, b.Args) && codeOf(a) == codeOf(b) &&
		(a.Exe == b.Exe || filepath.Base(a.Exe) == filepath.Base(b.Exe) && !within(a.Exe, codeOf(a)) && !within(b.Exe, codeOf(b)))
}

func codeOf(s ipc.LaunchSpec) string {
	for _, kv := range s.Env {
		if dir, ok := strings.CutPrefix(kv, programs.DirVariable+"="); ok {
			return dir
		}
	}
	return ""
}

func within(path, dir string) bool {
	return dir != "" && strings.HasPrefix(path, dir+string(filepath.Separator))
}

// SecretsGiven has the program of the extension name told, though what it is told is the same.
func (s *services) SecretsGiven(name string) { s.channels.Tell(name) }

// Renewed has the service of the extension name start again with the next change of it.
func (s *services) Renewed(name string) { s.anew[name] = true }

// taken notes that the keeper gets the spec built for a background service from the
// row of the revision. A service that is to start anew and has the same spec
// is restarted: the desired state replaces only one whose spec differs.
func (s *services) taken(d *core.SpecDraft, revision int64) {
	name := d.Name
	again := s.again[name]
	delete(s.fresh, name)
	delete(s.again, name)
	delete(s.kept, name)
	if again || d.Running != nil && d.Running.SpecID != d.SpecID {
		s.channels.Stopping(name)
	}
	if w := s.want[name]; w.revision != revision {
		w.revision = revision
		s.want[name] = w
	}
	if r, _ := s.book.row(name); r.BuiltFrom != revision {
		if err := s.book.keep(name, func(r *extform.Row) { r.BuiltFrom = revision }); err != nil {
			s.c.Log().WarnErr("extensions.service", err, "which version of an extension its background service runs could not be recorded", "extension", name)
		}
		if d.Running == nil || d.Running.SpecID != d.SpecID {
			s.c.Services().OnPurpose(d.Service) // also where the warden ended before it could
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
// service is built again, and its ends so far count no more; one that was
// on and runs the same spec is restarted, so that saving its settings
// restarts it and an update's stop ends.
func (s *services) changed(name string) {
	before, had := s.want[name]
	if r, ok := s.book.row(name); !ok || r.Moving == "" {
		s.opened(name)
	}
	s.fresh[name] = true
	s.look()
	now, has := s.want[name]
	if !has {
		for _, m := range []map[string]bool{s.fresh, s.again, s.anew} {
			delete(m, name)
		}
		return
	}
	told := s.goesOn(name) && !s.anew[name]
	delete(s.anew, name)
	if now.held == "" && !told {
		s.c.Services().OnPurpose(ipc.Extension(name))
	}
	// Where it was held or is now, the desired state starts or stops it.
	s.again[name] = had && before.held == "" && now.held == "" && !told
	if now.held == "" { // else it was just asked to stop
		s.channels.Stays(name)
	}
}

// state follows the keeper's report of a background service.
func (s *services) state(ch facts.Change) {
	sp, ok := ch.New.(ipc.ServiceProc)
	name := ch.Service.Name
	if !ok {
		return
	}
	if _, kept := s.kept[name]; kept && sp.State != ipc.StateRunning && sp.State != ipc.StateExited {
		delete(s.kept, name)
		s.c.Services().InvalidateSpecs() // its next run begins with what was chosen meanwhile
	}
	switch sp.State {
	case ipc.StateRunning:
		if s.want[name].held != "" {
			s.stop(name) // it was started before the hold reached the keeper, or ran on without a warden
		}
	case ipc.StateStopped, ipc.StateHeld:
		s.stopped(name)
		// Stopped while it is neither held nor stopped for a change: it is
		// started again.
		// One without a spec waits for that.
		_, has := s.c.Facts().Spec(sp.Service)
		if w, ok := s.want[name]; ok && has && w.held == "" && !s.book.use.isClosed(name) {
			s.c.Services().Keeper(ipc.Message{Type: ipc.TypeStart, Service: sp.Service}, nil)
		}
	}
}

// stop is somebody who waits for the end of a service; done gets why it did not end.
type stop struct{ done func(error) }

// ServiceRuns says whether the background service of the extension name runs.
func (s *services) ServiceRuns(name string) bool {
	sp, ok := s.c.Facts().Service(ipc.Extension(name))
	return ok && sp.State == ipc.StateRunning
}

// StopService has nothing of the extension name begun until it is changed, stops its
// background service and calls done once that has ended, or with why it did not.
func (s *services) StopService(name string, done func(error)) {
	s.book.use.close(name)
	sp, ok := s.c.Facts().Service(ipc.Extension(name))
	if !ok || sp.State == ipc.StateStopped || sp.State == ipc.StateHeld {
		done(nil)
		return
	}
	w := &stop{done}
	s.stops[name] = append(s.stops[name], w)
	s.c.At(s.c.Now().Add(ServiceStopWait), core.Act, "extensions.service_stop", func() {
		s.answer(name, w, errors.New("its background service did not end"))
	})
	s.channels.Stopping(name)
	s.c.Services().Keeper(ipc.Message{Type: ipc.TypeStop, Service: ipc.Extension(name), Mode: ipc.StopGraceful}, func(ack ipc.Message) {
		if ack.Refused() { // the keeper has no such service
			s.answer(name, w, nil)
		}
	})
}

// Quiet calls done once no program of the extension name runs any more, or with one that
// does not end. It is asked after StopService, so none begins meanwhile.
func (s *services) Quiet(name string, done func(error)) { s.quiet(name, s.c.Now().Add(runsWait), done) }

// quiet calls done once no program of the extension name runs, or at until with one
// that does.
func (s *services) quiet(name string, until time.Time, done func(error)) {
	left := s.book.use.under(name)
	switch {
	case len(left) == 0:
		done(nil)
	case !s.c.Now().Before(until):
		done(fmt.Errorf("'%s' still runs", left[0]))
	default:
		s.c.At(s.c.Now().Add(runsLook), core.Act, "extensions.runs", func() { s.quiet(name, until, done) })
	}
}

// waiter waits for an extension that may not be run now.
type waiter struct {
	then func()
	late *core.Timer
}

// whenOpen calls then at once, or, while the extension name may not be run, once it may
// again, at the latest after wait.
func (s *services) whenOpen(name string, wait time.Duration, then func()) {
	if !s.book.use.isClosed(name) {
		then()
		return
	}
	w := &waiter{then: then}
	w.late = s.c.At(s.c.Now().Add(wait), core.Act, "extensions.run_waits", func() {
		s.waits[name] = slices.DeleteFunc(s.waits[name], func(o *waiter) bool { return o == w })
		then()
	})
	s.waits[name] = append(s.waits[name], w)
}

// opened lets the extension name be run again.
func (s *services) opened(name string) {
	s.book.use.open(name)
	waits := s.waits[name]
	delete(s.waits, name)
	for _, w := range waits {
		w.late.Stop()
		w.then()
	}
}

// stopped answers the stops that wait for the service of the extension name.
func (s *services) stopped(name string) {
	for _, w := range slices.Clone(s.stops[name]) {
		s.answer(name, w, nil)
	}
}

// answer answers one stop that waits, once.
func (s *services) answer(name string, w *stop, why error) {
	i := slices.Index(s.stops[name], w)
	if i < 0 {
		return
	}
	s.stops[name] = slices.Delete(s.stops[name], i, i+1)
	if len(s.stops[name]) == 0 {
		delete(s.stops, name)
	}
	w.done(why)
}

// linesOp answers the last lines of a background service: of the run under way from
// the keeper's buffer, else of the last one that ended by itself, from its log.
func (s *services) linesOp(call *core.Call) {
	var a extform.ServiceArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	of := ipc.Extension(a.Extension)
	reply := func(all []string) {
		call.Reply(extform.ServiceLines{Lines: append([]string{}, all[max(0, len(all)-ServiceLinesShown):]...)})
	}
	call.Later()
	if sp, _ := s.c.Facts().Service(of); sp.State != ipc.StateRunning {
		if r, _ := s.c.Services().Record(of); (&extform.RunEnd{ExitCode: r.ExitCode}).Refused() {
			reply(nil) // it printed nothing; what the log has is an earlier run's
			return
		}
		core.Go(s.c, "extensions.lines", 0, s.c.Layout().ServiceLog(of.Parts()), func(_ context.Context, path string) (string, error) {
			return servicelog.LastRun(path, linesMax), nil
		}, func(text string, _ error) { reply(Lines(text)) })
		return
	}
	s.c.Services().Keeper(ipc.Message{Type: ipc.TypeGetOutput, Service: of}, func(out ipc.Message) {
		if out.Type != ipc.TypeOutput {
			reply(nil)
			return
		}
		reply(Lines(ipc.OutputEnd(out, 0)))
	})
}

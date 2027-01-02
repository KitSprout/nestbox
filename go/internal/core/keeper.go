package core

import (
	"fmt"
	"slices"
	"syscall"
	"time"

	"nestbox/internal/core/confirm"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/keeperlink"
	"nestbox/internal/core/launchspec"
	"nestbox/internal/events"
	"nestbox/internal/ipc"
	"nestbox/internal/logx"
	"nestbox/internal/settings"
)

const (
	// healthInterval is the time between health requests to the keeper.
	//
	//nestbox:fixed health_interval
	healthInterval = 30 * time.Second
	// keeperKillAfter: a hung keeper is sent SIGTERM, then SIGKILL after
	// this.
	//
	//nestbox:fixed keeper_kill_after
	keeperKillAfter = 2 * time.Minute
	// firstSpecsWait is how long a keeper that has just started, and so runs no
	// service, is kept waiting for specs that cannot be built yet, and how long
	// a restart that waited for idle waits for its folder's. It ends well
	// before the keeper starts from its stored specs by itself (90 seconds).
	//
	//nestbox:fixed first_specs_wait
	firstSpecsWait = 30 * time.Second
)

// keeperState is the warden's side of the keeper connection.
type keeperState struct {
	link      *keeperlink.Link
	health    keeperlink.Health
	lastState *ipc.Message // the last set_state sent
	helloSeen bool
	answered  bool // the keeper has answered this warden, and an event of its silence is closed
	// said: this warden's hello went to the keeper. A warden on trial is
	// refused everything before it, so nothing goes earlier: early holds
	// what was to be sent meanwhile, in order.
	said  bool
	early []earlyMessage
	// swap marks the services whose newly built spec goes to the keeper
	// with the next desired state although they run: a restart or
	// an apply is being carried out for them.
	swap map[ipc.Service]bool
	// start are those of them that wait out their restart delay, which a changed spec does
	// not end: they are started once the keeper has it.
	start []ipc.Service
	// between are the services that a restart has stopped and not started again yet.
	between map[ipc.Service]betweenRuns
	// firstBy is when the first desired state goes to the keeper at the
	// latest; zero once one went.
	firstBy time.Time
	// specsBy is until when a waiting restart waits for a launch spec that
	// cannot be built yet, from the keeper's hello on.
	specsBy time.Time
	// first is the one service that may be started for now, none for every one
	// (StartFirst), or with others the one that may not (StartAllBut); handing counts the switches of versions given to the
	// keeper and not acknowledged yet.
	first   ipc.Service
	others  bool
	handing int
	// switchID is the switch of versions that the keeper told of last.
	switchID string
	// retry builds the launch specs again while one of them cannot be.
	retry *Timer
	// reads counts the reads for a service that waits for its preparation, and
	// readAt is when the next one is due (readForPreparation).
	reads  int
	readAt time.Time
}

// earlyMessage is a message to the keeper that waits for the hello.
type earlyMessage struct {
	m    ipc.Message
	done func(ipc.Message)
}

// SpecDraft is one service's launch spec while the contributors fill it in.
type SpecDraft = launchspec.Draft

// SpecContributor fills its part of a folder's launch spec: the working
// folder and names (folders), the executable (the Claude Code versions), the
// plugin folder (plugin), the command line and environment (launch).
type SpecContributor func(folder string, d *SpecDraft)

// sendKeeper sends a message to the keeper, answering done with its ack or
// output. Before this warden's hello it waits for it.
func (w *Warden) sendKeeper(m ipc.Message, done func(ipc.Message)) {
	if w.o.KeeperLink == nil {
		if done != nil {
			done(ipc.Message{Type: ipc.TypeAck, Code: ipc.CodeNoKeeper, Error: "no keeper"})
		}
		return
	}
	if !w.keeper.said && m.Type != ipc.TypeHello {
		w.keeper.early = append(w.keeper.early, earlyMessage{m, done})
		return
	}
	if m.Type == ipc.TypeSwitch {
		w.keeper.handing++
		answered := done
		done = func(r ipc.Message) {
			w.keeper.handing--
			if r.Refused() {
				w.readSwitchAgain()
			}
			if answered != nil {
				answered(r)
			}
		}
	}
	if w.keeper.link == nil {
		w.keeper.link = keeperlink.New(w.o.KeeperLink)
	}
	if err := w.keeper.link.Send(m, done); err != nil {
		w.log.WarnErr("core.keeper", logx.Code(err, "keeper_send"), "a message to the keeper could not be sent",
			"type", m.Type)
	}
}

func (w *Warden) sayHello() {
	w.sendKeeper(ipc.Message{Type: ipc.TypeHello, Program: "warden", Version: w.o.Version,
		Versions: []int{ipc.ProtocolVersion}}, nil)
	w.keeper.said = true
	early := w.keeper.early
	w.keeper.early = nil
	for _, e := range early {
		w.sendKeeper(e.m, e.done)
	}
	if w.servers.Open() {
		w.stateDirty = true
	}
	w.holds.CheckAll()
}

// KeeperMessage queues a message from the keeper for the loop; any goroutine
// may call it.
func (w *Warden) KeeperMessage(m ipc.Message) {
	take := func(m ipc.Message) { w.handle("core.keeper", m.Type, func() { w.fromKeeper(m) }) }
	if b := w.lines.Add(m); b != nil {
		w.post(func() {
			for _, m := range w.lines.Take(b) {
				take(m)
			}
		})
	}
	if m.Type != ipc.TypeChannelOut {
		w.post(func() { take(m) })
	}
}

func (w *Warden) fromKeeper(m ipc.Message) {
	k := &w.keeper
	switch m.Type {
	case ipc.TypeHello:
		k.helloSeen = true
		defer w.helloIfReady()
		w.setKeeperInfo(func(i *facts.KeeperInfo) {
			i.Version, i.KnownGoodWarden = m.Version, m.KnownGoodWarden
		})
		w.markResponsive()
		w.keeperSpecs(m.Specs)
		var states []ipc.ServiceProc
		for _, sp := range m.Services {
			if sp, ok := w.fromTheKeeper(sp); ok {
				states = append(states, sp)
			}
		}
		w.servicesKnown.Store(true)
		if !w.dbRefused() {
			w.book.Hello(w.keeperRun(), states)
			// The keeper keeps its desired state; giving it ours is a
			// compare on its side, never a replay.
			k.lastState = nil
			k.firstBy = w.clk.Now().Add(w.scaled(firstSpecsWait))
			k.specsBy = k.firstBy
			w.at(k.firstBy, Act, "keeper_first_state", func() { w.stateDirty = w.stateDirty || !w.keeper.firstBy.IsZero() })
			w.stateDirty = true
		}
	case ipc.TypeHealthReply:
		k.health.HealthAnswered()
		w.readSwitchAgain()
		w.setKeeperInfo(func(i *facts.KeeperInfo) {
			i.Version, i.KnownGoodWarden = m.Version, m.KnownGoodWarden
		})
		w.markResponsive()
		w.settled()
		for _, s := range m.Services {
			w.record(s)
		}
	case ipc.TypeServiceState:
		if m.Proc != nil {
			w.record(*m.Proc)
		}
	case ipc.TypeSwitchState:
		if m.Switch != nil {
			w.readSwitch(m.Switch, m.CID)
		}
		if w.o.Passed != nil && !w.notPassed() {
			w.o.Passed()
		}
		w.openSocket()
	case ipc.TypePendingRecords:
		if !w.dbRefused() {
			w.book.Away(slices.DeleteFunc(m.Records, func(r ipc.Record) bool {
				return r.Service != nil && !w.servers.KeeperHolds(*r.Service) // another holds it by now
			}))
		}
	case ipc.TypeAck, ipc.TypeOutput:
		w.settled()
		if answered := k.link != nil && k.link.Answer(m); !answered && m.Refused() {
			w.log.Warn("core.keeper", "keeper_refused", "the keeper refused a message", "id", m.ID, "code", m.Code, "error", m.Error)
		}
	}
	if w.dbRefused() {
		return
	}
	for _, fn := range w.keeperSubs {
		fn(m)
	}
}

// keeperRun names the keeper's process, so that its count of restarts is not taken
// for that of another one; "" when it cannot be read.
func (w *Warden) keeperRun() string {
	if w.o.KeeperPID <= 0 {
		return ""
	}
	p, err := w.o.Proc.Get(w.o.KeeperPID)
	if err != nil {
		return ""
	}
	run := p.Run
	if run == "" {
		run = p.Start.UTC().Format(time.RFC3339)
	}
	return fmt.Sprintf("%d %s", w.o.KeeperPID, run)
}

// settled takes an answer of the keeper's as the sign that it has read the hello.
func (w *Warden) settled() {
	if !w.dbRefused() {
		w.book.Settled()
	}
}

// record notes what the keeper says of a service, in its record too.
func (w *Warden) record(s ipc.ServiceProc) {
	if s, ok := w.fromTheKeeper(s); ok && !w.dbRefused() {
		w.book.Hear(s)
	}
}

// fromTheKeeper is serviceState for a state the keeper tells; false for a service that
// is not to be noted. A server that another holds by now is none of the keeper's: it
// ends the one it still has once the desired state no longer has it.
func (w *Warden) fromTheKeeper(s ipc.ServiceProc) (ipc.ServiceProc, bool) {
	if !w.servers.KeeperHolds(s.Service) {
		return s, false
	}
	return w.serviceState(s), w.knows(s.Service)
}

// serviceState notes what its holder says of a service, and returns it with its
// start.
func (w *Warden) serviceState(s ipc.ServiceProc) ipc.ServiceProc {
	// A keeper that names the start saw it itself, whatever became of the clock
	// since. Else the warden reads it, for a child of its holder: an earlier
	// keeper's can be off by as much as the clock was set.
	if s.State == ipc.StateRunning && s.PID > 0 && s.Run == "" {
		if p, err := w.o.Proc.Get(s.PID); err == nil && w.servers.Parent(p.PPID) && !p.Start.IsZero() {
			s.Start, s.Run = p.Start, p.Run
		} else if was, ok := w.facts.Service(s.Service); ok && err != nil && was.Run != "" && was.PID == s.PID && was.State == s.State {
			s.Start, s.Run = was.Start, was.Run // read before, and just ending now: the same run still
		}
	}
	if !w.knows(s.Service) {
		w.log.Debug("core.keeper", "a service of a kind not known here is left alone", "kind", s.Kind, "name", s.Name)
		return s
	}
	w.changed(w.facts.SetOf(facts.FactService, s.Service, s))
	w.endBetween(s)
	return s
}

// knows reports whether a module declares the kind of the service. One of any
// other kind is noted nowhere and taken for no other.
func (w *Warden) knows(s ipc.Service) bool {
	_, ok := w.kinds[s.Kind]
	return ok
}

func (w *Warden) setKeeperInfo(f func(*facts.KeeperInfo)) {
	info := w.facts.Keeper()
	f(&info)
	w.changed(w.facts.Set(facts.FactKeeper, "", info))
}

func (w *Warden) markResponsive() {
	k := &w.keeper
	info := w.facts.Keeper()
	if info.State != facts.KeeperRunning {
		w.setKeeperInfo(func(i *facts.KeeperInfo) { i.State, i.Since = facts.KeeperRunning, w.clk.Now() })
	}
	was := k.health.Responsive()
	if was || !k.answered && w.ev != nil {
		// At the first answer to this warden too: an event may be open that one of
		// before opened, which has ended with the keeper that was silent.
		k.answered = true
		w.resolve(codeKeeperUnresponsive, "", "")
	}
	if was {
		w.log.Info("core.keeper", "the keeper answers again")
	}
}

// healthCheck asks the keeper for its health every interval. A request still
// unanswered at the next one makes the keeper unresponsive: the event opens
// and, once every folder whose server it holds is idle, the keeper is sent SIGTERM, and SIGKILL
// after keeperKillAfter if it still does not answer; the system service manager
// starts it again.
func (w *Warden) healthCheck() {
	k := &w.keeper
	if !k.said {
		// A request kept back for the hello would read as unanswered.
		w.at(w.clk.Now().Add(w.scaled(healthInterval)), Observe, "keeper_health", w.healthCheck)
		return
	}
	if k.health.Check() {
		w.setKeeperInfo(func(i *facts.KeeperInfo) { i.State, i.Since = facts.KeeperUnresponsive, w.clk.Now() })
		w.log.Warn("core.keeper", "keeper_unresponsive", "the keeper did not answer a health check")
		w.Emit(codeKeeperUnresponsive, events.Occurrence{})
	}
	if w.o.KeeperPID > 0 && k.health.Terminate(w.servers.KeeperIdle()) {
		w.signalKeeper(syscall.SIGTERM)
		w.at(w.clk.Now().Add(w.scaled(keeperKillAfter)), Act, "keeper_kill", func() {
			if w.keeper.health.Unresponsive() {
				w.signalKeeper(syscall.SIGKILL)
			}
		})
	}
	w.sendKeeper(ipc.Message{Type: ipc.TypeHealth}, nil)
	w.at(w.clk.Now().Add(w.scaled(healthInterval)), Observe, "keeper_health", w.healthCheck)
}

func (w *Warden) signalKeeper(sig syscall.Signal) {
	if err := w.o.Proc.Signal(w.o.KeeperPID, sig); err != nil {
		w.log.WarnErr("core.keeper", logx.Code(err, "keeper_signal"), "the keeper could not be signalled",
			"signal", sig.String())
		return
	}
	w.log.Info("core.keeper", "the hung keeper was signalled", "signal", sig.String())
}

// keeperSpecs takes the specs the keeper says it holds (its hello) as the
// running specs.
func (w *Warden) keeperSpecs(specs []ipc.LaunchSpec) {
	held := map[ipc.Service]bool{}
	for _, s := range specs {
		if w.knows(s.Service) && w.servers.KeeperHolds(s.Service) {
			held[s.Service] = true
			w.changed(w.facts.SetOf(facts.FactSpec, s.Service, s))
		}
	}
	for _, of := range w.facts.Services(facts.FactSpec) {
		if !held[of] && w.servers.KeeperHolds(of) {
			w.changed(w.facts.UnsetOf(facts.FactSpec, of))
		}
	}
}

// buildSpec builds the launch spec of a service from the contributors, or says what
// it waits for.
func (w *Warden) buildSpec(of ipc.Service) *SpecDraft {
	d := w.draftOf(of, w.set)
	if w.unread {
		d.WaitFor(launchspec.WaitsForSettings, noSettings)
		return d
	}
	d.Sending = d.Running == nil || w.keeper.swap[of] || !w.serviceRuns(of)
	return w.fill(d)
}

// noSettings is what every launch spec waits for while no settings are in force.
const noSettings = "no settings are in force"

// draftOf begins the launch spec of a service that is built from the settings.
func (w *Warden) draftOf(of ipc.Service, from *settings.Set) *SpecDraft {
	d := &SpecDraft{LaunchSpec: ipc.LaunchSpec{Service: of}, Settings: from}
	if r, held := w.facts.Spec(of); held {
		d.Running = &r
	}
	if env, ok := w.facts.Environ(); ok {
		d.Env = slices.Clone(env)
	}
	return d
}

func (w *Warden) fill(d *SpecDraft) *SpecDraft {
	w.specs.Build(d, w.kinds[d.Kind], func(part func()) { w.handle("core.spec", d.Name, part) })
	return d
}

// services lists every service the keeper is to hold: the folders', and those that
// the modules contribute.
func (w *Warden) services() []ipc.Service {
	var out []ipc.Service
	for _, f := range w.facts.Folders() {
		out = append(out, ipc.Folder(f))
	}
	return append(out, w.specs.Services()...)
}

// Specs builds every known folder's launch spec. A folder whose spec cannot be
// built now is left out with the reason.
func (w *Warden) Specs() (specs []ipc.LaunchSpec, missing map[string]string) {
	missing = map[string]string{}
	for _, folder := range w.facts.Folders() {
		if d := w.buildSpec(ipc.Folder(folder)); d.Ready() {
			specs = append(specs, d.LaunchSpec)
		} else {
			missing[folder] = d.Missing
		}
	}
	return specs, missing
}

// desiredSpec is the spec the keeper is to hold for a service, d the one built
// now. While none can be built, it is the spec the keeper holds already. A built
// spec that differs from the one the service runs is held aside until the
// service's next restart or start: it goes to the keeper while a restart
// or an apply is carried out for it (WhenIdle), or once the service
// is not running; the keeper replaces a running service whose spec changes. Of a
// kind whose changed spec is sent at once it goes now.
// ok is false only for a service that has neither spec, or does not run and waits
// for the new one (Outdated); the keeper therefore does not run it.
func (w *Warden) desiredSpec(of ipc.Service, d *SpecDraft) (ipc.LaunchSpec, bool) {
	running, has := w.facts.Spec(of)
	switch {
	case !d.Ready():
		return running, has && !(d.Outdated && !w.serviceRuns(of))
	case !has || d.SpecID == running.SpecID || w.keeper.swap[of] || w.kinds[of.Kind].SpecAtOnce || !w.serviceRuns(of):
		if d.Taken != nil {
			w.handle("core.spec", of.Name, d.Taken)
		}
		return d.LaunchSpec, true
	}
	return running, true
}

// serviceRuns reports whether the service runs or is about to run
// again: running, or just exited (the keeper starts it again at once). The
// keeper's hello names every service it has, so one not reported counts as
// running only before the hello: a keeper that has just started runs none.
func (w *Warden) serviceRuns(of ipc.Service) bool {
	s, ok := w.facts.Service(of)
	if !ok {
		return !w.keeper.helloSeen
	}
	return s.State == ipc.StateRunning || s.State == ipc.StateExited
}

// firstSpecsPending reports whether the first desired state waits: the keeper
// would start a service it does not run with the spec it stored, the one of
// before an update, as the new one cannot be built yet. It waits as a whole:
// one folder whose spec does not come keeps every service off until firstBy. A
// service that is no folder's keeps the others waiting only for the environment,
// which all of them need.
func (w *Warden) firstSpecsPending(built func(ipc.Service) *SpecDraft) bool {
	if w.keeper.firstBy.IsZero() || !w.clk.Now().Before(w.keeper.firstBy) {
		return false
	}
	return slices.ContainsFunc(w.services(), func(of ipc.Service) bool {
		_, reported := w.facts.Service(of)
		_, has := w.facts.Spec(of)
		if reported || !has || !w.mayStart(of) {
			return false
		}
		_, folder := of.Folder()
		d := built(of)
		return d.Missing != "" && (folder || d.Reason == launchspec.WaitsForEnvironment)
	})
}

// mayStart reports whether nothing of the host's keeps the service off: no hold,
// and a folder is enabled.
func (w *Warden) mayStart(of ipc.Service) bool {
	if folder, ok := of.Folder(); ok {
		if en, _ := w.facts.Enabled(folder); !en {
			return false
		}
	}
	return !w.holds.Held(of)
}

// startsService reports whether the desired state has the keeper start a
// service: one it does not run, of a folder enabled again, added, or no longer
// held; or one of a kind whose changed spec is sent at once.
func (w *Warden) startsService(built func(ipc.Service) *SpecDraft) bool {
	return slices.ContainsFunc(w.services(), func(of ipc.Service) bool {
		if !w.mayStart(of) {
			return false
		}
		if w.kinds[of.Kind].SpecAtOnce {
			return built(of).Ready()
		}
		return !w.serviceRuns(of) && built(of).Ready()
	})
}

// noteWaits writes what each service waits for that cannot start before its launch
// spec is built. One that runs, or that the keeper starts again by itself after an
// end, waits for nothing.
func (w *Warden) noteWaits(built func(ipc.Service) *SpecDraft) {
	waits := map[ipc.Service]string{}
	for _, of := range w.services() {
		s, _ := w.facts.Service(of)
		if _, has := w.facts.Spec(of); has && (w.serviceRuns(of) || s.State == ipc.StateBackoff) {
			continue
		}
		if d := built(of); d.Reason != "" {
			waits[of] = d.Reason
			if c := w.facts.SetOf(facts.FactWaitsFor, of, d.Reason); c != nil {
				w.logOf(of).Info("core.spec", "a service waits for its launch spec", "reason", d.Reason, "missing", d.Missing)
				w.changed(c)
			}
		}
	}
	for _, of := range w.facts.Services(facts.FactWaitsFor) {
		if waits[of] == "" {
			w.changed(w.facts.UnsetOf(facts.FactWaitsFor, of))
		}
	}
}

// readForPreparation has the inputs of the launch specs read again while a service
// waits for its preparation: its program may be in a PATH that the login shell gives
// by now. Less and less often, since what is missing may stay so. Nothing waits
// for it.
func (w *Warden) readForPreparation(built func(ipc.Service) *SpecDraft) {
	k := &w.keeper
	if !slices.ContainsFunc(w.services(), func(of ipc.Service) bool {
		return w.mayStart(of) && built(of).Reason == launchspec.WaitsForPreparation
	}) {
		k.reads = 0
		return
	}
	if now := w.clk.Now(); k.reads == 0 || !now.Before(k.readAt) {
		k.reads++
		k.readAt = now.Add(w.scaled(confirm.RetryAfter(k.reads)))
		w.readFirst(func() { w.stateDirty = true })
	}
}

// retrySpecs has the launch specs built again after a while: one that would go to
// the keeper now cannot be built, and nobody may tell once it can.
func (w *Warden) retrySpecs() {
	if w.keeper.retry != nil {
		return
	}
	w.keeper.retry = w.at(w.clk.Now().Add(w.scaled(launchspec.Retry)), Act, "spec_retry", func() {
		w.keeper.retry = nil
		w.stateDirty = true
	})
}

// specWaits reports whether a newly built spec of the service waits for its next
// restart.
func (w *Warden) specWaits(of ipc.Service) bool {
	d := w.buildSpec(of)
	running, has := w.facts.Spec(of)
	return d.Ready() && has && d.SpecID != running.SpecID
}

// swapSpec sends the service's newly built spec with the next desired state
// even though the service runs, which makes the keeper replace the service. With start
// one that waits for its next start is started with it.
func (w *Warden) swapSpec(of ipc.Service, start bool) {
	if w.keeper.swap == nil {
		w.keeper.swap = map[ipc.Service]bool{}
	}
	w.keeper.swap[of] = true
	if start && w.servers.KeeperHolds(of) { // another holder starts it for the spec itself
		w.keeper.start = append(w.keeper.start, of)
	}
	w.stateDirty = true
}

// startSwapped starts the services that waited out their restart delay, now that the
// keeper has their new specs.
func (w *Warden) startSwapped() {
	start := w.keeper.start
	w.keeper.start = nil
	for _, of := range start {
		if p, _ := w.facts.Service(of); p.State == ipc.StateBackoff { // else it has begun by now
			w.servers.RestartOf(of) // the keeper starts none that is held or disabled
		}
	}
}

// pushState sends the desired state (a spec for every service the keeper is to hold, the
// disabled folders, the holds) when it
// differs from what was last sent, or after the keeper's hello. Nothing is sent
// before the keeper's hello, which names the specs it holds: a service leaves the
// desired state only when it is removed, never because its spec is not ready. The
// first one waits a while for the specs of services that do not run
// (firstSpecsPending); one that has a service start waits for the inputs of its
// spec that are too old (readFirst). With no settings in force the keeper goes on
// with what it holds.
func (w *Warden) pushState() {
	w.stateDirty = false
	if w.dbRefused() || w.o.KeeperLink == nil || !w.keeper.helloSeen {
		return
	}
	drafts := map[ipc.Service]*SpecDraft{}
	built := func(of ipc.Service) *SpecDraft {
		d := drafts[of]
		if d == nil {
			d = w.buildSpec(of)
			drafts[of] = d
			if d.Missing != "" && w.mayStart(of) && (!w.serviceRuns(of) || w.kinds[of.Kind].SpecAtOnce) {
				w.retrySpecs()
			}
		}
		return d
	}
	w.noteWaits(built)
	w.readForPreparation(built)
	if w.unread || w.firstSpecsPending(built) || w.startsService(built) && w.readFirst(func() { w.stateDirty = true }) {
		return
	}
	w.keeper.firstBy = time.Time{}
	w.book.Keep(w.services())
	var specs, others []ipc.LaunchSpec
	var disabled []ipc.Service
	for _, of := range w.services() {
		if !w.servers.KeeperHolds(of) {
			if s, ok := w.desiredSpec(of, built(of)); ok {
				others = append(others, s)
			}
			continue
		}
		if folder, ok := of.Folder(); ok {
			if en, _ := w.facts.Enabled(folder); !en {
				disabled = append(disabled, of)
			}
		}
		if s, ok := w.desiredSpec(of, built(of)); ok {
			specs = append(specs, s)
		}
	}
	w.keeper.swap = nil
	defer w.startSwapped()
	w.wantServers(others)
	m := ipc.Message{Type: ipc.TypeSetState, Specs: specs, Disabled: disabled, Holds: slices.Concat(w.holds.All(w.servers.KeeperHolds), w.waitForFirst(specs), w.heldBetween(specs))}
	if last := w.keeper.lastState; last != nil && keeperlink.SameState(*last, m) {
		return
	}
	w.keeper.lastState = &m
	w.keeperSpecs(specs)
	defer w.stopHeld()
	w.sendKeeper(m, func(a ipc.Message) {
		if a.Refused() {
			// Sent again at the next health check, if nothing else
			// changes before.
			w.log.Warn("core.keeper", "keeper_refused", "the keeper refused the desired state", "code", a.Code, "error", a.Error)
			w.keeper.lastState = nil
			w.at(w.clk.Now().Add(w.scaled(healthInterval)), Act, "keeper_state_again", func() { w.stateDirty = true })
		}
	})
}

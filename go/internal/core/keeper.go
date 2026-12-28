package core

import (
	"slices"
	"syscall"
	"time"

	"nestbox/internal/core/facts"
	"nestbox/internal/core/keeperlink"
	"nestbox/internal/events"
	"nestbox/internal/ipc"
	"nestbox/internal/logx"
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
	// said: this warden's hello went to the keeper. A warden on trial is
	// refused everything before it, so nothing goes earlier: early holds
	// what was to be sent meanwhile, in order.
	said  bool
	early []earlyMessage
	// swap marks the services whose newly built spec goes to the keeper
	// with the next desired state although they run: a restart or
	// an apply is being carried out for them.
	swap map[ipc.Service]bool
	// firstBy is when the first desired state goes to the keeper at the
	// latest; zero once one went.
	firstBy time.Time
	// specsBy is until when a waiting restart waits for a launch spec that
	// cannot be built yet, from the keeper's hello on.
	specsBy time.Time
	// first is the one service that may be started for now, none for every one
	// (StartFirst); handing counts the switches of versions given to the
	// keeper and not acknowledged yet.
	first   ipc.Service
	handing int
	// switchID is the switch of versions that the keeper told of last.
	switchID string
}

// earlyMessage is a message to the keeper that waits for the hello.
type earlyMessage struct {
	m    ipc.Message
	done func(ipc.Message)
}

// SpecDraft is one service's launch spec while the contributors fill it in.
// A contributor that cannot give its part yet sets Missing; the folder then
// keeps the spec the keeper holds for it (Running), so a spec that is not
// ready never stops a service. Running is nil when the keeper holds none.
type SpecDraft struct {
	ipc.LaunchSpec
	Missing string
	Running *ipc.LaunchSpec
	// Sending says the spec being built goes to the keeper if it differs
	// from the one held: the keeper holds none, the service is not running, or
	// a restart or an apply is being carried out for the folder. A
	// contributor that puts a file in place for its part of the spec does it
	// then, and only then; otherwise the running service's files stay as they
	// are.
	Sending bool
	// KeepsEnvironment says whether the Claude Code of Exe can keep a
	// service's environment without a first session; nil while it is not
	// known. The module that gives Exe sets it.
	KeepsEnvironment *bool
}

// SpecContributor fills its part of the folder's launch spec: the working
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
	for of := range w.waits {
		w.checkIdle(of)
	}
}

// KeeperMessage queues a message from the keeper for the loop; any goroutine
// may call it.
func (w *Warden) KeeperMessage(m ipc.Message) {
	w.post(func() { w.handle("core.keeper", m.Type, func() { w.fromKeeper(m) }) })
}

func (w *Warden) fromKeeper(m ipc.Message) {
	k := &w.keeper
	switch m.Type {
	case ipc.TypeHello:
		k.helloSeen = true
		defer w.helloIfReady()
		w.setKeeperInfo(func(i *facts.KeeperInfo) {
			i.Version, i.KnownGoodWarden, i.Trial = m.Version, m.KnownGoodWarden, m.KeeperTrial
			i.WardenTrialEnds = m.WardenTrialEnds
		})
		w.markResponsive()
		w.keeperSpecs(m.Specs)
		for _, sp := range m.Services {
			w.serviceState(sp)
		}
		w.servicesKnown.Store(true)
		if !w.dbRefused() {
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
			i.Version, i.KnownGoodWarden, i.Trial = m.Version, m.KnownGoodWarden, m.KeeperTrial
			i.WardenTrialEnds = m.WardenTrialEnds
		})
		w.markResponsive()
		for _, s := range m.Services {
			w.serviceState(s)
		}
	case ipc.TypeServiceState:
		if m.Proc != nil {
			w.serviceState(*m.Proc)
		}
	case ipc.TypeSwitchState:
		if m.Switch != nil {
			w.readSwitch(m.Switch, m.CID)
		}
		if w.o.Passed != nil && !w.notPassed() {
			w.o.Passed()
		}
		w.openSocket()
	case ipc.TypeAck, ipc.TypeOutput:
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

func (w *Warden) serviceState(s ipc.ServiceProc) {
	// The service is known by its pid and start, which the warden reads
	// itself for a child of the keeper: on Linux a start is worked out from the
	// boot time, which moves when the clock is set, so a keeper and a warden
	// started at different times read different ones for the same process.
	if s.State == ipc.StateRunning && s.PID > 0 && w.o.KeeperPID > 0 {
		if p, err := w.o.Proc.Get(s.PID); err == nil && p.PPID == w.o.KeeperPID && !p.Start.IsZero() {
			s.Start = p.Start
		}
	}
	if !w.knows(s.Service) {
		w.log.Debug("core.keeper", "a service of a kind not known here is left alone", "kind", s.Kind, "name", s.Name)
		return
	}
	w.changed(w.facts.SetOf(facts.FactService, s.Service, s))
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
	if k.health.Responsive() {
		w.resolve(codeKeeperUnresponsive, "", "")
		w.log.Info("core.keeper", "the keeper answers again")
	}
}

// healthCheck asks the keeper for its health every interval. A request still
// unanswered at the next one makes the keeper unresponsive: the event opens
// and, once every folder is idle, the keeper is sent SIGTERM, and SIGKILL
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
	if w.o.KeeperPID > 0 && k.health.Terminate(w.facts.AllIdle()) {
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
		if w.knows(s.Service) {
			held[s.Service] = true
			w.changed(w.facts.SetOf(facts.FactSpec, s.Service, s))
		}
	}
	for _, of := range w.facts.Services(facts.FactSpec) {
		if !held[of] {
			w.changed(w.facts.UnsetOf(facts.FactSpec, of))
		}
	}
}

// noExecutable is why a launch spec cannot be built when no contributor gave
// the executable.
const noExecutable = "no executable"

// buildSpec assembles the launch spec of a folder's service from the
// contributors; missing says why it cannot be built now.
func (w *Warden) buildSpec(of ipc.Service) (spec ipc.LaunchSpec, missing string) {
	d := &SpecDraft{LaunchSpec: ipc.LaunchSpec{Service: of, Restart: ipc.DefaultRestart(),
		StopGrace: ipc.Duration(ipc.StopGrace)}}
	r, held := w.facts.Spec(of)
	if held {
		d.Running = &r
	}
	d.Sending = !held || w.keeper.swap[of] || !w.serviceRuns(of)
	for _, part := range w.specParts {
		w.handle("core.spec", of.Name, func() { part(of.Name, d) })
	}
	switch {
	case d.Missing != "":
		return ipc.LaunchSpec{}, d.Missing
	case d.Exe == "":
		return ipc.LaunchSpec{}, noExecutable
	}
	d.Service = of
	d.Env = keeperlink.SortedEnv(d.Env)
	return d.WithID(), ""
}

// Specs assembles every known folder's launch spec from the contributors.
// A folder whose spec cannot be built now is left out with the reason.
func (w *Warden) Specs() (specs []ipc.LaunchSpec, missing map[string]string) {
	missing = map[string]string{}
	for _, folder := range w.facts.Folders() {
		if s, why := w.buildSpec(ipc.Folder(folder)); why != "" {
			missing[folder] = why
		} else {
			specs = append(specs, s)
		}
	}
	return specs, missing
}

// desiredSpec is the spec the keeper is to hold for a known folder's service. While
// the contributors cannot build one, it is the spec the keeper holds already.
// A built spec that differs from the one the service runs is held aside until
// the service's next restart or start: it goes to the keeper while a restart
// or an apply is carried out for it (WhenIdle), or once the service
// is not running; the keeper replaces a running service whose spec changes.
// ok is false only for a folder that has neither spec, which the keeper
// therefore does not run.
func (w *Warden) desiredSpec(of ipc.Service) (ipc.LaunchSpec, bool) {
	built, why := w.buildSpec(of)
	running, has := w.facts.Spec(of)
	switch {
	case why != "":
		w.logOf(of).Debug("core.spec", "no launch spec yet; the keeper keeps the one it holds", "missing", why, "kept", has)
		return running, has
	case !has || built.SpecID == running.SpecID || w.keeper.swap[of] || !w.serviceRuns(of):
		return built, true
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
// one folder whose spec does not come keeps every service off until firstBy.
func (w *Warden) firstSpecsPending() bool {
	if w.keeper.firstBy.IsZero() || !w.clk.Now().Before(w.keeper.firstBy) {
		return false
	}
	for _, f := range w.facts.Folders() {
		of := ipc.Folder(f)
		_, reported := w.facts.Service(of)
		_, has := w.facts.Spec(of)
		if en, _ := w.facts.Enabled(f); !en || reported || !has || len(w.holds[of]) > 0 {
			continue
		}
		if _, why := w.buildSpec(of); why != "" {
			w.log.Debug("core.spec", "the first desired state waits for a launch spec", "folder", f, "missing", why)
			return true
		}
	}
	return false
}

// startsService reports whether the desired state has the keeper start a
// service it does not run: one of a folder enabled again, added, or no longer
// held.
func (w *Warden) startsService() bool {
	return slices.ContainsFunc(w.facts.Folders(), func(f string) bool {
		en, _ := w.facts.Enabled(f)
		return en && len(w.holds[ipc.Folder(f)]) == 0 && !w.serviceRuns(ipc.Folder(f))
	})
}

// specWaits reports whether a newly built spec of the service waits for its next
// restart.
func (w *Warden) specWaits(of ipc.Service) bool {
	built, why := w.buildSpec(of)
	running, has := w.facts.Spec(of)
	return why == "" && has && built.SpecID != running.SpecID
}

// swapSpec sends the service's newly built spec with the next desired state
// even though the service runs, which makes the keeper replace the service.
func (w *Warden) swapSpec(of ipc.Service) {
	if w.keeper.swap == nil {
		w.keeper.swap = map[ipc.Service]bool{}
	}
	w.keeper.swap[of] = true
	w.stateDirty = true
}

// pushState sends the desired state (a spec for every known folder and
// every extension's background service, the disabled ones, the holds) when it differs from what was last sent, or
// after the keeper's hello. Nothing is sent before the keeper's hello, which
// names the specs it holds: a folder leaves the desired state only when it is
// removed, never because its spec is not ready. The first one waits a while
// for the specs of services that do not run (firstSpecsPending); one that has a
// service start waits for the inputs of its spec that are too old (readFirst).
func (w *Warden) pushState() {
	w.stateDirty = false
	if w.dbRefused() || w.o.KeeperLink == nil || !w.keeper.helloSeen || w.firstSpecsPending() {
		return
	}
	if w.startsService() && w.readFirst(func() { w.stateDirty = true }) {
		return
	}
	w.keeper.firstBy = time.Time{}
	var specs []ipc.LaunchSpec
	var disabled []ipc.Service
	for _, f := range w.facts.Folders() {
		if en, _ := w.facts.Enabled(f); !en {
			disabled = append(disabled, ipc.Folder(f))
		}
		if s, ok := w.desiredSpec(ipc.Folder(f)); ok {
			specs = append(specs, s)
		}
	}
	w.keeper.swap = nil
	for _, fn := range w.extServices {
		more, off := fn()
		specs, disabled = append(specs, more...), append(disabled, off...)
	}
	m := ipc.Message{Type: ipc.TypeSetState, Specs: specs, Disabled: disabled, Holds: append(w.allHolds(), w.waitForFirst(specs)...)}
	if last := w.keeper.lastState; last != nil && keeperlink.SameState(*last, m) {
		return
	}
	w.keeper.lastState = &m
	w.keeperSpecs(specs)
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

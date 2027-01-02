package coretest

import (
	"bytes"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	"nestbox/internal/ipc"
	"nestbox/internal/keeper/channel"
	"nestbox/internal/logx"
	"nestbox/internal/proc"
	"nestbox/internal/switchlog"
)

// Receiver takes the keeper's messages: the warden, or a test that records
// them.
type Receiver interface {
	KeeperMessage(m ipc.Message)
}

// FakeKeeper stands in for the keeper. Every message passes through the real
// frame encoding both ways, so the wire form is exercised; it is delivered
// without a goroutine, so the loop stays deterministic. It follows the
// keeper's rules message by message (a contract test in the keeper's package
// plays one script against both): it says hello, naming the specs it holds
// and its services' states, as soon as a warden is attached; it keeps the desired state across warden
// restarts and answers the warden's hello with its pending records and each
// service's state; it answers each message but hello, health and get_output
// with an ack carrying the message's id and correlation id, and a message
// about a service it never had a spec for with an error; and it runs the
// services of the desired state with the keeper's rules: a hold keeps a service
// from starting and stops no service that runs; a changed spec or a restart
// replaces a running service, reported as exited and then running; a held
// service that ends, or is restarted, is held; the end of a hold starts a
// service that is not running.
//
// A service's process is a pid of its own and nothing else: a stop ends it at
// once (or with EndStopped, when Lingers is set), so the stop mode, the stop grace, the restart delays after a crash
// and the spacing of first starts are not modelled; with Delays set a service that ended
// by itself waits for its next start until Again. Its output is what a test
// gives with Output, kept per service across runs with a mark where each of
// the last four runs begins, as the keeper's output buffers are.
type FakeKeeper struct {
	T testing.TB

	mu      sync.Mutex
	to      Receiver
	sent    []ipc.Message // what the warden sent, in order
	Silent  bool          // answer nothing: a hung keeper
	Lingers bool          // a service that is stopped runs on until EndStopped
	Refuse  *ipc.Message  // answer every message but hello with this one's code and error (a warden on trial before its hello)
	// Delays has a service that ends by itself wait for its next start until Again, a
	// restart or the end of a hold, as the keeper's later restarts do; RefusesStarts has the system
	// refuse every start, after which the service waits so too.
	Delays        bool
	RefusesStarts bool
	// Clock, when set, tells when a run started and a state began, as the keeper does.
	Clock func() time.Time
	// Refusals are the errors, with their codes, that messages of a type are
	// answered with; Taken runs once a switch was acknowledged.
	Refusals map[string]*ipc.Message
	Taken    func()
	// Given are the journals of the switches it was sent, as they stood then.
	Given   []*switchlog.Journal
	Version string // its version, and the known-good warden's it names
	// KnownGood, when set, is the known-good warden's version it names
	// instead of Version: a new warden that passed its trial.
	KnownGood string
	services  map[ipc.Service]ipc.ServiceProc // each one's last reported state
	sups      map[ipc.Service]*fakeSup
	specs     map[ipc.Service]ipc.LaunchSpec
	order     []ipc.Service // the specs' services in the order they were given
	disabled  []ipc.Service
	holds     []ipc.Hold
	held      map[ipc.Service]bool // services with a hold, as of the last desired state
	listed    map[ipc.Service]bool // services in the last desired state's specs
	records   []ipc.Record
	nextPID   int
	out       []ipc.Message // replies queued while the lock is held
	outputs   map[ipc.Service]*fakeOutput
	health    map[string]*healthMessage // by type (wire)
}

// fakeOutput is one service's kept output and where its recent runs begin.
type fakeOutput struct {
	stdout, stderr []byte
	runs           []ipc.OutputRun
}

// fakeSup is one service's supervisor, as the keeper has one: it exists from
// the service's first spec for the keeper's lifetime.
type fakeSup struct {
	svc      ipc.Service
	spec     *ipc.LaunchSpec
	held     bool
	disabled bool
	pid      int
	start    time.Time // of the run
	state    string
	total    int
	asked    bool // the last run ended because the keeper was asked to end it
	channel  bool // its run was started with one
	ending   bool // it was stopped and lingers; replace says it is to start again
	replace  bool
}

// NewFakeKeeper returns a keeper with nothing running, of version "1.0.0",
// the harness's default version.
func NewFakeKeeper(t testing.TB) *FakeKeeper {
	return &FakeKeeper{T: t, Version: "1.0.0", services: map[ipc.Service]ipc.ServiceProc{}, sups: map[ipc.Service]*fakeSup{},
		specs: map[ipc.Service]ipc.LaunchSpec{}, held: map[ipc.Service]bool{}, listed: map[ipc.Service]bool{}, nextPID: 5000,
		outputs: map[ipc.Service]*fakeOutput{}, health: map[string]*healthMessage{}}
}

// Attach connects the keeper to a new warden (or a test's receiver) and says
// hello, naming the specs it holds, as the keeper does as soon as it has
// started the warden.
func (k *FakeKeeper) Attach(r Receiver) {
	k.mu.Lock()
	k.to = r
	k.mu.Unlock()
	k.Hello()
}

// wire passes a message through the frame encoding. A health check comes every 30 seconds,
// and a test that moves the clock by days has thousands of them, all the same but for their
// ids: one that is as the one before it is given as that one was read.
func (k *FakeKeeper) wire(m ipc.Message) ipc.Message {
	switch m.Type {
	case ipc.TypeHealth:
		bare := m
		bare.Type, bare.ID, bare.CID, bare.V = "", "", "", 0
		if !reflect.ValueOf(&bare).Elem().IsZero() { // it says something
			return k.encoded(m)
		}
	case ipc.TypeHealthReply:
	default:
		return k.encoded(m)
	}
	k.mu.Lock()
	last := k.health[m.Type]
	k.mu.Unlock()
	if last == nil || !last.as(m) {
		last = &healthMessage{given: m, read: k.encoded(m)}
		k.mu.Lock()
		k.health[m.Type] = last
		k.mu.Unlock()
	}
	again := last.read
	again.ID, again.CID = m.ID, m.CID
	again.Services = slices.Clone(again.Services)
	return again
}

// healthMessage is a health check that says nothing, or an answer, and as it was read.
type healthMessage struct{ given, read ipc.Message }

// as says whether m is the same, by all that an answer is made of (take).
func (h *healthMessage) as(m ipc.Message) bool {
	g := h.given
	return g.V == m.V && g.Version == m.Version && g.KnownGoodWarden == m.KnownGoodWarden && slices.Equal(g.Services, m.Services)
}

func (k *FakeKeeper) encoded(m ipc.Message) ipc.Message {
	var buf bytes.Buffer
	if err := ipc.WriteMessage(&buf, m); err != nil {
		k.T.Fatalf("keeper message: %v", err)
	}
	got, err := ipc.ReadMessage(&buf)
	if err != nil {
		k.T.Fatalf("keeper message: %v", err)
	}
	return got
}

// Send takes a message from the warden.
func (k *FakeKeeper) Send(m ipc.Message) error {
	m = k.wire(m)
	k.mu.Lock()
	if n := len(k.sent); n > 0 && m.Type == ipc.TypeHealth && k.sent[n-1].Type == ipc.TypeHealth {
		k.sent[n-1] = m // of the checks in a row the last one is kept
	} else {
		k.sent = append(k.sent, m)
	}
	if m.Type == ipc.TypeSwitch {
		if j, err := switchlog.Read(m.Journal); err == nil && j != nil {
			k.Given = append(k.Given, j)
		}
	}
	if !k.Silent {
		k.take(m)
	}
	k.mu.Unlock()
	k.flush()
	if m.Type == ipc.TypeSwitch && k.Taken != nil {
		k.Taken()
	}
	return nil
}

// TellSwitch tells the warden of the switch of versions j, as the keeper does
// at each change of its journal.
func (k *FakeKeeper) TellSwitch(j *switchlog.Journal) {
	k.mu.Lock()
	k.queue(switchState(j))
	k.mu.Unlock()
	k.flush()
}

func switchState(j *switchlog.Journal) ipc.Message {
	st := &ipc.SwitchState{To: j.To, Stage: j.Stage, Since: j.Since[j.Stage].Time}
	if r := j.Result; r != nil {
		st.Result = &ipc.SwitchResult{Outcome: r.Outcome, Stage: r.Stage, Code: r.Code, Detail: r.Detail, At: r.At.Time}
	}
	return ipc.Message{Type: ipc.TypeSwitchState, CID: j.ID, Switch: st}
}

// take acts on one message of the warden; the lock is held.
func (k *FakeKeeper) take(m ipc.Message) {
	ack := func(err error) {
		r := ipc.Message{Type: ipc.TypeAck, ID: m.ID, CID: m.CID, OK: err == nil}
		if err != nil {
			r.Error, r.Code = err.Error(), logx.CodeOf(err)
		}
		k.queue(r)
	}
	r := k.Refusals[m.Type]
	if k.Refuse != nil && m.Type != ipc.TypeHello {
		r = k.Refuse
	}
	if r != nil {
		k.queue(ipc.Message{Type: ipc.TypeAck, ID: m.ID, CID: m.CID, Code: r.Code, Error: r.Error})
		return
	}
	switch m.Type {
	case ipc.TypeHello:
		if len(k.records) > 0 {
			k.queue(ipc.Message{Type: ipc.TypePendingRecords, Records: k.records})
			k.records = nil
		}
		for _, f := range k.reported() {
			s := k.services[f]
			k.queue(ipc.Message{Type: ipc.TypeServiceState, Proc: &s})
		}
	case ipc.TypeHealth:
		var services []ipc.ServiceProc
		for _, f := range k.reported() {
			services = append(services, k.services[f])
		}
		k.queue(ipc.Message{Type: ipc.TypeHealthReply, ID: m.ID, CID: m.CID, Version: k.Version, Services: services,
			KnownGoodWarden: k.knownGood()})
	case ipc.TypeSetState:
		k.setState(m)
		ack(nil)
	case ipc.TypeStart, ipc.TypeStop, ipc.TypeRestart, ipc.TypeGetOutput:
		s := k.sups[m.Service]
		if s == nil {
			ack(logx.Code(fmt.Errorf("unknown service: %s %s", m.Kind, m.Name), ipc.CodeUnknownService))
			return
		}
		switch m.Type {
		case ipc.TypeGetOutput:
			r := ipc.Message{Type: ipc.TypeOutput, ID: m.ID, CID: m.CID, Service: m.Service}
			if o := k.outputs[m.Service]; o != nil {
				r.Stdout, r.Stderr, r.Runs = slices.Clone(o.stdout), slices.Clone(o.stderr), slices.Clone(o.runs)
			}
			k.queue(r)
			return
		case ipc.TypeStart:
			if s.pid == 0 && s.mayRun() {
				k.launch(s)
			}
		case ipc.TypeStop:
			if s.pid != 0 {
				k.stopped(s, false)
			} else if s.state != ipc.StateStopped {
				k.emit(s, ipc.StateStopped, nil)
			}
		case ipc.TypeRestart:
			if s.pid != 0 {
				k.stopped(s, true)
			} else if s.mayRun() {
				k.launch(s)
			}
		}
		ack(nil)
	case ipc.TypeChannelIn:
		switch s := k.sups[m.Service]; {
		case len(m.Line) >= channel.ExtChannelBuffer:
			ack(logx.Code(errors.New("the line is too long"), ipc.CodeLineTooLong))
		case s == nil || s.pid == 0 || !s.channel || m.PID != 0 && m.PID != s.pid:
			ack(logx.Code(errors.New("no channel is open"), ipc.CodeNoChannel))
		default:
			ack(nil)
		}
	case ipc.TypeSwitch: // it takes the switch; the warden runs on, and of an update by itself it is told
		ack(nil)
		if j, err := switchlog.Read(m.Journal); err == nil && j != nil && j.Kind == switchlog.KindRolling && j.Caller == switchlog.CallerAutomatic {
			self := switchlog.Self(proc.System())
			j.Driver = &self
			if err := switchlog.Write(m.Journal, j); err != nil {
				k.T.Fatal(err)
			}
			k.queue(switchState(j))
		}
	default:
		if !ipc.Known(m.Type) {
			ack(logx.Code(fmt.Errorf("unknown message type %s", m.Type), ipc.CodeUnknownMessage))
			return
		}
		ack(nil)
	}
}

func (k *FakeKeeper) knownGood() string {
	if k.KnownGood != "" {
		return k.KnownGood
	}
	return k.Version
}

// queue keeps a message to send once the lock is released.
func (k *FakeKeeper) queue(m ipc.Message) { k.out = append(k.out, m) }

// flush sends the queued messages to the warden, in order.
func (k *FakeKeeper) flush() {
	k.mu.Lock()
	out, to := k.out, k.to
	k.out = nil
	k.mu.Unlock()
	for _, m := range out {
		m.V = ipc.ProtocolVersion
		m = k.wire(m)
		if to != nil {
			to.KeeperMessage(m)
		}
	}
}

// Hello sends the keeper's hello, naming the specs it holds and its services'
// states.
func (k *FakeKeeper) Hello() {
	k.mu.Lock()
	var specs []ipc.LaunchSpec
	for _, svc := range k.order {
		specs = append(specs, k.specs[svc])
	}
	var services []ipc.ServiceProc
	for _, f := range k.reported() {
		services = append(services, k.services[f])
	}
	k.queue(ipc.Message{Type: ipc.TypeHello, Program: "keeper", Version: k.Version,
		Versions: []int{ipc.ProtocolVersion}, KnownGoodWarden: k.knownGood(), Specs: specs,
		Services: services})
	k.mu.Unlock()
	k.flush()
}

// StartAgain makes the keeper one that has just started, as after a reboot or
// once it has replaced itself: it holds the desired state it stored and runs
// nothing, until a warden gives it a state.
func (k *FakeKeeper) StartAgain() {
	k.mu.Lock()
	k.services, k.sups = map[ipc.Service]ipc.ServiceProc{}, map[ipc.Service]*fakeSup{}
	k.held, k.listed, k.outputs = map[ipc.Service]bool{}, map[ipc.Service]bool{}, map[ipc.Service]*fakeOutput{}
	k.to, k.out = nil, nil
	k.mu.Unlock()
}

// Holds makes spec the one that the keeper holds, and the service runs if it does,
// as a warden of another version gave it.
func (k *FakeKeeper) Holds(spec ipc.LaunchSpec) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.specs[spec.Service] = spec
	if s := k.sups[spec.Service]; s != nil {
		s.spec = &spec
	}
	p := k.services[spec.Service]
	p.SpecID = spec.SpecID
	k.services[spec.Service] = p
}

// Forgets makes the keeper one that holds no spec, as on a host whose services
// never started.
func (k *FakeKeeper) Forgets() {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.specs, k.order = map[ipc.Service]ipc.LaunchSpec{}, nil
}

// Records keeps pending records for the next warden hello, as the keeper
// keeps what happens while no warden listens.
func (k *FakeKeeper) Records(recs ...ipc.Record) {
	k.mu.Lock()
	k.records = append(k.records, recs...)
	k.mu.Unlock()
}

// Report sends one service's state as given, whatever the keeper's rules say.
func (k *FakeKeeper) Report(s ipc.ServiceProc) {
	k.mu.Lock()
	k.services[s.Service] = s
	k.queue(ipc.Message{Type: ipc.TypeServiceState, Proc: &s})
	k.mu.Unlock()
	k.flush()
}

// Wrote passes on lines that the run of svc wrote on its channel.
func (k *FakeKeeper) Wrote(svc ipc.Service, lines ...string) {
	var out []ipc.Message
	for _, l := range lines {
		out = append(out, ipc.Message{Line: l})
	}
	k.Channel(svc, k.PIDOf(svc), out...)
}

// Channel passes on what a run of svc wrote on its channel, whole lines or not.
func (k *FakeKeeper) Channel(svc ipc.Service, pid int, lines ...ipc.Message) {
	k.mu.Lock()
	for _, m := range lines {
		m.Type, m.Service, m.PID = ipc.TypeChannelOut, svc, pid
		k.queue(m)
	}
	k.mu.Unlock()
	k.flush()
}

// Exit ends the folder's service by itself, as ExitOf does.
func (k *FakeKeeper) Exit(folder string, code int) { k.ExitOf(ipc.Folder(folder), code) }

// ExitOf ends the service svc by itself with code, as a crash or a service
// that gives up: a held one is then held, a disabled or unlisted one stopped,
// any other started again at once (the keeper's first restart has no delay), or with
// Delays once its wait is over.
func (k *FakeKeeper) ExitOf(svc ipc.Service, code int) {
	k.mu.Lock()
	if s := k.sups[svc]; s != nil && s.pid != 0 {
		s.pid, s.asked = 0, false
		k.emit(s, ipc.StateExited, &code)
		switch {
		case s.disabled || s.spec == nil:
			k.emit(s, ipc.StateStopped, &code)
		case s.held:
			k.emit(s, ipc.StateHeld, &code)
		default:
			s.total++
			if k.Delays {
				k.emit(s, ipc.StateBackoff, &code)
			} else {
				k.launch(s)
			}
		}
	}
	k.mu.Unlock()
	k.flush()
}

// Again ends the wait of the folder's service for its next start, and reports whether it
// waited for one.
func (k *FakeKeeper) Again(folder string) bool {
	k.mu.Lock()
	s := k.sups[ipc.Folder(folder)]
	waited := s != nil && s.state == ipc.StateBackoff
	if waited {
		k.launch(s)
	}
	k.mu.Unlock()
	k.flush()
	return waited
}

// setState applies a desired state as the keeper does; the lock is held.
func (k *FakeKeeper) setState(m ipc.Message) {
	dis := map[ipc.Service]bool{}
	for _, f := range m.Disabled {
		dis[f] = true
	}
	held := map[ipc.Service]bool{}
	for _, h := range m.Holds {
		held[h.Service] = true
	}
	want := map[ipc.Service]bool{}
	k.specs, k.order = map[ipc.Service]ipc.LaunchSpec{}, nil
	for _, sp := range m.Specs {
		if sp.SpecID == "" {
			sp.SpecID = sp.ComputeID()
		}
		k.specs[sp.Service] = sp
		k.order = append(k.order, sp.Service)
		want[sp.Service] = true
		s := k.sups[sp.Service]
		if s == nil {
			s = &fakeSup{svc: sp.Service, held: held[sp.Service], disabled: dis[sp.Service], state: ipc.StateStopped}
			k.sups[sp.Service] = s
			k.setSpec(s, &sp)
			continue
		}
		hold, wasHeld := held[sp.Service], k.held[sp.Service]
		if hold && !wasHeld {
			k.setHeld(s, true) // first, so nothing below starts it
		}
		if dis[sp.Service] {
			k.setDisabled(s, true)
			k.setSpec(s, &sp)
		} else {
			k.setSpec(s, &sp)
			k.setDisabled(s, false)
		}
		if !hold && wasHeld {
			k.setHeld(s, false) // last, so it starts with the new spec
		}
	}
	var gone []ipc.Service
	for f := range k.sups {
		if !want[f] {
			gone = append(gone, f)
		}
	}
	slices.SortFunc(gone, ipc.CompareServices)
	for _, f := range gone {
		s := k.sups[f]
		k.setSpec(s, nil)
		if !held[f] && k.held[f] {
			k.setHeld(s, false)
		}
	}
	k.held, k.listed = held, want
	k.disabled, k.holds = slices.Clone(m.Disabled), slices.Clone(m.Holds)
}

func (s *fakeSup) mayRun() bool { return s.spec != nil && !s.disabled && !s.held }

// setSpec gives the supervisor a spec; nil unlists the service.
func (k *FakeKeeper) setSpec(s *fakeSup, spec *ipc.LaunchSpec) {
	old := s.spec
	s.spec = spec
	switch {
	case spec == nil:
		if s.pid != 0 {
			k.stopped(s, false)
		} else if s.state != ipc.StateStopped {
			k.emit(s, ipc.StateStopped, nil)
		}
	case old != nil && old.SpecID == spec.SpecID:
	case s.pid != 0:
		// A changed spec replaces the running service; a held or disabled
		// one is stopped and not started.
		k.stopped(s, !s.disabled && !s.held)
	case s.state == ipc.StateBackoff:
		// It keeps waiting; the new spec is used at the next start.
	case s.mayRun():
		k.launch(s)
	case s.held && !s.disabled && s.state != ipc.StateHeld:
		k.emit(s, ipc.StateHeld, nil)
	}
}

func (k *FakeKeeper) setDisabled(s *fakeSup, v bool) {
	was := s.disabled
	s.disabled = v
	switch {
	case v && s.pid != 0:
		k.stopped(s, false)
	case v && s.state != ipc.StateStopped:
		k.emit(s, ipc.StateStopped, nil)
	case !v && was && s.pid == 0 && s.mayRun():
		k.launch(s)
	}
}

func (k *FakeKeeper) setHeld(s *fakeSup, v bool) {
	was := s.held
	s.held = v
	switch {
	case v && s.pid == 0:
		k.emit(s, ipc.StateHeld, nil)
	case !v && was && s.pid == 0 && s.mayRun():
		k.launch(s)
	case !v && was && s.pid == 0 && s.state == ipc.StateHeld:
		k.emit(s, ipc.StateStopped, nil)
	}
}

// stopped ends the running service at once; replace says it was stopped to be
// started again, which a held or disabled one is not.
func (k *FakeKeeper) stopped(s *fakeSup, replace bool) {
	if k.Lingers {
		s.ending, s.replace = true, replace
		return
	}
	s.pid = 0
	code := 0
	s.asked = true
	if replace {
		k.emit(s, ipc.StateExited, &code)
		if s.mayRun() {
			k.launch(s)
			return
		}
	}
	if s.held {
		k.emit(s, ipc.StateHeld, &code)
	} else {
		k.emit(s, ipc.StateStopped, &code)
	}
}

// EndStopped ends the services that linger, and from now on a stop ends a
// service at once again.
func (k *FakeKeeper) EndStopped() {
	k.mu.Lock()
	k.Lingers = false
	var ending []ipc.Service
	for f, s := range k.sups {
		if s.ending {
			ending = append(ending, f)
		}
	}
	slices.SortFunc(ending, ipc.CompareServices)
	for _, f := range ending {
		s := k.sups[f]
		s.ending = false
		k.stopped(s, s.replace)
	}
	k.mu.Unlock()
	k.flush()
}

func (k *FakeKeeper) launch(s *fakeSup) {
	s.asked = false
	if k.RefusesStarts {
		code := ipc.ExitStartRefused
		k.emit(s, ipc.StateExited, &code)
		s.total++
		k.emit(s, ipc.StateBackoff, &code)
		return
	}
	if k.Clock != nil {
		s.start = k.Clock()
	}
	k.nextPID++
	s.pid, s.channel = k.nextPID, s.spec.Channel != ""
	o := k.output(s.svc)
	o.runs = append(o.runs, ipc.OutputRun{PID: s.pid, Stdout: len(o.stdout), Stderr: len(o.stderr)})
	if len(o.runs) > ipc.OutputRunsKept {
		o.runs = o.runs[len(o.runs)-ipc.OutputRunsKept:]
	}
	k.emit(s, ipc.StateRunning, nil)
}

// emit reports the supervisor's state, with the exit code of its last run.
func (k *FakeKeeper) emit(s *fakeSup, state string, code *int) {
	s.state = state
	p := ipc.ServiceProc{Service: s.svc, State: state, PID: s.pid, PGID: s.pid, Restarts: s.total, ExitCode: code,
		Asked: s.asked}
	if s.spec != nil {
		p.SpecID = s.spec.SpecID
	}
	if k.Clock != nil {
		p.Since = k.Clock()
		if s.pid != 0 {
			p.Start = s.start
		}
	}
	k.services[s.svc] = p
	k.queue(ipc.Message{Type: ipc.TypeServiceState, Proc: &p})
}

// reported lists the services the keeper reports: listed ones and any still
// running; the lock is held.
func (k *FakeKeeper) reported() []ipc.Service {
	var out []ipc.Service
	for f, p := range k.services {
		if k.listed[f] || p.State == ipc.StateRunning {
			out = append(out, f)
		}
	}
	slices.SortFunc(out, ipc.CompareServices)
	return out
}

func (k *FakeKeeper) output(svc ipc.Service) *fakeOutput {
	o := k.outputs[svc]
	if o == nil {
		o = &fakeOutput{}
		k.outputs[svc] = o
	}
	return o
}

// Output adds to what the folder's running service printed, on its standard
// output and its standard error.
func (k *FakeKeeper) Output(folder, stdout, stderr string) {
	k.OutputOf(ipc.Folder(folder), stdout, stderr)
}

// OutputOf is Output for the service svc.
func (k *FakeKeeper) OutputOf(svc ipc.Service, stdout, stderr string) {
	k.mu.Lock()
	o := k.output(svc)
	o.stdout = append(o.stdout, stdout...)
	o.stderr = append(o.stderr, stderr...)
	k.mu.Unlock()
}

// PID is the pid of the folder's running service; 0 when none runs.
func (k *FakeKeeper) PID(folder string) int { return k.PIDOf(ipc.Folder(folder)) }

// PIDOf is PID for the service svc.
func (k *FakeKeeper) PIDOf(svc ipc.Service) int {
	k.mu.Lock()
	defer k.mu.Unlock()
	if s := k.sups[svc]; s != nil {
		return s.pid
	}
	return 0
}

// Sent lists the messages the warden sent, optionally only of one type.
func (k *FakeKeeper) Sent(typ string) []ipc.Message {
	k.mu.Lock()
	defer k.mu.Unlock()
	var out []ipc.Message
	for _, m := range k.sent {
		if typ == "" || m.Type == typ {
			out = append(out, m)
		}
	}
	return out
}

// Last is the last message of a type the warden sent; ok false when none.
func (k *FakeKeeper) Last(typ string) (ipc.Message, bool) {
	s := k.Sent(typ)
	if len(s) == 0 {
		return ipc.Message{}, false
	}
	return s[len(s)-1], true
}

// Services lists each service as last reported, by kind and name.
func (k *FakeKeeper) Services() []ipc.ServiceProc {
	k.mu.Lock()
	defer k.mu.Unlock()
	var out []ipc.ServiceProc
	for _, s := range k.services {
		out = append(out, s)
	}
	slices.SortFunc(out, func(a, b ipc.ServiceProc) int { return ipc.CompareServices(a.Service, b.Service) })
	return out
}

// State is the desired state the keeper keeps.
func (k *FakeKeeper) State() (specs map[ipc.Service]ipc.LaunchSpec, disabled []ipc.Service, holds []ipc.Hold) {
	k.mu.Lock()
	defer k.mu.Unlock()
	specs = map[ipc.Service]ipc.LaunchSpec{}
	for f, s := range k.specs {
		specs[f] = s
	}
	return specs, slices.Clone(k.disabled), slices.Clone(k.holds)
}

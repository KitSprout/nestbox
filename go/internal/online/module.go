// Package online keeps each enabled folder's service online. It judges each
// service from the keeper's word on its process, the status line in its
// output, the lines of its debug logs and a probe of the backend; it
// orders restarts the keeper does not do by itself (a service that runs but
// cannot be reached, services after the network returns, a restart asked for);
// it holds a folder whose cause only a person can fix and lets it go once the
// cause is gone; and it raises the events of a folder that stays down, comes
// back, or registers as a different computer. The keeper restarts a service
// that ended with its own delays, so a crash loop is never dense.
//
// The status line and the debug logs are undocumented Claude Code output;
// when neither can be read the judgement uses the process and the probe and
// marks the folder limited.
package online

import (
	"context"
	"errors"
	"os"
	"strings"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/statusdoc"
	"nestbox/internal/core/whenidle"
	"nestbox/internal/decl"
	"nestbox/internal/ipc"
	"nestbox/internal/logx"
	"nestbox/internal/online/netprobe"
	"nestbox/internal/proc"
	"nestbox/internal/store"
)

// Restart reasons the module records.
const (
	restartRequested        = "requested"
	restartOffline          = "offline"
	restartNetworkRecovered = "network_recovered"
	restartExited           = "exited"
	// restartSystemService is a service started again after the whole system
	// service stopped and started (an install over a running one, a reboot):
	// its run ended while no warden was there. It counts in the daily record
	// as a planned restart and is the folder's last restart like any other.
	restartSystemService = "system_service"
)

// firstLooks are the judgements after a service starts, before the regular
// ones every signalInterval: a new service is seen online within seconds,
// and one slowed down (a loaded host, the system's first check of a new
// executable) within a few more. Each look is one output request.
var firstLooks = []time.Duration{time.Second, 3 * time.Second, 5 * time.Second, 10 * time.Second,
	15 * time.Second, 20 * time.Second}

// testProbeEnv, in the warden's environment, replaces the probe's answer:
// "ok" or "fail", or "file:<path>", where each probe reads the file and fails
// while it holds "fail". The system service passes NESTBOX_TEST_* variables to
// the warden only in a test build, so a release never sees it.
const testProbeEnv = "NESTBOX_TEST_PROBE"

// Option tunes the module, for tests.
type Option func(*Module)

// WithProbe replaces the probe of the backend; proxy is the service's
// HTTPS_PROXY.
func WithProbe(p func(ctx context.Context, proxy string) error) Option {
	return func(m *Module) { m.probe = p }
}

// WithTimerScale multiplies the wait for a started service to register and
// the time between judgements; the test build sets it so a scenario need not
// wait the real minutes. Zero or less means 1.
func WithTimerScale(f float64) Option {
	return func(m *Module) {
		if f > 0 {
			m.scale = f
		}
	}
}

// Module is the online module.
type Module struct {
	// unloaded says that what earlier wardens recorded could not be read.
	unloaded bool
	c        core.Core
	probe    func(ctx context.Context, proxy string) error
	scale    float64 // WithTimerScale; zero is 1

	loc      *time.Location // WithLocation; nil is the local zone
	day      map[string]*dayTrack
	lookedTo time.Time // an earlier warden's last look at any folder

	probeState   probeState
	probeRunning bool
	bootRetries  int // the retries of a failed first probe so far
	exe, version string
	setupDone    bool
	exiting      bool // a restart of every folder ended this warden's work: it asked to end
	firstDone    bool
	f            map[string]*folderState

	procs              Processes // the host's
	looking, lookAgain bool      // lookElsewhere is under way, and asked for meanwhile
}

// folderState is what the module keeps about one folder.
type folderState struct {
	pid     int       // the running service's pid; 0 when none runs
	run     facts.Run // the run a verdict is about: the running one or the last that ended
	before  facts.Run // the last run with a process before that one
	ran     bool      // a run ended by itself since the service was last stopped or held
	started time.Time // when it started
	verdict facts.Verdict
	limited bool
	// refused is since when Claude Code refuses the folder's runs as already
	// served; zero when its last run was not.
	refused time.Time

	notOnline   time.Time // not online since, while enabled
	downEmitted bool
	offline     time.Time // running, probe fine, not online since
	ordered     bool      // a restart was ordered for this stretch
	recovering  bool      // the probe came back; grace runs until graceUntil
	graceUntil  time.Time
	reading     bool // an output read and judgement is under way

	needs        string // the module's hold reason, while it holds the folder
	needsDetail  string
	needsRun     facts.Run    // the run that showed the cause; the zero value when none is known
	trialAt      time.Time    // when a held folder gets its trial start
	trial        bool         // a trial run is under way
	notified     int          // the pid whose trust refusal was sent on
	trustStopped int          // the pid stopped for the folder list's trust hold
	stopAsked    int          // the pid this module asked the keeper to stop
	logEnded     map[int]bool // the ended runs whose output goes to the service log
	// lastOutput is the last line the last run that ended printed, and
	// outputLogged says that run's output went to the service log: what a
	// folder_down event quotes and points to.
	lastOutput   string
	outputLogged bool
	lastEnd      string               // how the last run that ended ended ("exit 1")
	reported     bool                 // this warden has had a report of the folder's service
	recorded     bool                 // a verdict was recorded since the start
	restored     facts.Verdict        // the verdict an earlier warden recorded, until this warden judges
	restoredPID  int                  // the run that verdict was judged for
	sessions     map[string]time.Time // the logs of the sessions whose processes run, with when each was first seen
	unnamed      bool                 // one of these processes does not tell its session
	takenUp      int                  // the run that was there before this warden and whose start is not known
	loginAsked   int                  // the pid whose login error was sent on to the login's module
	logTold      int                  // the pid whose empty debug log was reported
	logRead      int                  // the pid whose readable debug log was reported
	staleRun     int                  // the run whose stale heartbeats stretch is followed
	staleSince   time.Time            // when that stretch began; zero when the heartbeats are fresh
	// lacks is since when the run lackRun shows nothing of a capability that it
	// should show by now (see).
	lackRun int
	lacks   map[string]time.Time

	pending     string // the reason of a restart ordered and not yet seen
	pendingBy   string
	lastRestart restartRecord

	envID       string
	seen        time.Time
	newComputer bool

	// cutFrom: the running service's own text shows it cut off from the
	// backend since then (its own clock, else this warden's first look);
	// zero while it does not.
	cutFrom time.Time
	// restoredCut: the cutFrom recorded for the run restoredPID names.
	restoredCut time.Time
	// unsaved: the row was not written because a switch of versions is under
	// way (save).
	unsaved bool
	// netTrial: the hold of a cut-off service was let go for one start while
	// the probe still fails.
	netTrial bool
	account  account // the one the running service was started under
	// elsewhere is a server in the folder that nestbox did not start; nil for none.
	elsewhere *elsewhere
}

type restartRecord struct {
	At     time.Time `json:"at"`
	Reason string    `json:"reason"`
	By     string    `json:"by,omitempty"`
}

// scaled returns d at the module's timer scale.
func (m *Module) scaled(d time.Duration) time.Duration {
	if m.scale > 0 {
		return time.Duration(float64(d) * m.scale)
	}
	return d
}

// New returns the module.
func New(opts ...Option) *Module {
	m := &Module{procs: Processes{Proc: proc.System(), Cwd: proc.Cwd}}
	for _, o := range opts {
		o(m)
	}
	if m.probe == nil {
		switch v := os.Getenv(testProbeEnv); {
		case strings.HasPrefix(v, "file:"):
			m.probe = func(context.Context, string) error {
				if b, _ := os.ReadFile(strings.TrimPrefix(v, "file:")); strings.TrimSpace(string(b)) == "fail" {
					return errors.New("the test build's probe fails")
				}
				return nil
			}
		case v == "ok":
			m.probe = func(context.Context, string) error { return nil }
		case v == "fail":
			m.probe = func(context.Context, string) error { return errors.New("the test build's probe fails") }
		default:
			m.probe = func(ctx context.Context, proxy string) error { return netprobe.TLSProber{}.Probe(ctx, proxy) }
		}
	}
	return m
}

// Name is the module's name.
func (*Module) Name() string { return Name }

// Start loads what earlier wardens recorded, registers the contributors,
// subscribers, the restart operation and the timers.
func (m *Module) Start(c core.Core) error {
	m.c = c
	m.f = map[string]*folderState{}
	m.exiting = false
	m.bootRetries = 0
	m.looking, m.lookAgain = false, false
	m.loadInstall()
	err := m.load()
	if m.unloaded = err != nil; m.unloaded {
		c.Log().WarnErr("online.start", logx.Code(err, "db_read"), "what earlier wardens recorded could not be read")
	}
	m.adoptDownEvents()
	c.Contribute(core.StatusPart(m.status))
	c.Contribute(core.ReportPart(m.reportPart))
	c.Contribute(core.ImpactPart(m.impact))
	c.Contribute(core.OnlineReader(m.wereOnline))
	c.Handle(OpRestart, m.restart)
	c.Handle(OpHistory, m.historyOp)
	c.Handle(OpStates, m.statesOp)
	c.On(core.OnService(facts.FactService, decl.JudgedOnline, core.Observe, m.onService))
	c.On(core.OnService(facts.FactWaitsFor, decl.JudgedOnline, core.Observe, func(ch facts.Change) { m.judgeWaiting(ch.Service.Name) }))
	c.On(core.OnFact(facts.FactEnabled, core.Judge, m.onEnabled))
	c.On(core.OnNotify(core.NotifySessionProcesses, core.Observe, m.sessionsRun))
	c.On(core.OnFact(facts.FactSwitch, core.Observe, func(facts.Change) {
		for folder, s := range m.f {
			if s.unsaved {
				m.save(folder)
			}
		}
	}))
	c.On(core.OnNotify(whenidle.NotifyRestart, core.Observe, m.onRestarting))
	c.On(core.OnNotify(core.NotifyEventAcknowledged, core.Observe, m.onAcknowledged))
	c.On(core.OnNotify(core.NotifyLoginRead, core.Observe, m.onLoginRead))
	c.On(core.OnSignal(signalConfigChange, core.Judge, func(core.Signal) { m.readSettings() }))
	m.startDaily()
	c.At(c.Now(), core.Observe, "online.probe", m.runProbe)
	c.At(c.Now().Add(coredecl.RecheckInterval), core.Judge, "online.settings", m.settingsTick)
	c.At(c.Now().Add(m.scaled(signalInterval)), core.Judge, "online.judge", m.tick)
	return nil
}

// status adds the module's folder fields.
func (m *Module) status(b *statusdoc.Builder) {
	for _, folder := range m.c.Facts().Folders() {
		s := m.state(folder)
		if s.lastRestart.At.IsZero() && m.unloaded {
			b.UnreadFolder(folder, "last_restart", Name, b.Now())
		} else if s.lastRestart.At.IsZero() {
			b.Folder(folder, "last_restart", nil, Name)
		} else {
			b.Folder(folder, "last_restart", map[string]string{"at": s.lastRestart.At.UTC().Format(time.RFC3339),
				"reason": s.lastRestart.Reason}, Name)
		}
		b.Folder(folder, "limited", s.limited, Name)
		b.Folder(folder, "new_computer", s.newComputer, Name)
		if s.elsewhere == nil {
			b.Folder(folder, "served_elsewhere", nil, Name)
		} else {
			b.Folder(folder, "served_elsewhere", *s.elsewhere, Name)
		}
	}
}

// onEnabled forgets a removed folder and closes the down event of a
// disabled or removed one.
func (m *Module) onEnabled(ch facts.Change) {
	en, _ := ch.New.(bool)
	if ch.New != nil && en {
		return
	}
	s := m.state(ch.Key)
	m.c.Resolve(codeFolderDown, ch.Key, "")
	s.notOnline, s.downEmitted, s.offline, s.ordered = time.Time{}, false, time.Time{}, false
	s.elsewhere = nil
	if s.needs != "" {
		s.trial = false // its event ends too
		m.release(ch.Key)
	}
	if ch.New == nil {
		m.c.Resolve(codeFolderNewComputer, ch.Key, "")
		m.forgetAccount(ch.Key)
		delete(m.f, ch.Key)
		_ = m.c.Tx(func(tx *store.Tx) error {
			_, err := tx.Exec(`DELETE FROM online_runtime WHERE folder = ?`, ch.Key)
			return err
		})
	}
}

// onService follows the keeper's reports: a new run is recorded with why it
// started; an ended run's output is read for its cause.
func (m *Module) onService(ch facts.Change) {
	p, ok := ch.New.(ipc.ServiceProc)
	if !ok {
		return
	}
	folder := ch.Service.Name
	s := m.state(folder)
	if p.State == ipc.StateRunning && p.PID != s.pid {
		defer m.lookElsewhere()
	}
	first := !s.reported
	s.reported = true
	s.noteRun(p, m.c.Now())
	switch {
	case first && p.State == ipc.StateRunning && s.pid == 0 && s.restored.State != "" &&
		(p.PID == s.restoredPID || s.restoredPID == 0):
		// The keeper kept this service running while no warden was there: it
		// is taken up as it is, with the verdict the last warden recorded for
		// this very run, until the next judgement; a restart ordered before
		// stays pending. A run that started while no warden was there is a
		// new run: the recorded verdict was of the one before. A record of
		// an earlier build names no run and is taken up as before.
		s.pid, s.started = p.PID, p.Start
		if s.started.IsZero() {
			s.started, s.takenUp = m.c.Now(), p.PID
		}
		s.verdict = s.restored
		s.cutFrom = s.restoredCut
		m.takeUpAccount(folder)
		m.publish(folder, s.restored)
		m.c.At(m.c.Now().Add(firstLooks[0]), core.Judge, "online.first_look", func() {
			if cur, ok := m.c.Servers().State(folder); ok && cur.State == ipc.StateRunning && cur.PID == p.PID {
				m.readOutput(folder, 0, time.Time{}, cur)
			}
		})
	case p.State == ipc.StateRunning && p.PID != s.pid:
		ended, endedStart := s.pid, s.started
		s.pid, s.started = p.PID, p.Start
		if s.started.IsZero() {
			s.started = m.c.Now()
		}
		reason, by := s.pending, s.pendingBy
		// A trial start while the network is gone, and a start the keeper
		// made before a hold reached it, are no restart: only the start that
		// comes back online counts (trialConnected, releaseHold).
		uncounted := s.netTrial || m.heldUnreachable(folder)
		if reason == "" && (ended != 0 || s.ran) && !uncounted {
			reason = restartExited
		}
		if reason == "" && ended == 0 && s.restoredPID != 0 && p.PID != s.restoredPID {
			// The run an earlier warden recorded ended while no warden was
			// there, and this is its folder's service started again.
			reason = restartSystemService
		}
		s.restoredPID = 0
		s.ran = false
		s.pending, s.pendingBy = "", ""
		if reason != "" {
			s.lastRestart = restartRecord{At: s.started, Reason: reason, By: by}
			m.countRestart(folder, reason, s.verdict.Reason == reasonAlreadyServed)
		}
		s.offline, s.ordered, s.cutFrom = time.Time{}, false, time.Time{}
		m.askAccount(folder)
		m.save(folder) // the verdict recorded from now on is this run's
		switch {
		case s.netTrial:
			// Held again at once, so that it is not started again
			// when the trial ends without the network; the trial run itself
			// goes on.
			m.c.Services().Hold(ch.Service, reasonUnreachable)
		case m.heldUnreachable(folder):
			// Started while the hold was on its way to the keeper.
			s.stopAsked = p.PID
			m.c.Servers().Stop(folder)
		}
		if ended != 0 {
			m.noteEndedRunLog(folder, s, ended, endedStart)
			m.readOutput(folder, ended, endedStart, p)
		}
		pid := p.PID
		for _, d := range firstLooks {
			m.c.At(m.c.Now().Add(d), core.Judge, "online.first_look", func() {
				if cur, ok := m.c.Servers().State(folder); ok && cur.State == ipc.StateRunning && cur.PID == pid {
					m.readOutput(folder, 0, time.Time{}, cur)
				}
			})
		}
		m.verdict(folder, judgement{State: StateStarting}, nil)
	case p.State != ipc.StateRunning && s.pid != 0:
		ended := s.pid
		m.noteEndedRunLog(folder, s, ended, s.started)
		s.pid, s.cutFrom = 0, time.Time{}
		m.forgetAccount(folder)
		if s.netTrial {
			s.netTrial = false
			m.c.Log().Info("online.hold", "the trial start did not reach the backend; the folder stays held", "folder", folder)
		}
		s.ran = p.State == ipc.StateExited || p.State == ipc.StateBackoff
		if m.unarranged(folder, ended, p) {
			// Judged now: the output arrives after the next run may have
			// begun, or ended too.
			if s.logEnded == nil {
				s.logEnded = map[int]bool{}
			}
			s.logEnded[ended] = true
		}
		m.readOutput(folder, ended, s.started, p)
	default:
		if p.State == ipc.StateStopped || p.State == ipc.StateHeld {
			s.ran = false
		}
		m.judgeStopped(folder, p)
	}
}

// noteRun keeps which run the folder's verdicts are about: the one with a process,
// else the last that ended. A start that was refused is a run of its own, and so is
// one that ended by itself before this warden saw its process; the end of a run
// that the keeper was asked to end says nothing of another.
func (s *folderState) noteRun(p ipc.ServiceProc, now time.Time) {
	r := facts.RunOf(p)
	if r == (facts.Run{}) {
		refused := p.State == ipc.StateExited && p.EndReason() == ipc.ReasonStartRefused
		if !refused && (s.run != (facts.Run{}) || p.Asked || p.EndReason() == "") {
			return
		}
		if r = facts.EndedAt(p.Since); p.Since.IsZero() {
			r = facts.EndedAt(now)
		}
	}
	if r != s.run && s.run.PID != 0 {
		s.before = s.run
	}
	s.run = r
}

// runOf is the run of a process of the folder's service; the zero value for one of
// long ago.
func (s *folderState) runOf(pid int) facts.Run {
	for _, r := range []facts.Run{s.run, s.before} {
		if pid != 0 && r.PID == pid {
			return r
		}
	}
	return facts.Run{}
}

// publish writes the folder's verdict with the run it is about: for a cause only a
// person can fix the run that showed it, whichever runs by now.
func (m *Module) publish(folder string, v facts.Verdict) {
	s := m.state(folder)
	v.Run = s.run
	if s.needs != "" && !s.trial {
		v.Run = s.needsRun
	}
	m.c.Publish(facts.SetOnline(ipc.Folder(folder), v))
}

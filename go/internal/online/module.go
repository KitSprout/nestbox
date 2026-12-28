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
	"bytes"
	"path/filepath"

	"nestbox/internal/claudetext"
	"nestbox/internal/clock"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/fsx"
	"nestbox/internal/textfmt"
	"runtime"

	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"nestbox/internal/ccsettings"
	"os"
	"slices"
	"strings"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/statusdoc"
	"nestbox/internal/core/whenidle"
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/online/netprobe"
	"nestbox/internal/store"
	"nestbox/internal/sysservice"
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
	c     core.Core
	probe func(ctx context.Context, proxy string) error
	scale float64 // WithTimerScale; zero is 1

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
}

// folderState is what the module keeps about one folder.
type folderState struct {
	pid     int       // the running service's pid; 0 when none runs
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
	lastEnd      string        // how the last run that ended ended ("exit 1")
	reported     bool          // this warden has had a report of the folder's service
	recorded     bool          // a verdict was recorded since the start
	restored     facts.Verdict // the verdict an earlier warden recorded, until this warden judges
	restoredPID  int           // the run that verdict was judged for
	loginAsked   int           // the pid whose login error was sent on to the login's module
	logTold      int           // the pid whose empty debug log was reported
	logRead      int           // the pid whose readable debug log was reported
	staleRun     int           // the run whose stale heartbeats stretch is followed
	staleSince   time.Time     // when that stretch began; zero when the heartbeats are fresh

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
	m := &Module{}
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
	m.loadInstall()
	if err := m.load(); err != nil {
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
	c.On(core.OnFact(facts.FactSwitch, core.Observe, func(facts.Change) {
		for folder, s := range m.f {
			if s.unsaved {
				m.save(folder)
			}
		}
	}))
	c.On(core.OnNotify(whenidle.NotifyRestart, core.Observe, m.onRestarting))
	c.On(core.OnNotify(core.NotifyEventAcknowledged, core.Observe, m.onAcknowledged))
	c.On(core.OnSignal(signalConfigChange, core.Judge, func(core.Signal) { m.readSettings() }))
	m.startDaily()
	c.At(c.Now(), core.Observe, "online.probe", m.runProbe)
	c.At(c.Now().Add(coredecl.RecheckInterval), core.Judge, "online.settings", m.settingsTick)
	c.At(c.Now().Add(m.scaled(signalInterval)), core.Judge, "online.judge", m.tick)
	return nil
}

func (m *Module) state(folder string) *folderState {
	s := m.f[folder]
	if s == nil {
		s = &folderState{}
		m.f[folder] = s
		m.adoptHold(folder, s)
	}
	return s
}

// adoptHold takes up a hold of this module that an earlier warden placed: the
// core keeps it, the cause and the trial start timer are the module's own
// memory. The folder gets a trial start soon, and a variable's hold is
// re-read at once.
func (m *Module) adoptHold(folder string, s *folderState) {
	for _, h := range m.c.Services().Holds(ipc.Folder(folder)) {
		// A hold while the network is gone needs no person: the probe ends it.
		if h.Module == Name && h.Reason != reasonUnreachable {
			s.needs, s.trialAt = h.Reason, m.c.Now()
			return
		}
	}
}

// adoptDownEvents takes up the folder_down events an earlier warden left
// open, so the folder's return online closes them as it closes its own, and
// keeps folder.new_computer only where its event is still open.
func (m *Module) adoptDownEvents() {
	open, err := m.c.Events().Open(context.Background())
	if err != nil {
		m.c.Log().WarnErr("online.start", logx.Code(err, "db_read"), "the open events could not be read; a down event an earlier warden opened stays until it is closed by hand")
		return
	}
	newComputer := map[string]bool{}
	for _, e := range open {
		if e.Code == codeFolderDown.Name() && e.Folder != "" {
			m.state(e.Folder).downEmitted = true
		}
		if e.Code == codeFolderNewComputer.Name() {
			newComputer[e.Folder] = true
		}
	}
	// folder.new_computer shows the open event: a mark whose event was
	// acknowledged or closed meanwhile goes.
	for folder, s := range m.f {
		if s.newComputer && !newComputer[folder] {
			s.newComputer = false
			m.save(folder)
		}
	}
}

// onAcknowledged clears folder.new_computer once its event is acknowledged.
func (m *Module) onAcknowledged(data any) {
	a, ok := data.(core.EventAcknowledged)
	if !ok || a.Code != codeFolderNewComputer.Name() || a.Folder == "" {
		return
	}
	if s, ok := m.f[a.Folder]; ok && s.newComputer {
		s.newComputer = false
		m.save(a.Folder)
	}
}

// loadInstall reads the Claude Code version install verified and whether
// setup is complete.
func (m *Module) loadInstall() {
	err := m.c.Tx(func(tx *store.Tx) error {
		var v string
		switch err := tx.QueryRow(`SELECT value FROM setup_steps WHERE name = ?`, sysservice.ClaudeRow).Scan(&v); {
		case err == nil:
			var r struct {
				Version string `json:"version"`
				Exe     string `json:"exe"`
			}
			if json.Unmarshal([]byte(v), &r) == nil {
				m.exe, m.version = r.Exe, r.Version
			}
		case !errors.Is(err, sql.ErrNoRows):
			return err
		}
		var n int
		if err := tx.QueryRow(`SELECT count(*) FROM setup_steps WHERE name = ?`, sysservice.SetupCompleteRow).Scan(&n); err != nil {
			return err
		}
		m.setupDone = n > 0
		return nil
	})
	if err != nil {
		m.c.Log().WarnErr("online.start", logx.Code(err, "db_read"), "install's records could not be read")
	}
}

func (m *Module) load() error {
	return m.c.Tx(func(tx *store.Tx) error {
		rows, err := tx.Query(`SELECT folder, state, reason, last_restart_at, last_restart_reason, last_restart_by, env_id, seen,
			new_computer, first_enable_done, limited, pending, pending_by, pid, cut_from FROM online_runtime`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var folder, state, vreason, reason, by, env, pending, pendingBy string
			var at, seen, cut int64
			var nc, first, limited, pid int
			if err := rows.Scan(&folder, &state, &vreason, &at, &reason, &by, &env, &seen, &nc, &first, &limited, &pending,
				&pendingBy, &pid, &cut); err != nil {
				return err
			}
			s := m.state(folder)
			if at > 0 {
				s.lastRestart = restartRecord{At: time.UnixMilli(at).UTC(), Reason: reason, By: by}
			}
			s.envID, s.newComputer = env, nc != 0
			// The verdict itself is judged again; until then status shows the
			// limited mark the last judgement gave.
			s.limited = limited != 0
			s.restored, s.restoredPID = facts.Verdict{State: state, Reason: vreason, Limited: limited != 0}, pid
			s.pending, s.pendingBy = pending, pendingBy
			if seen > 0 {
				s.seen = time.UnixMilli(seen).UTC()
			}
			if cut > 0 {
				s.restoredCut = time.UnixMilli(cut).UTC()
			}
			if first != 0 {
				m.firstDone = true
			}
		}
		return rows.Err()
	})
}

// restarting says whether a switch of versions has everything stop and start.
func (m *Module) restarting() bool { return m.c.Facts().Restarting() != nil }

// wereOnline are the folders that an earlier warden recorded as online.
func (m *Module) wereOnline() []string {
	var out []string
	for folder, s := range m.f {
		if s.restored.State == StateOnline {
			out = append(out, folder)
		}
	}
	slices.Sort(out)
	return out
}

// save records the folder's runtime row. While a switch of versions has
// everything stop and start, the rows stay as it found them: they say which
// services were online when it began, by which the new version is judged,
// whichever warden asks.
func (m *Module) save(folder string) {
	s := m.state(folder)
	if s.unsaved = m.restarting(); s.unsaved {
		return
	}
	first := 0
	if folder == core.EntryFolder && m.firstDone {
		first = 1
	}
	ms := func(t time.Time) int64 {
		if t.IsZero() {
			return 0
		}
		return t.UnixMilli()
	}
	b := func(v bool) int {
		if v {
			return 1
		}
		return 0
	}
	err := m.c.Tx(func(tx *store.Tx) error {
		_, err := tx.Exec(`INSERT INTO online_runtime (folder, state, reason, version, last_restart_at, last_restart_reason,
			last_restart_by, env_id, seen, new_computer, first_enable_done, limited, pending, pending_by, pid, cut_from)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (folder) DO UPDATE SET state = excluded.state, reason = excluded.reason, version = excluded.version,
			last_restart_at = excluded.last_restart_at, last_restart_reason = excluded.last_restart_reason,
			last_restart_by = excluded.last_restart_by, env_id = excluded.env_id, seen = excluded.seen,
			new_computer = excluded.new_computer, first_enable_done = excluded.first_enable_done,
			limited = excluded.limited, pending = excluded.pending, pending_by = excluded.pending_by, pid = excluded.pid,
			cut_from = excluded.cut_from`,
			folder, s.verdict.State, s.verdict.Reason, m.version, ms(s.lastRestart.At), s.lastRestart.Reason,
			s.lastRestart.By, s.envID, ms(s.seen), b(s.newComputer), first, b(s.limited), s.pending, s.pendingBy, s.pid, ms(s.cutFrom))
		return err
	})
	if err != nil {
		m.c.Log().WarnErr("online.save", logx.Code(err, "db_write"), "a folder's online record could not be written",
			"folder", folder)
	}
}

// status adds the module's folder fields.
func (m *Module) status(b *statusdoc.Builder) {
	for _, folder := range m.c.Facts().Folders() {
		s := m.state(folder)
		if s.lastRestart.At.IsZero() {
			b.Folder(folder, "last_restart", nil, Name)
		} else {
			b.Folder(folder, "last_restart", map[string]string{"at": s.lastRestart.At.UTC().Format(time.RFC3339),
				"reason": s.lastRestart.Reason}, Name)
		}
		b.Folder(folder, "limited", s.limited, Name)
		b.Folder(folder, "new_computer", s.newComputer, Name)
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
	if s.needs != "" {
		m.release(ch.Key)
	}
	if ch.New == nil {
		m.c.Resolve(codeFolderNewComputer, ch.Key, "")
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
	first := !s.reported
	s.reported = true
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
			s.started = m.c.Now()
		}
		s.verdict = s.restored
		s.cutFrom = s.restoredCut
		m.c.Publish(facts.SetOnline(ch.Service, s.restored))
		m.c.At(m.c.Now().Add(firstLooks[0]), core.Judge, "online.first_look", func() {
			if cur, ok := m.c.Facts().Service(ch.Service); ok && cur.State == ipc.StateRunning && cur.PID == p.PID {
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
		m.save(folder) // the verdict recorded from now on is this run's
		switch {
		case s.netTrial:
			// Held again at once, so that the keeper does not start it again
			// when the trial ends without the network; the trial run itself
			// goes on.
			m.c.Services().Hold(ch.Service, reasonUnreachable)
		case m.heldUnreachable(folder):
			// Started while the hold was on its way to the keeper.
			s.stopAsked = p.PID
			m.c.Services().Keeper(ipc.Message{Type: ipc.TypeStop, Service: ch.Service, Mode: ipc.StopGraceful}, nil)
		}
		if ended != 0 {
			m.noteEndedRunLog(folder, s, ended, endedStart)
			m.readOutput(folder, ended, endedStart, p)
		}
		pid := p.PID
		for _, d := range firstLooks {
			m.c.At(m.c.Now().Add(d), core.Judge, "online.first_look", func() {
				if cur, ok := m.c.Facts().Service(ch.Service); ok && cur.State == ipc.StateRunning && cur.PID == pid {
					m.readOutput(folder, 0, time.Time{}, cur)
				}
			})
		}
		m.verdict(folder, judgement{State: StateStarting}, nil)
	case p.State != ipc.StateRunning && s.pid != 0:
		ended := s.pid
		m.noteEndedRunLog(folder, s, ended, s.started)
		s.pid, s.cutFrom = 0, time.Time{}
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

// tick judges every folder, every signalInterval.
func (m *Module) tick() {
	defer m.c.At(m.c.Now().Add(m.scaled(signalInterval)), core.Judge, "online.judge", m.tick)
	m.resumeAll()
	f := m.c.Facts()
	for _, folder := range f.Folders() {
		s := m.state(folder)
		if s.needs != "" {
			m.recheck(folder)
		}
		m.trialUnreachable(folder)
		p, ok := f.Service(ipc.Folder(folder))
		switch {
		case ok && p.State == ipc.StateRunning:
			m.readOutput(folder, 0, time.Time{}, p)
		case ok || f.WaitsFor(ipc.Folder(folder)) != "":
			m.judgeWaiting(folder)
		}
	}
}

// judgeWaiting judges a folder whose service does not run, also one that the
// keeper has not had yet, since its launch spec cannot be built.
func (m *Module) judgeWaiting(folder string) {
	switch p, ok := m.c.Facts().Service(ipc.Folder(folder)); {
	case !ok:
		m.verdict(folder, judgement{State: StateStarting}, nil)
	case p.State != ipc.StateRunning:
		m.judgeStopped(folder, p)
	}
}

// readOutput asks the keeper for the service's output, reads the debug logs in
// a worker and judges. ended, when not 0, is a run that just ended, which
// started at since: its own output, and its debug log when the output
// names none, are read for a cause only a person can fix.
func (m *Module) readOutput(folder string, ended int, since time.Time, p ipc.ServiceProc) {
	s := m.state(folder)
	if ended == 0 && s.reading {
		return
	}
	s.reading = ended == 0
	m.c.Services().Keeper(ipc.Message{Type: ipc.TypeGetOutput, Service: ipc.Folder(folder)}, func(out ipc.Message) {
		if ended == 0 {
			s.reading = false
		}
		if ended != 0 {
			text := runOutput(out, ended)
			if s.logEnded[ended] {
				// A run that ended by itself: what a down event quotes.
				delete(s.logEnded, ended)
				m.serviceLog(folder, ended, p, text)
				s.lastOutput, s.outputLogged, s.lastEnd = firstNonEmpty(claudetext.ServedLine(text), claudetext.LastLine(text)), true, exitReason(p, m.probeState)
			}
			m.ended(folder, ended, since, p, text)
			return
		}
		cur, okp := m.c.Facts().Service(ipc.Folder(folder))
		if !okp || cur.State != ipc.StateRunning || cur.PID != s.pid {
			return
		}
		text := runOutput(out, s.pid)
		in := debugInput{Log: m.c.Layout().NestDebugLog(folder), Since: s.started, Now: m.c.Now()}
		pid := s.pid
		core.Go(m.c, "online.debug_log", 0, in, func(_ context.Context, in debugInput) (debugSignals, error) {
			return readDebug(in.Log, in.Since, in.Now), nil
		}, func(dbg debugSignals, _ error) {
			if s.pid != pid {
				return
			}
			m.judgeRunning(folder, text, dbg)
		})
	})
}

type debugInput struct {
	Log        string
	Since, Now time.Time
}

// runOutput is the output of the run of pid in an output message: its
// standard output and standard error, from where the run begins to where the
// next one does.
func runOutput(out ipc.Message, pid int) []byte {
	part := func(b []byte, from, to int) []byte {
		from, to = min(max(from, 0), len(b)), min(max(to, 0), len(b))
		if to < from {
			to = from
		}
		return b[from:to]
	}
	for i, r := range out.Runs {
		if r.PID != pid {
			continue
		}
		oEnd, eEnd := len(out.Stdout), len(out.Stderr)
		if i+1 < len(out.Runs) {
			oEnd, eEnd = out.Runs[i+1].Stdout, out.Runs[i+1].Stderr
		}
		b := slices.Clone(part(out.Stdout, r.Stdout, oEnd))
		return append(append(b, '\n'), part(out.Stderr, r.Stderr, eEnd)...)
	}
	if len(out.Runs) > 0 {
		return nil // the run's output is no longer kept
	}
	return append(slices.Clone(out.Stdout), out.Stderr...)
}

// judgeRunning judges a running service from its output and debug logs.
func (m *Module) judgeRunning(folder string, output []byte, dbg debugSignals) {
	s := m.state(folder)
	line, has := claudetext.LastStatusLine(output)
	in := inputs{Now: m.c.Now(), Started: s.started, Probe: m.probeState, Line: line, HasLine: has,
		Connected: claudetext.ConnectedOnce(output), Debug: dbg, Wait: m.scaled(api.OnlineWait)}
	j := judge(in)
	switch {
	case !j.Registered && claudetext.ServedLine(output) != "":
		m.noteRefused(s)
	case j.State == StateDown && j.Reason == reasonNotOnline:
		s.refused = time.Time{} // a refused run would have ended by now
	}
	m.noteHeartbeat(folder, s, dbg)
	m.noteRunLog(folder, s, dbg)
	if reason := firstNonEmpty(claudetext.DetectReason(output), dbg.Reason); reason != "" && !j.Registered {
		if m.cause(folder, s.pid, reason) {
			return
		}
	} else if j.Registered && dbg.Reason == reasonLoginInvalid {
		// The service's sign-in was refused after it registered (the 401
		// line): the login is read at once.
		m.cause(folder, s.pid, dbg.Reason)
	}
	if j.State == StateDown && j.Reason == reasonNotOnline && m.probeState == probeOK {
		if v, ok := m.offVar(folder); ok {
			m.hold(folder, reasonRCEnv, v)
			return
		}
	}
	if dbg.EnvID != "" {
		m.registeredAs(folder, dbg.EnvID)
	}
	if m.cutTooLong(folder, s, in) {
		return
	}
	if s.netTrial && j.Registered && s.cutFrom.IsZero() {
		m.trialConnected(folder, s)
	}
	m.verdict(folder, j, nil)
}

// noteRefused marks a folder whose run was refused as already served.
func (m *Module) noteRefused(s *folderState) {
	if s.refused.IsZero() {
		s.refused = m.c.Now()
	}
}

// cutTooLong follows how long the running service's own text shows it cut off
// from the backend; at unreachableStopAfter while the probe fails, the folder
// is held and the service stopped (holdUnreachable). A service still
// connected by its own text is never stopped for the probe alone: the probe
// may fail while Claude Code is fine (a proxy only its settings name).
func (m *Module) cutTooLong(folder string, s *folderState, in inputs) bool {
	cut, since := cutOff(in)
	before := s.cutFrom
	defer func() {
		if !s.cutFrom.Equal(before) {
			m.save(folder) // a warden restart goes on counting from it
		}
	}()
	switch {
	case !cut:
		s.cutFrom = time.Time{}
		return false
	case !since.IsZero() && (s.cutFrom.IsZero() || since.Before(s.cutFrom)):
		// The earliest the run said: a status line read again later gives a
		// later start.
		s.cutFrom = since
	case s.cutFrom.IsZero():
		s.cutFrom = in.Now
	}
	if m.probeState != probeFailed || in.Now.Sub(s.cutFrom) < m.scaled(unreachableStopAfter) {
		return false
	}
	if en, _ := m.c.Facts().Enabled(folder); !en || m.heldUnreachable(folder) {
		return false
	}
	m.holdUnreachable(folder, s)
	return true
}

// noteRunLog tells once per run whether its debug log has a line of the run:
// an empty one after the time to register counts as a silent run for the
// module that watches the Claude Code executable.
func (m *Module) noteRunLog(folder string, s *folderState, dbg debugSignals) {
	switch {
	case dbg.Readable && s.logRead != s.pid:
		s.logRead = s.pid
		m.c.Notify(core.NotifyServiceRunLog, core.ServiceRunLog{Folder: folder, PID: s.pid})
	case !dbg.Readable && s.logTold != s.pid && m.c.Now().Sub(s.started) >= m.scaled(api.OnlineWait):
		s.logTold = s.pid
		m.c.Notify(core.NotifyServiceRunLog, core.ServiceRunLog{Folder: folder, PID: s.pid, Silent: true})
	}
}

// noteEndedRunLog reports a run that ended before its debug log was reported:
// the log is read once for the run's own stretch and the run counts as silent
// when it holds no line. A run that crashes at once is counted this way.
func (m *Module) noteEndedRunLog(folder string, s *folderState, pid int, since time.Time) {
	if pid == 0 || s.logRead == pid || s.logTold == pid {
		return
	}
	in := debugInput{Log: m.c.Layout().NestDebugLog(folder), Since: since, Now: m.c.Now()}
	core.Go(m.c, "online.debug_log", 0, in, func(_ context.Context, in debugInput) (debugSignals, error) {
		return readDebug(in.Log, in.Since, in.Now), nil
	}, func(dbg debugSignals, _ error) {
		if s.logRead == pid || s.logTold == pid {
			return
		}
		if dbg.Readable {
			s.logRead = pid
		} else {
			s.logTold = pid
		}
		m.c.Notify(core.NotifyServiceRunLog, core.ServiceRunLog{Folder: folder, PID: pid, Silent: !dbg.Readable})
	})
}

// noteHeartbeat logs the stretches of stale session heartbeats of the
// folder's run, those past staleLogAfter: one line when a stretch begins and
// one when the heartbeat is back, not one per look. A stale heartbeat has no part in the verdict. A
// stretch ends with no line once no session owes a heartbeat any more or
// with its run; a log that cannot be read leaves it as it was.
func (m *Module) noteHeartbeat(folder string, s *folderState, dbg debugSignals) {
	if s.staleRun != s.pid {
		s.staleRun, s.staleSince = s.pid, time.Time{}
	}
	if !dbg.Readable {
		return
	}
	now := m.c.Now()
	stale := dbg.Owing && (dbg.LastHeartbeat.IsZero() || now.Sub(dbg.LastHeartbeat) > staleLogAfter)
	switch {
	case stale && s.staleSince.IsZero():
		s.staleSince = now
		beat := "none since its start"
		if !dbg.LastHeartbeat.IsZero() {
			beat = now.Sub(dbg.LastHeartbeat).Round(time.Second).String() + " ago"
		}
		m.c.Log().Info("online.heartbeat", "the session heartbeats are stale; this does not count as unreachable",
			"folder", folder, "newest", beat)
	case !stale && !s.staleSince.IsZero():
		since := s.staleSince
		s.staleSince = time.Time{}
		if dbg.Owing {
			m.c.Log().Info("online.heartbeat", "the session heartbeats are back", "folder", folder,
				"stale_for", now.Sub(since).Round(time.Second).String())
		}
	}
}

// ended takes the end of a run: a cause only a person can fix in its output
// holds the folder (a trust refusal goes to the folder list); exit 69 with
// the probe failing is the network.
func (m *Module) ended(folder string, pid int, since time.Time, p ipc.ServiceProc, output []byte) {
	refused := claudetext.ServedLine(output) != ""
	if refused {
		m.noteRefused(m.state(folder))
	} else {
		m.state(folder).refused = time.Time{}
	}
	if reason := claudetext.DetectReason(output); reason != "" {
		if m.cause(folder, pid, reason) {
			return
		}
	} else if !since.IsZero() {
		// A cause the service wrote only to its debug log (its sign-in
		// refused, which ends it) is read from the run's own lines.
		in := debugInput{Log: m.c.Layout().NestDebugLog(folder), Since: since, Now: m.c.Now()}
		core.Go(m.c, "online.debug_log", 0, in, func(_ context.Context, in debugInput) (debugSignals, error) {
			return readDebug(in.Log, in.Since, in.Now), nil
		}, func(dbg debugSignals, _ error) {
			if dbg.Reason != "" {
				m.cause(folder, pid, dbg.Reason)
			}
		})
	}
	if p.ExitCode != nil && *p.ExitCode == claudetext.ExitCannotRegister && m.probeState == probeOK && !refused {
		if v, ok := m.offVar(folder); ok {
			m.hold(folder, reasonRCEnv, v)
			return
		}
	}
	if cur, ok := m.c.Facts().Service(ipc.Folder(folder)); ok && cur.State != ipc.StateRunning {
		m.judgeStopped(folder, cur)
	}
}

// cause acts on a cause read from a service's output or debug log; it reports
// whether the folder is now handled by it.
func (m *Module) cause(folder string, pid int, reason string) bool {
	s := m.state(folder)
	switch reason {
	case claudetext.NeedTrust, claudetext.NeedConsent:
		if s.notified != pid {
			s.notified = pid
			// Not yet a refusal of the trust nestbox wrote: a start can come
			// before the trust is written, and the folder list writes it
			// again and judges by the next start.
			m.c.Log().Info("online.trust", "the service stopped for a workspace not trusted", "folder", folder)
			m.c.Notify(core.NotifyTrustRefused, folder)
		}
		return false
	case claudetext.NeedLogin, claudetext.NeedAccount:
		// The login's own module reads the login at once and holds every
		// service while it is invalid; a login error while the probe fails is
		// the network.
		if m.probeState == probeFailed && reason == claudetext.NeedLogin {
			return false
		}
		if s.loginAsked != pid {
			s.loginAsked = pid
			m.c.Notify(core.NotifyLoginCheck, core.LoginCheck{Folder: folder, Reason: reason})
		}
		return false
	case claudetext.NeedLoginPolicy:
		// The login's module is asked to read the login too; it reads valid
		// for these, so the folder is held here, as a cause seen only by
		// starting.
		if s.loginAsked != pid {
			s.loginAsked = pid
			m.c.Notify(core.NotifyLoginCheck, core.LoginCheck{Folder: folder, Reason: claudetext.NeedLogin})
		}
		if m.probeState == probeFailed {
			return false
		}
		m.hold(folder, reasonLoginInvalid, loginPolicyDetail)
		return true
	case claudetext.NeedDisabled:
		if m.probeState == probeFailed {
			return false
		}
		m.hold(folder, reason, "")
		return true
	case claudetext.NeedEnv:
		v, _ := m.offVar(folder)
		m.hold(folder, reasonRCEnv, v)
		return true
	}
	m.c.Log().Info("online.cause", "the service stopped at a question nobody answered", "folder", folder,
		"reason", reason)
	return false
}

// judgeStopped judges a folder whose service does not run, and starts an
// enabled one the keeper reports stopped with nothing holding it.
func (m *Module) judgeStopped(folder string, p ipc.ServiceProc) {
	j := judgement{State: StateDown}
	switch p.State {
	case ipc.StateStarting:
		j.State = StateStarting
	case ipc.StateHeld:
		j.Reason = exitReason(p, m.probeState)
		if len(m.c.Services().Holds(ipc.Folder(folder))) == 0 {
			// No hold of the host's: it waits for the first service on a new
			// version, or a hold has just ended.
			j = judgement{State: StateStarting}
		}
	case ipc.StateStopped:
		j.Reason = reasonStopped
		en, _ := m.c.Facts().Enabled(folder)
		if en && len(m.c.Services().Holds(ipc.Folder(folder))) == 0 && m.c.Facts().PathPresent(folder) {
			if _, has := m.c.Facts().Spec(ipc.Folder(folder)); has {
				m.c.Services().Keeper(ipc.Message{Type: ipc.TypeStart, Service: ipc.Folder(folder)}, nil)
			}
		}
	default:
		j.Reason = exitReason(p, m.probeState)
	}
	m.verdict(folder, j, &p)
}

// exitReason is the reason code of an ended run.
func exitReason(p ipc.ServiceProc, probe probeState) string {
	switch {
	case p.ExitCode != nil && *p.ExitCode == claudetext.ExitCannotRegister && probe == probeFailed:
		return reasonUnreachable
	case p.ExitCode != nil && *p.ExitCode == claudetext.ExitCannotRegister:
		return reasonCannotRegister
	case p.ExitCode != nil:
		return fmt.Sprintf("exit %d", *p.ExitCode)
	case p.Signal != "":
		return "signal " + p.Signal
	}
	return reasonStopped
}

// verdict sets the folder's verdict, after what holds, the folder list and
// the version say, and carries out the restart policy and the events.
func (m *Module) verdict(folder string, j judgement, p *ipc.ServiceProc) {
	s := m.state(folder)
	now := m.c.Now()
	f := m.c.Facts()
	en, known := f.Enabled(folder)
	if !known {
		return
	}
	v, waits := facts.Verdict{State: j.State, Reason: j.Reason}, f.WaitsFor(ipc.Folder(folder))
	switch {
	case s.needs != "" && !s.trial:
		v = facts.Verdict{State: StateNeedsAction, Reason: s.needs}
	case len(m.c.Services().Holds(ipc.Folder(folder))) > 0 && s.needs == "":
		h := m.c.Services().Holds(ipc.Folder(folder))[0]
		switch h.Reason {
		case reasonTrustRefused, reasonLoginInvalid, reasonClaudeUnavailable:
			v = facts.Verdict{State: StateNeedsAction, Reason: h.Reason}
			if h.Reason == reasonTrustRefused && s.pid != 0 && s.trustStopped != s.pid {
				// A service waiting at the trust question would run unregistered
				// until a person acts; stopped, it starts again once the hold
				// ends.
				s.trustStopped, s.stopAsked = s.pid, s.pid
				m.c.Services().Keeper(ipc.Message{Type: ipc.TypeStop, Service: ipc.Folder(folder), Mode: ipc.StopGraceful}, nil)
			}
		case "adding":
			v = facts.Verdict{State: StateStarting}
		default:
			v = facts.Verdict{State: StateDown, Reason: h.Reason}
		}
	case m.exe == "" && f.SpecID(ipc.Folder(folder)) == "" && (waits == "" || waits == reasonClaudeUnavailable):
		v = facts.Verdict{State: StateNeedsAction, Reason: reasonClaudeUnavailable}
	case waits != "" && s.pid == 0:
		v = facts.Verdict{State: StateStarting, Reason: waits}
	}
	switch {
	case v.State == StateOnline:
		s.refused = time.Time{}
	case !s.refused.IsZero() && now.Sub(s.refused) < m.scaled(api.ServedMax) && v.State != StateNeedsAction && len(m.c.Services().Holds(ipc.Folder(folder))) == 0 && j.Reason != reasonUnreachable &&
		j.Reason != reasonStopped:
		v = facts.Verdict{State: StateStarting, Reason: reasonAlreadyServed}
	}
	s.limited = v.State == StateOnline && j.Limited
	v.Limited = s.limited
	// What is said of a service that the keeper has not told of yet is no record: the
	// next warden would take it for the verdict on a run that goes on.
	changed := s.reported && (v != s.verdict || !s.recorded)
	s.recorded = s.recorded || s.reported
	s.verdict = v
	m.c.Publish(facts.SetOnline(ipc.Folder(folder), v))
	if !en || !f.PathPresent(folder) {
		if changed {
			m.save(folder)
		}
		return
	}

	if v.State == StateOnline {
		if s.trial || s.needs != "" {
			m.release(folder)
		}
		if s.downEmitted {
			m.c.Resolve(codeFolderDown, folder, "")
			m.c.Emit(codeFolderRecovered, events.Occurrence{Folder: folder})
		}
		s.notOnline, s.downEmitted, s.offline, s.ordered, s.recovering = time.Time{}, false, time.Time{}, false, false
		s.netTrial = false
		m.dropRestart(folder)
		s.lastOutput, s.outputLogged, s.lastEnd = "", false, ""
		s.seen = now
		if changed {
			m.save(folder)
		}
		m.firstEnable(folder)
		return
	}
	if changed {
		m.save(folder)
	}
	if s.notOnline.IsZero() {
		s.notOnline = now
	}
	if v.State != StateNeedsAction && v.Reason != reasonAlreadyServed && !s.downEmitted && now.Sub(s.notOnline) >= keyDownEventAfter.Get(m.c.Settings()) {
		s.downEmitted = true
		// The operational log has the service's ends but not why; the service
		// log holds the output of a run that ended by itself, and the debug
		// log what a running service that never registered wrote. Both stay
		// in the fields; the text quotes the last line of output.
		log := m.c.Layout().NestDebugLog(folder)
		if s.outputLogged {
			log = m.c.Layout().ServiceLog(folder)
		}
		how := describe(v)
		if v.State == StateStarting && s.lastEnd != "" {
			how = strings.ReplaceAll(s.lastEnd, "_", " ") // restarted after an end: how it ended
		}
		fields := map[string]string{"state": v.State, "reason": v.Reason, "how": how,
			"since": s.notOnline.UTC().Format(time.RFC3339), "log": log}
		form := ""
		switch {
		case m.heldUnreachable(folder) && v.Reason == reasonUnreachable:
			// Stopped while the network is gone (its trial starts end at
			// once): started again once the network is back.
			form = formNetwork
		case s.lastOutput != "":
			form, fields["output"] = formOutput, s.lastOutput
		case s.outputLogged:
			form = formNoOutput
		case s.pid != 0 && v.Reason == reasonUnreachable:
			// A running service is restarted once the network is back.
			form = formNetwork
		}
		m.c.Emit(codeFolderDown, events.Occurrence{Folder: folder, Form: form, Fields: fields})
	}
	m.policy(folder, v, p)
}

// describe says in words how a folder is not online: its reason ("exit 1",
// "not online after start"), else its state.
func describe(v facts.Verdict) string {
	switch v.Reason {
	case "":
		return strings.ReplaceAll(v.State, "_", " ")
	case reasonNotOnline:
		return "running, never registered"
	}
	if strings.HasPrefix(v.Reason, "waiting_") {
		return textfmt.StateReasons[v.Reason]
	}
	return strings.ReplaceAll(v.Reason, "_", " ")
}

// policy orders the restarts the keeper does not do by itself.
func (m *Module) policy(folder string, v facts.Verdict, p *ipc.ServiceProc) {
	s := m.state(folder)
	now := m.c.Now()
	if m.probeState == probeFailed || v.State == StateNeedsAction || len(m.c.Services().Holds(ipc.Folder(folder))) > 0 {
		s.offline, s.ordered = time.Time{}, false
		return
	}
	running := s.pid != 0
	if s.recovering && !now.Before(s.graceUntil) {
		s.recovering = false
		if running {
			m.order(folder, restartNetworkRecovered, false, nil)
		} else if p != nil && p.State != ipc.StateStopped {
			m.order(folder, restartNetworkRecovered, true, nil)
		}
		return
	}
	if !running || v.State != StateDown {
		s.offline, s.ordered = time.Time{}, false
		return
	}
	if s.offline.IsZero() {
		s.offline = now
	}
	// Cut off long by its own clock (the probe came back only now, say): the
	// restart comes before Claude Code gives up by itself.
	long := !s.cutFrom.IsZero() && now.Sub(s.cutFrom) >= m.scaled(unreachableStopAfter)
	if !s.ordered && (now.Sub(s.offline) >= keyRestartAfter.Get(m.c.Settings()) || long) {
		s.ordered = true
		// This restart is the one after the network's return: the grace
		// does not restart the new run again.
		s.recovering = false
		m.order(folder, restartOffline, false, nil)
	}
}

// waitingRestart is the reason of the module's restart that waits for the
// folder to be idle; "" when none waits.
func (m *Module) waitingRestart(folder string) string {
	for _, w := range m.c.Services().Waits(ipc.Folder(folder)) {
		if w.Module == Name && w.Kind == whenidle.Restart {
			return w.Reason
		}
	}
	return ""
}

// dropRestart drops the restart that waits because the folder's service was
// unreachable: it is back online by itself. One somebody asked for stays.
func (m *Module) dropRestart(folder string) {
	reason := m.waitingRestart(folder)
	if reason != restartOffline && reason != restartNetworkRecovered {
		return
	}
	m.c.Services().CancelWait(ipc.Folder(folder), whenidle.Restart, "")
	m.state(folder).pending = ""
	m.save(folder)
	m.c.Log().Info("online.restart", "the waiting restart is dropped: the service is back online", "folder", folder,
		"reason", reason)
}

// onRestarting takes the reason of a restart another module ordered, as the
// core carries it out, so the restart is recorded with it and not as an exit
// nobody arranged.
func (m *Module) onRestarting(data any) {
	r, ok := data.(whenidle.Restarting)
	if !ok {
		return
	}
	if len(r.Also) > 0 {
		reasons := []string{r.Module + ":" + r.Reason}
		for _, x := range r.Also {
			reasons = append(reasons, x.Module+":"+x.Reason)
		}
		m.c.Log().Info("online.restart", "one restart carries out several", "folder", r.Service.Name,
			"reasons", strings.Join(reasons, ","))
	}
	// Among restarts carried out together, this module's own keeps the
	// reason and who asked that it recorded when it ordered it.
	for _, x := range append([]whenidle.Restarting{r}, r.Also...) {
		if x.Module == Name {
			return
		}
	}
	s := m.state(r.Service.Name)
	s.pending, s.pendingBy = r.Reason, r.Module
	m.save(r.Service.Name)
}

// order restarts the folder's service once it is idle, or at once. A restart
// somebody asked for that already waits stands for one of the module's own:
// it keeps its reason and who asked.
func (m *Module) order(folder, reason string, now bool, data json.RawMessage) {
	s := m.state(folder)
	if reason != restartRequested && !now && m.waitingRestart(folder) == restartRequested {
		if s.pending == "" {
			// A run that started by itself since then took the reason.
			s.pending = restartRequested
			if s.lastRestart.Reason == restartRequested {
				s.pendingBy = s.lastRestart.By
			}
			m.save(folder)
		}
		return
	}
	s.pending = reason
	if reason != restartRequested {
		s.pendingBy = ""
	}
	m.save(folder)
	m.c.Log().Info("online.restart", "a restart is ordered", "folder", folder, "reason", reason, "now", now)
	m.c.Services().WhenIdle(ipc.Folder(folder), whenidle.Action{Kind: whenidle.Restart, Reason: reason, Now: now, Data: data,
		OnPurpose: reason == restartRequested})
}

// registeredAs compares the environment id a run registered as with the one
// recorded.
func (m *Module) registeredAs(folder, id string) {
	s := m.state(folder)
	if s.envID == id {
		return
	}
	if s.envID != "" {
		s.newComputer = true
		m.c.Emit(codeFolderNewComputer, events.Occurrence{Folder: folder, Key: id,
			Fields: map[string]string{"environment_id": id, "previous": s.envID}})
	}
	s.envID = id
	m.save(folder)
}

// firstEnable raises first_enable_done once, when setup is complete and the
// entry is online.
func (m *Module) firstEnable(folder string) {
	if folder != core.EntryFolder || m.firstDone {
		return
	}
	if !m.setupDone {
		m.loadInstall()
		if !m.setupDone {
			return
		}
	}
	m.firstDone = true
	m.c.Emit(codeFirstEnableDone, events.Occurrence{})
	m.save(folder)
}

// offVar finds a variable that stops Remote Control in the folder's
// service's environment.
func (m *Module) offVar(folder string) (string, bool) {
	v, _, ok := m.offVarSource(folder)
	return v, ok
}

// sourceLoginShell names the login shell's environment as a variable's
// source: the launch specification's environment is built from it.
const sourceLoginShell = "the login shell's environment"

// offVarSource finds a variable that stops Remote Control in the folder's
// service's environment and where it comes from: the env block of a Claude
// Code settings file of the folder's levels (the user's, the folder's, the
// managed ones), highest level first, as those override the process
// environment; else the environment the keeper starts the service with, which
// comes from the login shell.
func (m *Module) offVarSource(folder string) (name, source string, ok bool) {
	sp, has := m.c.Facts().Spec(ipc.Folder(folder))
	if !has {
		return "", "", false
	}
	if sp.Cwd != "" {
		if set, err := ccsettings.NewLocator(m.c.Layout(), runtime.GOOS).Files(sp.Cwd); err == nil {
			for _, c := range ccsettings.ReadAll(set) {
				var doc struct {
					Env map[string]any `json:"env"`
				}
				if !c.Exists || json.Unmarshal(c.Data, &doc) != nil {
					continue
				}
				for _, k := range claudetext.RemoteControlOffVars {
					if v, _ := doc.Env[k].(string); stopsRemoteControl(k, v) {
						return k, c.File.Path, true
					}
				}
			}
		}
	}
	for _, kv := range sp.Env {
		k, v, _ := strings.Cut(kv, "=")
		if slices.Contains(claudetext.RemoteControlOffVars, k) && stopsRemoteControl(k, v) {
			return k, sourceLoginShell, true
		}
	}
	return "", "", false
}

// stopsRemoteControl tells whether one of claudetext.RemoteControlOffVars set to v
// stops Remote Control.
func stopsRemoteControl(k, v string) bool {
	return v != "" && !(k == "ANTHROPIC_BASE_URL" && strings.Contains(v, "api.anthropic.com"))
}

// loginPolicyDetail names, in a hold's event, the refusals of the sign-in
// that the login read cannot see.
const loginPolicyDetail = "trusted devices or the organization's eligibility"

// hold keeps the folder's service from being restarted for a cause only a
// person can fix, with one event.
func (m *Module) hold(folder, reason, detail string) {
	s := m.state(folder)
	first := s.needs == ""
	s.needs, s.needsDetail, s.trial = reason, detail, false
	s.trialAt = m.c.Now().Add(trialStartInterval)
	m.c.Services().Hold(ipc.Folder(folder), reason)
	if s.pid != 0 {
		// The service cannot come online; stopped, it starts again with the
		// newest spec once the hold ends.
		s.stopAsked = s.pid
		m.c.Services().Keeper(ipc.Message{Type: ipc.TypeStop, Service: ipc.Folder(folder), Mode: ipc.StopGraceful}, nil)
	}
	if first {
		m.c.Log().Info("online.hold", "the folder is held for a cause only a person can fix", "folder", folder,
			"reason", reason, "detail", detail)
	}
	form := reason
	if reason == reasonRCDisabled && detail != "" {
		form = events.NeedsRemoteControlSetting
	}
	fields := map[string]string{"reason": reason, "detail": detail}
	switch reason {
	case reasonRCEnv:
		fields = map[string]string{"reason": reason, "variable": detail}
		if v, src, ok := m.offVarSource(folder); ok && v == detail {
			fields["source"] = src
			form = events.NeedsRemoteControlEnvSource
		}
	case reasonRCDisabled, reasonLoginInvalid:
	default:
		form = "" // a cause without its own wording
	}
	m.c.Emit(events.CodeFolderNeedsAction, events.Occurrence{Folder: folder, Key: reason, Form: form, Fields: fields})
	m.verdict(folder, judgement{State: StateNeedsAction, Reason: reason}, nil)
}

// recheck re-reads a held folder's cause: a variable that is gone ends the
// hold; a cause seen only by starting gets a trial start every
// trialStartInterval.
func (m *Module) recheck(folder string) {
	s := m.state(folder)
	if s.trial {
		return
	}
	if s.needs == reasonRCEnv {
		if _, has := m.c.Facts().Spec(ipc.Folder(folder)); !has {
			return // the launch specification is not built yet; nothing to read the variable from
		}
		if _, still := m.offVar(folder); !still {
			m.release(folder)
		}
		return
	}
	if s.needs == reasonRCDisabled && s.needsDetail == "" {
		// A hold taken up from an earlier warden carries no file; the file is
		// looked for before a trial start.
		s.needsDetail = m.rcOffSetting(folder)
	}
	if s.needs == reasonRCDisabled && s.needsDetail != "" {
		return // held by a settings file: re-read every coredecl.RecheckInterval and on ConfigChange, no trial start
	}
	if !m.c.Now().Before(s.trialAt) {
		s.trial = true
		s.trialAt = m.c.Now().Add(trialStartInterval)
		m.c.Log().Info("online.hold", "a trial start of a held folder", "folder", folder, "reason", s.needs)
		m.c.Services().Release(ipc.Folder(folder), s.needs)
	}
}

// release ends the module's hold of the folder; the event closes once the
// cause is gone (the folder online, or its variable removed).
func (m *Module) release(folder string) {
	s := m.state(folder)
	if s.needs == "" {
		return
	}
	reason := s.needs
	m.c.Services().Release(ipc.Folder(folder), reason)
	if !s.trial || s.verdict.State == StateOnline {
		m.c.Resolve(events.CodeFolderNeedsAction, folder, reason)
		m.c.Log().Info("online.hold", "the cause is gone; the hold ended", "folder", folder, "reason", reason)
	}
	s.needs, s.needsDetail, s.trial = "", "", false
}

// runProbe probes the backend in a worker, every online.probe_interval.
func (m *Module) runProbe() {
	defer m.c.At(m.c.Now().Add(keyProbeInterval.Get(m.c.Settings())), core.Observe, "online.probe", m.runProbe)
	m.probeOnce(m.probeState == probeUnknown, false)
}

// probeOnce probes the backend once in a worker. first is this warden's
// first probe: when it fails (a host whose network comes up seconds after
// boot), the probe is tried again (retry) every bootProbeRetryDelay, up to
// bootProbeRetries times, and the running services are judged at once when
// one of these succeeds, so a service that registered meanwhile does not
// read down until the next regular probe and judgement.
func (m *Module) probeOnce(first, retry bool) {
	if m.probeRunning {
		return
	}
	m.probeRunning = true
	core.Go(m.c, "online.probe", 2*netprobe.DefaultTimeout, m.proxy(), func(ctx context.Context, proxy string) (struct{}, error) {
		return struct{}{}, m.probe(ctx, proxy)
	}, func(_ struct{}, err error) {
		m.probeRunning = false
		m.probed(err)
		switch {
		case !first && !retry:
		case err == nil && retry:
			m.judgeRunningNow()
		case err != nil && m.bootRetries < bootProbeRetries:
			m.bootRetries++
			m.retryProbe()
		}
	})
}

// retryProbe probes again after bootProbeRetryDelay while the probe fails.
func (m *Module) retryProbe() {
	m.c.At(m.c.Now().Add(bootProbeRetryDelay), core.Observe, "online.probe", func() {
		switch {
		case m.probeState != probeFailed:
		case m.probeRunning:
			m.retryProbe() // a regular probe is under way
		default:
			m.probeOnce(false, true)
		}
	})
}

// judgeRunningNow judges every running service at once.
func (m *Module) judgeRunningNow() {
	f := m.c.Facts()
	for _, folder := range f.Folders() {
		if p, ok := f.Service(ipc.Folder(folder)); ok && p.State == ipc.StateRunning {
			m.readOutput(folder, 0, time.Time{}, p)
		}
	}
}

// proxy is the HTTPS proxy the services use, from the first folder that has
// one: the env block of its Claude Code settings files, highest level first,
// as Claude Code sets those over its process environment; else the
// environment the keeper starts it with.
func (m *Module) proxy() string {
	f := m.c.Facts()
	for _, folder := range f.Folders() {
		sp, has := f.Spec(ipc.Folder(folder))
		if !has {
			continue
		}
		if sp.Cwd != "" {
			if set, err := ccsettings.NewLocator(m.c.Layout(), runtime.GOOS).Files(sp.Cwd); err == nil {
				for _, c := range ccsettings.ReadAll(set) {
					var doc struct {
						Env map[string]any `json:"env"`
					}
					if !c.Exists || json.Unmarshal(c.Data, &doc) != nil {
						continue
					}
					for _, k := range proxyVars {
						if v, _ := doc.Env[k].(string); v != "" {
							return v
						}
					}
				}
			}
		}
		for _, kv := range sp.Env {
			k, v, _ := strings.Cut(kv, "=")
			if slices.Contains(proxyVars, k) && v != "" {
				return v
			}
		}
	}
	return ""
}

// proxyVars name the HTTPS proxy.
var proxyVars = []string{"HTTPS_PROXY", "https_proxy"}

func (m *Module) probed(err error) {
	was := m.probeState
	m.c.Publish(facts.SetNetwork(err == nil))
	if err != nil {
		m.probeState = probeFailed
		if was != probeFailed {
			m.c.Log().Warn("online.probe", "probe_failed", "the backend cannot be reached", "error", err.Error())
		}
		return
	}
	m.probeState = probeOK
	// Held by this warden or an earlier one: the probe ends the hold.
	started := m.releaseUnreachable()
	if was != probeFailed {
		return
	}
	m.c.Log().Info("online.probe", "the backend can be reached again")
	grace := m.c.Now().Add(keyRecoveryGrace.Get(m.c.Settings()))
	for folder, s := range m.f {
		if s.verdict.State != StateOnline && !started[folder] {
			s.recovering, s.graceUntil = true, grace
			m.c.At(grace, core.Judge, "online.recovery", func() { m.recovered(folder) })
		}
	}
}

// holdUnreachable holds a folder whose service has been cut off from the
// backend for unreachableStopAfter while the probe fails, and stops the
// service with a normal stop, so the keeper starts nothing while the network
// is gone: Claude Code's own give-up, about 10 minutes after it loses the
// backend, may drop its environment, and a start without the network only
// fails (exit 69). A shorter loss is left to Claude Code, which reconnects by
// itself.
func (m *Module) holdUnreachable(folder string, s *folderState) {
	m.c.Services().Hold(ipc.Folder(folder), reasonUnreachable)
	if s.pid != 0 {
		s.stopAsked = s.pid
		m.c.Services().Keeper(ipc.Message{Type: ipc.TypeStop, Service: ipc.Folder(folder), Mode: ipc.StopGraceful}, nil)
	}
	m.c.Log().Info("online.hold", "the service is stopped until the backend can be reached, before Claude Code gives up by itself",
		"folder", folder, "cut_since", s.cutFrom.UTC().Format(time.RFC3339))
	m.verdict(folder, judgement{State: StateDown, Reason: reasonUnreachable}, nil)
}

// trialUnreachable lets a folder held by holdUnreachable go for one start
// every trialStartInterval while the probe still fails, so a probe that fails
// while the network is back (a proxy or certificate only Claude Code knows)
// does not hold it for ever. The trial run is held again as soon as it starts,
// so the keeper does not start it again when it ends without the network (exit
// 69); it is no restart unless it reaches the backend (trialConnected).
func (m *Module) trialUnreachable(folder string) {
	s := m.state(folder)
	if m.probeState != probeFailed || s.netTrial {
		return
	}
	for _, h := range m.c.Services().Holds(ipc.Folder(folder)) {
		if h.Module != Name || h.Reason != reasonUnreachable || m.c.Now().Sub(h.Since) < trialStartInterval {
			continue
		}
		s.netTrial = true
		m.c.Log().Info("online.hold", "a trial start while the probe still fails", "folder", folder)
		m.c.Services().Release(ipc.Folder(folder), reasonUnreachable)
	}
}

// releaseUnreachable ends the holds of holdUnreachable once the probe
// succeeds: the keeper starts each service again, recorded as
// network_recovered. It returns the folders.
func (m *Module) releaseUnreachable() map[string]bool {
	started := map[string]bool{}
	for _, folder := range m.c.Facts().Folders() {
		if !m.heldUnreachable(folder) {
			continue
		}
		if m.releaseHold(folder, m.state(folder)) {
			m.c.Log().Info("online.hold", "the backend can be reached; the service is started again", "folder", folder)
			started[folder] = true
		}
	}
	return started
}

// releaseHold ends the folder's hold of holdUnreachable; when nothing else
// holds the enabled folder, the keeper starts its service, recorded as
// network_recovered: a restart asked for during the hold is this start, so
// its waiting action goes. It reports whether a start follows.
func (m *Module) releaseHold(folder string, s *folderState) bool {
	m.c.Services().Release(ipc.Folder(folder), reasonUnreachable)
	if en, _ := m.c.Facts().Enabled(folder); !en || len(m.c.Services().Holds(ipc.Folder(folder))) > 0 {
		return false
	}
	if s.pid != 0 {
		// A trial run goes on: it is the start after the network's return.
		if s.netTrial {
			m.trialConnected(folder, s)
		}
		return false
	}
	m.c.Services().CancelWait(ipc.Folder(folder), whenidle.Restart, "")
	s.pending, s.pendingBy = restartNetworkRecovered, ""
	m.save(folder)
	return true
}

// trialConnected takes a trial run that reached the backend: the hold ends and
// the run is the folder's one restart after the network loss,
// network_recovered.
func (m *Module) trialConnected(folder string, s *folderState) {
	s.netTrial = false
	m.c.Services().Release(ipc.Folder(folder), reasonUnreachable)
	m.c.Services().CancelWait(ipc.Folder(folder), whenidle.Restart, "")
	s.lastRestart = restartRecord{At: s.started, Reason: restartNetworkRecovered}
	m.countRestart(folder, restartNetworkRecovered, false)
	m.save(folder)
	m.c.Log().Info("online.hold", "the trial start reached the backend; the hold ended", "folder", folder)
}

// heldUnreachable reports whether the folder is held by holdUnreachable.
func (m *Module) heldUnreachable(folder string) bool {
	for _, h := range m.c.Services().Holds(ipc.Folder(folder)) {
		if h.Module == Name && h.Reason == reasonUnreachable {
			return true
		}
	}
	return false
}

// recovered judges a folder once the grace after the network's return ends.
func (m *Module) recovered(folder string) {
	p, ok := m.c.Facts().Service(ipc.Folder(folder))
	switch {
	case !ok:
	case p.State == ipc.StateRunning:
		m.readOutput(folder, 0, time.Time{}, p)
	default:
		m.verdict(folder, judgement{State: StateDown, Reason: exitReason(p, m.probeState)}, &p)
	}
}

// restartAllData is what a waiting restart of every folder carries, so the
// next warden knows to carry it out at once, the asking session's
// folder last.
type restartAllData struct {
	All  bool   `json:"all"`
	Now  bool   `json:"now"`
	Last string `json:"last,omitempty"`
}

// restart answers the restart operation: once the folder is idle, or at
// once; recorded with the time and who asked. A restart asked for on a held
// folder looks at the cause again first.
func (m *Module) restart(call *core.Call) {
	var a RestartArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	if a.Folder == "" && !a.All && call.Caller.Class == decl.ToolProcess {
		a.Folder = call.Caller.Folder
	}
	if a.Folder == restartAllName {
		a.All, a.Folder = true, ""
	}
	if a.All {
		if call.Unattended {
			call.Fail(&api.Error{Code: api.CodeNotAllowed, Message: "Restarting everything needs a terminal of your own.", Exit: api.ExitNotAllowed})
			return
		}
		m.restartAll(call, a)
		return
	}
	en, known := m.c.Facts().Enabled(a.Folder)
	switch {
	case a.Folder == "":
		call.Fail(&api.Error{Code: api.CodeBadArgs, Message: "name the folder to restart", Exit: api.ExitUsage})
		return
	case !known:
		call.Fail(&api.Error{Code: api.CodeNotFound, Message: api.NoFolder(a.Folder), Exit: api.ExitError})
		return
	case !en:
		call.Fail(&api.Error{Code: "folder_disabled", Message: fmt.Sprintf("folder %s is disabled; enable it to start its service", a.Folder), Exit: api.ExitError})
		return
	case m.exe == "" && m.c.Facts().SpecID(ipc.Folder(a.Folder)) == "", heldFor(m.c.Services().Holds(ipc.Folder(a.Folder)), reasonClaudeUnavailable):
		// Held for no usable Claude Code: nothing a restart re-reads ends it.
		call.Fail(&api.Error{Code: reasonClaudeUnavailable, Message: "no usable Claude Code; the restart cannot be carried out", Exit: api.ExitNoClaude})
		return
	}
	by := askedBy(call)
	s := m.state(a.Folder)
	s.pendingBy = by
	m.c.Log().Info("online.restart", "a restart was asked for", "folder", a.Folder, "by", by, "now", a.Now,
		"at", m.c.Now().Format(time.RFC3339))
	if len(m.c.Services().Holds(ipc.Folder(a.Folder))) > 0 {
		m.recheckHeld(a.Folder)
		if len(m.c.Services().Holds(ipc.Folder(a.Folder))) == 0 && s.trial {
			// The hold ended for one trial start, which is the restart.
			s.pending = restartRequested
			m.save(a.Folder)
			m.c.Services().OnPurpose(ipc.Folder(a.Folder))
			m.reply(call, RestartReply{Short: a.Folder, Now: a.Now})
			return
		}
	}
	if len(m.c.Services().Holds(ipc.Folder(a.Folder))) > 0 {
		// A cause still there keeps the hold; the restart waits for it, not
		// for the folder to be idle.
		a.Now = false
	}
	m.order(a.Folder, restartRequested, a.Now, nil)
	r := RestartReply{Short: a.Folder, Now: a.Now}
	// A folder that is idle and not held restarts right after this reply;
	// only a busy or held one waits.
	stays := m.c.Facts().Busy(ipc.Folder(a.Folder)) || len(m.c.Services().Holds(ipc.Folder(a.Folder))) > 0
	for _, w := range m.c.Services().Waits(ipc.Folder(a.Folder)) {
		if w.Kind == whenidle.Restart && stays {
			r.Waiting = true
		}
	}
	m.reply(call, r)
}

// heldFor reports whether one of the holds has the reason.
func heldFor(holds []core.Hold, reason string) bool {
	for _, h := range holds {
		if h.Reason == reason {
			return true
		}
	}
	return false
}

// restartAllName is the short name that stands for every folder in a tool's
// arguments.
const restartAllName = "all"

func askedBy(call *core.Call) string {
	if call.Unattended {
		return "a program"
	}
	if call.Caller.Class == decl.ToolProcess {
		return fmt.Sprintf("session %s in %s", call.Caller.Session, call.Caller.Folder)
	}
	return "terminal"
}

func (m *Module) reply(call *core.Call, r RestartReply) {
	call.Reply(r)
}

// restartAll restarts the warden, which stops no service, then every enabled
// folder's service: each folder's restart is recorded as a waiting action,
// which survives the warden's restart, and the warden asks to end for the
// keeper to start it again. The new warden carries the waiting restarts out
// once each folder is idle, at once with now, the asking session's
// folder last.
func (m *Module) restartAll(call *core.Call, a RestartArgs) {
	if m.exe == "" {
		call.Fail(&api.Error{Code: reasonClaudeUnavailable, Message: "no usable Claude Code; the restart cannot be carried out", Exit: api.ExitNoClaude})
		return
	}
	by := askedBy(call)
	last := ""
	if call.Caller.Class == decl.ToolProcess {
		last = call.Caller.Folder
	}
	data, _ := json.Marshal(restartAllData{All: true, Now: a.Now, Last: last})
	n := 0
	f := m.c.Facts()
	for _, folder := range f.Folders() {
		if en, _ := f.Enabled(folder); !en {
			continue
		}
		m.state(folder).pendingBy = by
		m.order(folder, restartRequested, false, data)
		n++
	}
	m.c.Log().Info("online.restart", "a restart of every folder was asked for; the warden ends and its successor restarts them",
		"by", by, "now", a.Now, "folders", n, "at", m.c.Now().Format(time.RFC3339))
	m.exiting = true
	m.c.Exit()
	m.reply(call, RestartReply{Short: restartAllName, Now: a.Now, All: true, Folders: n, EndsJob: f.RestartBlocked()})
}

// resumeAll carries out, at once, the restarts of every folder a warden
// before this one recorded for --now, each folder but the asking
// session's first.
func (m *Module) resumeAll() {
	if m.exiting || m.c.Facts().Keeper().State != facts.KeeperRunning {
		return
	}
	type item struct{ folder, reason string }
	var first, last []item
	for _, folder := range m.c.Facts().Folders() {
		if len(m.c.Services().Holds(ipc.Folder(folder))) > 0 {
			continue // a held folder's restart waits for its hold to end
		}
		for _, w := range m.c.Services().Waits(ipc.Folder(folder)) {
			var d restartAllData
			if w.Module != Name || w.Kind != whenidle.Restart || json.Unmarshal(w.Data, &d) != nil || !d.All || !d.Now {
				continue
			}
			if d.Last == folder {
				last = append(last, item{folder, w.Reason})
			} else {
				first = append(first, item{folder, w.Reason})
			}
		}
	}
	for _, it := range append(first, last...) {
		m.c.Services().WhenIdle(ipc.Folder(it.folder), whenidle.Action{Kind: whenidle.Restart, Reason: it.reason, Now: true})
	}
}

// recheckHeld looks at a held folder's cause again for a restart asked for
// on it: a cause that shows in a file or a variable is read now; one that
// shows only by starting gets one start now. A cause still there keeps the
// hold. A hold of the folder list for a refused trust is looked at by its
// module.
func (m *Module) recheckHeld(folder string) {
	s := m.state(folder)
	m.c.Notify(core.NotifyRestartHeld, folder)
	switch {
	case s.needs == "":
	case s.needs == reasonRCDisabled && s.needsDetail != "":
		if m.rcOffSetting(folder) == "" {
			m.release(folder)
			m.verdict(folder, judgement{State: StateDown, Reason: reasonStopped}, nil)
		}
	default:
		s.trialAt = time.Time{}
		m.recheck(folder)
	}
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// signalConfigChange is the hook signal Claude Code sends when one of its
// settings files changed.
const signalConfigChange = decl.HookConfigChange

// settingDisableRC is the Claude Code setting that turns Remote Control off
// from any settings level.
const settingDisableRC = "disableRemoteControl"

// settingsTick re-reads the settings files every coredecl.RecheckInterval.
func (m *Module) settingsTick() {
	defer m.c.At(m.c.Now().Add(coredecl.RecheckInterval), core.Judge, "online.settings", m.settingsTick)
	m.readSettings()
}

// readSettings holds every folder whose settings turn Remote Control off and
// releases the folders whose files no longer do. The files are read in a
// worker; the result is taken in the loop.
func (m *Module) readSettings() {
	var in []rcOffInput
	for _, folder := range m.c.Facts().Folders() {
		if en, _ := m.c.Facts().Enabled(folder); !en {
			continue
		}
		sp, has := m.c.Facts().Spec(ipc.Folder(folder))
		if !has {
			continue // the working folder is not known yet
		}
		in = append(in, m.rcOffInput(folder, sp.Cwd))
	}
	if len(in) == 0 {
		return
	}
	core.Go(m.c, "online.settings_read", 0, in, func(_ context.Context, in []rcOffInput) (map[string]string, error) {
		out := map[string]string{}
		for _, x := range in {
			out[x.Folder] = x.read()
		}
		return out, nil
	}, func(files map[string]string, _ error) {
		for folder, file := range files {
			if en, _ := m.c.Facts().Enabled(folder); !en {
				continue
			}
			s := m.state(folder)
			switch {
			case file != "" && (s.needs == "" || (s.needs == reasonRCDisabled && s.needsDetail != file)):
				m.hold(folder, reasonRCDisabled, file)
			case file == "" && s.needs == reasonRCDisabled && s.needsDetail != "":
				m.release(folder)
				m.verdict(folder, judgement{State: StateDown, Reason: reasonStopped}, nil)
			}
		}
	})
}

// rcOffInput is what reading a folder's disableRemoteControl needs, so the
// read can run outside the loop.
type rcOffInput struct {
	Folder, Cwd, Service string
	Layout               layout.Layout
}

func (m *Module) rcOffInput(folder, cwd string) rcOffInput {
	return rcOffInput{Folder: folder, Cwd: cwd, Service: m.c.Layout().ServiceSettings(ipc.Folder(folder).Parts()), Layout: m.c.Layout()}
}

// rcOffSetting is the Claude Code settings file whose disableRemoteControl
// is true for the folder's service, the highest level that sets the key; ""
// when the key is not true.
func (m *Module) rcOffSetting(folder string) string {
	sp, ok := m.c.Facts().Spec(ipc.Folder(folder))
	if !ok {
		return ""
	}
	return m.rcOffInput(folder, sp.Cwd).read()
}

// read finds the file: the folder's levels as Claude Code reads them, the
// service settings file nestbox passes included.
func (x rcOffInput) read() string {
	if x.Cwd == "" {
		return ""
	}
	set, err := ccsettings.NewLocator(x.Layout, runtime.GOOS).Files(x.Cwd)
	if err != nil {
		return ""
	}
	set.Service = ccsettings.File{Scope: ccsettings.Service, Path: x.Service}
	v, ok := ccsettings.ReadEffective(set, "").Setting(settingDisableRC)
	if !ok || strings.TrimSpace(string(v.Value)) != "true" {
		return ""
	}
	return v.File.Path
}

// serviceLog appends one segment for a run that ended without nestbox asking:
// the time, the pid, how it ended and its output without terminal codes. The
// log sweep caps and rotates the file with the other logs of the folder.
func (m *Module) serviceLog(folder string, pid int, p ipc.ServiceProc, output []byte) {
	how := exitReason(p, probeOK)
	if p.ExitCode != nil {
		how = fmt.Sprintf("exit %d", *p.ExitCode)
	}
	seg := fmt.Sprintf("=== %s pid %d ended (%s)\n%s\n", m.c.Now().UTC().Format(time.RFC3339), pid, how,
		bytes.TrimRight(claudetext.StripANSI(output), "\n"))
	path := m.c.Layout().ServiceLog(folder)
	core.Go(m.c, "online.service_log", 0, seg, func(_ context.Context, seg string) (struct{}, error) {
		if err := fsx.EnsureDir(filepath.Dir(path)); err != nil {
			return struct{}{}, err
		}
		f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return struct{}{}, err
		}
		_, err = f.WriteString(seg)
		return struct{}{}, errors.Join(err, f.Close())
	}, func(_ struct{}, err error) {
		if err != nil {
			m.c.Log().WarnErr("online.service_log", logx.Code(err, "file_write"), "a service's output could not be kept",
				"folder", folder)
		}
	})
}

// unarranged tells whether a run ended without nestbox asking: the keeper's
// report says whether it was asked to end the run. A keeper of an earlier
// build does not say; then only the stops this module asked for are known.
func (m *Module) unarranged(folder string, pid int, p ipc.ServiceProc) bool {
	s := m.state(folder)
	if p.State != ipc.StateExited && p.State != ipc.StateBackoff {
		return false
	}
	return !p.Asked && s.stopAsked != pid
}

// newComputerAfter is how long a service may be away before it may come
// back as a new computer in the app.
//
//nestbox:fixed new_computer_after
const newComputerAfter = 30 * 24 * time.Hour

// impact warns, before a folder is enabled, that its service last online long
// enough ago may come back as a new computer. A folder never seen online has
// no earlier computer to lose.
func (m *Module) impact(folder string, kind core.ImpactKind) []string {
	if kind != core.ImpactEnable {
		return nil
	}
	s := m.state(folder)
	if s.seen.IsZero() {
		return nil
	}
	away := clock.Calendar(m.c.Now()).Sub(s.seen) // the days the host slept too
	if away < newComputerAfter {
		return nil
	}
	return []string{fmt.Sprintf("Folder %s was last online %s ago; its service may come back as a new computer in "+
		"the app, without its earlier sessions. nestbox records that if it happens.", folder,
		textfmt.Measured(away.Round(time.Hour)))}
}

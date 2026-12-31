// Package claude is the part of the versions that manages those of Claude Code
// which the services run: it gives every service its executable in the
// launch spec, takes a verified new version into use folder by folder when
// each is idle (rollout), sends the services back when a switched one fails
// (rollback), and repairs a missing or damaged executable. The decisions are
// in the sub-packages rollout and repair; this package observes, keeps their
// state and carries out their effects. Downloads, verification and file repairs
// run in workers and touch no database.
package claude

import (
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"sync/atomic"
	"syscall"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/claudecheck"
	"nestbox/internal/claudecli"
	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/jobs"
	"nestbox/internal/core/services"
	"nestbox/internal/core/whenidle"
	"nestbox/internal/decl"
	"nestbox/internal/download"
	"nestbox/internal/events"
	"nestbox/internal/ipc"
	"nestbox/internal/settings"
	"nestbox/internal/store"
	"nestbox/internal/switchlog"
	"nestbox/internal/sysservice"
	"nestbox/internal/versions/claude/rollout"
	"nestbox/internal/versions/items"
)

const (
	// silentRunsRepair is how many runs in a row with nothing in the debug
	// log start a check of the executable's content.
	//
	//nestbox:fixed silent_runs_repair
	silentRunsRepair = 3
	// executableCheckInterval is the time between checks of each launch
	// spec's executable.
	//
	//nestbox:fixed executable_check_interval
	executableCheckInterval = 30 * time.Second
)

// The waiting actions' callbacks and the restart reasons.
const (
	idleSwitch = "switch"
	idleReturn = "return"
	idleMove   = "move"

	reasonSwitch   = "version_switch"
	reasonRepaired = "claude_repaired"
	// holdUnavailable holds the services of a version that cannot be
	// repaired.
	holdUnavailable = "claude_unavailable"
)

var keySwitchDelayed = settings.Duration("update.switch_delayed_after", "168h", decl.Host,
	settings.Confirm(decl.AtOnce), settings.Min(time.Minute),
	settings.Doc("A switch to a new Claude Code version, or a restart onto a new nestbox version, waiting this long on a busy folder gets one event."),
	settings.Details("The event is `version_switch_delayed`. The switch itself still waits for the folder to be idle."),
	settings.Example("2d", "Be told when a switch has waited for two days."))

// Wordings of the module's events: a release whose content is wrong, a
// version below the minimum or beyond repair, and services moved off a
// version that could not be repaired.
const (
	formBadRelease   = "bad_release"
	formBelowMinimum = "below_minimum"
	formUnrepaired   = "unrepaired"
	formMoved        = "moved"
	formNoReturn     = "no_return"
)

var (
	codeRolledBack = events.Define("version_rolled_back", events.Record, events.PerFolder(), events.Brief("rolled back from {version}"),
		events.Says("", "Claude Code {version} failed ({reason}); the services went back to {to}.", ""),
		events.Says(formNoReturn, "Claude Code {version} failed ({reason}), and {to}, used before, is below the minimum, so no service starts.", ""),
		events.Doc("A switch to a new Claude Code version failed and the services went back to the version before; the failed version is not tried again by itself, but nestbox update tries it once more."))
	codeSwitchDelayed = events.Define("version_switch_delayed", events.Action, events.PerFolder(), events.Brief("switch waiting"),
		events.Says(waitsClaude, "Busy, so its switch to Claude Code {version} waits.", "If its work can stop, run 'nestbox restart {folder} --now' to switch now."),
		events.Says(waitsPlugin, "Busy, so its restart onto the new nestbox version waits.",
			"If its work can stop, run 'nestbox restart {folder} --now' to switch now."),
		events.Says(waitsBoth, "Busy, so its switch to Claude Code {version} and its restart onto the new nestbox version wait.",
			"If its work can stop, run 'nestbox restart {folder} --now' to switch now."),
		events.Says(formNotRestarted, "Its switch to Claude Code {version} waits, since its service could not be restarted.", "See 'nestbox status {folder}'."),
		events.Doc("A folder has been busy, or its service could not be restarted, for so long that its switch to a new Claude Code version or to the plugin of a new nestbox version still waits; it closes once switched. nestbox restart <name> alone waits for the folder to be idle again, so use --now when the work can stop."))
	codeCheckFailed = events.Define("claude_check_failed", events.Action, events.Brief("Claude Code update failing"),
		events.Says("", "No successful Claude Code update check since {since:time}.", "Check the connection to downloads.claude.ai."),
		events.Says(formBadRelease, "Claude Code {version} was not used because its release content is wrong.",
			"Acknowledge this; nestbox keeps checking for a newer one."),
		events.Doc("A Claude Code release could not be used (its signature, size or SHA-256 is wrong, or its program names another version), or no update check has succeeded for a long time; nestbox keeps checking. The first kind is told once for a release and closes when acknowledged, or once that release has been put right; the second closes with a successful check."))
	codeUnavailable = events.Define("claude_unavailable", events.Action, events.Brief("no usable Claude Code"),
		events.Says(formBelowMinimum, "Claude Code {version} is below the minimum {minimum}, so no service starts.",
			"Run 'nestbox update' to take a newer version."),
		events.Says(formUnrepaired, "Claude Code {version} cannot run and its repair is retried.",
			"Run 'nestbox update' to take a newer version, or wait."),
		events.Doc("No usable Claude Code executable, or the one in use is below the minimum version, so the services on it do not start. A damaged or missing one is repaired by nestbox, which keeps trying; one below the minimum is not repaired and needs a newer version, which the next update check installs when updates are automatic and nestbox update installs at once. It closes when a usable executable is in place."))
	codeRepaired = events.Define("claude_repaired", events.Record, events.Brief("{version} repaired"),
		events.Says("", "Claude Code {version} was repaired ({how}).", ""),
		events.Says(formMoved, "Claude Code {version} could not be repaired; the services move to {to}, each once idle.", ""),
		events.Doc("A missing or damaged Claude Code executable was repaired, and how. When it could not be repaired, the record says so and that the services move to another version, each once it is idle."))
)

// Option tunes the part, for tests.
type Option func(*Part)

// WithDist sets how the release site is reached; the default is the
// official site installing into the data location.
func WithDist(f func(c core.Core) (download.Dist, error)) Option {
	return func(m *Part) { m.newDist = f }
}

// WithTimerScale multiplies the time a switched service has to come online;
// the test build sets it so a scenario need not wait the real minutes. Zero
// or less means 1.
func WithTimerScale(f float64) Option {
	return func(m *Part) {
		if f > 0 {
			m.scale = f
		}
	}
}

// WithClaude sets how an executable is run for its verification; the
// default runs it with the warden's environment.
func WithClaude(f func(c core.Core, exe string) (claudecli.Claude, error)) Option {
	return func(m *Part) { m.newClaude = f }
}

// WithNeeds sets what a version has to have for the services to start as the
// settings say; the default is what nestbox needs whatever they say.
func WithNeeds(f func(*settings.Set) []claudecheck.Need) Option {
	return func(m *Part) { m.needs = f }
}

// Part manages the Claude Code versions.
type Part struct {
	c         core.Core
	newDist   func(core.Core) (download.Dist, error)
	newClaude func(core.Core, string) (claudecli.Claude, error)
	needs     func(*settings.Set) []claudecheck.Need
	dist      download.Dist
	scale     float64 // WithTimerScale; zero is 1

	rows                      *items.Rows
	channel, active, previous string
	vers                      map[string]*items.Item
	ro                        rollout.State
	last                      *items.Switch // how the last rollout ended
	resumed                   bool
	taking                    atomic.Bool      // a check or a download is in progress; the sweep's worker reads it
	fetching                  string           // the version whose files are being fetched and tried
	took                      *fetched         // a version just verified, until its rollout begins
	takeNow                   bool             // the user asked for it, so it does not wait for idle, for the version being taken
	takeBy                    *switchlog.Asker // who asked for it; nil when nobody did
	passedOver                func()           // a sweep that is to be made up for (Sweep)
	sweepListed               func()           // a test's hook: the sweep's worker has listed the folder
	timer                     *core.Timer
	delayTimer                *core.Timer
	startedWith               map[string]int    // folder -> the process whose version is known, by the spec that it was seen to run
	told                      map[string]string // folder -> what its delay event names; "" none
	hookAt                    map[string]time.Time

	rep repairs
	chk checks
	// wasOff says that the update mode was off when it was last looked at.
	wasOff bool
	// silent is, per folder, when the last look at its session
	// processes found one that never sent a hook signal (zero for none).
	silent map[string]time.Time
	// runLog is, per folder, the last service run reported by its debug log
	// and whether it was silent; silentRuns counts, per version, the silent
	// runs in a row.
	runLog     map[string]runLogState
	silentRuns map[string]int
	outage     time.Time // since when the host's network is down while a version is tried; zero while it is not
	// rec is the record in the journal of the rollout under way, or of the last one, as it
	// is to be, and recIn that it stood in the journal; nil for none. judged is told when no service is being judged any
	// more, judgedTold what it was told of last.
	rec        *switchlog.Journal
	recIn      bool
	cut        []string // the folders in whose turn the rollout under way was switched
	judged     func()
	judgedTold bool
	recTried   bool        // the record of the rollout was begun, or could not be
	coming     func() bool // Beside
}

type runLogState struct {
	pid    int
	silent bool
}

// New returns the part.
func New(opts ...Option) *Part {
	m := &Part{vers: map[string]*items.Item{}, hookAt: map[string]time.Time{}, silent: map[string]time.Time{}, runLog: map[string]runLogState{}, silentRuns: map[string]int{}, told: map[string]string{}, startedWith: map[string]int{}}
	m.needs = func(*settings.Set) []claudecheck.Need { return claudecheck.Always() }
	m.newDist = func(c core.Core) (download.Dist, error) {
		return download.Official(c.Layout(), c.Clock(), c.Log())
	}
	m.newClaude = func(c core.Core, exe string) (claudecli.Claude, error) {
		return claudecli.OfHost(c.Layout(), exe, c.Clock(), c.Log())
	}
	for _, o := range opts {
		o(m)
	}
	return m
}

// Declare lists the part's declarations.
func (*Part) Declare(d *decl.Decl) {
	d.Key(keySwitchDelayed, keyMode, keyRemoteControl)
	d.Noun("claude", "Claude Code in your own terminal.")
	d.Op(decl.Op{Name: OpHere, Kind: decl.Query, Args: HereArgs{}, Reply: HereReply{},
		Doc: "Say which listed folder holds a place and which Claude Code nestbox claude opens there."})
	d.Command(commandClaude)
	d.Code(codeRolledBack, codeSwitchDelayed, codeCheckFailed, codeUnavailable, codeRepaired)
	d.Limit(limits...)
}

// limits are the part's stated limits.
var limits = []decl.Limit{
	{Name: "folder_offline_while_switching",
		Text: "Each folder's service restarts to switch Claude Code versions, so the folder is briefly offline " +
			"while it switches; a host with a single folder is unreachable for that moment. An update that you " +
			"ask for restarts the others together once one folder has tried the version."},
	{Name: "claude_nothing_usable",
		Text: "When no Claude Code version can be used and the fallback version fails too, no service starts until " +
			"a person acts; status shows each folder as needs_action (claude_unavailable)."},
	{Name: "claude_minimum_version",
		Text: "Claude Code below " + claudecli.MinVersion.String() + " runs no service: status shows each folder as needs_action " +
			"(claude_unavailable), an event is recorded, and a rollback never goes below that version."},
}

// Start loads what rows keep of Claude Code and registers what the part does.
func (m *Part) Start(c core.Core, rows *items.Rows) error {
	m.c, m.rows = c, rows
	m.took, m.takeNow, m.takeBy, m.fetching = nil, false, nil, ""
	m.rep.init()
	clear(m.startedWith)
	if err := m.load(); err != nil {
		return err
	}
	m.publishInUse()
	m.wasOff = m.off()
	m.resumed, m.judgedTold = m.ro.Over(), false
	m.recTried = true
	m.resumeAlong()
	m.resumeRecord()
	if d, err := m.newDist(c); err != nil {
		c.Log().WarnErr("claude.start", err, "the release site cannot be reached; no download until restart")
	} else {
		m.dist = d
	}
	m.takeInstalled()
	c.Contribute(core.SpecPart(m.spec))
	c.Contribute(core.StatusPart(m.status))
	// For the other part too. A service on a version that failed goes back at once: its end
	// cuts none of those jobs short.
	c.Contribute(core.RestartsAfterJobs(idleReturn))
	c.On(core.OnNotify(jobs.Notify, core.Act, func(of any) {
		if of != items.Module { // it waits for no switch of nestbox's
			m.advance()
		}
	}))
	c.Handle(OpHere, m.here)
	c.On(core.OnIdle(idleSwitch, func(of ipc.Service, _ json.RawMessage) { m.applied(rollout.SwitchApplied, of.Name) }))
	c.On(core.OnIdle(idleReturn, func(of ipc.Service, _ json.RawMessage) { m.applied(rollout.ReturnApplied, of.Name) }))
	c.On(core.OnIdle(idleMove, func(ipc.Service, json.RawMessage) {})) // the spec part gives the new version
	c.On(core.OnService(facts.FactOnline, decl.JudgedOnline, core.Observe, func(ch facts.Change) {
		m.logVerdict(ch)
		m.ranHere(ch.Service.Name)
		m.onlineChanged(ch)
	}))
	c.On(core.OnNotify(core.NotifySettings, core.Act, m.settingsChanged))
	c.On(core.OnNotify(core.NotifySettings, core.Act, func(any) { m.takeNeeded() }))
	c.On(core.OnNotify(core.NotifySettings, core.Act, func(any) { m.tellDelays() }))
	c.On(core.OnNotify(core.NotifyClaudeChecked, core.Act, m.taken))
	// A waiting plugin restart has no notice of its own; the hourly sweep
	// and every busy or service change look at the waits.
	c.On(core.OnNotify(core.NotifySweep, core.Act, func(any) { m.tellDelays() }))
	c.On(core.OnNotify(core.NotifySessionProcesses, core.Observe, m.processes))
	c.On(core.OnNotify(core.NotifyHooksRan, core.Observe, m.hooksRan))
	c.On(core.OnNotify(services.NotifyRunLog, core.Observe, m.runLogged))
	advance := func(facts.Change) { m.advance() }
	for _, f := range []facts.ServiceFact{facts.FactOnline, facts.FactBusy} {
		c.On(core.OnService(f, decl.RunsClaudeCode, core.Act, advance))
	}
	c.On(core.OnFact(facts.FactSwitch, core.Act, func(facts.Change) { m.recordBack() }))
	for _, f := range []facts.Fact{facts.FactEnabled, facts.FactKeeper, facts.FactSwitch} {
		c.On(core.OnFact(f, core.Act, advance))
	}
	c.On(core.OnService(facts.FactService, decl.RunsClaudeCode, core.Observe, m.service))
	for _, f := range []facts.ServiceFact{facts.FactBusy, facts.FactService} {
		c.On(core.OnService(f, decl.RunsClaudeCode, core.Act, func(facts.Change) { m.tellDelays() }))
	}
	for _, ev := range []string{decl.HookSessionStart, decl.HookUserPromptSubmit, decl.HookStop} {
		c.On(core.OnSignal(ev, core.Observe, func(s core.Signal) {
			if s.Background { // another process than the service, perhaps of another version
				return
			}
			m.hookAt[s.Folder] = c.Now()
			core.SeeCapability(c, core.CapabilitySeen{Version: c.Facts().ClaudeVersion(ipc.Folder(s.Folder)),
				Capability: "service_plugin", Folder: s.Folder, There: true})
			m.advance()
		}))
	}
	for _, v := range m.vers {
		if v.Asked != nil {
			// The warden before was replaced, as by nestbox's own update, while
			// it took the version that somebody asked for.
			c.At(c.Now(), core.Act, "claude.asked", func() { m.check(true) })
			break
		}
	}
	c.At(c.Now(), core.Act, "claude.check", m.checkFiles)
	c.At(c.Now(), core.Act, "claude.versions", m.tellVersions)
	c.At(c.Now(), core.Act, "claude.delay", m.tellDelays)
	m.keepLinks()
	m.scheduleCheck()
	m.noteBelowMinimum()
	if m.active == "" {
		c.At(c.Now().Add(installLookInterval), core.Act, "claude.install", m.lookForInstall)
	}
	return nil
}

// installLookInterval is how often the module looks for the version install
// verified while it has none: install starts the system service first and records
// the version in a later step, with no restart of the warden after it.
const installLookInterval = 5 * time.Second

// lookForInstall takes the version install verified once install has
// recorded it, and gives the services their executable.
func (m *Part) lookForInstall() {
	err := m.c.Tx(m.fromInstall)
	if err != nil {
		m.c.Log().WarnErr("claude.install", err, "install's record of the verified version could not be read")
	}
	if m.active == "" {
		m.c.At(m.c.Now().Add(installLookInterval), core.Act, "claude.install", m.lookForInstall)
		return
	}
	m.publishInUse()
	m.tellVersions()
	m.c.Log().Info("claude.install", "the version install verified is in use", "version", m.active)
	m.noteBelowMinimum()
	m.c.Services().InvalidateSpecs()
	m.checkSoon()
	m.scheduleCheck()
	m.advance()
}

// load reads the stored state; with none, it takes the version install
// verified as the version in use.
func (m *Part) load() error {
	return m.c.Tx(func(tx *store.Tx) (err error) {
		if m.vers, err = m.rows.Items(tx); err != nil {
			return err
		}
		c, _, err := m.rows.Checks(tx)
		if err != nil {
			return err
		}
		m.channel, m.active, m.previous, m.last, m.ro = c.Channel, c.InUse, c.Previous, c.LastSwitch, rollout.State{}
		if len(c.Rollout) > 0 {
			if err := json.Unmarshal(c.Rollout, &m.ro); err != nil {
				m.c.Log().WarnErr("claude.start", err, "the stored rollout is unreadable and is dropped")
				m.ro = rollout.State{}
			}
		}
		m.loadChecks(c)
		if m.active == "" {
			return m.fromInstall(tx)
		}
		return nil
	})
}

// fromInstall takes the version install downloaded and verified.
func (m *Part) fromInstall(tx *store.Tx) error {
	var n int
	if err := tx.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'setup_steps'`).
		Scan(&n); err != nil || n == 0 {
		return err
	}
	var raw string
	switch err := tx.QueryRow(`SELECT value FROM setup_steps WHERE name = ?`, sysservice.ClaudeRow).Scan(&raw); {
	case errors.Is(err, sql.ErrNoRows):
		return nil
	case err != nil:
		return err
	}
	var r struct {
		Version string `json:"version"`
		SHA256  string `json:"sha256"`
		Channel string `json:"channel"`
	}
	if json.Unmarshal([]byte(raw), &r) != nil || r.Version == "" {
		return nil
	}
	m.active, m.channel = r.Version, r.Channel
	m.vers[r.Version] = &items.Item{State: items.InUse, SHA: r.SHA256, VerifiedAt: m.c.Now()}
	m.saveVersion(r.Version)
	m.saveState()
	return nil
}

func (m *Part) saveState() {
	c := m.checksKept()
	c.Channel, c.InUse, c.Previous, c.LastSwitch = m.channel, m.active, m.previous, m.last
	if !m.ro.Over() {
		c.Rollout, _ = json.Marshal(m.ro)
	}
	m.write(func(tx *store.Tx) error { return m.rows.PutChecks(tx, c) })
}

func (m *Part) saveVersion(name string) {
	m.write(func(tx *store.Tx) error { return m.rows.Put(tx, name, m.vers[name]) })
}

func (m *Part) write(fn func(*store.Tx) error) {
	if err := m.c.Tx(fn); err != nil {
		m.c.Log().WarnErr("claude.store", err, "the Claude Code version state could not be recorded")
	}
}

// setVersion records a version's state.
func (m *Part) setVersion(name, state, reason string) {
	v := m.vers[name]
	if v == nil {
		v = &items.Item{}
		m.vers[name] = v
	}
	v.State, v.Reason, v.HeldBy = state, reason, ""
	if state == items.Held || state == items.Refused {
		v.HeldBy = m.c.Version()
	}
	m.saveVersion(name)
	m.c.Log().Info("claude.version", "Claude Code version state", "version", name, "state", state, "reason", reason)
}

// versionFor is the version the folder's service is to run.
func (m *Part) versionFor(folder string) string { return m.ro.VersionFor(folder, m.active) }

// spec gives the folder's service its executable and says its version.
// A version below nestbox's minimum is never given, and the folder is held
// (holdBelowMinimum), so no service starts, also from a launch spec the keeper
// holds from before, and online says why.
func (m *Part) spec(folder string, d *core.SpecDraft) {
	if v := m.versionFor(folder); v != "" && !belowMinimum(v) {
		d.Exe, d.ClaudeVersion = m.c.Layout().ClaudeExe(v), v
	}
}

// belowMinimum reports a readable version lower than the lowest nestbox runs.
func belowMinimum(version string) bool {
	v, err := claudecli.ParseVersion(version)
	return err == nil && v.Less(claudecli.MinVersion)
}

// noteBelowMinimum records the event when the version in use is below the
// minimum, so nothing runs and the cause is on record.
func (m *Part) noteBelowMinimum() {
	m.holdBelowMinimum()
	if !belowMinimum(m.active) {
		return
	}
	m.c.Emit(codeUnavailable, events.Occurrence{Form: formBelowMinimum,
		Fields: map[string]string{"version": m.active, "minimum": claudecli.MinVersion.String()}})
	m.c.Log().Warn("claude.start", "claude_unavailable", "the version in use is below the minimum; no service starts",
		"version", m.active)
}

// holdBelowMinimum holds every folder whose version is below the minimum and
// releases the hold once its version is not, unless that version is a
// repair given up on (giveUp's hold, the same reason). A service that still
// runs keeps running; the keeper does not start it again.
func (m *Part) holdBelowMinimum() {
	for _, f := range m.c.Facts().Folders() {
		v := m.versionFor(f)
		if belowMinimum(v) && !m.movingUp(f) {
			m.c.Services().Hold(ipc.Folder(f), holdUnavailable)
			continue
		}
		if _, given := m.rep.retryAt[v]; given {
			continue
		}
		for _, h := range m.c.Services().Holds(ipc.Folder(f)) {
			if h.Module == items.Module && h.Reason == holdUnavailable {
				m.c.Services().Release(ipc.Folder(f), holdUnavailable)
			}
		}
	}
}

// movingUp reports whether the folder's switch to a version not below the
// minimum is ordered: its hold of the minimum ends so the switch can start it.
func (m *Part) movingUp(folder string) bool {
	return m.ro.Ordered(folder) && !belowMinimum(m.ro.Version)
}

// heldForRollout reports the folder's holds that keep it out of the rollout:
// this module's hold of a version below the minimum does not, since only a
// switch to another version ends it.
func (m *Part) heldForRollout(name string) []core.Hold {
	holds := m.c.Services().Holds(ipc.Folder(name))
	if !belowMinimum(m.versionFor(name)) || m.movingUp(name) {
		return holds
	}
	return slices.DeleteFunc(slices.Clone(holds), func(h core.Hold) bool { return h.Module == items.Module && h.Reason == holdUnavailable })
}

// service follows the keeper's service states: the version a started service
// runs, and an OS-refused start, which may be a damaged executable.
func (m *Part) service(ch facts.Change) {
	p, ok := ch.New.(ipc.ServiceProc)
	if !ok {
		return
	}
	switch {
	case p.State == ipc.StateRunning:
		if name := ch.Service.Name; p.SpecID == "" || p.SpecID == m.c.Servers().SpecID(name) { // else it still ends, on the spec before
			sp, _ := m.c.Servers().SpecOf(ch.Service)
			m.startedWith[name] = p.PID
			m.c.Publish(facts.SetClaudeVersion(ch.Service, m.c.Layout().ClaudeVersionOf(sp.Exe)))
		}
		if was, _ := ch.Old.(ipc.ServiceProc); facts.RunOf(was) != facts.RunOf(p) {
			m.newRun(ch.Service.Name, p)
		}
	case p.State == ipc.StateExited && damageSign(p):
		m.rep.suspect = true
		m.checkSoon()
	}
	m.advance()
}

// newRun forgets what the sessions of the folder's run before showed of its hooks,
// and logs the run that a switch brought.
func (m *Part) newRun(folder string, p ipc.ServiceProc) {
	delete(m.hookAt, folder)
	delete(m.silent, folder)
	if m.judging(folder) {
		m.c.Log().Info("claude.rollout", "the switched service runs anew", "folder", folder, "version", m.ro.Version, "pid", p.PID)
	}
}

// judging reports whether the folder's service was switched and has no verdict of
// the rollout yet.
func (m *Part) judging(folder string) bool {
	_, judged := m.ro.Judged(folder)
	return judged
}

// logVerdict logs what the online verdict says of the service being judged, and of
// which run.
func (m *Part) logVerdict(ch facts.Change) {
	of, judged := m.ro.Judged(ch.Service.Name)
	if v, ok := ch.New.(facts.Verdict); ok && judged {
		m.c.Log().Info("claude.rollout", "the online verdict on a switched service", "folder", ch.Service.Name,
			"state", v.State, "reason", v.Reason, "limited", v.Limited, "pid", v.Run.PID,
			"replaced", rollout.Run(v.Run).Same(of.Replaced))
	}
}

// signalKilled is how the keeper names SIGKILL in a service's state.
var signalKilled = syscall.SIGKILL.String()

// damageSign reports whether a service's end may be a damaged executable: a
// start the operating system refused (an exec format error among them), or a
// process killed by SIGKILL nobody asked for, which is how macOS ends an
// executable whose signature pages are damaged. Either only makes the next
// check read the content, which confirms or clears it.
func damageSign(p ipc.ServiceProc) bool {
	if p.ExitCode != nil && *p.ExitCode == ipc.ExitStartRefused {
		return true
	}
	return p.Signal == signalKilled && !p.Asked
}

// waitedOut says whether the rollout has waited for idle folders for as long as it may, and
// when it will have, zero for never.
func (m *Part) waitedOut() (bool, time.Time) {
	if m.ro.Over() || m.ro.Stage == rollout.Back || keyMode.Get(m.c.Settings()) == modeOff {
		return false, time.Time{}
	}
	return coredecl.WaitedOut(m.c.Settings(), m.ro.StartedAt, m.c.Now(), m.scaled)
}

// observe is what the rollout needs of the enabled folders.
func (m *Part) observe() rollout.Obs {
	f, o := m.c.Facts(), m.observedOnly()
	// Nor is one switched once an update of nestbox was written down for the keeper,
	// which has not taken it yet. One that an install left there may never be taken.
	handed := f.Switching() == nil && f.Switch().Begun() && f.Switch().Caller != switchlog.CallerInstall
	o.Later = len(core.Jobs(m.c)) > 0 || handed || m.isComing() || m.Fetching()
	over, _ := m.waitedOut()
	o.Immediate = (m.ro.Now || coredecl.KeyRestart.Get(m.c.Settings()) == coredecl.RestartNow || over) && !o.Later
	return o
}

// observedOnly is that without what says whether a service may be switched now.
func (m *Part) observedOnly() rollout.Obs {
	f := m.c.Facts()
	o := rollout.Obs{Now: m.c.Now(), NoWayBack: belowMinimum(m.ro.Previous), OnlineWait: m.scaledOnlineWait(), DelayAfter: keySwitchDelayed.Get(m.c.Settings())}
	for _, name := range f.Folders() {
		if en, _ := f.Enabled(name); !en {
			continue
		}
		p, _ := m.c.Servers().State(name)
		sp, _ := m.c.Servers().Spec(name)
		v := f.Online(ipc.Folder(name))
		if v.State == "needs_action" && v.Reason == holdUnavailable {
			// This module's own hold gave that verdict. It says nothing of the
			// version that ends the hold, whose service starts before it is
			// judged anew.
			v = facts.Verdict{Run: v.Run}
		}
		o.Folders = append(o.Folders, rollout.Folder{
			Name: name, Entry: name == core.EntryFolder, Idle: !f.Busy(ipc.Folder(name)), Sessions: len(f.ServiceSessions(name)) > 0,
			Running: p.State == ipc.StateRunning, Process: rollout.Run(facts.RunOf(p)), Version: m.c.Layout().ClaudeVersionOf(sp.Exe), Run: rollout.Run(v.Run),
			Online: v.State, Reason: v.Reason, Limited: v.State == "online" && v.Limited,
			Held: len(m.heldForRollout(name)) > 0, HeldElsewhere: heldElsewhere(m.heldForRollout(name)),
			// Once its new run has come, every signal kept is of that (newRun).
			Hook:       !m.ro.At.IsZero() && (!m.hookAt[name].Before(m.ro.At) || m.ro.Arrived && !m.hookAt[name].IsZero()),
			HookSilent: !m.ro.At.IsZero() && !m.silent[name].IsZero(),
		})
	}
	return o
}

// onlineModule is the module whose holds are causes its service shows
// itself (Remote Control off for the account, a variable that stops it);
// those, like this module's own, say something of the version.
const onlineModule = "online"

// heldElsewhere reports whether a hold whose cause is not the service's own
// is among the folder's holds.
func heldElsewhere(holds []core.Hold) bool {
	for _, h := range holds {
		if h.Module != onlineModule && h.Module != items.Module {
			return true
		}
	}
	return false
}

// wakeSwitch has the switch of nestbox look at its first service again.
func (m *Part) wakeSwitch() {
	if m.judged != nil {
		m.c.At(m.c.Now(), core.Act, "claude.lent", m.judged)
	}
}

// advance steps the rollout with what is observed now.
func (m *Part) advance() {
	m.holdBelowMinimum()
	defer m.holdBelowMinimum()
	defer m.tellJudged()
	if m.ro.Lent || m.ro.Failed != "" { // the switch of nestbox judges it, by what is new
		m.wakeSwitch()
		return
	}
	if j := m.c.Facts().Switching(); j != nil && (j.Stage != switchlog.StageServices || j.Caller != switchlog.CallerAutomatic) {
		// Everything stops and starts for nestbox's own version, and which
		// service starts is the switch's to say. The rollout is taken up
		// afterwards as after a restart of the warden, its wait begun anew. While
		// the services come over one by one, which can take days, it goes on; not
		// in an update asked for, which tries nestbox in one of them for minutes.
		m.resumed = false
		if s, effs := rollout.Pause(m.ro); len(effs) > 0 && s.Stage != rollout.Back {
			m.carryOut(s, effs)
		}
		if m.timer != nil {
			m.timer.Stop()
			m.timer = nil
		}
		if !m.WayBack() { // it looks at the hooks of the first service
			m.wakeSwitch()
		}
		return
	}
	defer m.noteOutage()
	if !m.recTried && !m.ro.Over() && !m.isComing() {
		m.recTried = true
		m.beginRecord()
		m.saveState()
	}
	if !m.ro.Over() {
		m.holdLacking()
	}
	if m.ro.Over() || m.c.Facts().Keeper().State != facts.KeeperRunning {
		return
	}
	o := m.observe()
	if !m.resumed {
		m.resumed = true
		s, effs := rollout.Resume(m.ro, o)
		m.carryOut(s, effs)
		o = m.observe()
	}
	s, effs := rollout.Step(m.ro, o)
	m.carryOut(s, effs)
	m.lookWhenDue()
}

// lookWhenDue has the rollout looked at when it is due with no other change.
func (m *Part) lookWhenDue() {
	if m.timer != nil {
		m.timer.Stop()
		m.timer = nil
	}
	due := rollout.Due(m.ro, m.observe())
	if over, at := m.waitedOut(); !over && !at.IsZero() && (due.IsZero() || at.Before(due)) {
		due = at
	}
	if !due.IsZero() {
		m.timer = m.c.At(due, core.Act, "claude.rollout", m.advance)
	}
}

// carryOut stores the new rollout state and carries out the effects.
func (m *Part) carryOut(s rollout.State, effs []rollout.Effect) {
	before := m.ro
	m.ro = s
	switch {
	case s.Over() && !before.Over():
		m.ended(before)
	case s.Done && !before.Done:
		m.ended(s) // told before the folder that asked is restarted
	case s.Stage == rollout.Back && before.Done && before.Stage != rollout.Back:
		m.setLast(s) // it failed there after all
	}
	m.record()
	if len(effs) == 0 && sameState(before, s) {
		return
	}
	m.write(func(*store.Tx) error {
		m.saveState()
		for _, e := range effs {
			m.effect(e)
		}
		return nil
	})
}

// ended keeps how a rollout went that is over, or has only the last folder left.
func (m *Part) ended(r rollout.State) {
	if m.ro.Over() && r.Done && r.Stage != rollout.Back {
		return // told before that folder
	}
	m.setLast(r)
}

// setLast has the last switch be the end of the rollout r. One that ended so already, while
// services were still to go back, stays told.
func (m *Part) setLast(r rollout.State) {
	before := m.last
	m.last = switchOf(r, m.c.Now())
	m.last.Told = before.Same(m.last) && before.Told && !r.StartedAt.IsZero() && !before.At.Before(r.StartedAt)
}

// switchOf is the end of the rollout r at now.
func switchOf(r rollout.State, now time.Time) *items.Switch {
	s := &items.Switch{ID: r.ID, From: r.Previous, To: r.Version, Outcome: switchlog.OutcomeDone, At: now, By: r.By}
	if r.Stage == rollout.Back {
		s.Outcome, s.Code = switchlog.OutcomeReturned, r.Reason
	}
	return s
}

func sameState(a, b rollout.State) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

func (m *Part) effect(e rollout.Effect) {
	c := m.c
	switch e.Kind {
	case rollout.Switch:
		if e.Now && c.Facts().Busy(ipc.Folder(e.Folder)) {
			m.cut = append(m.cut, e.Folder)
		}
		c.Services().WhenIdle(ipc.Folder(e.Folder), whenidle.Action{Kind: whenidle.Apply, Name: idleSwitch, Reason: reasonSwitch, Now: e.Now})
	case rollout.Cancel:
		c.Services().CancelWait(ipc.Folder(e.Folder), whenidle.Apply, idleSwitch)
	case rollout.Return:
		c.Services().CancelWait(ipc.Folder(e.Folder), whenidle.Apply, idleSwitch)
		c.Services().WhenIdle(ipc.Folder(e.Folder), whenidle.Action{Kind: whenidle.Apply, Name: idleReturn, Reason: reasonSwitch, Now: e.Now})
	case rollout.SetState:
		if e.State == items.InUse {
			m.activate(e.Version)
		} else {
			m.setVersion(e.Version, e.State, e.Reason)
			if e.Reason == rollout.ReasonNoHookSignal {
				core.SeeCapability(c, core.CapabilitySeen{Version: e.Version, Capability: "service_plugin"})
			}
		}
	case rollout.RolledBack:
		form := ""
		if belowMinimum(m.active) {
			form = formNoReturn
		}
		c.Emit(codeRolledBack, events.Occurrence{Folder: e.Folder, Form: form,
			Fields: map[string]string{"version": e.Version, "reason": e.Reason, "to": m.active}})
	case rollout.Delayed, rollout.Undelayed:
		m.tellDelay(e.Folder)
	case rollout.Finished:
		c.Services().InvalidateSpecs()
	case rollout.Passed:
		c.Log().Info("claude.rollout", "the switched service passed", "folder", e.Folder, "version", e.Version)
	case rollout.Stays:
		c.Log().Warn("claude.rollout", "no_way_back", "the switched service failed, and stays on the version, since the one before is below the minimum",
			"folder", e.Folder, "version", e.Version, "reason", e.Reason)
	case rollout.TakenBack:
		c.Log().Info("claude.rollout", "a switch that brought no new run of the service was taken back; it is ordered again",
			"folder", e.Folder, "version", e.Version)
		c.Services().InvalidateSpecs()
	}
}

// activate makes a version the one in use; the one before stays as the
// previous usable version.
func (m *Part) activate(v string) {
	wasBelow := belowMinimum(m.active)
	if wasBelow {
		m.c.Resolve(codeUnavailable, "", "")
	}
	if m.active != "" && m.active != v {
		m.previous = m.active
		m.setVersion(m.active, items.Verified, "")
	}
	m.active = v
	m.publishInUse()
	m.setVersion(v, items.InUse, "")
	m.saveState()
	m.keepLinks()
	if wasBelow {
		m.scheduleCheck() // at the usual interval again
	}
}

// applied records a switch or return carried out once its folder was idle.
func (m *Part) applied(kind, folder string) {
	replaced := m.replacedRun(folder, kind == rollout.ReturnApplied)
	s, ok := rollout.Applied(m.ro, kind, folder, replaced, m.c.Now())
	if !ok {
		m.c.Log().Info("claude.rollout", "a switch no longer wanted was left out", "folder", folder, "kind", kind)
		return
	}
	m.ro = s
	m.saveState()
	defer m.tellJudged()
	if kind == rollout.SwitchApplied {
		m.tellDelay(folder)
	}
	m.lookWhenDue() // no change of the service follows where no spec can be built
	m.c.Log().Info("claude.rollout", "service switched", "folder", folder, "kind", kind,
		"version", m.versionFor(folder), "replaces", replaced.PID)
	if kind == rollout.ReturnApplied && belowMinimum(m.versionFor(folder)) {
		// The version before is not started, so no change of the service
		// follows that would end the rollout and hold the folder.
		m.ro = rollout.Returned(m.ro, folder)
		m.saveState()
		m.advance()
	}
}

// replacedRun is the folder's run that a switch, or a return (back), now replaces: the
// running one, else the last that ended; zero for one that runs the version it is
// to have already, as when a switch taken back came through after all.
func (m *Part) replacedRun(folder string, back bool) rollout.Run {
	of := ipc.Folder(folder)
	p, _ := m.c.Servers().State(folder)
	switch {
	case p.State != ipc.StateRunning:
		return rollout.Run(m.c.Facts().Online(of).Run)
	case (m.c.Facts().ClaudeVersion(of) == m.ro.Version) != back:
		return rollout.Run{}
	}
	return rollout.Run(facts.RunOf(p))
}

// ranHere marks the version of an online folder as one that ran here.
func (m *Part) ranHere(folder string) {
	v := m.vers[m.c.Facts().ClaudeVersion(ipc.Folder(folder))]
	if v != nil && !v.RanHere && m.c.Facts().Online(ipc.Folder(folder)).State == "online" {
		v.RanHere = true
		m.saveVersion(m.c.Facts().ClaudeVersion(ipc.Folder(folder)))
	}
}

// scaled is a time at the module's timer scale.
func (m *Part) scaled(d time.Duration) time.Duration {
	if m.scale > 0 {
		return time.Duration(float64(d) * m.scale)
	}
	return d
}

// scaledOnlineWait is api.OnlineWait at that scale.
func (m *Part) scaledOnlineWait() time.Duration { return m.scaled(api.OnlineWait) }

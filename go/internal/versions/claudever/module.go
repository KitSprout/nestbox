// Package claudever is the warden's module that manages the Claude Code
// versions the services run: it gives every service its executable in the
// launch spec, takes a verified new version into use folder by folder when
// each is idle (rollout), sends the services back when a switched one fails
// (rollback), and repairs a missing or damaged executable. The decisions are
// in the sub-packages rollout and repair; this package observes, stores and
// carries out their effects. Downloads, verification and file repairs run
// in workers and touch no database.
package claudever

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
	"nestbox/internal/core/services"
	"nestbox/internal/core/whenidle"
	"nestbox/internal/decl"
	"nestbox/internal/download"
	"nestbox/internal/events"
	"nestbox/internal/ipc"
	"nestbox/internal/settings"
	"nestbox/internal/store"
	"nestbox/internal/sysservice"
	"nestbox/internal/versions/claudever/rollout"
)

// Name is the module's name; its tables are prefixed with it.
const Name = "claudever"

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
		events.Doc("A switch to a new Claude Code version failed and the services went back to the version before; the failed version is not tried again by itself, but nestbox update run tries it once more."))
	codeSwitchDelayed = events.Define("version_switch_delayed", events.Action, events.PerFolder(), events.Brief("switch waiting"),
		events.Says(waitsClaude, "Busy, so its switch to Claude Code {version} waits.", "If its work can stop, run 'nestbox restart {folder} --now' to switch now."),
		events.Says(waitsPlugin, "Busy, so its restart onto the new nestbox version waits.",
			"If its work can stop, run 'nestbox restart {folder} --now' to switch now."),
		events.Says(waitsBoth, "Busy, so its switch to Claude Code {version} and its restart onto the new nestbox version wait.",
			"If its work can stop, run 'nestbox restart {folder} --now' to switch now."),
		events.Says(formNotRestarted, "Its switch to Claude Code {version} waits, since its service could not be restarted.", "See 'nestbox status {folder}'."),
		events.Doc("A folder has been busy, or its service could not be restarted, for so long that its switch to a new Claude Code version or to the new nestbox plugin still waits; it closes once switched. nestbox restart <name> alone waits for the folder to be idle again, so use --now when the work can stop."))
	codeCheckFailed = events.Define("claude_check_failed", events.Action, events.Brief("Claude Code update failing"),
		events.Says("", "No successful Claude Code update check since {since:time}.", "Check the connection to downloads.claude.ai."),
		events.Says(formBadRelease, "Claude Code {version} was not used because its release content is wrong.",
			"Acknowledge this; nestbox keeps checking for a newer one."),
		events.Doc("A Claude Code release could not be used (its signature, size or SHA-256 is wrong), or no update check has succeeded for a long time; nestbox keeps checking. The first kind closes when acknowledged, the second with a successful check."))
	codeUnavailable = events.Define("claude_unavailable", events.Action, events.Brief("no usable Claude Code"),
		events.Says(formBelowMinimum, "Claude Code {version} is below the minimum {minimum}, so no service starts.",
			"Run 'nestbox update run' to take a newer version."),
		events.Says(formUnrepaired, "Claude Code {version} cannot run and its repair is retried.",
			"Run 'nestbox update run' to take a newer version, or wait."),
		events.Doc("No usable Claude Code executable, or the one in use is below the minimum version, so the services on it do not start. A damaged or missing one is repaired by nestbox, which keeps trying; one below the minimum is not repaired and needs a newer version, which the next update check installs when updates are automatic and nestbox update run installs at once. It closes when a usable executable is in place."))
	codeRepaired = events.Define("claude_repaired", events.Record, events.Brief("{version} repaired"),
		events.Says("", "Claude Code {version} was repaired ({how}).", ""),
		events.Says(formMoved, "Claude Code {version} could not be repaired; the services move to {to}, each once idle.", ""),
		events.Doc("A missing or damaged Claude Code executable was repaired, and how. When it could not be repaired, the record says so and that the services move to another version, each once it is idle."))
)

var migrations = []decl.Migration{{Version: 1, SQL: `
CREATE TABLE claudever_versions (
	version TEXT PRIMARY KEY,
	state TEXT NOT NULL,
	reason TEXT NOT NULL DEFAULT '',
	sha256 TEXT NOT NULL DEFAULT '',
	verified_at INTEGER NOT NULL DEFAULT 0,
	ran_here INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE claudever_state (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	channel TEXT NOT NULL DEFAULT '',
	active TEXT NOT NULL DEFAULT '',
	previous TEXT NOT NULL DEFAULT '',
	rollout TEXT NOT NULL DEFAULT ''
);`}, {Version: 2, SQL: `
ALTER TABLE claudever_versions ADD COLUMN held_by TEXT NOT NULL DEFAULT '';
ALTER TABLE claudever_state ADD COLUMN last_check_at INTEGER NOT NULL DEFAULT 0;
ALTER TABLE claudever_state ADD COLUMN last_outcome TEXT NOT NULL DEFAULT '';
ALTER TABLE claudever_state ADD COLUMN last_success_at INTEGER NOT NULL DEFAULT 0;
ALTER TABLE claudever_state ADD COLUMN failing_since INTEGER NOT NULL DEFAULT 0;`}, {Version: 3, SQL: `
ALTER TABLE claudever_versions ADD COLUMN asked INTEGER NOT NULL DEFAULT 0;
ALTER TABLE claudever_versions ADD COLUMN asked_now INTEGER NOT NULL DEFAULT 0;`}, {Version: 4, SQL: `
ALTER TABLE claudever_state ADD COLUMN last_found TEXT NOT NULL DEFAULT '';`}}

// Option tunes the module, for tests.
type Option func(*Module)

// WithDist sets how the release site is reached; the default is the
// official site installing into the data location.
func WithDist(f func(c core.Core) (download.Dist, error)) Option {
	return func(m *Module) { m.newDist = f }
}

// WithTimerScale multiplies the time a switched service has to come online;
// the test build sets it so a scenario need not wait the real minutes. Zero
// or less means 1.
func WithTimerScale(f float64) Option {
	return func(m *Module) {
		if f > 0 {
			m.scale = f
		}
	}
}

// WithClaude sets how an executable is run for its verification; the
// default runs it with the warden's environment.
func WithClaude(f func(c core.Core, exe string) (claudecli.Claude, error)) Option {
	return func(m *Module) { m.newClaude = f }
}

// WithNeeds sets what a version has to have for the services to start as the
// settings say; the default is what nestbox needs whatever they say.
func WithNeeds(f func(*settings.Set) []claudecheck.Need) Option {
	return func(m *Module) { m.needs = f }
}

// Module manages the Claude Code versions.
type Module struct {
	c         core.Core
	newDist   func(core.Core) (download.Dist, error)
	newClaude func(core.Core, string) (claudecli.Claude, error)
	needs     func(*settings.Set) []claudecheck.Need
	dist      download.Dist
	scale     float64 // WithTimerScale; zero is 1

	channel, active, previous string
	vers                      map[string]*version
	ro                        rollout.State
	resumed                   bool
	taking                    atomic.Bool // a check or a download is in progress; the sweep's worker reads it
	took                      *fetched    // a version just verified, until its rollout begins
	takeNow                   bool        // update now said not to wait for idle, for the version being taken
	sweepListed               func()      // a test's hook: the sweep's worker has listed the folder
	timer                     *core.Timer
	delayTimer                *core.Timer
	told                      map[string]string // folder -> what its delay event names; "" none
	hookAt                    map[string]time.Time

	rep repairs
	chk checks
	// silent is, per folder, when the last look at its session
	// processes found one that never sent a hook signal (zero for none).
	silent map[string]time.Time
	// runLog is, per folder, the last service run reported by its debug log
	// and whether it was silent; silentRuns counts, per version, the silent
	// runs in a row.
	runLog     map[string]runLogState
	silentRuns map[string]int
	// wanted is who waits for a version of a minimum; inTheWay, that a rollout
	// of an earlier one was under way when the channel was checked for it.
	wanted   *wants
	inTheWay bool
}

type runLogState struct {
	pid    int
	silent bool
}

type version struct {
	State, Reason, SHA string
	VerifiedAt         time.Time
	RanHere            bool
	// HeldBy is the nestbox version that held the version; a held version
	// is retried once nestbox changed.
	HeldBy string
	// Asked and Now say, while the version is being downloaded, that update
	// now asked for it and said not to wait for idle.
	Asked, Now bool
}

// stateDownloading is a version being downloaded and verified.
const stateDownloading = "downloading"

// New returns the module.
func New(opts ...Option) *Module {
	m := &Module{vers: map[string]*version{}, hookAt: map[string]time.Time{}, silent: map[string]time.Time{}, runLog: map[string]runLogState{}, silentRuns: map[string]int{}, told: map[string]string{}}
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

// Name is the module's name.
func (*Module) Name() string { return Name }

// Declare lists the module's declarations.
func (*Module) Declare(d *decl.Decl) {
	d.Key(keySwitchDelayed, keyMode, keyRemoteControl)
	d.Noun("claude", "Claude Code in your own terminal.")
	d.Op(decl.Op{Name: OpHere, Kind: decl.Query, Args: HereArgs{}, Reply: HereReply{},
		Doc: "Say which listed folder holds a place and which Claude Code nestbox claude opens there."})
	d.Command(commandClaude)
	d.Code(codeRolledBack, codeSwitchDelayed, codeCheckFailed, codeUnavailable, codeRepaired)
	d.Table("claudever_versions", "claudever_state")
	d.Migration(migrations...)
	d.Limit(limits...)
}

// limits are the module's stated limits.
var limits = []decl.Limit{
	{Name: "folder_offline_while_switching",
		Text: "Each folder's service restarts to switch Claude Code versions, so the folder is briefly offline " +
			"while it switches; a host with a single folder is unreachable for that moment."},
	{Name: "claude_nothing_usable",
		Text: "When no Claude Code version can be used and the fallback version fails too, no service starts until " +
			"a person acts; status shows each folder as needs_action (claude_unavailable)."},
	{Name: "claude_minimum_version",
		Text: "Claude Code below " + claudecli.MinVersion.String() + " runs no service: status shows each folder as needs_action " +
			"(claude_unavailable), an event is recorded, and a rollback never goes below that version."},
}

// Start loads the stored state and registers the module's parts.
func (m *Module) Start(c core.Core) error {
	m.c = c
	m.rep.init()
	if err := m.load(); err != nil {
		return err
	}
	m.publishInUse()
	m.resumed = m.ro.Over()
	if d, err := m.newDist(c); err != nil {
		c.Log().WarnErr("claudever.start", err, "the release site cannot be reached; no download until restart")
	} else {
		m.dist = d
	}
	c.Contribute(core.SpecPart(m.spec))
	c.Contribute(core.StatusPart(m.status))
	c.Handle(OpHere, m.here)
	c.On(core.OnUpdate(m.update))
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
	c.On(core.OnNotify(core.NotifySweep, core.Act, m.sweep))
	c.On(core.OnNotify(core.NotifyClaudeWanted, core.Act, m.want))
	c.On(core.OnNotify(core.NotifyClaudeChecked, core.Act, m.taken))
	// A waiting plugin restart has no notice of its own; the hourly sweep
	// and every busy or service change look at the waits.
	c.On(core.OnNotify(core.NotifySweep, core.Act, func(any) { m.tellDelays() }))
	c.On(core.OnNotify(core.NotifySessionProcesses, core.Observe, m.processes))
	c.On(core.OnNotify(services.NotifyRunLog, core.Observe, m.runLogged))
	advance := func(facts.Change) { m.advance() }
	for _, f := range []facts.ServiceFact{facts.FactOnline, facts.FactBusy} {
		c.On(core.OnService(f, decl.RunsClaudeCode, core.Act, advance))
	}
	for _, f := range []facts.Fact{facts.FactEnabled, facts.FactKeeper, facts.FactRestartBlock, facts.FactSwitch} {
		c.On(core.OnFact(f, core.Act, advance))
	}
	c.On(core.OnService(facts.FactService, decl.RunsClaudeCode, core.Observe, m.service))
	for _, f := range []facts.ServiceFact{facts.FactBusy, facts.FactService} {
		c.On(core.OnService(f, decl.RunsClaudeCode, core.Act, func(facts.Change) { m.tellDelays() }))
	}
	for _, ev := range []string{decl.HookSessionStart, decl.HookUserPromptSubmit, decl.HookStop} {
		c.On(core.OnSignal(ev, core.Observe, func(s core.Signal) {
			m.hookAt[s.Folder] = c.Now()
			core.SeeCapability(c, core.CapabilitySeen{Version: c.Facts().ClaudeVersion(ipc.Folder(s.Folder)),
				Capability: "service_plugin", Folder: s.Folder, There: true})
			m.advance()
		}))
	}
	for _, v := range m.vers {
		if v.State == stateDownloading && v.Asked {
			// The warden before was replaced, as by nestbox's own update, while
			// it took the version the user asked for.
			c.At(c.Now(), core.Act, "claudever.asked", func() { m.check(true) })
			break
		}
	}
	c.At(c.Now(), core.Act, "claudever.check", m.checkFiles)
	c.At(c.Now(), core.Act, "claudever.versions", m.tellVersions)
	c.At(c.Now(), core.Act, "claudever.delay", m.tellDelays)
	m.keepLinks()
	m.scheduleCheck()
	m.noteBelowMinimum()
	if m.active == "" {
		c.At(c.Now().Add(installLookInterval), core.Act, "claudever.install", m.lookForInstall)
	}
	return nil
}

// installLookInterval is how often the module looks for the version install
// verified while it has none: install starts the system service first and records
// the version in a later step, with no restart of the warden after it.
const installLookInterval = 5 * time.Second

// lookForInstall takes the version install verified once install has
// recorded it, and gives the services their executable.
func (m *Module) lookForInstall() {
	err := m.c.Tx(m.fromInstall)
	if err != nil {
		m.c.Log().WarnErr("claudever.install", err, "install's record of the verified version could not be read")
	}
	if m.active == "" {
		m.c.At(m.c.Now().Add(installLookInterval), core.Act, "claudever.install", m.lookForInstall)
		return
	}
	m.publishInUse()
	m.tellVersions()
	m.c.Log().Info("claudever.install", "the version install verified is in use", "version", m.active)
	m.noteBelowMinimum()
	m.c.Services().InvalidateSpecs()
	m.checkSoon()
	m.scheduleCheck()
	m.advance()
}

// InUse reads the Claude Code version in use from the database as it stands,
// for a program that works on it without a warden; "" when it says none.
func InUse(tx *sql.Tx) (version string, err error) {
	var n int
	if err := tx.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'claudever_state'`).Scan(&n); err != nil || n == 0 {
		return "", err
	}
	err = tx.QueryRow(`SELECT active FROM claudever_state WHERE id = 1`).Scan(&version)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return version, err
}

// load reads the stored state; with none, it takes the version install
// verified as the version in use.
func (m *Module) load() error {
	return m.c.Tx(func(tx *store.Tx) error {
		var ro string
		err := tx.QueryRow(`SELECT channel, active, previous, rollout FROM claudever_state WHERE id = 1`).
			Scan(&m.channel, &m.active, &m.previous, &ro)
		switch {
		case errors.Is(err, sql.ErrNoRows):
		case err != nil:
			return err
		case ro != "":
			if err := json.Unmarshal([]byte(ro), &m.ro); err != nil {
				m.c.Log().WarnErr("claudever.start", err, "the stored rollout is unreadable and is dropped")
				m.ro = rollout.State{}
			}
		}
		if err := m.loadChecks(tx); err != nil {
			return err
		}
		rows, err := tx.Query(`SELECT version, state, reason, sha256, verified_at, ran_here, held_by, asked, asked_now
			FROM claudever_versions`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var v version
			var name string
			var at int64
			if err := rows.Scan(&name, &v.State, &v.Reason, &v.SHA, &at, &v.RanHere, &v.HeldBy, &v.Asked, &v.Now); err != nil {
				return err
			}
			if at != 0 {
				v.VerifiedAt = time.UnixMilli(at).UTC()
			}
			m.vers[name] = &v
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if m.active == "" {
			return m.fromInstall(tx)
		}
		return nil
	})
}

// fromInstall takes the version install downloaded and verified.
func (m *Module) fromInstall(tx *store.Tx) error {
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
	m.vers[r.Version] = &version{State: rollout.StateActive, SHA: r.SHA256, VerifiedAt: m.c.Now()}
	m.saveVersion(r.Version)
	m.saveState()
	return nil
}

func (m *Module) saveState() {
	ro := ""
	if !m.ro.Over() {
		b, _ := json.Marshal(m.ro)
		ro = string(b)
	}
	m.write(func(tx *store.Tx) error {
		_, err := tx.Exec(`INSERT INTO claudever_state (id, channel, active, previous, rollout, last_check_at,
			last_outcome, last_success_at, failing_since, last_found) VALUES (1, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (id) DO UPDATE SET channel = excluded.channel, active = excluded.active,
			previous = excluded.previous, rollout = excluded.rollout, last_check_at = excluded.last_check_at,
			last_outcome = excluded.last_outcome, last_success_at = excluded.last_success_at,
			failing_since = excluded.failing_since, last_found = excluded.last_found`, m.channel, m.active, m.previous, ro, millis(m.chk.lastAt),
			m.chk.outcome, millis(m.chk.lastSuccess), millis(m.chk.failingSince), m.chk.found)
		return err
	})
}

func (m *Module) saveVersion(name string) {
	v := m.vers[name]
	if v == nil {
		m.write(func(tx *store.Tx) error {
			_, err := tx.Exec(`DELETE FROM claudever_versions WHERE version = ?`, name)
			return err
		})
		return
	}
	var at int64
	if !v.VerifiedAt.IsZero() {
		at = v.VerifiedAt.UnixMilli()
	}
	m.write(func(tx *store.Tx) error {
		_, err := tx.Exec(`INSERT INTO claudever_versions (version, state, reason, sha256, verified_at, ran_here, held_by,
			asked, asked_now) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (version) DO UPDATE SET state = excluded.state,
			reason = excluded.reason, sha256 = excluded.sha256, verified_at = excluded.verified_at,
			ran_here = excluded.ran_here, held_by = excluded.held_by, asked = excluded.asked,
			asked_now = excluded.asked_now`, name, v.State, v.Reason, v.SHA, at, v.RanHere,
			v.HeldBy, v.Asked, v.Now)
		return err
	})
}

func (m *Module) write(fn func(*store.Tx) error) {
	if err := m.c.Tx(fn); err != nil {
		m.c.Log().WarnErr("claudever.store", err, "the Claude Code version state could not be recorded")
	}
}

// setVersion records a version's state.
func (m *Module) setVersion(name, state, reason string) {
	v := m.vers[name]
	if v == nil {
		v = &version{}
		m.vers[name] = v
	}
	v.State, v.Reason, v.HeldBy = state, reason, ""
	if state == rollout.StateHeld {
		v.HeldBy = m.c.Version()
	}
	m.saveVersion(name)
	m.c.Log().Info("claudever.version", "Claude Code version state", "version", name, "state", state, "reason", reason)
}

// versionFor is the version the folder's service is to run.
func (m *Module) versionFor(folder string) string { return m.ro.VersionFor(folder, m.active) }

// spec gives the folder's service its executable and says its version.
// A version below nestbox's minimum is never given, and the folder is held
// (holdBelowMinimum), so no service starts, also from a launch spec the keeper
// holds from before, and online says why.
func (m *Module) spec(folder string, d *core.SpecDraft) {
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
func (m *Module) noteBelowMinimum() {
	m.holdBelowMinimum()
	if !belowMinimum(m.active) {
		return
	}
	m.c.Emit(codeUnavailable, events.Occurrence{Form: formBelowMinimum,
		Fields: map[string]string{"version": m.active, "minimum": claudecli.MinVersion.String()}})
	m.c.Log().Warn("claudever.start", "claude_unavailable", "the version in use is below the minimum; no service starts",
		"version", m.active)
}

// holdBelowMinimum holds every folder whose version is below the minimum and
// releases the hold once its version is not, unless that version is a
// repair given up on (giveUp's hold, the same reason). A service that still
// runs keeps running; the keeper does not start it again.
func (m *Module) holdBelowMinimum() {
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
			if h.Module == Name && h.Reason == holdUnavailable {
				m.c.Services().Release(ipc.Folder(f), holdUnavailable)
			}
		}
	}
}

// movingUp reports whether the folder's switch to a version not below the
// minimum is ordered: its hold of the minimum ends so the switch can start it.
func (m *Module) movingUp(folder string) bool {
	return !m.ro.Over() && m.ro.Moving == folder && !belowMinimum(m.ro.Version)
}

// heldForRollout reports the folder's holds that keep it out of the rollout:
// this module's hold of a version below the minimum does not, since only a
// switch to another version ends it.
func (m *Module) heldForRollout(name string) []core.Hold {
	holds := m.c.Services().Holds(ipc.Folder(name))
	if !belowMinimum(m.versionFor(name)) || m.movingUp(name) {
		return holds
	}
	return slices.DeleteFunc(slices.Clone(holds), func(h core.Hold) bool { return h.Module == Name && h.Reason == holdUnavailable })
}

// service follows the keeper's service states: the version a started service
// runs, and an OS-refused start, which may be a damaged executable.
func (m *Module) service(ch facts.Change) {
	p, ok := ch.New.(ipc.ServiceProc)
	if !ok {
		return
	}
	switch {
	case p.State == ipc.StateRunning:
		sp, _ := m.c.Servers().SpecOf(ch.Service)
		m.c.Publish(facts.SetClaudeVersion(ch.Service, m.c.Layout().ClaudeVersionOf(sp.Exe)))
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
func (m *Module) newRun(folder string, p ipc.ServiceProc) {
	delete(m.hookAt, folder)
	delete(m.silent, folder)
	if m.judging(folder) {
		m.c.Log().Info("claudever.rollout", "the switched service runs anew", "folder", folder, "version", m.ro.Version, "pid", p.PID)
	}
}

// judging reports whether the folder's service was switched and has no verdict of
// the rollout yet.
func (m *Module) judging(folder string) bool {
	return !m.ro.Over() && m.ro.Moving == folder && !m.ro.At.IsZero()
}

// logVerdict logs what the online verdict says of the service being judged, and of
// which run.
func (m *Module) logVerdict(ch facts.Change) {
	if v, ok := ch.New.(facts.Verdict); ok && m.judging(ch.Service.Name) {
		m.c.Log().Info("claudever.rollout", "the online verdict on a switched service", "folder", ch.Service.Name,
			"state", v.State, "reason", v.Reason, "limited", v.Limited, "pid", v.Run.PID,
			"replaced", rollout.Run(v.Run).Same(m.ro.Replaced))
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

// observe is what the rollout needs of the enabled folders.
func (m *Module) observe() rollout.Obs {
	f := m.c.Facts()
	o := rollout.Obs{Now: m.c.Now(), OnlineWait: m.scaledOnlineWait(), DelayAfter: keySwitchDelayed.Get(m.c.Settings()),
		Immediate: (m.ro.Now || coredecl.KeyRestart.Get(m.c.Settings()) == coredecl.RestartNow) && !m.c.Facts().RestartBlocked()}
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
			Name: name, Entry: name == core.EntryFolder, Idle: !f.Busy(ipc.Folder(name)), Sessions: len(f.Sessions(name)) > 0,
			Running: p.State == ipc.StateRunning, Process: rollout.Run(facts.RunOf(p)), Version: m.c.Layout().ClaudeVersionOf(sp.Exe), Run: rollout.Run(v.Run),
			Online: v.State, Reason: v.Reason, Limited: v.State == "online" && v.Limited,
			Held: len(m.heldForRollout(name)) > 0, HeldElsewhere: heldElsewhere(m.heldForRollout(name)),
			Hook:       !m.ro.At.IsZero() && !m.hookAt[name].Before(m.ro.At),
			HookSilent: !m.ro.At.IsZero() && !m.silent[name].IsZero() && !m.silent[name].Before(m.ro.At),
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
		if h.Module != onlineModule && h.Module != Name {
			return true
		}
	}
	return false
}

// advance steps the rollout with what is observed now.
func (m *Module) advance() {
	m.holdBelowMinimum()
	defer m.holdBelowMinimum()
	if m.c.Facts().Switching() != nil {
		// Everything stops and starts for nestbox's own version, and which
		// service starts is the switch's to say. The rollout is taken up
		// afterwards as after a restart of the warden, its wait begun anew.
		m.resumed = false
		if m.timer != nil {
			m.timer.Stop()
			m.timer = nil
		}
		return
	}
	defer m.wantedLook()
	m.hurryWanted()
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
func (m *Module) lookWhenDue() {
	if m.timer != nil {
		m.timer.Stop()
		m.timer = nil
	}
	if due := rollout.Due(m.ro, m.observe()); !due.IsZero() {
		m.timer = m.c.At(due, core.Act, "claudever.rollout", m.advance)
	}
}

// carryOut stores the new rollout state and carries out the effects.
func (m *Module) carryOut(s rollout.State, effs []rollout.Effect) {
	before := m.ro
	m.ro = s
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

func sameState(a, b rollout.State) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

func (m *Module) effect(e rollout.Effect) {
	c := m.c
	switch e.Kind {
	case rollout.Switch:
		m.beginWanted()
		c.Services().WhenIdle(ipc.Folder(e.Folder), whenidle.Action{Kind: whenidle.Apply, Name: idleSwitch, Reason: reasonSwitch, Now: e.Now})
	case rollout.Cancel:
		c.Services().CancelWait(ipc.Folder(e.Folder), whenidle.Apply, idleSwitch)
	case rollout.Return:
		c.Services().CancelWait(ipc.Folder(e.Folder), whenidle.Apply, idleSwitch)
		c.Services().WhenIdle(ipc.Folder(e.Folder), whenidle.Action{Kind: whenidle.Apply, Name: idleReturn, Reason: reasonSwitch, Now: e.Now})
	case rollout.SetState:
		if e.State == rollout.StateActive {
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
		c.Log().Info("claudever.rollout", "the switched service passed", "folder", e.Folder, "version", e.Version)
	case rollout.TakenBack:
		c.Log().Info("claudever.rollout", "a switch that brought no new run of the service was taken back; it is ordered again",
			"folder", e.Folder, "version", e.Version)
		c.Services().InvalidateSpecs()
	}
}

// activate makes a version the one in use; the one before stays as the
// previous usable version.
func (m *Module) activate(v string) {
	wasBelow := belowMinimum(m.active)
	if wasBelow {
		m.c.Resolve(codeUnavailable, "", "")
	}
	if m.active != "" && m.active != v {
		m.previous = m.active
		m.setVersion(m.active, rollout.StateVerified, "")
	}
	m.active = v
	m.publishInUse()
	m.setVersion(v, rollout.StateActive, "")
	m.saveState()
	m.keepLinks()
	if wasBelow {
		m.scheduleCheck() // at the usual interval again
	}
}

// applied records a switch or return carried out once its folder was idle.
func (m *Module) applied(kind, folder string) {
	var replaced rollout.Run
	if kind == rollout.SwitchApplied {
		replaced = m.replacedRun(folder)
	}
	s, ok := rollout.Applied(m.ro, kind, folder, replaced, m.c.Now())
	if !ok {
		m.c.Log().Info("claudever.rollout", "a switch no longer wanted was left out", "folder", folder, "kind", kind)
		return
	}
	m.ro = s
	m.saveState()
	if kind == rollout.SwitchApplied {
		m.tellDelay(folder)
		m.lookWhenDue() // no change of the service follows where no spec can be built
	}
	m.c.Log().Info("claudever.rollout", "service switched", "folder", folder, "kind", kind,
		"version", m.versionFor(folder), "replaces", replaced.PID)
	if kind == rollout.ReturnApplied && belowMinimum(m.versionFor(folder)) {
		// The version before is not started, so no change of the service
		// follows that would end the rollout and hold the folder.
		m.advance()
	}
}

// replacedRun is the folder's run that a switch now replaces: the running one, else
// the last that ended; zero for one that runs the rollout's version already, as
// when a switch taken back came through after all.
func (m *Module) replacedRun(folder string) rollout.Run {
	of := ipc.Folder(folder)
	p, _ := m.c.Servers().State(folder)
	switch {
	case p.State != ipc.StateRunning:
		return rollout.Run(m.c.Facts().Online(of).Run)
	case m.c.Facts().ClaudeVersion(of) == m.ro.Version:
		return rollout.Run{}
	}
	return rollout.Run(facts.RunOf(p))
}

// ranHere marks the version of an online folder as one that ran here.
func (m *Module) ranHere(folder string) {
	v := m.vers[m.c.Facts().ClaudeVersion(ipc.Folder(folder))]
	if v != nil && !v.RanHere && m.c.Facts().Online(ipc.Folder(folder)).State == "online" {
		v.RanHere = true
		m.saveVersion(m.c.Facts().ClaudeVersion(ipc.Folder(folder)))
	}
}

// scaledOnlineWait is api.OnlineWait at the module's timer scale.
func (m *Module) scaledOnlineWait() time.Duration {
	if m.scale > 0 {
		return time.Duration(float64(api.OnlineWait) * m.scale)
	}
	return api.OnlineWait
}

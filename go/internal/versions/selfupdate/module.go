// Package selfupdate is the warden's module for nestbox's own updates: it
// checks the signed releases, places a verified new version, asks the keeper
// to trial it as the warden and then as the keeper, moves bin/nestbox once
// the new keeper is healthy, restarts each service onto the new plugin when it
// is idle, repairs the versions the host relies on, and deletes the
// versions nothing needs. Downloads and file checks run in workers and touch
// no database.
package selfupdate

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"errors"
	"net/http"
	"os"
	"strings"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/clock"
	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/statusdoc"
	"nestbox/internal/decl"
	"nestbox/internal/download"
	"nestbox/internal/events"
	"nestbox/internal/extension"
	"nestbox/internal/layout"
	"nestbox/internal/releases"
	"nestbox/internal/settings"
	"nestbox/internal/store"
	"nestbox/internal/sysinfo"
)

// Name is the module's name; its tables are prefixed with it.
const Name = "selfupdate"

// The fixed values of nestbox's own updates.
const (
	// checkWait is how long a check that falls due while one runs waits
	// before it looks again.
	checkWait = time.Minute
	// repairRetryAfter is the retry of a repair whose download did not match.
	//
	//nestbox:fixed repair_retry_after
	repairRetryAfter = 24 * time.Hour
	// trialUnknown is the trial time of a keeper that does not say when its
	// trial ends.
	trialUnknown = 10 * time.Minute
	// trialMin is the shortest trial besides none.
	trialMin = time.Minute
	// keeperUpdateDelayedAfter is how long a new keeper may wait for every
	// folder to be idle before an event says so.
	//
	//nestbox:fixed keeper_update_delayed_after
	keeperUpdateDelayedAfter = 7 * 24 * time.Hour
	// versionRunTimeout bounds the run of a new executable that reads its
	// version (the system holds the first start of a new file a moment).
	versionRunTimeout = 30 * time.Second
)

const (
	modeAuto = "auto"
	modeOff  = "off"
	// reasonUpdate is the restart reason of a service moving to the plugin
	// of the new version.
	reasonUpdate = "nestbox_update"
)

var keyMode = settings.String("update.nestbox", modeAuto, decl.Host, settings.OneOf(modeAuto, modeOff),
	settings.Confirm(decl.AtOnce),
	settings.Doc("nestbox's own update mode: auto checks and updates by itself; off only on update run."),
	settings.Details("A new version runs on trial first, and the earlier one comes back when the trial fails. One that can only "+
		"be switched to with all services stopped is never taken by itself: an event says so, and `nestbox update run` takes it."),
	settings.Example("off", "Update nestbox only when you run nestbox update run."))

// keyTrial is how long a new version runs on trial, as the warden and then
// as the keeper.
var keyTrial = settings.DurationOrZero("update.trial", "2m", decl.Host, settings.Confirm(decl.AtOnce),
	settings.Valid(func(d time.Duration) error {
		if d != 0 && d < trialMin {
			return errors.New("must be 0 or at least 1m")
		}
		return nil
	}),
	settings.Takes("a duration of at least 1m, or 0 for no trial"),
	settings.Doc("How long a new nestbox must run well before it replaces the old one; 0 does not wait."),
	settings.Details("An update that keeps the services running has two such waits, for the background process and then for the "+
		"program that keeps them running; one that needs them all stopped has none. The earlier version comes back when the new one fails within its time. At 0 a version that "+
		"does not start still goes back, and a failure after its start does not. A change counts from the next trial."),
	settings.Example("1m", "Take a new version after about two minutes."),
	settings.Example("0", "Do not wait for a new version to prove itself."))

var (
	codeCheckFailed = events.Define("nestbox_check_failed", events.Action, events.Brief("update check failing"),
		events.Says("", "No successful nestbox update check since {since:time}.", "Check the connection to github.com."),
		events.Doc("No check for a new nestbox version has succeeded for update.check_failed_after; a success closes it."))
	codeRolledBack = events.Define("nestbox_rolled_back", events.Record, events.Brief("rolled back from {version}"),
		events.Says("", "nestbox {version} failed its trial ({detail}); the previous version runs again.", ""),
		events.Says(formSwitch, "The switch to nestbox {version} failed at its stage {stage} ({code}); the previous version runs again.", ""),
		events.Says(formCutOff, "The switch to nestbox {version} was cut off at its stage {stage}; the previous version runs again.",
			"Run 'nestbox update run' to try again."),
		events.Says(formDisk, "The switch to nestbox {version} failed at its stage {stage} ({code}); the previous version runs again.",
			"Check the disk's free space, then run 'nestbox update run' to try again."),
		events.Says(formRefused, "nestbox {version} was not switched to ({detail}); nestbox {from} goes on.", ""),
		events.Doc("A new nestbox version failed its trial, or the switch to it failed, and the previous one runs again; the stage and the code of the reason are in the event's fields. A switch that was refused before anything stopped is told here too."))
	codeKeeperDelayed = events.Define("keeper_update_delayed", events.Action, events.Brief("keeper update waiting"),
		events.Says("", "The new keeper of nestbox {version} has waited since {since:time} for every folder to be idle.",
			"Leave them idle a moment, or restart nestbox's system service, which 'nestbox status -v' names."),
		events.Doc("A new keeper has waited long for every folder to be idle. Only the update waits, and nothing else stops; the old keeper keeps running and is switched once every folder is idle (or the system service is restarted), which closes it."))
	codeFileRefused = events.Define("warden_file_refused", events.Action, events.Brief("{version} refused: {check}"),
		events.Says("", "The keeper refused nestbox {version}'s warden file ({detail}).",
			"Check its owner and mode under versions/nestbox."),
		events.Doc("The keeper refused a new warden file and kept another executable running meanwhile, so nothing stops and the update does not proceed; the event names the failed check. It closes once that version is the one running."))
	codeDamaged = events.Define("nestbox_damaged", events.Action, events.Brief("nestbox {version} damaged"),
		events.Says("", "nestbox {version}'s executable is damaged ({why}) and its repair is retried.",
			"If this stays, download nestbox again and run its 'install'."),
		events.Doc("A nestbox version the host relies on is damaged and could not be repaired yet; nestbox tries again and closes the event once it is repaired."))
	codeNameClash = events.Define("extension_name_clash", events.Action, events.Brief("{version} waits for {extension}"),
		events.Says("", "nestbox {version} has a command of its own named {extension}, which an installed extension is named.",
			"For each, run 'nestbox extensions remove <name>', then add it again with --as <another name>."),
		events.Doc("A new nestbox version has a top-level word that an installed extension is named. An update that keeps the services running does not switch to it, so that a script's 'nestbox <name> ...' never runs another command. Where the platform updates nestbox, and after an update that needs all services stopped, nestbox's own command wins; that update names the extension, which then rests. It closes once no extension has such a name, or when a later check no longer finds such a version to take."))
	codeWaiting = events.Define("nestbox_update_waiting", events.Action, events.Brief("{version} needs 'nestbox update run'"),
		events.Says("", waitingWhat, waitingToDo),
		events.Says(formExtensions, waitingWhat, waitingToDo+waitingRest+"; the command lists them."),
		events.Says(formFirst, waitingFirstWhat, waitingFirstToDo),
		events.Says(formFirstExtensions, waitingFirstWhat, waitingFirstToDo+waitingRest+"; install names them."),
		events.Doc("A new nestbox version can only be switched to with all services stopped, so nestbox does not switch to it by itself and fetches no executable of it; a version below it that needs no stop is still taken meanwhile. Where neither the new version nor a release between converts this host's data, the event names the version to install first. "+
			"It closes once that version or a newer one runs, once it did not run here, when a later check no longer finds it, or once the older part of nestbox that made the stop necessary has restarted onto the version in use: the next check then takes the new version with the services running. It also closes when update.nestbox is turned off; once that is turned on again, the next check opens it anew if the version still waits."))
	codeRefused = events.Define("nestbox_update_refused", events.Record, events.Brief("{version} refused"),
		events.Says("", "nestbox {version} was not used ({reason}).", ""),
		events.Doc("A nestbox release failed verification (signature, checksum, size, version or release.json) and was not used, and the version in use stays. It is recorded once for each release and reason, and once more when another version of nestbox reads the release."))
)

// nestbox_update_waiting's sentences: as they are, where nothing converts this
// host's data and another version comes first, and what is added where an
// extension is installed.
const (
	waitingWhat      = "nestbox {version} is available and needs all services to stop briefly."
	waitingToDo      = "Run 'nestbox update run' to update."
	waitingFirstWhat = "nestbox {version} is available, needs all services to stop briefly and does not convert this host's data."
	waitingFirstToDo = "Download nestbox {first} from {address} and run its 'install' first."
	waitingRest      = " Extensions that do not run on it rest until they are updated"

	formExtensions      = "extensions"
	formFirst           = "first"
	formFirstExtensions = "first_extensions"
)

// The forms of nestbox_rolled_back for a switch with a journal.
const (
	formSwitch  = "switch"
	formCutOff  = "cut_off"
	formDisk    = "disk"    // full, or it took no write
	formRefused = "refused" // nothing had stopped
)

var migrations = []decl.Migration{{Version: 1, SQL: `
CREATE TABLE selfupdate_versions (
	version TEXT PRIMARY KEY,
	state TEXT NOT NULL,
	reason TEXT NOT NULL DEFAULT '',
	sha256 TEXT NOT NULL DEFAULT '',
	placed_at INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE selfupdate_state (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	last_check_at INTEGER NOT NULL DEFAULT 0,
	last_outcome TEXT NOT NULL DEFAULT '',
	last_success_at INTEGER NOT NULL DEFAULT 0,
	failing_since INTEGER NOT NULL DEFAULT 0,
	warden_version TEXT NOT NULL DEFAULT '',
	updated_at INTEGER NOT NULL DEFAULT 0,
	prev_warden TEXT NOT NULL DEFAULT '',
	keeper_wait_since INTEGER NOT NULL DEFAULT 0,
	previous_bin TEXT NOT NULL DEFAULT '',
	forced TEXT NOT NULL DEFAULT ''
);`}, {Version: 2, SQL: `
ALTER TABLE selfupdate_state ADD COLUMN forced_now INTEGER NOT NULL DEFAULT 0;
ALTER TABLE selfupdate_state ADD COLUMN forced_no_trial INTEGER NOT NULL DEFAULT 0;`}, {Version: 3, SQL: `
ALTER TABLE selfupdate_state ADD COLUMN last_found TEXT NOT NULL DEFAULT '';`}, {Version: 4, SQL: `
ALTER TABLE selfupdate_state ADD COLUMN waiting TEXT NOT NULL DEFAULT '';
ALTER TABLE selfupdate_state ADD COLUMN forced_by TEXT NOT NULL DEFAULT '';
ALTER TABLE selfupdate_state ADD COLUMN switch_told TEXT NOT NULL DEFAULT '';`}}

// The states of a version in selfupdate_versions.
const (
	statePlaced  = "placed"  // verified and placed; its SHA-256 recorded
	stateBad     = "bad"     // failed its trial; never tried again
	stateRefused = "refused" // failed verification; not fetched again
)

// Outcomes of a check, as status shows them.
const (
	outcomeCurrent = "current" // no newer release
	outcomeNew     = "new"     // a newer version was placed and its trial asked
	outcomeRefused = "refused" // the newest release failed verification
	outcomeFailed  = "failed"  // the site could not be read
	outcomeBad     = "bad"     // the newest release failed its trial before
	outcomeClash   = "clash"   // the newest release has a command named as an installed extension
	outcomeWaiting = "waiting" // the newest release needs a conversion, and none was placed
	// outcomeNoKey: the build has no release key, so it does not check.
	outcomeNoKey = "no_key"
)

// Option tunes the module.
type Option func(*Module)

// WithSite replaces the official release site: base serves both the API
// and the downloads, repo names the repository, key is the one trusted key,
// and plain http is allowed. The application passes it only in the tests'
// own build.
func WithSite(base, repo string, key ed25519.PublicKey, client *http.Client) Option {
	return func(m *Module) {
		m.site = releases.Config{Repo: repo, APIBase: base, DownloadBase: base, Keys: []ed25519.PublicKey{key}}
		m.reach = download.ClientConfig{AllowHTTP: true, HTTP: client}
	}
}

// WithoutKeys trusts no release key, so nestbox does not check for its
// updates, as a build without a key. The application passes it in the
// tests' own build when no stand-in site is named, so a test never reaches
// the official site.
func WithoutKeys() Option {
	return func(m *Module) { m.site.Keys = []ed25519.PublicKey{} }
}

// WithTimerScale multiplies the time that the first service on a new version
// has to come online; the test build sets it. Zero or less means 1.
func WithTimerScale(f float64) Option { return func(m *Module) { m.scale = f } }

// WithSetSize gives how many bytes the copy of the stored data holds that is
// made before a conversion, by which the free disk is judged.
func WithSetSize(f func(layout.Layout) (int64, error)) Option {
	return func(m *Module) { m.setSize = f }
}

// Module is nestbox's own updates.
type Module struct {
	c     core.Core
	site  releases.Config
	reach download.ClientConfig // how the site is reached
	src   *releases.Source

	vers map[string]*version
	st   state

	checking, repairing  bool
	checkHeld            bool      // a check waits for the keeper's hello
	wasOff               bool      // the update mode was off when it was last looked at
	abandoned            bool      // the check under way was for an update that was cancelled
	taking               *checkOut // the release the check found, while it is fetched
	dropped              string    // the version of an update that was asked for and ended with the last warden
	droppedAt            time.Time // when it was asked for, by the check it began: no other runs while it stands
	unsent               int       // how often a switch that an earlier warden did not send may still be sent
	unsentOut            bool      // it is sent, and the keeper has not answered yet
	trialEndAsked        bool      // the keeper was asked to look whether its trial is over
	run                  *run      // the update asked for last; nil when none was since the start
	seq                  int       // counts the changes of run
	followers            []*follower
	trialRefused         bool // the keeper refused the last warden trial; the next check comes after coredecl.ReleaseCheckRetry
	checkTimer           *core.Timer
	warnTimer, waitTimer *core.Timer
	warned               bool
	keeperAsked          bool
	asked                *coredecl.UpdateArgs // update now's options, until the check under way ends
	keeperRetry          bool                 // the next upgrade_keeper asks the keeper to forget its bad list
	// wardenWaits is the placed version whose trial as the warden waits for
	// the end of a login renewal or a backup, wardenRetry its retry.
	wardenWaits string
	wardenRetry bool
	// readExe runs an executable to read what it says of itself; tests
	// replace it.
	readExe func(ctx context.Context, clk clock.Clock, exe string) (exeSays, error)
	// checked has an executable check an extension's folder; tests replace it.
	checked func(ctx context.Context, clk clock.Clock, exe, dir string) ([]string, error)
	sys     sysinfo.Sysinfo                    // the host's free disk; tests replace it
	setSize func(layout.Layout) (int64, error) // WithSetSize
	ordered map[string]int                     // folder -> the service pid whose idle restart was ordered
	running map[string]runningService          // what each folder's service was last seen to run
	// orderedNow is the same for a restart ordered at once; a waiting idle
	// restart does not stop the one at once.
	orderedNow map[string]int
	// moving is the folder restarted at once whose return is awaited, with
	// the process it replaced and when; moveTimer ends the wait.
	moving    string
	movingPID int
	movingAt  time.Time
	moveTimer *core.Timer
	// started is when this warden started; specTimer looks again for a launch
	// spec that could not be built.
	started   time.Time
	specTimer *core.Timer
	// first is the service judged for a version that is being started, nil when
	// there is none; scale is WithTimerScale.
	first *firstService
	scale float64
	// readsUsage says that a usage read runs.
	readsUsage bool
}

// runningService is a service's process and the nestbox version whose plugin
// it was started with.
type runningService struct {
	pid     int
	version string
}

type version struct {
	State, Reason, SHA string
	PlacedAt           time.Time
}

// state is the module's row of selfupdate_state.
type state struct {
	LastCheck, LastSuccess, FailingSince time.Time
	Outcome                              string
	// Found is the version the last check that reached the site read.
	Found string
	// Waiting is the version nestbox_update_waiting is open for.
	Waiting string
	// WaitingMinimum is the minimum_compatible of that version.
	WaitingMinimum string
	// WaitingFirst is the version to install before that version, "" where
	// update run takes that version itself.
	WaitingFirst string
	// WardenVersion is the warden version that last ran; a new one orders
	// the idle plugin restarts.
	WardenVersion string
	// UpdatedAt is when WardenVersion began to run: services started before
	// it run the previous version's plugin until their idle restart.
	UpdatedAt time.Time
	// PrevWarden is the warden version before WardenVersion, whose plugin
	// those services still use.
	PrevWarden string
	// KeeperWaitSince is when the new keeper began waiting for all idle.
	KeeperWaitSince time.Time
	// PreviousBin is the version bin/nestbox named before it last moved.
	PreviousBin string
	// Forced is the version update now asked for, which completes in off
	// mode too.
	Forced string
	// Opts are the options update now gave for Forced.
	Opts coredecl.UpdateArgs
	// ForcedBy is who asked for the conversion to Forced (standingBy as
	// JSON); "" when no conversion stands. Opts.Now then says that a service
	// was stopped for it.
	ForcedBy string
	// Told is the switch, by its id, whose failure the user was told.
	Told string
}

// New returns the module.
func New(opts ...Option) *Module {
	m := &Module{vers: map[string]*version{}, ordered: map[string]int{}, orderedNow: map[string]int{},
		running: map[string]runningService{}, readExe: readExe, checked: checkedBy, sys: sysinfo.Real()}
	for _, o := range opts {
		o(m)
	}
	return m
}

// Name is the module's name.
func (*Module) Name() string { return Name }

// Declare lists the module's declarations.
func (*Module) Declare(d *decl.Decl) {
	d.Key(keyMode, keyTrial)
	d.Code(codeCheckFailed, codeRolledBack, codeKeeperDelayed, codeFileRefused, codeDamaged, codeRefused, codeNameClash, codeWaiting)
	d.Table("selfupdate_versions", "selfupdate_state")
	d.Migration(migrations...)
	d.Op(decl.Op{Name: opSwitchBegin, Kind: decl.Action, AnyCommand: true, Args: SwitchArgs{}, Reply: SwitchReply{},
		Doc: "Hand the switch of nestbox's version that 'nestbox install' has prepared to the keeper; only install asks for it. While a job runs that may not be cut short nothing is done, and the answer names it (waiting_for)."})
	d.Op(progressOps...)
	d.Limit(limits...)
}

// limits are the module's stated limits.
var limits = []decl.Limit{
	{Name: "release_signature_relies_on_repository_host",
		Text: "A release is signed by the release workflow of the repository host, so anyone who can write to " +
			"the repository can have a version signed; a signed bad version stays valid until a newer one " +
			"replaces it, and a host can be held on an old version when nothing new is published. The first " +
			"install relies on where nestbox was obtained."},
	{Name: "keeper_update_all_offline",
		Text: "A new keeper takes every folder briefly offline together: it waits until every folder is idle, or " +
			"goes at once when update.restart is now, when update run says --now, and when update run or the tool update_run " +
			"switches to a version that needs all services stopped."},
	{Name: "platform_restarts_everything", Environments: []string{"ha-addon"},
		Text: "In the Home Assistant add-on the platform installs nestbox's updates and decides when; each update " +
			"restarts everything, so every folder goes briefly offline together."},
}

// source is the release site cfg names, read by the one client for downloads.
func (m *Module) source(cfg releases.Config) (*releases.Source, error) {
	reach := m.reach
	reach.Clock = m.c.Clock()
	client, err := download.NewClient(reach)
	if err != nil {
		return nil, err
	}
	cfg.Client, cfg.Log = client, m.c.Log()
	return releases.New(cfg)
}

// Start loads the stored state and registers the module's parts.
func (m *Module) Start(c core.Core) error {
	m.c, m.started = c, c.Now()
	m.first, m.readsUsage = nil, false
	m.run, m.followers, m.taking, m.dropped, m.unsent, m.unsentOut, m.trialEndAsked = nil, nil, nil, "", 0, false, false
	if err := m.load(); err != nil {
		return err
	}
	cfg := m.site
	if cfg.Keys == nil {
		keys, err := releases.BuiltinKeys()
		if err != nil {
			return err
		}
		cfg.Keys = keys
	}
	if len(cfg.Keys) == 0 {
		// Every release would be refused as unsigned: nothing is checked.
		c.Log().Info("selfupdate.start", "no release key is built into this program; nestbox does not check for its updates")
	} else if src, err := m.source(cfg); err != nil {
		c.Log().WarnErr("selfupdate.start", err, "the release site cannot be used; no update until restart")
	} else {
		m.src = src
	}
	c.Contribute(core.StatusPart(m.status))
	c.On(core.OnUpdate(m.update))
	c.On(core.OnKeeper(m.keeperMessage))
	c.On(core.OnNotify(core.NotifySettings, core.Act, func(any) { m.modeChanged(); m.scheduleCheck() }))
	c.On(core.OnNotify(core.NotifySweep, core.Act, func(any) { m.sweep() }))
	c.On(core.OnService(facts.FactBusy, decl.RunsClaudeCode, core.Act, func(facts.Change) { m.advance() }))
	c.On(core.OnService(facts.FactService, decl.RunsClaudeCode, core.Act, func(facts.Change) { m.advance() }))
	c.On(core.OnFact(facts.FactKeeper, core.Act, func(facts.Change) { m.advance() }))
	c.On(core.OnService(facts.FactOnline, decl.JudgedOnline, core.Act, func(facts.Change) { m.advance() }))
	c.On(core.OnFact(facts.FactRestartBlock, core.Act, func(facts.Change) { m.advance() }))
	c.On(core.OnNotify(core.NotifySettings, core.Act, func(any) { m.advance() }))
	// A hook program that stops running may be a damaged executable.
	c.On(core.OnService(facts.FactPluginHealthy, decl.HoldsSessions, core.Act, func(ch facts.Change) {
		if ok, _ := ch.New.(bool); !ok {
			m.repairCheck()
		}
	}))
	c.Handle(opSwitchBegin, m.switchBegin)
	c.Handle(OpUpdateFollow, m.follow)
	c.Handle(OpUpdateCancel, m.cancelRun)
	c.On(core.OnNotify(core.NotifyUsageRead, core.Act, func(on any) { m.readsUsage, _ = on.(bool); m.goOn() }))
	c.On(core.OnFact(facts.FactSwitch, core.Act, func(facts.Change) { m.switchChanged(); m.advance() }))
	c.On(core.OnFact(facts.FactNetwork, core.Act, func(facts.Change) { m.lookAtFirst() }))
	c.On(core.OnFact(facts.FactEnabled, core.Act, func(facts.Change) { m.lookAtFirst() }))
	m.newWarden()
	if m.wasOff = m.off(); m.wasOff || m.waiting() == "" { // that version runs now, or a newer one
		m.endWaiting()
	}
	m.dropUnbegun()
	if m.unsentSwitch() != nil {
		m.unsent = switchTries
	}
	m.switchChanged()
	c.At(c.Now(), core.Act, "selfupdate.first", m.chooseFirst)
	c.At(c.Now(), core.Act, "selfupdate.repair", m.repairCheck)
	if m.platform() { // the platform switched already: its own command wins, and the user is told
		in := checkIn{lay: c.Layout(), clk: c.Clock(), readExe: m.readExe}
		core.Go(c, "selfupdate.names", 0, in, func(ctx context.Context, in checkIn) ([]string, error) {
			exe, err := os.Executable()
			if err != nil {
				return nil, err
			}
			says, err := in.readExe(ctx, in.clk, exe)
			return extension.Clashes(in.lay, says.Words), err
		}, func(names []string, err error) {
			if err != nil { // the event stays as it is
				c.Log().WarnErr("selfupdate.names", err, "the names of nestbox's own commands could not be read")
				return
			}
			m.judgeClash(c.Version(), names)
		})
	}
	m.scheduleCheck()
	return nil
}

func (m *Module) off() bool { return keyMode.Get(m.c.Settings()) == modeOff }

// platform says whether the platform's package installs nestbox's updates
// (the Home Assistant add-on): nestbox then checks, places and trials
// nothing of its own.
func (m *Module) platform() bool { return m.c.Environment() == layout.HAAddon.String() }

// forced says whether update now asked for the running version or a newer
// one, so the rest of the update goes on in off mode.
func (m *Module) forced() bool {
	return m.st.Forced != "" && releases.Compare(m.st.Forced, m.c.Version()) >= 0
}

func unix(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

func fromUnix(s int64) time.Time {
	if s == 0 {
		return time.Time{}
	}
	return time.Unix(s, 0).UTC()
}

func (m *Module) load() error {
	return m.c.Tx(func(tx *store.Tx) error {
		var lc, ls, fs, kw, ua int64
		var waiting string
		err := tx.QueryRow(`SELECT last_check_at, last_outcome, last_success_at, failing_since, warden_version,
			updated_at, prev_warden, keeper_wait_since, previous_bin, forced,
			forced_now, forced_no_trial, last_found, waiting, forced_by, switch_told FROM selfupdate_state WHERE id = 1`).
			Scan(&lc, &m.st.Outcome, &ls, &fs, &m.st.WardenVersion, &ua, &m.st.PrevWarden, &kw, &m.st.PreviousBin, &m.st.Forced,
				&m.st.Opts.Now, &m.st.Opts.NoTrial, &m.st.Found, &waiting, &m.st.ForcedBy, &m.st.Told)
		m.st.UpdatedAt = fromUnix(ua)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		m.st.Waiting, waiting, _ = strings.Cut(waiting, " ")
		m.st.WaitingMinimum, m.st.WaitingFirst, _ = strings.Cut(waiting, " ")
		m.st.LastCheck, m.st.LastSuccess, m.st.FailingSince, m.st.KeeperWaitSince = fromUnix(lc), fromUnix(ls), fromUnix(fs), fromUnix(kw)
		rows, err := tx.Query(`SELECT version, state, reason, sha256, placed_at FROM selfupdate_versions`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var v version
			var name string
			var at int64
			if err := rows.Scan(&name, &v.State, &v.Reason, &v.SHA, &at); err != nil {
				return err
			}
			v.PlacedAt = fromUnix(at)
			m.vers[name] = &v
		}
		return rows.Err()
	})
}

func (m *Module) saveState() {
	if err := m.c.Tx(m.writeState); err != nil {
		m.c.Log().WarnErr("selfupdate.save", err, "the update state could not be stored")
	}
}

func (m *Module) writeState(tx *store.Tx) error {
	s := m.st
	waiting := strings.TrimSpace(s.Waiting + " " + s.WaitingMinimum + " " + s.WaitingFirst)
	_, err := tx.Exec(`INSERT INTO selfupdate_state (id, last_check_at, last_outcome, last_success_at, failing_since,
			warden_version, updated_at, prev_warden, keeper_wait_since, previous_bin, forced, forced_now, forced_no_trial, last_found, waiting,
			forced_by, switch_told) VALUES (1, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (id) DO UPDATE SET last_check_at = excluded.last_check_at, last_outcome = excluded.last_outcome,
			last_success_at = excluded.last_success_at, failing_since = excluded.failing_since,
			warden_version = excluded.warden_version, updated_at = excluded.updated_at, prev_warden = excluded.prev_warden,
			keeper_wait_since = excluded.keeper_wait_since, previous_bin = excluded.previous_bin, forced = excluded.forced,
			forced_now = excluded.forced_now, forced_no_trial = excluded.forced_no_trial, last_found = excluded.last_found,
			waiting = excluded.waiting, forced_by = excluded.forced_by, switch_told = excluded.switch_told`,
		unix(s.LastCheck), s.Outcome, unix(s.LastSuccess), unix(s.FailingSince), s.WardenVersion, unix(s.UpdatedAt), s.PrevWarden,
		unix(s.KeeperWaitSince), s.PreviousBin, s.Forced, s.Opts.Now, s.Opts.NoTrial, s.Found, waiting, s.ForcedBy, s.Told)
	return err
}

func (m *Module) saveVersion(name string) {
	v := m.vers[name]
	err := m.c.Tx(func(tx *store.Tx) error {
		_, err := tx.Exec(`INSERT INTO selfupdate_versions (version, state, reason, sha256, placed_at) VALUES (?, ?, ?, ?, ?)
			ON CONFLICT (version) DO UPDATE SET state = excluded.state, reason = excluded.reason,
			sha256 = excluded.sha256, placed_at = excluded.placed_at`, name, v.State, v.Reason, v.SHA, unix(v.PlacedAt))
		return err
	})
	if err != nil {
		m.c.Log().WarnErr("selfupdate.save", err, "a version's record could not be stored", "version", name)
	}
}

func (m *Module) setVersion(name, st, reason, sha string) {
	v := m.vers[name]
	if v == nil {
		v = &version{}
		m.vers[name] = v
	}
	v.State, v.Reason = st, reason
	if sha != "" {
		v.SHA, v.PlacedAt = sha, m.c.Now()
	}
	m.saveVersion(name)
}

// status gives host.nestbox_update.
func (m *Module) status(b *statusdoc.Builder) {
	b.Host("nestbox_update", m.updateState(), "nestbox updates")
	for _, folder := range m.c.Facts().Folders() {
		b.Folder(folder, "other_nestbox_version", m.behindOn(folder), "the service's launch spec")
	}
}

// updateState is host.nestbox_update.
// A build without a release key does not check, whatever the mode says, so
// its mode is off and its outcome no_key.
func (m *Module) updateState() map[string]any {
	mode, outcome := m.mode(), m.lastOutcome()
	if m.noChecks() == noChecksKey {
		outcome = outcomeNoKey
	}
	to, done := m.switching()
	return map[string]any{"mode": mode, "last_check_at": stamp(m.st.LastCheck),
		"last_outcome": outcome, "last_success_at": stamp(m.st.LastSuccess), "check_warning": m.checkWarning(),
		"switching_to": to, "switching_done_at": stamp(done), "other_version_in": m.behind()}
}

// mode is the update mode in effect: off on a build without a release key.
func (m *Module) mode() string {
	if m.noChecks() == noChecksKey {
		return modeOff
	}
	return keyMode.Get(m.c.Settings())
}

func stamp(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// update answers the update request: its state, or update now.
func (m *Module) update(r *core.UpdateRequest) {
	if !r.Now {
		state := m.updateState()
		state["version"] = m.c.Version()
		if why := m.noChecks(); why != "" {
			state["checks"] = why
		}
		text, last := "nestbox "+m.c.Version()+"; update mode "+m.mode()+", "+m.checkText()+".", m.st.LastCheck
		if m.noChecks() == noChecksKey {
			last = time.Time{}
		}
		r.AnswerRow(Name, "nestbox", text, state, coredecl.UpdateRow{Program: "nestbox", Version: m.c.Version(),
			Mode: m.mode(), LastCheck: last, State: m.stateWords()})
		return
	}
	switch why := m.noChecks(); why {
	case noChecksPlatform:
		r.AnswerState(Name, "nestbox", "nestbox is not checked (the platform installs its updates).",
			map[string]any{"checking": false, "reason": why})
		return
	case noChecksKey:
		r.AnswerState(Name, "nestbox", "nestbox is not checked (this build has no release key).",
			map[string]any{"checking": false, "reason": why})
		return
	}
	if m.going() {
		r.AnswerState(Name, "nestbox", "nestbox is already being updated to "+m.run.p.To+".",
			map[string]any{"checking": false, "started": false})
		return
	}
	if m.checkingRun() == nil {
		m.newRun(m.askedBy(r))
	}
	m.askUpdate(r.Args)
	if !m.check(true) {
		if m.taking != nil && m.taking.Waiting == nil && m.checkingRun() != nil {
			m.settleNone() // which release there is, is known already
		}
		r.AnswerState(Name, "nestbox", "nestbox is already being checked.",
			map[string]any{"checking": true, "started": false})
		return
	}
	m.run.own = true
	text, state := "nestbox is being checked for a new version.", map[string]any{"checking": true, "started": true}
	if at := m.working(true); r.Caller.Class == decl.ToolProcess && m.waiting() != "" && len(at) > 0 {
		// The conversion that the last check found stops every service.
		text += " " + interruptsLine(at)
		state["interrupts"] = at
	}
	r.AnswerState(Name, "nestbox", text, state)
}

// noKeyWords say that a build without a release key does not check.
const noKeyWords = "no checks: this build has no release key"

// Why this nestbox does not check for its updates: the platform installs
// them, or the build has no release key; "" when it checks.
const (
	noChecksPlatform = "platform_updates"
	noChecksKey      = "no_release_key"
)

func (m *Module) noChecks() string {
	switch {
	case m.platform():
		return noChecksPlatform
	case m.src == nil:
		return noChecksKey
	}
	return ""
}

// stateWords is how nestbox's updates stand in a few words: why there are
// no checks, else the last check's outcome.
func (m *Module) stateWords() string {
	switch m.noChecks() {
	case noChecksPlatform:
		return "updates come from the platform"
	case noChecksKey:
		return noKeyWords
	}
	if j := m.c.Facts().Switching(); j != nil {
		return "switching to " + j.To + ": " + j.Stage
	}
	if m.going() {
		return "switching to " + m.run.p.To + ": " + m.run.stage()
	}
	if to, done := m.switching(); to != "" {
		return switchWords(done)
	}
	if folders := m.behind(); len(folders) > 0 {
		return api.OtherVersionWords(folders)
	}
	if m.st.LastCheck.IsZero() {
		return "not checked yet" + m.lastTry()
	}
	outcome := m.outcomeNow()
	words, ok := outcomeWords[outcome]
	switch {
	case outcome == outcomeWaiting && m.waiting() == "":
		words = "new version found" // no part that runs is below its minimum any more
	case outcome == outcomeWaiting && m.st.WaitingFirst != "":
		words = m.waiting() + " needs nestbox " + m.st.WaitingFirst + " first"
	case outcome == outcomeWaiting:
		words = m.waiting() + " needs 'nestbox update run'"
	case !ok:
		words = outcome
	}
	return words + m.lastTry()
}

// lastOutcome is what the last check found, as a code. One that found a version
// waiting stands as outcomeNow judges it: that version may run by now.
func (m *Module) lastOutcome() string {
	if m.st.Outcome == outcomeWaiting {
		return m.outcomeNow()
	}
	return m.st.Outcome
}

// outcomeNow is the last check's outcome as it stands by now: the version it
// found may since have become the running one, or failed its trial, which
// leaves the one that waits for the user, if one does. A check of an earlier
// nestbox kept no version: it found the one that runs now.
func (m *Module) outcomeNow() string {
	if m.st.Outcome != outcomeNew && m.st.Outcome != outcomeWaiting {
		return m.st.Outcome
	}
	found := m.st.Found
	if found == "" {
		found = m.c.Version()
	}
	runs := releases.Compare(found, m.c.Version()) <= 0
	v := m.vers[found]
	bad := v != nil && v.State == stateBad
	switch {
	case m.st.Outcome == outcomeNew && !runs && !bad:
		return outcomeNew
	case m.waiting() != "" || m.st.Outcome == outcomeWaiting && !runs && !bad:
		return outcomeWaiting
	case bad && !runs:
		return outcomeBad
	}
	return outcomeCurrent
}

// outcomeWords write a check's outcome in words; the JSON keeps the codes.
var outcomeWords = map[string]string{outcomeCurrent: "up to date", outcomeNew: "new version placed",
	outcomeRefused: "newest release refused", outcomeFailed: "check failed", outcomeBad: "newest release failed its trial",
	outcomeClash: "newest release waits: an extension has the name of one of its commands"}

// checkText says how the checks stand, in words: why there are none, or
// the last one.
func (m *Module) checkText() string {
	switch m.noChecks() {
	case noChecksPlatform:
		return "updates come from the platform"
	case noChecksKey:
		return noKeyWords
	}
	if m.st.LastCheck.IsZero() {
		return "not checked yet"
	}
	s := "last check " + m.st.LastCheck.Local().Format("2006-01-02 15:04")
	if o := m.lastOutcome(); o != "" {
		s += " (" + o + ")"
	}
	return s
}

// Package nestbox is the part of the versions for nestbox's own updates: it
// checks the signed releases, places a verified new version, asks the keeper
// to trial it as the warden and then as the keeper, moves bin/nestbox once
// the new keeper is healthy, restarts each service onto the new plugin when it
// is idle, repairs the versions the host relies on, and deletes the
// versions nothing needs. Downloads and file checks run in workers and touch
// no database.
package nestbox

import (
	"context"
	"crypto/ed25519"
	"errors"
	"net/http"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/clock"
	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/installed"
	"nestbox/internal/core/jobs"
	"nestbox/internal/core/statusdoc"
	"nestbox/internal/decl"
	"nestbox/internal/download"
	"nestbox/internal/events"
	"nestbox/internal/layout"
	"nestbox/internal/placing"
	"nestbox/internal/releases"
	"nestbox/internal/settings"
	"nestbox/internal/switchlog"
	"nestbox/internal/sysinfo"
	"nestbox/internal/versions/asked"
	"nestbox/internal/versions/items"
)

// The fixed values of nestbox's own updates.
const (
	// checkWait is how long a check that falls due while one runs waits
	// before it looks again.
	checkWait = time.Minute
	// repairRetryAfter is the retry of a repair whose download did not match.
	//
	//nestbox:fixed repair_retry_after
	repairRetryAfter = 24 * time.Hour
	// trialMin is the shortest trial besides none.
	trialMin = time.Minute
	// keeperUpdateDelayedAfter is how long a new keeper may wait for every
	// folder to be idle before an event says so.
	//
	//nestbox:fixed keeper_update_delayed_after
	keeperUpdateDelayedAfter = 7 * 24 * time.Hour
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
	settings.Details("An update by itself that keeps the services running has two such waits, for the background process and then for the "+
		"program that keeps them running; one that needs them all stopped, or that you ask for, has none. The earlier version comes back when the new one fails within its time. At 0 a version that "+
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
	codeWaiting = events.Define("nestbox_update_waiting", events.Action, events.Brief("{version} {waits}"),
		events.Says("", waitingWhat, waitingToDo),
		events.Says(formExtensions, waitingWhat, waitingToDo+waitingRest+"; the command lists them."),
		events.Says(formFirst, waitingFirstWhat, waitingFirstToDo),
		events.Says(formFirstExtensions, waitingFirstWhat, waitingFirstToDo+waitingRest+"; install names them."),
		events.Says(formName, "nestbox {version} is available and has a command of its own named {extension}, which an installed extension is named.",
			"For each, run 'nestbox extensions remove <name>', then add it again with --as <another name>."),
		events.Doc("A new nestbox version can only be switched to with all services stopped, so nestbox does not switch to it by itself and fetches no executable of it; a version below it that needs no stop is still taken meanwhile. Where neither the new version nor a release between converts this host's data, the event names the version to install first. "+
			"It closes once that version or a newer one runs, once it did not run here, when a later check no longer finds it, or once the older part of nestbox that made the stop necessary has restarted onto the version in use: the next check then takes the new version with the services running. It also closes when update.nestbox is turned off; once that is turned on again, the next check opens it anew if the version still waits. "+
			"A version that has a command named as an installed extension waits too, so that a script's 'nestbox <name> ...' never runs another command; that notice closes once no such extension is installed, or when a later check finds no such name."))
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

	formName            = "name"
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

// Option tunes the part.
type Option func(*Part)

// WithSite replaces the official release site: base serves both the API
// and the downloads, repo names the repository, key is the one trusted key,
// and plain http is allowed. The application passes it only in the tests'
// own build.
func WithSite(base, repo string, key ed25519.PublicKey, client *http.Client) Option {
	return func(m *Part) {
		m.site = releases.Config{Repo: repo, APIBase: base, DownloadBase: base, Keys: []ed25519.PublicKey{key}}
		m.reach = download.ClientConfig{AllowHTTP: true, HTTP: client}
	}
}

// WithoutKeys trusts no release key, so nestbox does not check for its
// updates, as a build without a key. The application passes it in the
// tests' own build when no stand-in site is named, so a test never reaches
// the official site.
func WithoutKeys() Option {
	return func(m *Part) { m.site.Keys = []ed25519.PublicKey{} }
}

// WithTimerScale multiplies the time that the first service on a new version
// has to come online; the test build sets it. Zero or less means 1.
func WithTimerScale(f float64) Option { return func(m *Part) { m.scale = f } }

// WithSetSize gives how many bytes the copy of the stored data holds that is
// made before a conversion, by which the free disk is judged.
func WithSetSize(f func(layout.Layout) (int64, error)) Option {
	return func(m *Part) { m.setSize = f }
}

// ClaudeVersions is the part that keeps the versions of Claude Code, as far as an
// update of nestbox needs it.
type ClaudeVersions interface {
	// Beside gives it what says whether an update of nestbox is on its way that a
	// version could come with; Wake has it look at that again. Fetching says that one that
	// the user asked for is not there yet, Comes which one is being taken into use.
	Beside(coming func() bool)
	Wake()
	Fetching() bool
	Comes() *switchlog.Claude
	// Tries says that one waits for a first service. Lend has the folder's service start
	// with it, Lent is that folder, and Shown what its sessions show of it. What came of
	// it is said by Passed, SetAside, with back where the folder's service still runs it, or,
	// without a verdict, TakeBack, which is false where the version before cannot run.
	Tries() bool
	Lend(folder string) bool
	Lent() string
	Shown(folder string) (reason string, known bool)
	Passed(folder string)
	// Online is said in the stage in which every service starts: the others start with it; passed says that its
	// sessions' hooks were judged too.
	Online(folder string, passed bool)
	// WayBack says whether the services can go back to the version before.
	WayBack() bool
	// TakeNewer has the newest version fetched where the last check found one that could
	// not be taken then.
	TakeNewer(by *switchlog.Asker) bool
	// WhyNot is why none of at least minimum is being taken into use.
	WhyNot(minimum string) string
	SetAside(folder, state, reason string, back bool)
	TakeBack() bool
	// Again is TakeBack where the folder is started once more to tell whose fault it is
	// that it did not come online, Tried that folder and the reason.
	Again(folder, reason string) bool
	Tried() (folder, reason string)
	// Takes says that the folder's service will be restarted for one.
	Takes(folder string) bool
	// Interrupted are the folders in whose turn the version under way was switched to.
	Interrupted() []string
	// Judging says that a service was restarted on a new version and is to have its
	// verdict soon; WhenJudged has a function called each time none is any more.
	Judging() bool
	WhenJudged(func())
	// Checking says whether a check runs, or a version is being fetched.
	Checking() bool
	// Stuck says why the version being tried gets no verdict for now, "" for none.
	Stuck() string
}

// Part is nestbox's own updates.
type Part struct {
	c     core.Core
	site  releases.Config
	reach download.ClientConfig // how the site is reached
	src   *releases.Source

	rows   *items.Rows
	claude ClaudeVersions
	vers   map[string]*items.Item
	st     state

	checking, repairing  bool
	passedOver           func()    // the sweep that a check or a repair kept from running; nil for none
	checkHeld            bool      // a check waits for the keeper's hello
	wasOff               bool      // the update mode was off when it was last looked at
	abandoned            bool      // the check under way was for an update that was cancelled
	taking               *checkOut // the release the check found, while it is fetched
	dropped              string    // the version of an update that was asked for and ended with the last warden
	droppedAt            time.Time // when it was asked for, by the check it began: no other runs while it stands
	unsent               int       // how often a switch that an earlier warden did not send may still be sent
	unsentOut            bool      // it is sent, and the keeper has not answered yet
	run                  *run      // the update asked for last; nil when none was since the start
	seq                  int       // counts the changes of run
	followers            []*follower
	trialRefused         bool // the keeper refused the last update; the next check comes after coredecl.ReleaseCheckRetry
	checkTimer           *core.Timer
	warnTimer, waitTimer *core.Timer
	warned               bool
	asked                *coredecl.UpdateArgs // update now's options, until the check under way ends
	// next is the placed version that waits for its turn, up its journal while this
	// warden drives it; proceeded is the switch whose services this one has said to
	// be over.
	next      string
	up        *update
	proceeded string
	// toldFirst is the switch of whose first service the keeper was told in `services`.
	toldFirst string
	// toPutBack is an update that has ended, while the journal from before it could not
	// be put back.
	toPutBack *update
	// readExe runs an executable to read what it says of itself; tests
	// replace it.
	readExe func(ctx context.Context, clk clock.Clock, exe string) (placing.Says, error)
	// checked has an executable check an extension's folder; tests replace it.
	checked func(ctx context.Context, clk clock.Clock, exe, dir string) ([]string, error)
	sys     sysinfo.Sysinfo                    // the host's free disk; tests replace it
	setSize func(layout.Layout) (int64, error) // WithSetSize
	ordered map[string]int                     // folder -> the service pid whose idle restart was ordered
	endedAt map[string]time.Time               // when that service was first seen to have ended, while the next one is not online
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
	specAt    time.Time // when that is due
	// first is the service judged for a version that is being started, nil when
	// there is none; scale is WithTimerScale.
	first   *firstService
	scale   float64
	jobTold bool // the other modules were told of a switch that they wait for
}

// runningService is a service's process and the nestbox version whose plugin
// it was started with.
type runningService struct {
	pid     int
	version string
}

// state is what is kept beside the versions: how the checks stand, which version
// runs and what was asked for.
type state struct {
	LastCheck, LastSuccess, FailingSince time.Time
	// Outcome is what the last check came to, a word of coredecl's, and Reason the
	// code that goes with it.
	Outcome, Reason string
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
	// PreviousBin is the version bin/nestbox named before it last moved.
	PreviousBin string
	// Forced is the version update now asked for, which completes in off
	// mode too.
	Forced string
	// Opts are the options update now gave for Forced, By who asked for it, nil
	// where that is not known.
	Opts coredecl.UpdateArgs
	By   *switchlog.Asker
	// Standing says that Forced is a conversion that has not come to its switch.
	// Opts.Now then says that a service was stopped for it, and Before is what
	// was asked for the running version's own update.
	Standing bool
	Before   *before
	// LastSwitch is the last switch whose end was taken note of, and told where
	// it is to be.
	LastSwitch *items.Switch
}

// New returns the part.
func New(opts ...Option) *Part {
	m := &Part{vers: map[string]*items.Item{}, ordered: map[string]int{}, endedAt: map[string]time.Time{}, orderedNow: map[string]int{},
		running: map[string]runningService{}, readExe: placing.ReadExe, checked: placing.CheckedBy, sys: sysinfo.Real()}
	for _, o := range opts {
		o(m)
	}
	return m
}

// Declare lists the part's declarations.
func (*Part) Declare(d *decl.Decl) {
	d.Key(keyMode, keyTrial)
	d.Code(codeCheckFailed, codeRolledBack, codeKeeperDelayed, codeFileRefused, codeDamaged, codeRefused, codeWaiting)
	d.Op(decl.Op{Name: opSwitchBegin, Kind: decl.Action, AnyCommand: true, Args: SwitchArgs{}, Reply: SwitchReply{},
		Doc: "Hand the switch of nestbox's version that 'nestbox install' has prepared to the keeper; only install asks for it. While a job runs that may not be cut short nothing is done, and the answer names it (waiting_for)."})
	d.Op(progressOps...)
	d.Limit(limits...)
}

// limits are the part's stated limits.
var limits = []decl.Limit{
	{Name: "release_signature_relies_on_repository_host",
		Text: "A release is signed by the release workflow of the repository host, so anyone who can write to " +
			"the repository can have a version signed; a signed bad version stays valid until a newer one " +
			"replaces it, and a host can be held on an old version when nothing new is published. The first " +
			"install relies on where nestbox was obtained."},
	{Name: "keeper_update_all_offline",
		Text: "A new keeper takes every folder briefly offline together: it waits until every folder is idle, or " +
			"goes at once when update.restart is now and when update run or the tool update_run asked for the update."},
	{Name: "platform_restarts_everything", Environments: []string{"ha-addon"},
		Text: "In the Home Assistant add-on the platform installs nestbox's updates and decides when; each update " +
			"restarts everything, so every folder goes briefly offline together."},
}

// source is the release site cfg names, read by the one client for downloads.
func (m *Part) source(cfg releases.Config) (*releases.Source, error) {
	reach := m.reach
	reach.Clock = m.c.Clock()
	client, err := download.NewClient(reach)
	if err != nil {
		return nil, err
	}
	cfg.Client, cfg.Log = client, m.c.Log()
	return releases.New(cfg)
}

// Start loads what rows keep of nestbox and registers what the part does.
// claude is asked for the Claude Code that an update needs.
func (m *Part) Start(c core.Core, rows *items.Rows, claude ClaudeVersions) error {
	m.c, m.rows, m.claude, m.started = c, rows, claude, c.Now()
	m.first, m.jobTold = nil, false
	m.next, m.up, m.proceeded, m.toldFirst, m.toPutBack = "", nil, "", "", nil
	m.run, m.followers, m.taking, m.dropped, m.unsent, m.unsentOut = nil, nil, nil, "", 0, false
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
		c.Log().Info("nestbox.start", "no release key is built into this program; nestbox does not check for its updates")
	} else if src, err := m.source(cfg); err != nil {
		c.Log().WarnErr("nestbox.start", err, "the release site cannot be used; no update until restart")
	} else {
		m.src = src
	}
	c.Contribute(core.StatusPart(m.status))
	c.On(core.OnUpdate(m.update))
	c.On(core.OnKeeper(m.keeperMessage))
	c.On(core.OnNotify(core.NotifySettings, core.Act, func(any) { m.modeChanged(); m.scheduleCheck() }))
	c.On(core.OnService(facts.FactBusy, decl.RunsClaudeCode, core.Act, func(facts.Change) { m.advance() }))
	c.On(core.OnService(facts.FactService, decl.RunsClaudeCode, core.Act, func(facts.Change) { m.advance() }))
	c.On(core.OnFact(facts.FactKeeper, core.Act, func(facts.Change) { m.advance(); m.makeUpSweep() }))
	c.On(core.OnService(facts.FactOnline, decl.JudgedOnline, core.Act, func(facts.Change) { m.advance() }))
	c.Contribute(core.JobsUnderWay(m.jobs))
	m.jobTold = len(m.jobs()) > 0 // whoever asks from now on finds it
	claude.WhenJudged(func() { m.advance(); m.goOn() })
	claude.Beside(m.coming)
	c.On(core.OnNotify(jobs.Notify, core.Act, func(of any) {
		if of != items.Module { // its own switch is not news to it
			m.advance()
			m.goOn()
		}
	}))
	c.On(core.OnFact(facts.FactKeeper, core.Act, func(facts.Change) { m.tellJobs() }))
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
	c.On(core.OnFact(facts.FactSwitch, core.Act, func(facts.Change) { m.switchChanged(); m.advance(); m.tellJobs() }))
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
	m.dropOwn()
	m.switchChanged()
	m.noteTrial()
	c.At(c.Now(), core.Act, "nestbox.first", m.chooseFirst)
	c.At(c.Now(), core.Act, "nestbox.repair", m.repairCheck)
	c.At(c.Now(), core.Act, "nestbox.clash", func() {
		if m.clashGone(); m.off() {
			m.closeClash(func(events.Event) bool { return true })
		}
	})
	c.On(core.OnNotify(installed.NotifyChanged, core.Observe, func(any) { m.clashGone() }))
	m.scheduleCheck()
	return nil
}

func (m *Part) off() bool { return keyMode.Get(m.c.Settings()) == modeOff }

// platform says whether the platform's package installs nestbox's updates
// (the Home Assistant add-on): nestbox then checks, places and trials
// nothing of its own.
func (m *Part) platform() bool { return m.c.Environment() == layout.HAAddon.String() }

// forced says whether update now asked for the running version or a newer
// one, so the rest of the update goes on in off mode.
func (m *Part) forced() bool {
	return m.st.Forced != "" && releases.Compare(m.st.Forced, m.c.Version()) >= 0
}

// status gives host.nestbox.
func (m *Part) status(b *statusdoc.Builder) {
	b.Host("nestbox", m.Versions(), "nestbox versions")
	for _, folder := range m.c.Facts().Folders() {
		b.Folder(folder, "other_nestbox_version", m.behindOn(folder), "the service's launch spec")
	}
}

// updateState is the state of the updates as the update request answers it.
// A build without a release key does not check, whatever the mode says, so
// its mode is off.
func (m *Part) updateState() map[string]any {
	s := m.standing()
	to, done := "", time.Time{}
	if j := m.underWay(); j != nil {
		to = j.To
		if j.Trial != nil && j.Trial.EndsAt != nil {
			done = j.Trial.EndsAt.Time
		}
	}
	return map[string]any{"mode": m.mode(), "last_check_at": stamp(m.st.LastCheck),
		"last_outcome": s.Outcome, "last_reason": s.Reason, "last_found": s.Version, "last_text": s.Text(), "last_success_at": stamp(m.st.LastSuccess), "check_warning": m.checkWarning(),
		"switching_to": to, "switching_done_at": stamp(done), "other_version_in": m.behind()}
}

// mode is the update mode in effect: off on a build without a release key.
func (m *Part) mode() string {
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
func (m *Part) update(r *core.UpdateRequest) {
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
		r.AnswerRow(items.Module, "nestbox", text, state, coredecl.UpdateRow{Program: items.OfNestbox.Program, Version: m.c.Version(),
			Mode: m.mode(), LastCheck: last, State: m.stateWords()})
		return
	}
	switch why := m.noChecks(); why {
	case noChecksPlatform:
		r.AnswerState(items.Module, "nestbox", "nestbox is not checked (the platform installs its updates).",
			map[string]any{"checking": false, "reason": why})
		return
	case noChecksKey:
		r.AnswerState(items.Module, "nestbox", "nestbox is not checked (this build has no release key).",
			map[string]any{"checking": false, "reason": why})
		return
	}
	if m.going() {
		r.AnswerState(items.Module, "nestbox", "nestbox is already being updated to "+m.run.p.To+".",
			map[string]any{"checking": false, "started": false})
		return
	}
	if m.checkingRun() == nil {
		m.newRun(asked.By(m.c, r))
	}
	m.askUpdate(r.Args)
	if !m.check(true) {
		r.AnswerState(items.Module, "nestbox", "nestbox is already being checked.",
			map[string]any{"checking": true, "started": false})
		return
	}
	m.run.own = true
	text, state := "nestbox is being checked for a new version.", map[string]any{"checking": true, "started": true}
	if s := m.lastFound(); m.vers[s.Version].SetAside() {
		text += " " + s.Again()
	}
	if s, at := m.lastFound(), m.working(m.waiting() != ""); r.Caller.Class == decl.ToolProcess && len(at) > 0 &&
		(m.waiting() != "" || m.brings() != nil || s.Outcome == api.OutcomeNewVersion) {
		// The update that the last check found stops every service.
		text += " " + interruptsLine(at)
		state["interrupts"] = at
	}
	r.AnswerState(items.Module, "nestbox", text, state)
}

// Why this nestbox does not check for its updates: the platform installs
// them, or the build has no release key; "" when it checks.
const (
	noChecksPlatform = api.ReasonPlatform
	noChecksKey      = api.ReasonNoKey
)

func (m *Part) noChecks() string {
	switch {
	case m.platform():
		return noChecksPlatform
	case m.src == nil:
		return noChecksKey
	}
	return ""
}

// standing is how nestbox's updates stand by now: why there are no checks, else the
// switch under way, else what the last check found.
func (m *Part) standing() api.Standing {
	if why := m.noChecks(); why != "" {
		return api.Standing{Outcome: api.OutcomeNotChecked, Reason: why}
	}
	if j := m.underWay(); j != nil {
		return api.Standing{Outcome: api.OutcomeSwitching, Version: j.To, Stage: j.Stage, Detail: m.until(j)}
	}
	if m.going() {
		return api.Standing{Outcome: api.OutcomeSwitching, Version: m.run.p.To, Stage: m.run.stage()}
	}
	return m.lastFound()
}

// underWay is the switch under way by its journal: one that the keeper has, or the
// update that this warden drives; nil for none.
func (m *Part) underWay() *switchlog.Journal {
	if j := m.c.Facts().Switching(); j != nil {
		return j
	}
	if m.up != nil {
		return m.up.j
	}
	return nil
}

// until is when the switch j, which is under way, should be done with its stage, or
// what that waits for; "" where neither is known.
func (m *Part) until(j *switchlog.Journal) string {
	u := j.Form()
	if m.brings() != nil {
		if u = m.bringsForm(j); u.Unsettled != "" {
			return u.Unsettled
		}
	}
	switch {
	case u.WaitingFor == switchlog.WaitIdle:
		return "waiting for idle folders"
	case u.WaitingFor != "":
		return "waiting for " + api.JobEnd(u.WaitingFor)
	case u.EndsAt != "":
		return "done about " + j.Trial.EndsAt.Local().Format("15:04")
	}
	return ""
}

// lastFound is what the last check found, as it stands by now: the version may since have
// become the running one, or failed its trial, which leaves the one that waits for the
// user, if one does. A check of an earlier nestbox kept no version: it found the one
// that runs now.
func (m *Part) lastFound() api.Standing {
	s := api.Standing{Outcome: m.st.Outcome, Reason: m.st.Reason, Version: m.st.Found}
	switch {
	case m.st.LastCheck.IsZero() || s.Outcome == "" || s.Outcome == api.OutcomeNotChecked:
		return api.Standing{Outcome: api.OutcomeNotChecked}
	case s.Outcome == api.OutcomeCheckFailed:
		return api.Standing{Outcome: s.Outcome, Reason: s.Reason}
	}
	runs := s.Version == "" || releases.Compare(s.Version, m.c.Version()) <= 0
	v := m.vers[s.Version]
	bad := v != nil && v.State == items.Bad
	clash := s.Outcome == api.OutcomeWaiting && s.Reason == api.ReasonExtension
	switch w := m.waiting(); {
	case !runs && v != nil && v.State == items.Held:
		return api.Standing{Outcome: api.OutcomeHeld, Reason: v.Reason, Version: s.Version}
	case !runs && !bad && (clash || s.Outcome == api.OutcomeNewVersion):
		return s
	case !runs && s.Outcome == api.OutcomeRefused:
		return s
	case w != "":
		s = api.Standing{Outcome: api.OutcomeWaiting, Reason: api.ReasonConversion, Version: w}
		if m.st.WaitingFirst != "" {
			s.Detail = "nestbox " + m.st.WaitingFirst + " first"
		}
		return s
	case runs:
		return api.Standing{Outcome: api.OutcomeUpToDate}
	case bad || s.Outcome == api.OutcomeBad:
		return api.Standing{Outcome: api.OutcomeBad, Version: s.Version}
	case s.Outcome == api.OutcomeWaiting: // no part that runs is below its minimum any more
		return api.Standing{Outcome: api.OutcomeNewVersion, Version: s.Version}
	}
	return api.Standing{Outcome: api.OutcomeUpToDate}
}

// stateWords is how nestbox's updates stand, for the update table: the text of the
// standing, but for the folders whose service still runs another version, which are
// named once no switch is under way; and how the last update that did not take ended.
func (m *Part) stateWords() string {
	s := m.standing()
	switch folders := m.behind(); {
	case m.noChecks() != "" || s.Outcome == api.OutcomeSwitching:
		return s.Text()
	case len(folders) > 0:
		return api.OtherVersionWords(folders)
	}
	return s.Text() + m.lastTry()
}

// checkText says how the checks stand, in words.
func (m *Part) checkText() string {
	if m.noChecks() != "" || m.st.LastCheck.IsZero() {
		return m.standing().Text()
	}
	return "last check " + m.st.LastCheck.Local().Format("2006-01-02 15:04") + " (" + m.standing().Text() + ")"
}

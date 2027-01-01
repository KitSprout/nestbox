// Package resources is the feature module that watches the host and the
// data location. Every minute it reads free disk and free memory and opens
// disk_low or memory_low before either runs out; every hour, and at warden
// start, it sweeps: log files are rotated at their size, deleted after the
// retention and oldest first at the total cap, the temporary folder and the
// rejected settings files are cleaned, closed events and change records past
// the retention are deleted, and the modules that keep records of their own
// are told so they delete theirs in the same pass. The sweep's record holds
// what nestbox itself takes. It gives the status each
// folder's memory and log use and the size of Claude Code's own files
// outside the data location, and keeps the switch that turns debug records
// on for a while.
//
// It deletes log and record files only: nothing under the versions folders,
// no session record and no file of the user's, and it never follows a
// symbolic link.
package resources

import (
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/ipc"
	"nestbox/internal/logx"
	"nestbox/internal/proc"
	"nestbox/internal/settings"
	"nestbox/internal/sysinfo"
)

// Logs are the warden's own log file and levels, which the module tunes from
// the settings: the file's rotation size and the debug selectors in effect.
type Logs struct {
	Sink   *logx.FileSink
	Levels *logx.Levels
}

// Option tunes a Module.
type Option func(*Module)

// WithSysinfo makes the module read disk and memory through s (tests).
func WithSysinfo(s sysinfo.Sysinfo) Option { return func(m *Module) { m.sys = s } }

// WithProc makes the module read the process table through p (tests).
func WithProc(p proc.Proc) Option { return func(m *Module) { m.procs = p } }

// WithLogs hands the module the warden's log file and levels.
func WithLogs(l Logs) Option { return func(m *Module) { m.logs = l } }

// Module is the resources module.
type Module struct {
	sys   sysinfo.Sysinfo
	procs proc.Proc
	logs  Logs
	c     core.Core

	// What is measured, kept only for the status; every start measures it
	// again.
	figures map[ipc.Service]figures
	outside *outsideFigures

	// Judgements of the readings. Their effect (an open event) is in the
	// database; these only say what was told already, so a start judges
	// again from the first reading.
	disk   verdict
	memory verdict
	// memBelow is when free memory first fell below its limit, in this run.
	memBelow time.Time
	// readFailed is true while a reading fails, so the failure is logged
	// once.
	readFailed bool

	observing bool
	sweeping  bool

	switches    []ipc.DebugSelector
	switchTimer *core.Timer
}

// verdict is what the module last told of one reading.
type verdict int

const (
	unjudged verdict = iota // nothing yet in this run
	fine
	low
)

// New returns the module.
func New(opts ...Option) *Module {
	m := &Module{figures: map[ipc.Service]figures{}}
	for _, o := range opts {
		o(m)
	}
	return m
}

// SetLogs is WithLogs for the program's assembly, which makes the log file
// after the modules.
func (m *Module) SetLogs(l Logs) { m.logs = l }

// Name is the module's name.
func (*Module) Name() string { return Name }

// FileBytes is the size at which a log file is rotated, in bytes; 0 when the
// setting is off. The roles open their log files with it.
func FileBytes(s *settings.Set) int64 {
	c := keyLogFileMB.Get(s)
	if c.Off {
		return 0
	}
	return int64(c.V) * bytesPerMB
}

// DebugSelectors are the selectors of the log.debug setting.
func DebugSelectors(s *settings.Set) []string { return keyLogDebug.Get(s) }

// Start registers the timers, the operation, the status and the settings
// follow-up.
func (m *Module) Start(c core.Core) error {
	m.c = c
	if m.sys == nil {
		m.sys = sysinfo.Real()
	}
	if m.procs == nil {
		m.procs = proc.System()
	}
	m.loadSwitches()
	m.applyLogsTelling(false)
	// A keeper that says hello (a new one, after a restart) is told the
	// selectors once the warden's own hello has gone.
	c.On(core.OnKeeper(func(msg ipc.Message) {
		if msg.Type == ipc.TypeHello {
			c.At(c.Now(), core.Report, "resources.tell_keeper", m.tellKeeper)
		}
	}))
	c.Handle(OpLogs, m.handleLogs)
	c.On(core.OnNotify(core.NotifySettings, core.Observe, func(any) { m.applyLogs() }))
	c.Contribute(core.StatusPart(m.statusPart))
	core.Extensions(c).ServicesTake(m.extensionTakes)
	m.recheck()
	m.sweepTick()
	return nil
}

// recheck reads the host and the services' figures now and again after
// coredecl.RecheckInterval.
func (m *Module) recheck() {
	m.c.At(m.c.Now().Add(coredecl.RecheckInterval), core.Observe, "resources.recheck", m.recheck)
	m.observe()
}

// sweepTick is the hourly sweep.
func (m *Module) sweepTick() {
	m.c.At(m.c.Now().Add(sweepInterval), core.Act, "resources.sweep", m.sweepTick)
	m.sweep()
}

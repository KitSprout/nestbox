// Package launch is what each service starts with beyond its folder: the
// start options and the start mode, the environment imported from the user's
// login shell, the small service settings file nestbox generates for each
// service with its compare and put-back, the file protections, and the check of
// start options. It also reads the sandbox in effect and the bypass mark when
// the status is asked for.
//
// The module contributes to every service's launch spec the command line
// after the executable, the environment and the terminal setting. The service
// settings file is read by Claude Code once, at the service's start, and a
// changed file would stop new sessions from opening, so the file a
// running service started with is never edited: a changed file is prepared
// beside it and put in place only when the spec is sent for a restart or a
// start. Applying start options when the folder is idle, the fall-back to
// the last options that worked, and the confirmation of a change belong to the
// changes module; this one makes the spec they apply.
package launch

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"nestbox/internal/ccsettings"
	"nestbox/internal/claudecheck"
	"nestbox/internal/claudecli"
	"nestbox/internal/claudetext"
	"nestbox/internal/core"
	"nestbox/internal/core/confirm"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/launchspec"
	"nestbox/internal/core/records"
	"nestbox/internal/core/statusdoc"
	"nestbox/internal/core/whenidle"
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/fsx"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/proc"
	"nestbox/internal/settings"
	"nestbox/internal/store"
)

// Options tune the module; the defaults are the real host's.
type Options struct {
	loginShell func(ctx context.Context, shell string) ([]string, error)
	baseEnv    func() []string
	locator    *ccsettings.Locator
	proc       proc.Proc
	lookPath   func(name string) (string, error)
	cgroup     func() string // what /proc/self/cgroup holds
	requests   string        // the folder of WithRequests, "" for none
}

// Option changes an Option of the module, for tests.
type Option func(*Options)

// WithLoginShell replaces the read of the login shell's environment.
func WithLoginShell(f func(ctx context.Context, shell string) ([]string, error)) Option {
	return func(o *Options) { o.loginShell = f }
}

// WithBaseEnv replaces the warden's own environment, which the fall-back uses
// when the login shell cannot be read.
func WithBaseEnv(f func() []string) Option { return func(o *Options) { o.baseEnv = f } }

// WithLocator replaces where Claude Code's settings files are looked for.
func WithLocator(l ccsettings.Locator) Option { return func(o *Options) { o.locator = &l } }

// WithProc replaces the process table that the sessions nestbox opened are read from.
func WithProc(p proc.Proc) Option { return func(o *Options) { o.proc = p } }

// WithUnit replaces what says whether a systemd service holds this process, and where
// programs are looked for.
func WithUnit(cgroup string, lookPath func(string) (string, error)) Option {
	return func(o *Options) { o.cgroup, o.lookPath = func() string { return cgroup }, lookPath }
}

// Module is the starting of services.
type Module struct {
	opts Options
	c    core.Core

	tools   []decl.Tool
	locator ccsettings.Locator
	login   loginEnv
	files   map[string]*fileState
	firsts  map[string]*firstState
	bg      sessions
}

// loginEnv is the last read of the login shell's environment.
type loginEnv struct {
	have     bool
	reading  bool
	vars     []string
	at       time.Time
	fallback bool
	waiting  []func() // the starts that wait for the read under way
}

// fileState is what the module knows of one service's settings files.
type fileState struct {
	current []byte // the file the service started with, as nestbox wrote it
	next    []byte // the file waiting beside it; nil when none
	cleaned bool   // a stray next file was looked for

	// A run of failures of the file step: how many tries of it failed, whether
	// putting the file in place is among what failed, whether a restart waits
	// for it, and the next try.
	failed  int
	swap    bool
	restart bool
	retry   *core.Timer
}

// ended ends a run of failures.
func (st *fileState) ended() {
	st.retry.Stop()
	st.failed, st.swap, st.restart, st.retry = 0, false, false, nil
}

// New returns the module.
func New(opts ...Option) *Module {
	m := &Module{opts: Options{loginShell: proc.LoginShellEnv, baseEnv: os.Environ, proc: proc.System(), lookPath: proc.LookPath, cgroup: ownCgroup}, files: map[string]*fileState{}}
	for _, o := range opts {
		o(&m.opts)
	}
	return m
}

// Name is the module's name.
func (*Module) Name() string { return Name }

// Start registers the contributors and the timer of the compare, loads what
// a previous warden wrote and starts the first read of the login shell's
// environment.
func (m *Module) Start(c core.Core) error {
	m.c = c
	m.login, m.files = loginEnv{}, map[string]*fileState{}
	m.tools = nil
	m.locator = ccsettings.NewLocator(c.Layout(), runtime.GOOS)
	if m.opts.locator != nil {
		m.locator = *m.opts.locator
	}
	for _, d := range c.Declarations() {
		m.tools = append(m.tools, d.Tools()...)
	}
	if err := c.Tx(m.load); err != nil {
		c.Log().WarnErr("launch.start", logx.Code(err, "db_read"), "the record of the services' settings files could not be read")
	}
	c.Contribute(core.SpecPart(m.specPart))
	c.Contribute(core.StartInput(m.readBeforeStart))
	m.startFirst(c)
	c.Contribute(core.StatusPart(m.statusPart))
	c.Contribute(core.LineTaker(m.takesLine, func(folder string) bool { return m.mayLetIn(folder, "") }, m.closed))
	c.Contribute(core.ModeReader(m.startMode))
	c.Contribute(core.SettingPart(m.inboundSays))
	c.Contribute(core.SettingPart(m.belowSays))
	c.Contribute(core.UnshownPart(core.Unshown{Now: m.unshownNow, Says: m.unshownSays}))
	c.On(core.OnNotify(core.NotifySettings, core.Observe, func(any) {
		m.publishEnviron()
		c.Services().InvalidateSpecs()
	}))
	c.On(core.OnNotify(core.NotifyFolderRemoved, core.Act, func(d any) {
		if r, ok := d.(core.FolderRemoved); ok {
			m.forget(r.Short)
			delete(m.firsts, r.Short)
			m.stopRemoved(r.Short)
		}
	}))
	c.On(core.OnService(facts.FactService, decl.RunsClaudeCode, core.Observe, func(ch facts.Change) {
		// A service just started: the next start gets a read at most
		// loginShellReuse old.
		if sp, ok := ch.New.(ipc.ServiceProc); ok && sp.State == ipc.StateRunning {
			m.refreshLogin()
		}
	}))
	c.At(c.Now().Add(coredecl.RecheckInterval), core.Observe, "launch_recheck", m.recheck)
	m.readLogin()
	m.startSessions()
	c.At(c.Now(), core.Act, "launch_removed", func() { m.stopRemoved() })
	return nil
}

func (m *Module) load(tx *store.Tx) error {
	rows, err := tx.Query(`SELECT service_name, content FROM launch_files WHERE service_kind IN (?, ?)`, ipc.KindEntry, ipc.KindFolder)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var folder string
		var content []byte
		if err := rows.Scan(&folder, &content); err != nil {
			return err
		}
		m.state(folder).current = content
	}
	return rows.Err()
}

func (m *Module) state(folder string) *fileState {
	st := m.files[folder]
	if st == nil {
		st = &fileState{}
		m.files[folder] = st
	}
	return st
}

// options are a service's start options.
type options struct {
	mode     string
	capacity int // 0: Claude Code's
	spawn    string
	extra    []string
	noFirst  bool // no session of the service's own at start, its environment kept
}

// optionsOf reads a service's start options: the entry's own keys for the
// entry, the folder's for any other.
func optionsOf(s *settings.Set, folder string) options {
	var o options
	// A folder's own value wins; the host default stands behind it.
	capacity, spawn := keyDefaultsCapacity.Get(s), keyDefaultsSpawn.Get(s)
	if folder == core.EntryFolder {
		o.mode = keyEntryMode.Get(s).V
		if c := keyEntryCapacity.Get(s); c.Set {
			capacity = c
		}
		if sp := keyEntrySpawn.Get(s); sp.Set {
			spawn = sp
		}
		o.extra = keyEntryFlags.Get(s)
		o.noFirst = !keyEntryCreate.Get(s)
	} else {
		o.mode = keyFolderMode.For(s, folder).V
		if c := keyFolderCapacity.For(s, folder); c.Set {
			capacity = c
		}
		if sp := keyFolderSpawn.For(s, folder); sp.Set {
			spawn = sp
		}
		o.extra = keyFolderFlags.For(s, folder)
		o.noFirst = !keyFolderCreate.For(s, folder)
	}
	if capacity.Set {
		o.capacity = capacity.V
	}
	o.spawn = spawn.V
	if o.spawn == spawnSession {
		o.noFirst = false // that service is its one session, and ends with it
	}
	return o
}

// Needs is what a Claude Code version has to have for the services to start as set
// says: what nestbox itself needs, and what the start options of the entry and of
// each listed folder do, a disabled one too, since it can be enabled at any time.
func Needs(set *settings.Set) []claudecheck.Need {
	out := claudecheck.Always()
	if set == nil {
		return out
	}
	for _, folder := range append([]string{core.EntryFolder}, set.Folders()...) {
		out = append(out, needsOf(set, folder)...)
	}
	return out
}

// needsOf are the needs of one service's settings.
func needsOf(set *settings.Set, folder string) []claudecheck.Need {
	mode, create, extra, of := keyFolderMode.Name(), keyFolderCreate.Name(), keyFolderFlags.Name(), folder
	if folder == core.EntryFolder {
		mode, create, extra, of = keyEntryMode.Name(), keyEntryCreate.Name(), keyEntryFlags.Name(), ""
	}
	o := optionsOf(set, folder)
	var out []claudecheck.Need
	if o.mode != "" {
		out = append(out, claudecheck.Need{Capability: "permission_mode", Item: o.mode, Key: mode, Folder: of})
	}
	for _, f := range extraFlags(o.extra, keyBlacklistFlags.Get(set)) {
		if name, _, _ := strings.Cut(f, "="); strings.HasPrefix(name, "-") {
			out = append(out, claudecheck.Need{Capability: "start_options", Item: name, Key: extra, Folder: of})
		}
	}
	if o.noFirst {
		out = append(out, claudecheck.Need{Capability: "keep_environment", Key: create, Folder: of},
			claudecheck.Need{Capability: "start_options", Item: claudecli.NoFirstSession, Key: create, Folder: of})
	}
	return out
}

// Without are the start options of a service as set has them, by the settings' names
// and as TOML text, without what is lacking: "" takes the setting out. Only those
// that change are there.
func Without(set *settings.Set, folder string, lacking []claudecheck.Need) map[string]string {
	out, gone := map[string]string{}, []string{}
	flags := ""
	for _, n := range lacking {
		switch {
		case n.Folder != folder && (n.Folder != "" || folder != core.EntryFolder):
		case n.Capability == "permission_mode":
			out[n.Key] = ""
		case n.Key == keyFolderFlags.Name(), n.Key == keyEntryFlags.Name():
			gone, flags = append(gone, n.Item), n.Key
		}
	}
	if flags != "" {
		out[flags] = ""
		if left := dropFlags(optionsOf(set, folder).extra, func(name string) bool { return slices.Contains(gone, name) }); len(left) > 0 {
			b, _ := json.Marshal(left)
			out[flags] = string(b)
		}
	}
	return out
}

// specPart contributes a service's command line after its executable, its
// environment and its terminal setting, and puts its settings file in place
// when the spec is the one being sent.
func (m *Module) specPart(folder string, d *core.SpecDraft) {
	if !m.login.have && !d.Comparing { // in a comparison it is the same on both sides
		m.readLogin()
		d.WaitFor(launchspec.WaitsForEnvironment, "the login shell's environment is not read yet")
		return
	}
	if d.Sending && m.heldForVariable(folder) {
		m.refreshLogin()
	}
	s := d.Settings
	o := optionsOf(s, folder)
	if o.noFirst && d.Exe != "" {
		if _, known := records.Capability(m.c, d.ClaudeVersion, "keep_environment"); !known {
			// It is a matter of some tenths of a second. Nothing is wrong with the
			// Claude Code: what the settings ask of it cannot be settled yet.
			d.WaitFor(launchspec.WaitsForSettings, "it is not known yet whether this Claude Code version can start without a session")
			if !d.Comparing {
				return
			}
		}
		// A version in use that lacks one of the two goes on being used, and starts
		// the service with a session.
		o.noFirst = len(claudecheck.Lacking([]claudecheck.Need{{Capability: "keep_environment"},
			{Capability: "start_options", Item: claudecli.NoFirstSession}}, func(name string) claudecheck.Finding {
			f, _ := records.Capability(m.c, d.ClaudeVersion, name)
			return f
		})) == 0
	}
	env, file := m.serviceFile(s, folder, d.Cwd, o)
	if d.Comparing {
		// Only the content counts.
	} else if err := m.place(folder, d, file); err != nil {
		d.WaitFor(launchspec.WaitsForSettings, "the service settings file could not be put in place")
		return
	}
	d.Args = m.argv(folder, o, keyBlacklistFlags.Get(s))
	for _, kv := range env.Process {
		k, v, _ := strings.Cut(kv, "=")
		d.Env = setEnv(d.Env, k, v)
	}
	// The digest makes a changed settings file a changed spec, so the change
	// waits for the service's next restart like any other, and a restart
	// carries it.
	d.Env = setEnv(d.Env, envSettingsGen, digest(file))
	d.TTY = false
	if d.Sending && !d.Comparing {
		d.Taken = func() { m.nameFirst(folder, d.LaunchSpec, d.ClaudeVersion) }
	}
}

// serviceFile is the environment and the content of the settings file of the folder's
// service with the settings s, whose start options are o; dir is the folder's path.
func (m *Module) serviceFile(s *settings.Set, folder, dir string, o options) (serviceEnv, []byte) {
	env := buildServiceEnv(m.inherited(s, roleOf(folder)))
	below := ""
	if d := records.DeliveryOf(m.c, folder); d.Below || d.Brings { // by the settings in force, as letsIn
		below = m.c.Layout().NestboxExe(m.c.Version())
	}
	return env, buildServiceFile(fileInput{lay: m.c.Layout(), tools: m.tools, block: env.Block,
		protect: keyProtectFiles.Get(s), bypass: o.mode == bypassMode, accept: m.letsIn(folder, dir), below: below})
}

// argv is the command line after the executable.
func (m *Module) argv(folder string, o options, blacklist []string) []string {
	l, host := m.c.Layout(), m.c.Host()
	a := []string{"remote-control",
		"--name", core.ServiceName(host, folder),
		"--remote-control-session-name-prefix", host + "-" + folder,
		"--settings", l.ServiceSettings(ipc.Folder(folder).Parts()),
		"--debug-file", l.ServiceDebugLog(ipc.Folder(folder).Parts())}
	if o.mode != "" {
		a = append(a, "--permission-mode", o.mode)
	}
	if o.capacity > 0 {
		a = append(a, "--capacity", strconv.Itoa(o.capacity))
	}
	if o.spawn != "" {
		a = append(a, "--spawn", o.spawn)
	}
	if o.noFirst {
		a = append(a, claudecli.NoFirstSession, claudecli.KeepEnvironment)
	}
	return append(a, extraFlags(o.extra, blacklist)...)
}

// readLogin starts a read of the login shell's environment in a worker.
func (m *Module) readLogin() {
	if m.login.reading {
		return
	}
	m.login.reading = true
	shell := ""
	for _, kv := range m.opts.baseEnv() {
		if v, ok := strings.CutPrefix(kv, "SHELL="); ok {
			shell = v
		}
	}
	read := m.opts.loginShell
	core.Go(m.c, "launch.login_shell", loginShellTimeout, shell,
		func(ctx context.Context, sh string) ([]string, error) { return read(ctx, sh) },
		func(env []string, err error) {
			m.login.reading = false
			fallback := err != nil
			if fallback {
				// The system service manager's environment, with the install
				// shell's PATH it carries, is what is left.
				env = m.opts.baseEnv()
				m.c.Log().WarnErr("launch.env", logx.Code(err, "login_shell_unreadable"),
					"the login shell's environment could not be read; the warden's own environment is used")
			}
			changed := !m.login.have || m.login.fallback != fallback || !slices.Equal(m.login.vars, env)
			m.login.have, m.login.vars, m.login.at, m.login.fallback = true, env, m.c.Now(), fallback
			if changed {
				m.publishEnviron()
				m.c.Services().InvalidateSpecs()
			}
			waiting := m.login.waiting
			m.login.waiting = nil
			for _, done := range waiting {
				done()
			}
		})
}

// inherited is what a service's environment is made from; role is that of a
// service that runs Claude Code.
func (m *Module) inherited(s *settings.Set, role string) envInput {
	return envInput{login: m.login.vars, exclude: keyEnvExclude.Get(s), lay: m.c.Layout(),
		environment: m.c.Environment(), version: m.c.Version(), role: role}
}

// publishEnviron writes the environment that services of every kind inherit, once
// the login shell was read.
func (m *Module) publishEnviron() {
	if m.login.have && m.c.SettingsFiles().InForce() { // env.exclude is known
		m.c.Publish(facts.SetEnviron(inheritedEnv(m.inherited(m.c.Settings(), ""))))
	}
}

// readBeforeStart has a start wait while the environment is read again, when
// the last read is older than loginShellReuse: the service gets the user's
// present profile. Before the first read has ended no spec can be built, and
// that is waited for already.
func (m *Module) readBeforeStart(done func()) bool {
	if !m.login.have || m.c.Now().Sub(m.login.at) < loginShellReuse {
		return false
	}
	m.login.waiting = append(m.login.waiting, done)
	m.readLogin()
	return true
}

// heldForVariable reports whether the folder is held for a variable that turns
// Remote Control off. Any other start has the environment read before it
// (readBeforeStart).
func (m *Module) heldForVariable(folder string) bool {
	return slices.ContainsFunc(m.c.Services().Holds(ipc.Folder(folder)), func(h core.Hold) bool { return h.Reason == claudetext.NeedEnv })
}

// refreshLogin reads the environment again when the last read is older than
// loginShellReuse, and keeps nothing waiting. A folder held for a variable of
// the profile is looked at again so: its specs are built while it is held.
func (m *Module) refreshLogin() {
	if m.c.Now().Sub(m.login.at) >= loginShellReuse {
		m.readLogin()
	}
}

// place makes the service settings file of the spec being built: when the spec
// is the one being sent, the file is put in place (the one before kept as
// settings.prev.json); otherwise a changed file waits as settings.next.json
// and the running service's file is left alone.
func (m *Module) place(folder string, d *core.SpecDraft, want []byte) error {
	st, l := m.state(folder), m.c.Layout()
	if st.current == nil && d.Running != nil {
		// A service runs that no record says what it started with: the file
		// there is what it started with.
		if disk, ok, err := fsx.ReadIfExists(l.ServiceSettings(ipc.Folder(folder).Parts())); err == nil && ok {
			st.current = disk
			m.record(folder, disk)
		}
	}
	var err error
	staged := false
	switch {
	case bytes.Equal(st.current, want):
		if err = m.dropNext(folder, st); err == nil {
			if err = m.putRight(folder, d, want); err != nil {
				st.swap = true
			}
		}
	case d.Sending:
		if err = m.swap(folder, st, want); err != nil {
			st.swap = true
		}
	default:
		err, staged = m.stage(folder, st, want), true
	}
	if err != nil {
		m.failed(folder, st, err, d.Sending && d.Running != nil)
		return err
	}
	if staged && st.swap {
		return nil // the file waits; the step that fails is to put it in place
	}
	if st.failed > 0 {
		m.c.Log().Info("launch.file", "a service settings file is as it should be after tries that failed",
			"folder", folder, "failures", st.failed)
	}
	st.ended()
	return nil
}

// putRight sees to it that the service of the spec being built starts with the
// settings file on record. One that is not at its place is written and nothing is
// told: a version before kept it elsewhere. One that a command changed is put back
// as recheck does it. The file that a service runs with is recheck's.
func (m *Module) putRight(folder string, d *core.SpecDraft, content []byte) error {
	if !d.Sending && startsWith(d.Running, m.c.Layout().ServiceSettings(ipc.Folder(folder).Parts())) {
		return nil
	}
	return m.putBack(folder, content)
}

// putBack writes the settings file on record where it is not at its place.
func (m *Module) putBack(folder string, content []byte) error {
	path := m.c.Layout().ServiceSettings(ipc.Folder(folder).Parts())
	disk, ok, err := fsx.ReadIfExists(path)
	if err != nil || ok && bytes.Equal(disk, content) {
		return err
	}
	if err := m.write(folder, content); err != nil {
		return err
	}
	if ok {
		m.c.Emit(codeSettingsRestored, events.Occurrence{Folder: folder, Key: "service_settings:" + folder})
	}
	return nil
}

// startsWith reports whether the spec gives its program the settings file path.
func startsWith(spec *ipc.LaunchSpec, path string) bool {
	return spec != nil && slices.Contains(spec.Args, path)
}

// write puts content at the place of the service's settings file.
func (m *Module) write(folder string, content []byte) error {
	l := m.c.Layout()
	for _, dir := range []string{l.ServiceFiles(ipc.Folder(folder).Parts()), l.ServiceLogs(ipc.Folder(folder).Parts())} {
		if err := fsx.EnsureDir(dir); err != nil {
			return err
		}
	}
	return fsx.WriteFile(l.ServiceSettings(ipc.Folder(folder).Parts()), content, layout.FileMode)
}

// swap puts want in place as the service's settings file, keeping the one it
// replaces as settings.prev.json. Each file is written whole and replaced in
// one step, so a failure leaves the file that was there.
func (m *Module) swap(folder string, st *fileState, want []byte) error {
	l := m.c.Layout()
	if err := fsx.EnsureDir(l.ServiceFiles(ipc.Folder(folder).Parts())); err != nil {
		return err
	}
	if st.current != nil {
		if err := fsx.WriteFile(l.ServiceSettingsPrev(ipc.Folder(folder).Parts()), st.current, layout.FileMode); err != nil {
			return err
		}
	}
	if err := m.write(folder, want); err != nil {
		return err
	}
	st.current = want
	if err := m.dropNext(folder, st); err != nil {
		return err
	}
	m.record(folder, want)
	m.c.Log().Info("launch.file", "a service settings file was put in place", "folder", folder)
	return nil
}

// stage prepares the changed file beside the running service's.
func (m *Module) stage(folder string, st *fileState, want []byte) error {
	if bytes.Equal(st.next, want) {
		return nil
	}
	if err := fsx.EnsureDir(m.c.Layout().ServiceFiles(ipc.Folder(folder).Parts())); err != nil {
		return err
	}
	if err := fsx.WriteFile(m.c.Layout().ServiceSettingsNext(ipc.Folder(folder).Parts()), want, layout.FileMode); err != nil {
		return err
	}
	st.next = want
	return nil
}

// dropNext removes the file waiting beside the service's, when it is no longer
// wanted.
func (m *Module) dropNext(folder string, st *fileState) error {
	if st.next == nil && st.cleaned {
		return nil
	}
	if err := os.Remove(m.c.Layout().ServiceSettingsNext(ipc.Folder(folder).Parts())); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	st.next, st.cleaned = nil, true
	return nil
}

// record keeps the file a service started with, so a put-back after a warden
// restart knows what to put back.
func (m *Module) record(folder string, content []byte) {
	err := m.c.Tx(func(tx *store.Tx) error {
		of := ipc.Folder(folder)
		_, err := tx.Exec(`INSERT INTO launch_files (service_kind, service_name, content) VALUES (?, ?, ?)
			ON CONFLICT (service_kind, service_name) DO UPDATE SET content = excluded.content`, of.Kind, of.Name, content)
		return err
	})
	if err != nil {
		m.c.Log().WarnErr("launch.file", logx.Code(err, "db_write"), "the service settings file could not be recorded",
			"folder", folder)
	}
}

// failed logs the first failure of a run, whose end place logs, and arms the
// next try: after 30 seconds, then 1, 2 and 4 minutes, then every 5 minutes. The
// spec keeps what it was meanwhile. A try that something else brings before that
// time changes nothing when it fails too, and is not counted.
//
// The failing step was part of a restart or an apply when restart is true;
// that order is then given again, since the core forgets it once a spec that
// could not be built has been dealt with.
func (m *Module) failed(folder string, st *fileState, err error, restart bool) {
	st.restart = st.restart || restart
	if st.failed == 0 {
		m.c.Log().WarnErr("launch.file", logx.Code(err, "service_file_failed"),
			"a service settings file could not be written; the spec stays as it was and the step is tried again",
			"folder", folder)
	}
	if st.retry != nil {
		return
	}
	st.failed++
	st.retry = m.c.At(m.c.Now().Add(confirm.RetryAfter(st.failed)), core.Act, "launch_retry", func() {
		st.retry = nil
		if st.restart {
			m.c.Services().WhenIdle(ipc.Folder(folder), whenidle.Action{Kind: whenidle.Restart, Reason: "apply", Now: true})
			return
		}
		m.c.Services().InvalidateSpecs()
	})
}

// recheck compares each service's settings file with the one nestbox wrote
// and puts the written one back when a command changed it or removed it. The
// matter is recorded as a record that needs nothing, and the service restarts when its folder is idle: it
// opens no new session with a file that changed after its start.
func (m *Module) recheck() {
	defer m.c.At(m.c.Now().Add(coredecl.RecheckInterval), core.Observe, "launch_recheck", m.recheck)
	l := m.c.Layout()
	for folder, st := range m.files {
		if spec, ok := m.c.Servers().Spec(folder); st.current == nil || !ok || !startsWith(&spec, l.ServiceSettings(ipc.Folder(folder).Parts())) {
			continue // the file is put right before a service starts with it
		}
		disk, ok, err := fsx.ReadIfExists(l.ServiceSettings(ipc.Folder(folder).Parts()))
		if err != nil {
			m.c.Log().WarnErr("launch.file", logx.Code(err, "service_file_unreadable"),
				"a service settings file could not be read to compare it", "folder", folder)
			continue
		}
		if ok && bytes.Equal(disk, st.current) {
			continue
		}
		if err := fsx.WriteFile(l.ServiceSettings(ipc.Folder(folder).Parts()), st.current, layout.FileMode); err != nil {
			m.c.Log().WarnErr("launch.file", logx.Code(err, "service_file_failed"),
				"a changed service settings file could not be put back", "folder", folder)
			continue
		}
		m.c.Emit(codeSettingsRestored, events.Occurrence{Folder: folder, Key: "service_settings:" + folder})
		if s, ok := m.c.Servers().State(folder); !ok || s.State == ipc.StateRunning {
			m.c.Services().WhenIdle(ipc.Folder(folder), whenidle.Action{Kind: whenidle.Restart, Reason: "apply"})
		}
	}
}

// forget takes a removed folder's files away.
func (m *Module) forget(folder string) {
	if st := m.files[folder]; st != nil {
		st.ended()
	}
	delete(m.files, folder)
	_ = os.RemoveAll(m.c.Layout().ServiceFiles(ipc.Folder(folder).Parts()))
	if err := m.c.Tx(func(tx *store.Tx) error {
		of := ipc.Folder(folder)
		_, err := tx.Exec(`DELETE FROM launch_files WHERE service_kind = ? AND service_name = ?`, of.Kind, of.Name)
		return err
	}); err != nil {
		m.c.Log().WarnErr("launch.file", logx.Code(err, "db_write"), "a removed folder's record could not be deleted",
			"folder", folder)
	}
}

// statusPart gives each service's sandbox in effect and its bypass mark,
// read from the settings files now.
func (m *Module) statusPart(b *statusdoc.Builder) {
	const source = "Claude Code's settings files"
	unread := func(folder string) {
		b.UnreadFolder(folder, "sandbox", source, b.Now())
		b.UnreadFolder(folder, "can_bypass_confirmation", source, b.Now())
	}
	s := m.c.Settings()
	for _, folder := range m.c.Facts().Folders() {
		path := m.c.Layout().Entry
		if folder != core.EntryFolder {
			spec, _ := m.c.Servers().Spec(folder)
			path = spec.Cwd
		}
		if path == "" {
			unread(folder)
			continue
		}
		set, err := m.locator.Files(path)
		if err != nil {
			unread(folder)
			continue
		}
		set.Service = ccsettings.File{Scope: ccsettings.Service, Path: m.c.Layout().ServiceSettings(ipc.Folder(folder).Parts())}
		st := ccsettings.Sandbox(ccsettings.ReadEffective(set, optionsOf(s, folder).mode))
		if st.Unknown {
			unread(folder)
			continue
		}
		b.Folder(folder, "sandbox", map[string]any{"in_effect": st.InEffect, "source": st.Source}, source)
		b.Folder(folder, "can_bypass_confirmation", st.CanBypass, source)
	}
}

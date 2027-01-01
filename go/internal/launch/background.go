package launch

// The sessions that nestbox opens by itself in Claude Code's background: opened with
// the folder's settings file and mode and no service of it needed, followed by their
// process, and stopped once they are archived in the app or their folder is removed.
// Each step is recorded before it is done, so a warden that ends in between is
// followed by one that goes on from there.

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"nestbox/internal/ccsettings"
	"nestbox/internal/claudecheck"
	"nestbox/internal/claudecli"
	"nestbox/internal/claudetext"
	"nestbox/internal/core"
	"nestbox/internal/core/confirm"
	"nestbox/internal/core/opened"
	"nestbox/internal/core/records"
	"nestbox/internal/fsx"
	"nestbox/internal/ipc"
	"nestbox/internal/launch/background"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/proc"
	"nestbox/internal/store"
)

const (
	// openingLook and openLook are the times between two looks at the sessions, while
	// one is being opened and else.
	openingLook = 500 * time.Millisecond
	openLook    = 5 * time.Second
	// lookTimeout bounds one look, stopTimeout the end of one session.
	lookTimeout = 10 * time.Second
	stopTimeout = 90 * time.Second
)

// capBackground is the capability of Claude Code that all of this rests on.
const capBackground = "background_session"

// The reason codes of a session that was not opened.
const (
	codeNotListed    = "folder_not_listed"
	codeDisabled     = "folder_disabled"
	codeNotNow       = "not_now"
	codeNoClaude     = "claude_unavailable"
	codeNoBackground = "no_background_session"
	codeOpenFailed   = "open_failed"
)

// ownSession is a session that nestbox opened.
type ownSession struct {
	background.Row
	done     func(opened.Session, error) // who waits for it, nil for nobody
	running  bool                        // claude --bg runs for it
	stopping bool                        // claude stop runs for it
	given    bool                        // it is no longer waited for
	failed   int                         // how often it could not be stopped
	retry    time.Time                   // when that is tried again
}

// sessions are those sessions, by address.
type sessions struct {
	own     map[string]*ownSession
	timer   *core.Timer
	looking bool
}

// startSessions takes up the sessions that an earlier warden opened. Which process each
// is counts from now on, before anything of theirs is answered.
func (m *Module) startSessions() {
	m.bg = sessions{own: map[string]*ownSession{}}
	var rows []background.Row
	err := m.c.Tx(func(tx *store.Tx) (err error) { rows, err = background.Load(tx); return })
	if err != nil {
		m.c.Log().WarnErr("launch.session", logx.Code(err, "db_read"), "the records of the sessions that nestbox opened could not be read")
	}
	table := core.Opened(m.c)
	for _, r := range rows {
		s := &ownSession{Row: r}
		m.bg.own[r.Name.Address] = s
		if r.Known() {
			table.Known(r.Opened())
		} else { // however long ago it began, the first look says what became of it
			table.Begin(r.Name.Address, m.pathOf(r.Folder))
		}
	}
	if err == nil {
		m.dropFiles(rows)
	}
	m.c.Contribute(core.SessionOpener(m.openSession))
	m.c.On(core.OnNotify(core.NotifySessionBlank, core.Act, m.stopByID))
	m.readRequests()
	if len(rows) > 0 {
		m.bg.timer = m.c.At(m.c.Now(), core.Observe, "launch_sessions", m.lookAtSessions)
	}
}

// dropFiles deletes the files of sessions that are not among rows. Their settings files
// hold the user's environment.
func (m *Module) dropFiles(rows []background.Row) {
	l := m.c.Layout()
	keep := map[string]bool{}
	for _, r := range rows {
		keep[l.SessionOutput(r.Folder, r.Name.Seq)], keep[l.SessionSettings(r.Folder, r.Name.Seq)] = true, true
	}
	files, err := fsx.Match(l.SessionsOpening(), "*")
	for _, f := range files {
		if !keep[f] {
			err = errors.Join(err, os.Remove(f))
		}
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		m.c.Log().WarnErr("launch.session", logx.Code(err, "file_delete"), "the files of sessions that have ended could not all be deleted")
	}
}

// pathOf is the real path of a folder, a listed one that never ran included; "" where
// it is not known.
func (m *Module) pathOf(folder string) string {
	dir := ""
	if spec, ok := m.c.Servers().Spec(folder); ok {
		dir = spec.Cwd
	}
	if folder == core.EntryFolder {
		dir = cmp.Or(dir, m.c.Layout().Entry)
	}
	if dir == "" {
		_ = m.c.Tx(func(tx *store.Tx) error {
			recs, err := records.Folders(m.c, tx)
			for _, k := range recs.Known {
				if k.Short == folder {
					dir = k.Path
				}
			}
			return err
		})
	}
	if real, err := fsx.RealPath(dir); dir != "" && err == nil {
		return real
	}
	return dir
}

// mayOpen says why no session of the folder can be opened now, nil where one can.
func (m *Module) mayOpen(folder string) error {
	enabled, listed := m.c.Facts().Enabled(folder)
	switch {
	case !m.c.SettingsFiles().InForce() || m.c.Facts().JobsWait():
		return logx.Code(errors.New("the settings are not read or nestbox changes its version"), codeNotNow)
	case !listed:
		return logx.Code(errors.New("the folder is not listed"), codeNotListed)
	case !enabled:
		return logx.Code(errors.New("the folder is disabled"), codeDisabled)
	case m.c.Facts().ClaudeInUse() == "":
		return logx.Code(errors.New("there is no Claude Code to open it with"), codeNoClaude)
	}
	if f, known := records.Capability(m.c, m.c.Facts().ClaudeInUse(), capBackground); known && f.Result == claudecheck.No {
		return logx.Code(errors.New("this Claude Code version opens no session in the background"), codeNoBackground)
	}
	return nil
}

// openSession opens a session of a folder, once the environment is read that it gets.
func (m *Module) openSession(r opened.Request, done func(opened.Session, error)) {
	if !m.login.have {
		m.login.waiting = append(m.login.waiting, func() { m.openSession(r, done) })
		m.readLogin()
		return
	}
	if m.readBeforeStart(func() { m.openSession(r, done) }) {
		return
	}
	run, file, s, err := m.beginSession(r)
	if err != nil {
		if code := logx.CodeOf(err); slices.Contains([]string{codeNotNow, codeNoClaude, codeDisabled, codeNotListed, opened.NotDue}, code) {
			m.c.Log().Info("launch.session", "no session is opened for now", "folder", r.Folder, "reason", err.Error())
		} else {
			m.c.Log().WarnErr("launch.session", logx.Code(err, codeOpenFailed), "a session could not be opened", "folder", r.Folder)
		}
		done(opened.Session{}, err)
		return
	}
	s.done = done
	// Only now, with a record that a warden after this one deletes it by.
	if err := errors.Join(fsx.EnsureDir(m.c.Layout().SessionsOpening()), fsx.WriteFile(run.Settings, file, layout.FileMode)); err != nil {
		err = logx.Code(fmt.Errorf("its settings file could not be written: %w", err), codeOpenFailed)
		m.c.Log().WarnErr("launch.session", err, "a session could not be opened", "folder", r.Folder, "address", s.Name.Address)
		m.forgetSession(s, err)
		return
	}
	s.running = true
	core.Go(m.c, "launch.session_open", 0, run, func(ctx context.Context, run claudecli.Background) (string, error) {
		return "", claudecli.OpenBackground(ctx, run)
	}, func(_ string, err error) {
		s.running = false
		if err != nil {
			m.c.Log().WarnErr("launch.session", logx.Code(err, codeOpenFailed), "a session could not be opened",
				"folder", r.Folder, "address", s.Name.Address)
			// One that began all the same is nestbox's to stop, once its id is there.
			if errors.Is(err, claudecli.ErrStart) {
				m.forgetSession(s, err)
			} else {
				m.giveUp(s, err)
			}
		}
		m.lookSoon()
	})
}

// beginSession records the session that is opened and says how; file is what its settings
// file holds.
func (m *Module) beginSession(r opened.Request) (run claudecli.Background, file []byte, s *ownSession, err error) {
	if err := m.mayOpen(r.Folder); err != nil {
		return run, nil, nil, err
	}
	dir, l := m.pathOf(r.Folder), m.c.Layout()
	if st, err := os.Stat(dir); dir == "" || err != nil || !st.IsDir() {
		return run, nil, nil, logx.Code(errors.New("the folder's path is not there"), codeOpenFailed)
	}
	mode, env, file, err := m.sessionFile(r.Folder, dir)
	if err != nil {
		return run, nil, nil, err
	}
	claude := m.c.Facts().ClaudeInUse()
	s = &ownSession{Row: background.Row{Folder: r.Folder, Claude: claude, Nestbox: m.c.Version(), Began: m.c.Now()}}
	err = m.c.Tx(func(tx *store.Tx) error {
		book := core.Book(m.c)
		if book == nil {
			return records.ErrNoReader
		}
		if s.Name, err = book.Name(tx, r.Folder, r.Words); err != nil {
			return err
		}
		if err := background.Save(tx, s.Row); err != nil || r.Named == nil {
			return err
		}
		return r.Named(tx, s.Name, s.Began)
	})
	if err != nil {
		return run, nil, nil, err
	}
	m.bg.own[s.Name.Address] = s
	core.Opened(m.c).Begin(s.Name.Address, dir)
	m.c.Notify(core.NotifySessionOpening, s.Name.Address)
	of := ipc.Folder(r.Folder)
	kind, name := of.Parts()
	outside := m.outside()
	if outside != nil {
		env = m.withBus(env)
	}
	line := ""
	if r.Line != nil {
		line = r.Line(s.Began)
	}
	return claudecli.Background{Exe: l.ClaudeExe(claude), Dir: dir, Env: env, Title: s.Name.Title, Line: line, Mode: mode,
		Settings: l.SessionSettings(r.Folder, s.Name.Seq), DebugFile: l.SessionDebugLog(kind, name, s.Name.Seq),
		Output: l.SessionOutput(r.Folder, s.Name.Seq), Outside: outside, Clock: m.c.Clock()}, file, s, nil
}

// outside is the command that has what follows it run in a unit of its own. Where
// systemd holds nestbox it ends, with nestbox's service, every process that began under
// it, and the supervisor that the first claude --bg starts holds the sessions that the
// user opened too.
func (m *Module) outside() []string {
	if m.c.Environment() != layout.Linux.String() || !inUserUnit(m.opts.cgroup()) {
		return nil
	}
	scope, err := m.opts.lookPath("systemd-run")
	if err != nil {
		m.c.Log().WarnErr("launch.session", logx.Code(err, "no_systemd_run"), "Claude Code's supervisor can end with nestbox's service")
		return nil
	}
	return []string{scope, "--user", "--scope", "--quiet", "--collect", "--"}
}

// inUserUnit tells by what /proc/self/cgroup says whether the user's systemd holds this
// process as a service.
func inUserUnit(cgroup string) bool {
	for _, line := range strings.Split(cgroup, "\n") {
		_, below, user := strings.Cut(line, "/user@")
		_, below, _ = strings.Cut(below, "/")
		if user && strings.Contains(below+"/", ".service/") {
			return true
		}
	}
	return false
}

func ownCgroup() string {
	b, _ := os.ReadFile("/proc/self/cgroup")
	return string(b)
}

// withBus is env with what systemd-run finds the user's systemd by, where env lacks it.
func (m *Module) withBus(env []string) []string {
	for _, name := range []string{"XDG_RUNTIME_DIR=", "DBUS_SESSION_BUS_ADDRESS="} {
		of := func(kv string) bool { return strings.HasPrefix(kv, name) }
		if i := slices.IndexFunc(m.opts.baseEnv(), of); i >= 0 && !slices.ContainsFunc(env, of) {
			env = append(env, m.opts.baseEnv()[i])
		}
	}
	return env
}

// sessionFile gives the mode of a session of the folder, the environment of the command
// that opens it and the content of its own settings file. The mode is the one that the
// service runs with, where it does; all else is by the settings in force. It is always given:
// where none is set the service has the one of Claude Code's own settings, or its default,
// while claude --bg would begin in another.
func (m *Module) sessionFile(folder, dir string) (mode string, env []string, file []byte, err error) {
	s := m.c.Settings()
	o := optionsOf(s, folder)
	path := m.c.Layout().ServiceSettings(ipc.Folder(folder).Parts())
	if runs, _ := m.c.Servers().State(folder); runs.State == ipc.StateRunning {
		if spec, held := m.c.Servers().Spec(folder); held && startsWith(&spec, path) {
			o.mode = ""
			if i := slices.Index(spec.Args, "--permission-mode") + 1; i > 0 && i < len(spec.Args) {
				o.mode = spec.Args[i]
			}
		}
	}
	set, _ := m.settingsOf(folder, dir)
	inForce := ccsettings.ReadEffective(set, o.mode)
	o.mode = inForce.Mode.Value
	senv, of := m.serviceFile(s, folder, dir, o)
	env, rest := background.Environ(senv.Process)
	// The file goes before the user's and the folder's own settings, which for a service go
	// before what the login shell says.
	for _, name := range m.setByUser(folder, dir) {
		delete(rest, name)
	}
	_, said := inForce.Setting(background.IsolationKey)
	if file, err = background.Settings(of, rest, !said && o.spawn != spawnWorktree); err != nil {
		return "", nil, nil, logx.Code(fmt.Errorf("the settings file could not be made: %w", err), codeOpenFailed)
	}
	return o.mode, env, file, nil
}

// setByUser are the variables that Claude Code's settings of the user and of the folder set.
func (m *Module) setByUser(folder, dir string) (names []string) {
	set, ok := m.settingsOf(folder, dir)
	if !ok {
		return nil
	}
	for _, f := range []ccsettings.File{set.User, set.Shared, set.Local} {
		c, err := ccsettings.Read(f)
		if err != nil {
			continue
		}
		v, err := c.Get(ccsettings.Path{"env"})
		var env map[string]json.RawMessage
		if err == nil && v.Present && json.Unmarshal(v.Raw, &env) == nil {
			names = append(names, slices.Collect(maps.Keys(env))...)
		}
	}
	return names
}

// lookSoon arms the next look, sooner while a session is being opened; with no session
// there is none.
func (m *Module) lookSoon() {
	m.bg.timer.Stop()
	m.bg.timer = nil
	if len(m.bg.own) == 0 || m.bg.looking {
		return
	}
	in := openLook
	for _, s := range m.bg.own {
		if !s.Known() && !s.given {
			in = openingLook
		}
	}
	m.bg.timer = m.c.At(m.c.Now().Add(in), core.Observe, "launch_sessions", m.lookAtSessions)
}

// lookIn is what a look needs, and seen what it says of one session.
type lookIn struct {
	rows   []background.Row
	lay    layout.Layout
	proc   proc.Proc
	uid    int
	output []string // by row, the file of what claude --bg printed
	logs   []string // by row, the session's debug log
}

type seen struct {
	job      string
	found    []claudecli.BackgroundSession
	runs     bool
	bridged  bool
	archived bool
}

func (m *Module) lookAtSessions() {
	m.bg.timer = nil
	in := lookIn{lay: m.c.Layout(), proc: m.opts.proc, uid: os.Getuid()}
	for _, a := range slices.Sorted(maps.Keys(m.bg.own)) {
		s := m.bg.own[a]
		if s.running || s.stopping {
			continue
		}
		kind, name := ipc.Folder(s.Folder).Parts()
		in.rows = append(in.rows, s.Row)
		in.output = append(in.output, in.lay.SessionOutput(s.Folder, s.Name.Seq))
		in.logs = append(in.logs, in.lay.SessionDebugLog(kind, name, s.Name.Seq))
	}
	m.bg.looking = true
	core.Go(m.c, "launch.sessions", lookTimeout, in, look, func(out []seen, err error) {
		m.bg.looking = false
		if err != nil {
			m.c.Log().WarnErr("launch.sessions", logx.Code(err, "look_failed"), "the sessions that nestbox opened could not be looked at")
		}
		for i := range out {
			if s := m.bg.own[in.rows[i].Name.Address]; s != nil && !s.stopping {
				m.judgeSession(s, out[i])
			}
		}
		m.lookSoon()
	})
}

// look reads what there is of each session. It runs in a worker.
func look(_ context.Context, in lookIn) ([]seen, error) {
	out := make([]seen, len(in.rows))
	for i, r := range in.rows {
		if !r.Known() {
			out[i].job = cmp.Or(r.Job, claudecli.OpenedJob(in.output[i], r.Name.Title))
			if out[i].job != "" {
				out[i].found = claudecli.BackgroundSessions(in.lay.ConfigDir, in.proc, in.uid, out[i].job)
			}
			continue
		}
		p, err := in.proc.Get(r.PID)
		if out[i].runs = err != nil && !errors.Is(err, proc.ErrNotFound) || err == nil && !p.Ended && p.Is(r.Start, r.Run); !out[i].runs {
			continue
		}
		rec, ok := claudecli.RecordOf(in.lay.ConfigDir, r.PID)
		if !ok || rec.Job != r.Job {
			continue
		}
		out[i].bridged = r.Bridged || rec.Bridge != ""
		// Either of the two alone can have another cause, and it ends the session.
		out[i].archived = r.Bridged && rec.Bridge == "" && saysArchived(in.logs[i])
	}
	return out, nil
}

// saysArchived reports whether the debug log of a session has the line of one that was
// archived in the app.
func saysArchived(log string) bool {
	f, err := os.Open(log)
	if err != nil {
		return false
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 64<<10)
	for {
		line, _, err := r.ReadLine() // of a longer one a piece at a time
		if err != nil {
			return false
		}
		if claudetext.ArchivedElsewhere(string(line)) {
			return true
		}
	}
}

// judgeSession takes what a look saw of a session.
func (m *Module) judgeSession(s *ownSession, v seen) {
	now, was := m.c.Now(), s.Row
	if s.Known() {
		switch {
		case !v.runs:
			m.forgetSession(s, nil)
			return
		case v.archived && !s.Archived:
			s.Archived, s.Stop = true, true
			m.c.Log().Info("launch.session", "a session that nestbox opened was archived in the app; its process is ended", "address", s.Name.Address)
		}
		s.Bridged = s.Bridged || v.bridged
		m.saveSession(s, was)
		if s.Stop && !now.Before(s.retry) {
			m.stopSession(s)
		}
		return
	}
	s.Job = v.job
	if p, ok := s.Of(v.found, now); ok {
		m.sessionKnown(s, p)
		return
	}
	m.saveSession(s, was)
	switch late := now.Sub(s.Began); {
	case late < background.Wait:
	case !s.given:
		err := logx.Code(fmt.Errorf("Claude Code's record of the session did not come within %s", background.Wait), codeOpenFailed)
		m.c.Log().WarnErr("launch.session", err, "a session was opened and is not known", "address", s.Name.Address, "printed", s.Job != "")
		if s.Job == "" {
			m.forgetSession(s, err)
			return
		}
		m.giveUp(s, err)
	case s.Job == "" || late >= background.Late:
		m.c.Log().Warn("launch.session", "session_unknown", "a session whose opening failed is not looked for any more; if it runs, it counts as opened by hand",
			"address", s.Name.Address)
		m.forgetSession(s, nil)
	}
}

// sessionKnown takes the process that a session is: from now on its hooks and tools are
// the folder's.
func (m *Module) sessionKnown(s *ownSession, p claudecli.BackgroundSession) {
	row := s.Took(p)
	err := m.c.Tx(func(tx *store.Tx) error {
		if err := background.Save(tx, row); err != nil {
			return err
		}
		return core.Book(m.c).Record(tx, row.Opened(), row.Name, row.Claude, row.Began)
	})
	if err != nil { // the next look tries it again
		m.c.Log().WarnErr("launch.session", logx.Code(err, "db_write"), "a session that nestbox opened could not be recorded", "address", s.Name.Address)
		return
	}
	s.Row = row
	core.Opened(m.c).Known(row.Opened())
	m.c.Log().Info("launch.session", "a session was opened", "address", s.Name.Address, "session", s.Session, "pid", s.PID)
	m.c.Notify(core.NotifySessionOpened, s.Opened())
	if s.done != nil {
		s.done(s.Opened(), nil)
		s.done = nil
	}
	if s.Stop {
		m.stopSession(s)
	}
}

func (m *Module) saveSession(s *ownSession, was background.Row) {
	if s.Row == was {
		return
	}
	if err := m.c.Tx(func(tx *store.Tx) error { return background.Save(tx, s.Row) }); err != nil {
		m.c.Log().WarnErr("launch.session", logx.Code(err, "db_write"), "a session that nestbox opened could not be recorded", "address", s.Name.Address)
	}
}

// giveUp tells who waits that the session is not there.
func (m *Module) giveUp(s *ownSession, err error) {
	s.given = true
	core.Opened(m.c).GiveUp(s.Name.Address)
	m.c.Notify(core.NotifySessionGone, opened.Ended{Address: s.Name.Address})
	if s.done != nil {
		s.done(opened.Session{}, err)
		s.done = nil
	}
}

// forgetSession takes out a session whose process is gone, or that is not looked for
// any more; err is why it could not be opened.
func (m *Module) forgetSession(s *ownSession, err error) {
	// The files first: a warden that ends in between is followed by one that has the record.
	_ = os.Remove(m.c.Layout().SessionOutput(s.Folder, s.Name.Seq))
	_ = os.Remove(m.c.Layout().SessionSettings(s.Folder, s.Name.Seq))
	if e := m.c.Tx(func(tx *store.Tx) error { return background.Delete(tx, s.Name.Address) }); e != nil {
		m.c.Log().WarnErr("launch.session", logx.Code(e, "db_write"), "the record of a session could not be deleted", "address", s.Name.Address)
	}
	delete(m.bg.own, s.Name.Address)
	if !s.Known() {
		if !s.given {
			m.giveUp(s, err)
		}
		return
	}
	core.Opened(m.c).Gone(s.Opened())
	m.c.Notify(core.NotifySessionGone, opened.Ended{ID: s.Session, Address: s.Name.Address, Archived: s.Archived})
	m.c.Log().Info("launch.session", "a session that nestbox opened has ended", "address", s.Name.Address, "session", s.Session, "archived", s.Archived)
}

// stopByID ends the session of that id, where it is one that nestbox opened.
func (m *Module) stopByID(data any) {
	id, _ := data.(string)
	for _, s := range m.bg.own {
		if s.Known() && s.Session == id {
			was := s.Row
			s.Stop = true // a warden after this one goes on with it
			m.saveSession(s, was)
			m.stopSession(s)
			return
		}
	}
}

// stopSession ends the process of a session.
func (m *Module) stopSession(s *ownSession) {
	if s.stopping || m.bg.own[s.Name.Address] != s {
		return
	}
	if !m.login.have { // claude stop finds the supervisor by the user's environment
		m.login.waiting = append(m.login.waiting, func() { m.stopSession(s) })
		m.readLogin()
		return
	}
	s.stopping = true
	l, lay := m.c.Facts().ClaudeInUse(), m.c.Layout()
	exe := lay.ClaudeExe(s.Claude)
	if _, err := os.Stat(exe); err != nil {
		exe = lay.ClaudeExe(l)
	}
	env, _ := background.Environ(buildServiceEnv(m.inherited(m.c.Settings(), roleOf(s.Folder))).Process)
	in := claudecli.Stopping{Exe: exe, Env: env, ConfigDir: lay.ConfigDir, Job: s.Job, PID: s.PID, UID: os.Getuid(), Start: s.Start, Run: s.Run,
		Proc: m.opts.proc, Clock: m.c.Clock()}
	core.Go(m.c, "launch.session_stop", stopTimeout, in, func(ctx context.Context, in claudecli.Stopping) (struct{}, error) {
		return struct{}{}, claudecli.StopBackground(ctx, in)
	}, func(_ struct{}, err error) {
		s.stopping = false
		if err == nil {
			m.forgetSession(s, nil)
			m.lookSoon()
			return
		}
		s.failed++
		s.retry = m.c.Now().Add(confirm.RetryAfter(s.failed))
		if s.failed == 1 {
			m.c.Log().WarnErr("launch.session", logx.Code(err, "stop_failed"), "a session that nestbox opened could not be stopped; it is tried again",
				"address", s.Name.Address)
		}
		m.lookSoon()
	})
}

// stopRemoved ends the sessions of folders that were removed, by the record of that: a
// folder that is only missing in the list may not have been read yet. now are those
// that have just been removed.
func (m *Module) stopRemoved(now ...string) {
	if len(m.bg.own) == 0 {
		return
	}
	removed := map[string]bool{}
	if err := m.c.Tx(func(tx *store.Tx) error {
		recs, err := records.Folders(m.c, tx)
		for _, k := range recs.Known {
			removed[k.Short] = k.Retired
		}
		return err
	}); err != nil && !errors.Is(err, records.ErrNoReader) {
		m.c.Log().WarnErr("launch.session", logx.Code(err, "db_read"), "the removed folders could not be read")
	}
	for _, s := range m.bg.own {
		if !removed[s.Folder] && !slices.Contains(now, s.Folder) {
			continue
		}
		was := s.Row
		s.Stop = true
		m.saveSession(s, was)
		if s.Known() && !s.stopping && !m.c.Now().Before(s.retry) {
			m.stopSession(s)
		}
	}
}

// roleOf is the role that a folder's sessions have.
func roleOf(folder string) string {
	if folder == core.EntryFolder {
		return "entry"
	}
	return "folder"
}

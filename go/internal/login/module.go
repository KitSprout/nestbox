// Package login is the feature module of the host's Claude Code login as
// nestbox knows it. It reads the login through Claude Code (`claude auth
// status`) every hour, the text that gives the earlier end of its window every hour
// too and when the login changed, at once when a service or a turn says the login failed,
// and every minute while a read fails or the login is invalid; it writes the
// login fact other modules read, holds every service while the login cannot be
// used, keeps the one reminder before the login ends, notices an account
// change, and runs a renewal: Claude Code's login on a pseudo-terminal of the
// warden's, the URL handed to the person, the code they paste handed on, the
// old login file kept and put back when the renewal fails.
//
// What the module saved is the source after a warden restart: the newest
// read in login_reads gives the state, the window and the account until the
// first read of the new warden, the core's holds are taken up or released by
// that state, and a backup a renewal left in secrets/ is settled by the first
// read.
package login

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"nestbox/internal/claudecli"
	"nestbox/internal/claudetext"
	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/statusdoc"
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/ipc"
	"nestbox/internal/logx"
	"nestbox/internal/store"
)

// NewClaude makes the Claude Code the module runs: the executable and the
// environment of a service, taken from a folder's launch spec, so the login
// read and renewed is the one the services use.
type NewClaude func(c core.Core, exe string, env []string) (claudecli.Claude, error)

// Option tunes a Module.
type Option func(*Module)

// WithClaude sets how an executable is run (tests give a fake).
func WithClaude(f NewClaude) Option { return func(m *Module) { m.newClaude = f } }

// Module is the login module.
type Module struct {
	newClaude NewClaude
	reminder  func() string // WithReminder; nil: nestbox itself
	c         core.Core

	state      string         // valid, invalid or unknown
	auth       claudecli.Auth // the newest read that worked (or the one recorded)
	observedAt time.Time      // when it was read
	// The account recorded (acknowledged): hashes of the e-mail address and
	// of the organisation; changed while the account read differs from it.
	email, org string
	changed    bool
	stage      int // the reminder stage last given, -1 for none

	reading     bool      // a read worker runs
	again       bool      // a read was asked for while one ran
	textAt      time.Time // when the text with the login's window was last read; zero for not yet
	readThisRun bool
	readTimer   *core.Timer
	remind      *core.Timer
	settle      bool // backups a renewal left wait for the next read

	usageRead bool // a usage read is under way
	ren       *renewal
	waiting   *waitingStart // a renewal start waiting for a usage read to end
}

// New returns the module.
func New(opts ...Option) *Module {
	m := &Module{state: StateUnknown, stage: -1}
	for _, o := range opts {
		o(m)
	}
	if m.newClaude == nil {
		m.newClaude = func(c core.Core, exe string, env []string) (claudecli.Claude, error) {
			return claudecli.New(exe, env, c.Clock(), c.Log())
		}
	}
	return m
}

// Name is the module's name.
func (*Module) Name() string { return Name }

// Start reads back what was recorded, takes up its holds by it, registers
// the handlers and subscribers and reads the login at once.
func (m *Module) Start(c core.Core) error {
	m.c = c
	if err := m.load(); err != nil {
		c.Log().WarnErr("login.start", logx.Code(err, "db_read"), "the recorded login could not be read")
	}
	if left, err := leftovers(c.Layout().Secrets()); err != nil {
		c.Log().WarnErr("login.start", logx.Code(err, "backup_list"), "the login backups could not be listed")
	} else if len(left) > 0 {
		m.settle = true
		c.Log().Info("login.start", "a renewal that did not end left a login backup; the next read settles it", "count", len(left))
	}
	if !m.changed {
		// No change is waiting for an answer, so none may keep the next from
		// opening an event.
		c.Resolve(codeAccountChanged, "", "")
	}
	// The recorded state stands until the first read: the fact, the holds
	// and the event agree with it.
	switch m.state {
	case StateValid:
		c.Publish(facts.SetLogin(true))
		m.syncHolds(false, false)
	case StateInvalid:
		c.Publish(facts.SetLogin(false))
		m.syncHolds(true, true)
	}
	c.Handle(OpStatus, m.statusOp)
	c.Handle(OpRenewStart, m.startOp)
	c.Handle(OpRenewCode, m.codeOp)
	c.Handle(OpRenewCancel, m.cancelOp)
	c.Contribute(core.StatusPart(m.statusPart))
	c.Contribute(core.AccountReader(accountsRead))
	c.Contribute(core.ReportAccounts(m.reportAccounts))
	c.On(core.OnNotify(core.NotifyLoginCheck, core.Observe, func(data any) {
		if lc, ok := data.(core.LoginCheck); ok {
			c.Log().Info("login.check", "a service's output asks for a login read", "folder", lc.Folder, "reason", lc.Reason)
		}
		m.read()
	}))
	c.On(core.OnNotify(core.NotifyUsageRead, core.Observe, m.onUsageRead))
	c.On(core.OnSignal(decl.HookStopFailure, core.Observe, m.onStopFailure))
	c.On(core.OnNotify(core.NotifyEventAcknowledged, core.Observe, m.onAcknowledged))
	c.On(core.OnFact(facts.FactEnabled, core.Judge, func(facts.Change) {
		if m.state == StateInvalid {
			m.syncHolds(true, false)
		}
	}))
	// No read can run before a launch spec names the Claude Code; the first
	// one starts the first read.
	c.On(core.OnService(facts.FactSpec, decl.RunsClaudeCode, core.Observe, func(facts.Change) {
		if !m.readThisRun && !m.reading {
			m.read()
		}
	}))
	m.readTimer = c.At(c.Now(), core.Observe, "login.read", m.read)
	return nil
}

// target is the executable and the environment of the login the services
// use: the host entry's service, else the first folder with a launch spec.
func (m *Module) target() (exe string, env []string, ok bool) {
	f := m.c.Facts()
	for _, folder := range append([]string{core.EntryFolder}, f.Folders()...) {
		if sp, has := m.c.Servers().Spec(folder); has && sp.Exe != "" {
			return sp.Exe, sp.Env, true
		}
	}
	return "", nil, false
}

func (m *Module) arm(d time.Duration) {
	if m.readTimer != nil {
		m.readTimer.Stop()
	}
	m.readTimer = m.c.At(m.c.Now().Add(d), core.Observe, "login.read", m.read)
}

// readIn is what a read worker gets.
type readIn struct {
	claude  claudecli.Claude
	creds   string
	secrets string
	settle  bool
	before  claudecli.Auth // the newest read before
	text    bool           // the text is due, whatever the login is
}

// readOut is what it returns.
type readOut struct {
	auth    claudecli.Auth
	text    textRead
	settled settleResult
}

// read starts a read of the login in a worker; one runs at a time, and none
// while a renewal runs (its end reads the login itself).
func (m *Module) read() {
	if m.reading {
		m.again = true
		return
	}
	if m.ren != nil {
		m.arm(coredecl.RecheckInterval)
		return
	}
	exe, env, ok := m.target()
	if !ok {
		m.arm(coredecl.RecheckInterval)
		return
	}
	claude, err := m.newClaude(m.c, exe, env)
	if err != nil {
		m.c.Log().WarnErr("login.read", logx.Code(err, "claude_unavailable"), "the Claude Code to read the login with cannot be run")
		m.arm(coredecl.RecheckInterval)
		return
	}
	m.reading, m.again, m.readThisRun = true, false, true
	began := m.c.Now()
	in := readIn{claude: claude, creds: credentialsPath(m.c.Layout()), secrets: m.c.Layout().Secrets(), settle: m.settle,
		before: m.auth, text: m.textAt.IsZero() || !began.Before(m.textAt.Add(textInterval))}
	core.Go(m.c, "login.read", readTimeout, in, doRead, func(out readOut, err error) { m.readDone(began, out, err) })
}

// doRead is the read worker: claude auth status, the text where it is due, and
// the backups a renewal left settled by what it says.
func doRead(ctx context.Context, in readIn) (readOut, error) {
	a, err := in.claude.Login(ctx)
	if err != nil {
		return readOut{}, err
	}
	out := readOut{auth: a}
	if in.settle {
		out.settled = settleBackups(in.secrets, in.creds, a.Valid())
		if out.settled.restored {
			if a2, err := in.claude.Login(ctx); err == nil {
				out.auth = a2
			}
		}
	}
	if out.auth, out.text = window(ctx, in.claude, in.before, in.text, out.auth); ctx.Err() != nil {
		return readOut{}, ctx.Err()
	}
	return out, nil
}

// textRead is what became of the text with the login's window in a read.
type textRead int

const (
	textNotAsked textRead = iota
	textWasRead
	textFailed
)

// window gives the login a its window: read from the text where that is due or the
// login is another one than that read before, else, or where the text cannot be read, that
// of the read before, for the same login. The later end is the one that a has.
func window(ctx context.Context, claude claudecli.Claude, before claudecli.Auth, due bool, a claudecli.Auth) (claudecli.Auth, textRead) {
	if !a.LoggedIn {
		return a, textNotAsked
	}
	same := sameLogin(before, a)
	did := textNotAsked
	if due || !same {
		with, err := claude.LoginWindow(ctx, a)
		if err == nil {
			return with, textWasRead
		}
		did = textFailed
	}
	if same {
		a.Earlier = before.Earlier
		if a.Later == nil {
			a.Later = before.Later
		}
	}
	return a, did
}

// sameLogin reports whether now is the login that was read before, not renewed
// since. Of a read that names no end only the account is compared.
func sameLogin(before, now claudecli.Auth) bool {
	return before.LoggedIn == now.LoggedIn && before.Method == now.Method &&
		before.EmailHash == now.EmailHash && before.OrgHash == now.OrgHash &&
		(now.Later == nil || toMillis(before.Later) == toMillis(now.Later))
}

func (m *Module) readDone(began time.Time, out readOut, err error) {
	m.reading = false
	if err != nil {
		// Not an invalid login: the last state stays.
		m.c.Log().WarnErr("login.read", logx.Code(err, "read_failed"), "the login could not be read; the last state stays")
		m.arm(coredecl.RecheckInterval)
	} else {
		m.noteSettled(out.settled)
		m.judge(out.auth, out.text)
	}
	m.tellRead(began, out.auth, err)
	if m.again {
		m.read()
	}
}

// tellRead tells the other modules of a read that ended.
func (m *Module) tellRead(began time.Time, a claudecli.Auth, err error) {
	r := core.LoginRead{Began: began, Worked: err == nil}
	if err == nil && a.Valid() {
		r.Organization = a.OrgHash
	}
	m.c.Notify(core.NotifyLoginRead, r)
}

func (m *Module) noteSettled(s settleResult) {
	switch {
	case s.err != nil:
		m.c.Log().WarnErr("login.settle", logx.Code(s.err, "backup_settle"), "a login backup a renewal left could not be settled; tried again at the next read")
	case s.found > 0:
		m.settle = false
		m.c.Log().Info("login.settle", "the login backups a renewal left are settled", "count", s.found, "put_back", s.restored)
	default:
		m.settle = false
	}
}

// judge takes one read of the login: the state, the fact, the holds and
// events, the account and the reminder, and the next read.
func (m *Module) judge(a claudecli.Auth, text textRead) {
	now := m.c.Now()
	switch text {
	case textWasRead:
		m.textAt = now
	case textFailed:
		m.textAt = time.Time{} // due at the next read, though the login is the same then
	}
	state := StateInvalid
	if a.Valid() {
		state = StateValid
	}
	was := m.state
	m.state, m.auth, m.observedAt = state, a, now
	m.account(a)
	m.save()
	m.c.Publish(facts.SetLogin(state == StateValid))
	if state != was {
		m.c.Log().Info("login.state", "the login's state changed", "from", was, "to", state, "method", a.Method)
	}
	m.syncHolds(state == StateInvalid, state != was)
	m.remindNow()
	if state == StateInvalid || text == textFailed {
		m.arm(coredecl.RecheckInterval)
	} else {
		// The reads in between move the hourly one, but not the text's.
		m.arm(min(readInterval, m.textAt.Add(textInterval).Sub(now)))
	}
}

// syncHolds holds every folder's service, with one host event (opened or
// updated when emit is set), while the login is invalid, and releases the holds and closes the event once it is
// valid; the folders then start by themselves.
func (m *Module) syncHolds(invalid, emit bool) {
	f := m.c.Facts()
	if invalid {
		for _, folder := range f.Folders() {
			m.c.Services().Hold(ipc.Folder(folder), reasonLoginInvalid)
		}
		if !emit {
			return
		}
		why := "it is logged out"
		if m.auth.LoggedIn {
			why = fmt.Sprintf("it is a %q login, and Remote Control needs a claude.ai login", m.auth.Method)
		}
		m.c.Emit(codeInvalid, events.Occurrence{
			Fields: map[string]string{"host": m.c.Host(), "method": m.auth.Method, "why": why}})
		return
	}
	for _, folder := range f.Folders() {
		for _, h := range m.c.Services().Holds(ipc.Folder(folder)) {
			if h.Module == Name {
				m.c.Services().Release(ipc.Folder(folder), h.Reason)
			}
		}
	}
	m.c.Resolve(codeInvalid, "", "")
}

// account compares the account read with the one recorded. A different one
// opens account_changed and holds nothing; once the event is acknowledged
// the next read records the new account; the recorded one back closes it.
func (m *Module) account(a claudecli.Auth) {
	if a.EmailHash == "" && a.OrgHash == "" {
		return
	}
	switch {
	case m.email == "" && m.org == "":
		m.email, m.org = a.EmailHash, a.OrgHash
	case a.EmailHash == m.email && a.OrgHash == m.org:
		if m.changed {
			m.changed = false
			m.c.Resolve(codeAccountChanged, "", "")
			m.c.Log().Info("login.account", "the recorded account is logged in again")
		}
	case m.changed && !m.isOpen(codeAccountChanged):
		m.email, m.org, m.changed = a.EmailHash, a.OrgHash, false
		m.c.Resolve(codeAccountChanged, "", "")
		m.c.Log().Info("login.account", "the account change was acknowledged; the new account is recorded")
	default:
		if !m.changed {
			m.c.Log().Info("login.account", "the logged-in account differs from the recorded one")
		}
		m.changed = true
		m.c.Emit(codeAccountChanged, events.Occurrence{Fields: map[string]string{"host": m.c.Host()}})
	}
}

// onAcknowledged records the account read as the account once its
// account_changed event is marked handled.
func (m *Module) onAcknowledged(data any) {
	a, ok := data.(core.EventAcknowledged)
	if !ok || a.Code != codeAccountChanged.Name() || !m.changed {
		return
	}
	if m.auth.EmailHash == "" && m.auth.OrgHash == "" {
		return
	}
	m.email, m.org, m.changed = m.auth.EmailHash, m.auth.OrgHash, false
	m.save()
	// The change is taken up, so its event lets go: the next change opens one.
	m.c.Resolve(codeAccountChanged, "", "")
	m.c.Log().Info("login.account", "the account change was acknowledged; the new account is recorded")
}

func (m *Module) isOpen(code *events.Code) bool {
	open, err := m.c.Events().Open(context.Background())
	if err != nil {
		return true // unknown: nothing is recorded as acknowledged
	}
	for _, e := range open {
		if e.Code == code.Name() {
			return true
		}
	}
	return false
}

// onStopFailure reads the login at once after a turn ended with an
// authentication error.
func (m *Module) onStopFailure(s core.Signal) {
	var p struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(s.Payload, &p) != nil {
		return
	}
	if claudetext.LoginFailed(p.Error) {
		m.c.Log().Info("login.check", "a turn ended with an authentication error; the login is read", "folder", s.Folder, "class", p.Error)
		m.read()
	}
}

func windowText(t *time.Time) string {
	if t == nil {
		return StateUnknown
	}
	return t.UTC().Format(time.RFC3339)
}

// load reads the newest recorded read and the account recorded.
func (m *Module) load() error {
	return m.c.Tx(func(tx *store.Tx) error {
		var at, earlier, later int64
		var state, method, email, org string
		var changed int
		err := tx.QueryRow(`SELECT read_at, state, method, earlier, later, email_hash, org_hash, account_changed
			FROM login_reads WHERE login = ? ORDER BY id DESC LIMIT 1`, sharedLogin).Scan(&at, &state, &method, &earlier, &later, &email, &org, &changed)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		m.state, m.observedAt = state, time.UnixMilli(at).UTC()
		m.auth = claudecli.Auth{LoggedIn: state == StateValid, Method: method, EmailHash: email, OrgHash: org,
			Earlier: fromMillis(earlier), Later: fromMillis(later)}
		m.changed = changed != 0
		err = tx.QueryRow(`SELECT email_hash, org_hash FROM login_reads WHERE login = ? AND account_changed = 0
			AND (email_hash != '' OR org_hash != '') ORDER BY id DESC LIMIT 1`, sharedLogin).Scan(&m.email, &m.org)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	})
}

// accountsRead are the accounts the login was read as.
func accountsRead(tx *store.Tx) (out []core.AccountRead, err error) {
	rows, err := tx.Query(`SELECT DISTINCT email_hash, org_hash FROM login_reads WHERE email_hash != '' ORDER BY 1, 2`)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var a core.AccountRead
		if err := rows.Scan(&a.EmailHash, &a.OrgHash); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// save records the read: a new row when anything but the time changed,
// else the newest row's time; the account recorded stays in the newest row
// read without a change of account.
func (m *Module) save() {
	a := m.auth
	email, org := a.EmailHash, a.OrgHash
	changed := 0
	if m.changed {
		changed = 1
	} else if email == "" && org == "" {
		email, org = m.email, m.org
	}
	err := m.c.Tx(func(tx *store.Tx) error {
		if err := m.saveOwner(tx); err != nil {
			return err
		}
		var id int64
		err := tx.QueryRow(`SELECT id FROM login_reads WHERE state = ? AND method = ? AND earlier = ? AND later = ?
			AND email_hash = ? AND org_hash = ? AND account_changed = ? AND id = (SELECT max(id) FROM login_reads WHERE login = ?)`,
			m.state, a.Method, toMillis(a.Earlier), toMillis(a.Later), email, org, changed, sharedLogin).Scan(&id)
		switch {
		case err == nil:
			_, err = tx.Exec(`UPDATE login_reads SET read_at = ? WHERE id = ?`, m.observedAt.UnixMilli(), id)
			return err
		case !errors.Is(err, sql.ErrNoRows):
			return err
		}
		_, err = tx.Exec(`INSERT INTO login_reads (login, read_at, state, method, earlier, later, email_hash, org_hash, account_changed)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, sharedLogin, m.observedAt.UnixMilli(), m.state, a.Method, toMillis(a.Earlier),
			toMillis(a.Later), email, org, changed)
		return err
	})
	if err != nil {
		m.c.Log().WarnErr("login.save", logx.Code(err, "db_write"), "the login read could not be recorded")
	}
}

func toMillis(t *time.Time) int64 {
	if t == nil {
		return 0
	}
	return t.UnixMilli()
}

func fromMillis(ms int64) *time.Time {
	if ms == 0 {
		return nil
	}
	t := time.UnixMilli(ms).UTC()
	return &t
}

// entry is the login as status shows it.
func (m *Module) entry() Entry {
	e := Entry{State: m.state, Expires: Window{Earlier: windowText(m.auth.Earlier), Later: windowText(m.auth.Later)},
		Source: "claude auth status", AccountChanged: m.changed}
	if !m.observedAt.IsZero() {
		s := m.observedAt.UTC().Format(time.RFC3339)
		e.ObservedAt = &s
	}
	return e
}

func (m *Module) statusPart(b *statusdoc.Builder) {
	b.HostAt("logins", []Entry{m.entry()}, "claude auth status", m.observedAt)
}

func (m *Module) statusOp(call *core.Call) {
	call.Reply(StatusReply{Schema: schema, Host: m.c.Host(), Logins: []InUse{{Entry: m.entry(), Account: m.inUse()}}, Renewing: m.ren != nil})
}

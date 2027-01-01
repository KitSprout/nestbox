package login

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
	"unicode"

	"nestbox/internal/api"
	"nestbox/internal/claudecli"
	"nestbox/internal/clock"
	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/jobs"
	"nestbox/internal/core/records"
	"nestbox/internal/core/whenidle"
	"nestbox/internal/decl"
	"nestbox/internal/fsx"
	"nestbox/internal/ipc"
	"nestbox/internal/logx"
	"nestbox/internal/store"
)

// The phases of a renewal.
const (
	phaseStarting  = "starting"  // the login command is starting; no URL yet
	phaseWaiting   = "waiting"   // the URL was handed out; waiting for the code
	phaseFinishing = "finishing" // the code was handed on; waiting for the end
)

// keychainNote is said before renewing a login that has no file to copy.
const keychainNote = "Note: this host keeps its login without a login file (in the macOS keychain), so it cannot be copied first; " +
	"if this renewal fails, the earlier login may be lost."

// renewal is the one renewal under way on the host. While it runs the
// module holds run/renew.lock, which a usage read and nestbox login renew
// in another process try.
type renewal struct {
	by       string // who started it, for the log
	name     string // who started it, as the replies name it
	session  string // the session that started it; "" for a terminal
	since    time.Time
	phase    string
	release  func() // lets the lock go
	claude   claudecli.Claude
	sess     claudecli.LoginSession
	timer    *core.Timer
	backup   string // the backup's path; "" without a login file
	data     []byte // the login file before
	hadFile  bool
	keychain bool // logged in with no login file to copy
	// The login before, which a success is judged against.
	beforeValid bool
	before      claudecli.Auth // the login before, when it was valid
}

// waitingStart is a renewal start that waits for a usage read to end.
type waitingStart struct {
	call  *core.Call
	timer *core.Timer
}

func refuse(code, format string, a ...any) *api.Error {
	return &api.Error{Code: code, Message: fmt.Sprintf(format, a...), Exit: api.ExitError}
}

func who(call *core.Call) (by, session string) {
	if call.Caller.Class == decl.ToolProcess {
		return fmt.Sprintf("session %s in %s", call.Caller.Session, call.Caller.Folder), call.Caller.Session
	}
	return "a terminal on this host (nestbox login renew)", ""
}

// jobs is the renewal under way.
func (m *Module) jobs() []jobs.Job {
	if m.ren == nil {
		return nil
	}
	return []jobs.Job{{Name: jobs.LoginRenewal, Since: m.ren.since}}
}

// jobsChanged goes on with a renewal start that waits for a usage read once that
// has ended.
func (m *Module) jobsChanged() {
	if w := m.waiting; w != nil && !core.JobRuns(m.c, jobs.UsageRead) {
		m.waiting = nil
		w.timer.Stop()
		m.begin(w.call)
	}
}

// startOp is login_renew and nestbox login renew: one renewal per
// host; the session that started one waiting for its code may start
// again (a fresh URL). A usage read under way ends first, as it may rewrite
// the login file; during a switch of versions, which would cut the renewal
// off, it is to be asked for again.
func (m *Module) startOp(call *core.Call) {
	if core.JobRuns(m.c, jobs.Switch) {
		call.Wait(jobs.Switch)
		return
	}
	_, session := who(call)
	if r := m.ren; r != nil {
		if r.phase == phaseWaiting && r.session == session {
			m.abandon("the renewal was started again")
		} else {
			call.Fail(refuse("renewal_in_progress", "Another renewal is in progress (begun by %s at %s); only one runs at a time, so start once it has ended.",
				r.name, r.since.UTC().Format("15:04 UTC")))
			return
		}
	}
	if m.waiting != nil {
		call.Fail(refuse("renewal_in_progress", "Another renewal is about to begin; start once it has ended."))
		return
	}
	call.Later()
	if core.JobRuns(m.c, jobs.UsageRead) {
		w := &waitingStart{call: call}
		w.timer = m.c.At(m.c.Now().Add(usageReadWait), core.Act, "login.renew_wait", func() {
			if m.waiting == w {
				m.waiting = nil
				m.begin(call)
			}
		})
		m.waiting = w
		m.c.Log().Info("login.renew", "a renewal waits for the usage read under way")
		return
	}
	m.begin(call)
}

// startIn is what the start worker gets.
type startIn struct {
	claude  claudecli.Claude
	clk     clock.Clock
	creds   string
	secrets string
	now     time.Time
}

// startOut is what it returns.
type startOut struct {
	sess    claudecli.LoginSession
	url     string
	backup  string
	data    []byte
	hadFile bool
}

// begin takes the lock, then copies the login file and starts the login
// command in a worker.
func (m *Module) begin(call *core.Call) {
	if core.JobRuns(m.c, jobs.Switch) { // it began while a usage read was waited for
		call.Wait(jobs.Switch)
		return
	}
	by, session := who(call)
	exe, env, ok := m.target()
	if !ok {
		call.Fail(&api.Error{Code: "claude_unavailable", Message: "No usable Claude Code, so the login cannot be renewed.", Exit: api.ExitNoClaude})
		return
	}
	claude, err := m.newClaude(m.c, exe, append(env, "TERM=xterm-256color"))
	if err != nil {
		call.Fail(&api.Error{Code: "claude_unavailable", Message: fmt.Sprintf("The Claude Code to renew with cannot be run: %v.", err), Exit: api.ExitNoClaude})
		return
	}
	release, err := fsx.TryLock(m.c.Layout().RenewLock())
	switch {
	case errors.Is(err, fsx.ErrLocked):
		call.Fail(refuse("renewal_in_progress", "Another renewal is in progress in another process (a login at install, or another nestbox); start once it has ended."))
		return
	case err != nil:
		call.FailErr(logx.Code(fmt.Errorf("taking the renewal lock: %w", err), "lock_failed"))
		return
	}
	name := by
	if session != "" {
		_ = m.c.Tx(func(tx *store.Tx) error {
			name = core.Address(m.c, records.SessionName(records.SessionAddresses(m.c, tx), session, call.Caller.Folder))
			return nil
		})
	}
	r := &renewal{by: by, name: name, session: session, since: m.c.Now(), phase: phaseStarting, release: release, claude: claude,
		beforeValid: m.state == StateValid, before: m.auth}
	m.ren = r
	core.JobsChanged(m.c)
	m.c.Log().Info("login.renew", "a renewal begins", "by", by)
	in := startIn{claude: claude, clk: m.c.Clock(), creds: credentialsPath(m.c.Layout()), secrets: m.c.Layout().Secrets(), now: m.c.Now()}
	core.Go(m.c, "login.renew_start", urlWait+10*time.Second, in, doStart, func(out startOut, err error) {
		m.started(call, r, out, err)
	})
}

// doStart is the start worker: the login file copied first (a renewal never
// runs with a file it could not copy), then the login command started.
func doStart(ctx context.Context, in startIn) (startOut, error) {
	path, data, hadFile, err := backup(in.creds, in.secrets, in.now)
	if err != nil {
		return startOut{}, logx.Code(fmt.Errorf("the login file could not be copied first: %w", err), "backup_failed")
	}
	out := startOut{backup: path, data: data, hadFile: hadFile}
	uctx, cancel := clock.WithTimeout(ctx, in.clk, urlWait)
	defer cancel()
	sess, url, err := in.claude.StartLogin(uctx)
	if err != nil {
		if path != "" {
			_ = os.Remove(path)
		}
		return out, logx.Code(err, "no_url")
	}
	out.sess, out.url = sess, url
	return out, nil
}

func (m *Module) started(call *core.Call, r *renewal, out startOut, err error) {
	if m.ren != r {
		if out.sess != nil {
			out.sess.Close()
		}
		return
	}
	if err != nil {
		m.end(r)
		m.c.Log().WarnErr("login.renew", err, "the renewal did not begin", "by", r.by)
		msg := fmt.Sprintf("Claude Code's login gave no login URL within %d seconds; the earlier login was not touched; try again later.", int(urlWait.Seconds()))
		if logx.CodeOf(err) == "backup_failed" {
			msg = "The login file could not be copied first, so the renewal was not begun: without the copy a failed renewal would lose the earlier login."
		}
		call.Fail(refuse(logx.CodeOf(err), "%s", msg))
		return
	}
	r.phase, r.sess, r.backup, r.data, r.hadFile = phaseWaiting, out.sess, out.backup, out.data, out.hadFile
	r.keychain = !out.hadFile && r.beforeValid
	r.timer = m.c.At(r.since.Add(renewalCodeWait), core.Act, "login.renew_expire", func() {
		if m.ren == r && r.phase == phaseWaiting {
			m.abandon(fmt.Sprintf("no code came within %d minutes", int(renewalCodeWait.Minutes())))
		}
	})
	m.c.Log().Info("login.renew", "the login URL was handed out; waiting for the code", "by", r.by, "copied", r.hadFile)
	reply := StartReply{URL: out.url, Until: r.since.Add(renewalCodeWait).UTC().Format("2006-01-02 15:04 UTC"), CodeOp: OpRenewCode, CancelOp: OpRenewCancel}
	if r.keychain {
		reply.Note = keychainNote
	}
	if call.Tool != "" {
		call.Reply(reply.Text())
		return
	}
	call.Reply(reply)
}

// end ends the renewal r: the timer stopped, the lock let go.
func (m *Module) end(r *renewal) {
	if r.timer != nil {
		r.timer.Stop()
	}
	if r.release != nil {
		r.release()
	}
	if m.ren == r {
		m.ren = nil
		core.JobsChanged(m.c)
	}
}

// abandon ends the renewal waiting for its code: its login command is ended
// and its copy deleted; the old login was never touched.
func (m *Module) abandon(why string) {
	r := m.ren
	if r == nil {
		return
	}
	sess, path := r.sess, r.backup
	m.end(r)
	defer m.readAsked()
	m.c.Log().Info("login.renew", "the renewal was cancelled; the earlier login stays", "by", r.by, "why", why)
	core.Go(m.c, "login.renew_close", 30*time.Second, struct{}{}, func(context.Context, struct{}) (struct{}, error) {
		if sess != nil {
			sess.Close()
		}
		if path != "" {
			_ = os.Remove(path)
		}
		return struct{}{}, nil
	}, func(struct{}, error) {})
}

// cancelOp is login_renew_cancel: whoever started the renewal that waits for
// its code gives none, so it ends now and the lock is free again.
func (m *Module) cancelOp(call *core.Call) {
	_, session := who(call)
	r := m.ren
	switch {
	case r == nil:
		call.Fail(refuse("no_renewal", "No renewal is waiting for a code."))
	case r.session != session:
		call.Fail(refuse("not_yours", "This renewal was begun by %s, so only it can end it.", r.name))
	case r.phase != phaseWaiting:
		call.Fail(refuse("renewal_not_waiting", "The renewal is not waiting for a code."))
	default:
		m.abandon("no code was given")
		call.Reply(CancelReply{Cancelled: true})
	}
}

// codeProblem says what is wrong with a code's form, never quoting it.
func codeProblem(code string) string {
	switch {
	case code == "":
		return "The code is empty: paste the code the page shows after you log in."
	case len(code) > maxCodeLen:
		return fmt.Sprintf("The code is too long (more than %d characters) to be the login page's code; paste only the code itself.", maxCodeLen)
	}
	for _, c := range code {
		if unicode.IsSpace(c) || unicode.IsControl(c) {
			return "The code has spaces, line breaks or control characters; paste only the code itself."
		}
	}
	return ""
}

// codeIn is what the code worker gets. The code lives only here and in the
// login command.
type codeIn struct {
	sess        claudecli.LoginSession
	code        logx.Secret
	claude      claudecli.Claude
	clk         clock.Clock
	creds       string
	backup      string
	data        []byte
	hadFile     bool
	beforeValid bool
	before      claudecli.Auth // the login before, when it was valid
	readFirst   bool           // a service was started meanwhile, under the login before
}

// codeOut is how the renewal ended.
type codeOut struct {
	outcome  string         // renewed, failed, unknown
	first    core.LoginRead // the read before the code, where one was asked for
	was      account        // the account that read named
	why      string
	auth     claudecli.Auth
	text     textRead
	began    time.Time // when the read of auth began
	readErr  error
	restored bool
	putErr   error
	result   claudecli.LoginResult // how the login command ended, for the log line; never its output
}

// codeOp is login_renew_code: the code from whoever started the renewal is
// handed to the login command, and the answer is how it ended.
func (m *Module) codeOp(call *core.Call) {
	var a CodeArgs
	if err := call.Args(&a); err != nil {
		// The decoder's words may quote the code: they are not passed on.
		call.Fail(refuse(api.CodeBadArgs, "The arguments cannot be read: give code, the code the login page showed, as text."))
		return
	}
	code := strings.TrimSpace(a.Code)
	if p := codeProblem(code); p != "" {
		call.Fail(refuse(api.CodeBadArgs, "%s", p))
		return
	}
	_, session := who(call)
	r := m.ren
	switch {
	case r == nil:
		call.Fail(refuse("no_renewal", "No renewal is waiting for a code: start one with %s first.", OpRenewStart))
		return
	case r.session != session:
		call.Fail(refuse("not_yours", "This renewal was begun by %s, so its code goes there; to renew here, start once it has ended.", r.name))
		return
	case r.phase == phaseStarting:
		call.Fail(refuse("renewal_starting", "The renewal is still starting (no login URL yet); try again shortly."))
		return
	case r.phase == phaseFinishing:
		call.Fail(refuse("renewal_finishing", "This renewal already has its code and is working on it."))
		return
	}
	r.phase = phaseFinishing
	r.timer.Stop()
	m.c.Log().Info("login.renew", "the code was given (not logged)", "by", r.by)
	call.Later()
	in := codeIn{sess: r.sess, code: logx.Secret(code), claude: r.claude, clk: m.c.Clock(), creds: credentialsPath(m.c.Layout()),
		backup: r.backup, data: r.data, hadFile: r.hadFile, beforeValid: r.beforeValid, before: r.before, readFirst: m.asked}
	m.asked = false
	core.Go(m.c, "login.renew_code", codeWorkerTimeout, in, doCode, func(out codeOut, err error) {
		if err != nil {
			out = codeOut{outcome: "unknown", why: "the renewal's end could not be awaited", readErr: err}
		}
		m.finished(call, r, out)
	})
}

// doCode is the code worker: the code handed on, the login read again, and
// the old login file put back when the renewal failed and overwrote it.
func doCode(ctx context.Context, in codeIn) (codeOut, error) {
	out := codeOut{outcome: "failed"}
	if in.readFirst {
		began := in.clk.Now()
		a, err := in.claude.Login(ctx)
		out.first = loginRead(began, a, err)
		out.was = accountOf(a)
	}
	res, lerr := in.sess.Code(ctx, in.code)
	out.result = res
	switch {
	case lerr == nil:
		out.why = "Claude Code's login ended normally"
	case errors.Is(lerr, claudecli.ErrNoEnd):
		out.why = "Claude Code's login did not end in time after the code"
	default:
		out.why = "Claude Code's login did not succeed (the code may be wrong or expired)"
	}
	out.began = in.clk.Now()
	out.readLogin(ctx, in)
	if out.readErr != nil {
		// Not judged: the copy stays for the next read to settle.
		out.outcome = "unknown"
		return out, nil
	}
	valid := out.auth.Valid()
	if (lerr == nil || errors.Is(lerr, claudecli.ErrNoEnd)) && renewedBy(in, out.auth) {
		out.outcome = "renewed"
		if in.backup != "" {
			_ = os.Remove(in.backup)
		}
		return out, nil
	}
	if lerr == nil {
		if valid {
			out.why += ", but the login's end did not move later"
		} else {
			out.why += ", but the login is not a claude.ai login Remote Control accepts"
		}
	}
	if in.hadFile && needsRestore(valid, in.creds) {
		if out.putErr = putBack(in.creds, in.data); out.putErr == nil {
			out.restored = true
			if again := (codeOut{}); again.readLogin(ctx, in) == nil {
				out.auth, out.text = again.auth, again.text
			}
		}
	}
	if out.putErr == nil && in.backup != "" {
		_ = os.Remove(in.backup)
	}
	return out, nil
}

// readLogin reads the login with its window at the renewal's end.
func (out *codeOut) readLogin(ctx context.Context, in codeIn) error {
	if out.auth, out.readErr = in.claude.Login(ctx); out.readErr == nil {
		out.auth, out.text = window(ctx, in.claude, in.before, true, out.auth)
		out.readErr = ctx.Err()
	}
	return out.readErr
}

// renewedBy: the login changed in the renewal: a valid claude.ai login of whose
// two ends one is later than before (or there was no valid login before), and
// for a file login a changed file. Claude Code gives the earlier end to the
// day, so a second renewal on one day moves the later one only.
func renewedBy(in codeIn, a claudecli.Auth) bool {
	if !a.Valid() {
		return false
	}
	if in.hadFile {
		cur, ok, err := fsx.ReadIfExists(in.creds)
		if err != nil || !ok || string(cur) == string(in.data) {
			return false
		}
	}
	if !in.beforeValid || in.before.Earlier == nil {
		return true
	}
	later := func(now, before *time.Time) bool { return now != nil && before != nil && now.After(*before) }
	return later(a.Earlier, in.before.Earlier) || later(a.Later, in.before.Later)
}

// finished ends the renewal: the login judged by the read at its end, and
// after a success every running service of its account restarts once when idle.
func (m *Module) finished(call *core.Call, r *renewal, out codeOut) {
	m.end(r)
	defer m.readAsked()
	before := m.last
	if out.first.Worked {
		m.c.Notify(core.NotifyLoginRead, out.first)
		if out.was != (account{}) {
			before = out.was
		}
	}
	if out.readErr == nil {
		m.judge(out.auth, out.text)
	} else {
		m.settle = true
		m.arm(coredecl.RecheckInterval)
	}
	last := loginRead(out.began, out.auth, out.readErr)
	if before.differs(m.last) {
		// What was started since the read before the code, or where that failed, may
		// run under either account.
		last.Organization = ""
	}
	m.c.Notify(core.NotifyLoginRead, last)
	reply := CodeReply{Outcome: out.outcome, Renewed: out.outcome == "renewed"}
	switch out.outcome {
	case "renewed":
		m.endReminder()
		restarting, left := m.restartAll(before)
		m.c.Log().Info("login.renew", "the login is renewed", "by", r.by, "restarts", len(restarting), "left", len(left))
		reply.Text = fmt.Sprintf("Renewal done: the login ends between %s and %s.", windowText(out.auth.Earlier), windowText(out.auth.Later))
		if len(left) > 0 {
			reply.Text += fmt.Sprintf(" It is another account, not yet used in %s, where no service was restarted; run '%s' to use it there.",
				strings.Join(left, ", "), restartCommand(left))
		} else if len(restarting) == 0 {
			reply.Text += " No running service needs a restart."
		}
		if len(restarting) > 0 {
			reply.Text += fmt.Sprintf(" Each service (%s) restarts once, when it is idle, to take the new login; no session is interrupted.",
				strings.Join(restarting, ", "))
		}
	case "unknown":
		m.c.Log().Warn("login.renew", "renewal_unjudged", "the login could not be read at the renewal's end; the next read settles it", "by", r.by)
		reply.Text = fmt.Sprintf("The renewal's result is not known yet: %s, but the login could not be read. "+
			"Nothing was restarted; see nestbox status for the login's state. You can start again at once.", out.why)
	default:
		m.c.Log().Info("login.renew", "the renewal failed", "by", r.by, "put_back", out.restored,
			"exit", out.result.ExitCode, "seconds", int(out.result.Took.Seconds()), "lines", out.result.Lines)
		reply.Text = fmt.Sprintf("The renewal did not succeed: %s.", out.why)
		switch {
		case out.putErr != nil:
			reply.Text += " The earlier login was overwritten and putting it back failed; the next read tries again."
			m.settle = true
		case out.restored:
			reply.Text += " The earlier login is kept: its file was put back."
		case out.auth.Valid():
			reply.Text += " The earlier login is still valid and in use."
		case r.keychain:
			reply.Text += " This host keeps its login in the macOS keychain, which cannot be copied first; see nestbox status for the login's state."
		}
		reply.Text += " Services were left alone. You can start a new renewal at once."
	}
	switch {
	case !reply.Renewed:
		call.Fail(refuse("renewal_"+out.outcome, "%s", reply.Text))
	case call.Tool != "":
		call.Reply(reply.Text)
	default:
		call.Reply(reply)
	}
}

// restartAll orders a restart (reason renewal) of every folder whose service
// runs, carried out once it is idle; a service that starts later starts with
// the new login anyway. One that was started under another account than the new
// login's is left as it is: before is the account in use before the renewal, which
// a service runs under of which nothing else is known.
func (m *Module) restartAll(before account) (restarting, left []string) {
	f := m.c.Facts()
	for _, folder := range f.Folders() {
		if p, ok := m.c.Servers().State(folder); !ok || p.PID == 0 {
			continue
		}
		under := account{org: f.StartedUnder(ipc.Folder(folder))}
		if under.org == "" || under.org == before.org {
			under = before
		}
		if under.differs(m.last) {
			left = append(left, folder)
			continue
		}
		m.c.Services().WhenIdle(ipc.Folder(folder), whenidle.Action{Kind: whenidle.Restart, Reason: reasonRenewal})
		restarting = append(restarting, folder)
	}
	return restarting, left
}

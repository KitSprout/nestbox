package login_test

import (
	"errors"
	"fmt"
	"nestbox/internal/core/records"
	"nestbox/internal/logx"
	"nestbox/internal/textfmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/claudecli"
	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/jobs"
	"nestbox/internal/core/whenidle"
	"nestbox/internal/coretest"
	"nestbox/internal/fsx"
	"nestbox/internal/ipc"
	"nestbox/internal/login"
	"nestbox/internal/store"
	"nestbox/internal/switchlog"
)

const theCode = "c0de-SECRET-4711"

func TestStatusListsTheOneLoginWithBothEndsOfItsWindow(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	r := f.status()
	if len(r.Logins) != 1 {
		t.Fatalf("logins %+v", r.Logins)
	}
	e := r.Logins[0]
	if e.State != login.StateValid || e.Expires.Earlier != rfc(earlier) || e.Expires.Later != rfc(earlier.Add(48*time.Hour)) ||
		e.ObservedAt == nil || e.AccountChanged {
		t.Fatalf("entry %+v", e)
	}
	inStatus := func() map[string]any {
		rows, _ := f.w.c.Status().Host["logins"].Value.([]map[string]any)
		if len(rows) != 1 {
			t.Fatalf("host.logins %+v", f.w.c.Status().Host["logins"])
		}
		return rows[0]
	}
	if r := inStatus(); r["login"] != "default" || r["state"] != login.StateValid {
		t.Fatalf("host.logins %+v", r)
	}
	// An unreadable window is unknown, and the login is judged by whether
	// it works.
	f.writeLogin(credFile{LoggedIn: true, Method: claudecli.MethodClaudeAI, Email: "acct1"})
	f.h.Advance(time.Hour)
	e = f.status().Logins[0]
	if e.State != login.StateValid || e.Expires.Earlier != login.StateUnknown || e.Expires.Later != login.StateUnknown {
		t.Fatalf("entry %+v", e)
	}
}

func TestBeforeAnyReadTheLoginIsUnknownAndTheFactUnset(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.cl.mu.Lock()
	f.cl.readErr = errors.New("keychain locked")
	f.cl.mu.Unlock()
	// A new data location: nothing recorded, every read fails.
	g := &fixture{t: t, w: &world{}, cl: f.cl}
	g.h = coretest.New(t, coretest.Options{}, g.w, &fresh{cl: f.cl})
	if e := g.status().Logins[0]; e.State != login.StateUnknown || e.ObservedAt != nil {
		t.Fatalf("entry %+v", e)
	}
	if _, known := g.h.W.Facts().Login(); known {
		t.Fatal("the login fact is set without a read")
	}
}

func TestOneReminderOpensAndIsUpdatedAtEachRemindDayAndClosesWhenRenewed(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.jump(earlier.Add(-7*24*time.Hour - time.Minute))
	if len(f.h.EventsOf("login_expiring")) != 0 {
		t.Fatal("a reminder before the first remind day")
	}
	for _, days := range []string{"7", "3", "1"} {
		d := map[string]time.Duration{"7": 7, "3": 3, "1": 1}[days]
		f.jump(earlier.Add(-d * 24 * time.Hour))
		ev := f.h.EventsOf("login_expiring")
		if len(ev) != 1 || ev[0].Fields["days"] != days || ev[0].Fields["host"] != "box" ||
			ev[0].Fields["earlier"] != rfc(earlier) || !strings.Contains(ev[0].What, textfmt.Time(earlier, time.Local)) ||
			!strings.Contains(ev[0].ToDo, "nestbox login renew") {
			t.Fatalf("at %s days: events %+v", days, ev)
		}
	}
	// Renewed by hand: the next read finds a later end and closes it.
	f.writeLogin(credFile{LoggedIn: true, Method: claudecli.MethodClaudeAI, Earlier: rfc(earlier.Add(27 * 24 * time.Hour)),
		Later: rfc(earlier.Add(28 * 24 * time.Hour)), Email: "acct1", Token: "t2"})
	f.h.Advance(time.Hour)
	if len(f.open("login_expiring")) != 0 {
		t.Fatal("the reminder stays after a renewal")
	}
}

func TestWhereAnotherRemindsOfTheLoginsEndNestboxDoesNot(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.reminder = "Claude Code"
	f.jump(earlier.Add(-7 * 24 * time.Hour))
	f.jump(earlier.Add(-3 * 24 * time.Hour))
	if n := len(f.h.EventsOf("login_expiring")); n != 0 {
		t.Fatalf("%d reminders beside the other's", n)
	}
	if r := f.status(); len(r.Logins) != 1 || r.Logins[0].State != login.StateValid || r.Logins[0].Expires.Earlier != rfc(earlier) {
		t.Errorf("the login is known no longer: %+v", r)
	}
	f.reminder = ""
	f.h.Advance(time.Hour)
	if ev := f.open("login_expiring"); len(ev) != 1 || ev[0].Fields["days"] != "3" {
		t.Fatalf("nestbox's own again: %+v", ev)
	}
	f.reminder = "Claude Code"
	f.h.Advance(time.Hour)
	if n := len(f.open("login_expiring")); n != 0 {
		t.Errorf("%d reminders open that the other gives now", n)
	}
	f.reminder = ""
	f.h.Advance(time.Hour)
	if n := len(f.open("login_expiring")); n != 1 {
		t.Fatalf("%d reminders open on the same day once they are nestbox's again", n)
	}
	// A warden that did not give the reminder itself closes it too, whatever the login is.
	f.writeLogin(credFile{LoggedIn: false})
	f.reminder = "Claude Code"
	f.h.Restart()
	if n := len(f.open("login_expiring")); n != 0 {
		t.Errorf("%d reminders open after a restart", n)
	}
}

func TestAnUnreadableEndGivesNoReminderAndAnEventOnlyWhenTheLoginFails(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.writeLogin(credFile{LoggedIn: true, Method: claudecli.MethodClaudeAI, Email: "acct1"})
	f.h.Advance(time.Hour)
	f.jump(earlier.Add(-2 * 24 * time.Hour))
	f.jump(earlier.Add(3 * 24 * time.Hour))
	if len(f.h.EventsOf("login_expiring")) != 0 || len(f.h.EventsOf("login_invalid")) != 0 {
		t.Fatalf("events %+v", f.h.Events(true))
	}
	f.writeLogin(credFile{LoggedIn: false})
	f.h.Advance(time.Hour)
	if len(f.open("login_invalid")) != 1 {
		t.Fatalf("events %+v", f.h.Events(true))
	}
}

// renew runs a renewal from a session in folder a with the code.
func (f *fixture) renew(onCode func(string) error) (start, end string) {
	f.t.Helper()
	f.cl.mu.Lock()
	f.cl.onCode = onCode
	f.cl.mu.Unlock()
	start = f.toolText(f.h.Tool("a", "session-1", login.OpRenewStart, map[string]any{}))
	end = f.toolText(f.h.Tool("a", "session-1", login.OpRenewCode, map[string]any{"code": theCode}))
	return start, end
}

func TestARenewalInASessionMovesTheEndLaterAndRestartsServicesOnlyWhenIdle(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	f.w.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder("a"), true)) // a session is running in a
	pidA := f.service("a").PID
	if pidA == 0 {
		t.Fatal("folder a's service does not run")
	}
	later := earlier.Add(27 * 24 * time.Hour)
	start, end := f.renew(func(code string) error {
		if code != theCode {
			return claudecli.ErrLoginFailed
		}
		f.writeLogin(credFile{LoggedIn: true, Method: claudecli.MethodClaudeAI, Earlier: rfc(later), Later: rfc(later.Add(time.Hour)),
			Email: "acct1", Token: "t2"})
		return nil
	})
	if !strings.Contains(start, "https://claude.ai/oauth/authorize") || !strings.Contains(start, login.OpRenewCode) {
		t.Fatalf("start reply %q", start)
	}
	if !strings.Contains(end, "Renewal done") || !strings.Contains(end, rfc(later)) {
		t.Fatalf("end reply %q", end)
	}
	if e := f.status().Logins[0]; e.Expires.Earlier != rfc(later) {
		t.Fatalf("entry %+v", e)
	}
	// Nothing is interrupted: the busy folder's restart waits.
	if f.service("a").PID != pidA {
		t.Fatal("the busy folder's service was restarted")
	}
	waits := f.h.W.Waits(ipc.Folder("a"))
	if len(waits) != 1 || waits[0].Kind != whenidle.Restart || waits[0].Reason != "renewal" {
		t.Fatalf("waits %+v", waits)
	}
	f.w.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder("a"), false))
	f.h.Settle()
	if f.service("a").PID == pidA {
		t.Fatal("the folder was not restarted once idle")
	}
	// No copy is left, and the lock is free.
	if left, _ := filepath.Glob(filepath.Join(f.h.Layout.Secrets(), "login-backup-*")); len(left) != 0 {
		t.Fatalf("copies left: %v", left)
	}
	release, err := fsx.TryLock(f.h.Layout.RenewLock())
	if err != nil {
		t.Fatalf("lock after the renewal: %v", err)
	}
	release()
}

func TestAWrongCodeFailsAndTheOldLoginStaysInUse(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	before, _ := os.ReadFile(f.cl.creds)
	pid := f.service("a").PID
	_, end := f.renew(func(string) error {
		// The login command overwrote the file before it failed.
		f.writeLogin(credFile{LoggedIn: false})
		return claudecli.ErrLoginFailed
	})
	if !strings.Contains(end, "did not succeed") || !strings.Contains(end, "put back") || !strings.Contains(end, "new renewal at once") {
		t.Fatalf("end reply %q", end)
	}
	if now, _ := os.ReadFile(f.cl.creds); string(now) != string(before) {
		t.Fatal("the old login file was not put back")
	}
	if valid, known := f.h.W.Facts().Login(); !valid || !known {
		t.Fatal("the login fact is not valid after a failed renewal")
	}
	if len(f.loginHolds()) != 0 || len(f.h.W.Waits(ipc.Folder("a"))) != 0 || f.service("a").PID != pid {
		t.Fatal("a failed renewal touched the services")
	}
	// One log line says how the login command ended: exit code, seconds from
	// the code to its end, line count.
	var recs []logx.Record
	for _, r := range f.h.Logs.Find("", "login.renew", "", "") {
		if r.Msg == "the renewal failed" {
			recs = append(recs, r)
		}
	}
	if len(recs) != 1 {
		t.Fatalf("failure log lines %d", len(recs))
	}
	if a := attrsText(recs[0].Attrs); !strings.Contains(a, "exit=1 ") || !strings.Contains(a, "seconds=3 ") ||
		!strings.Contains(a, "lines=4 ") {
		t.Fatalf("failure log line %s", a)
	}
	// A new renewal can start at once.
	if r := f.h.Tool("a", "session-1", login.OpRenewStart, map[string]any{}); !r.OK {
		t.Fatalf("a new renewal was refused: %+v", r.Error)
	}
}

func TestTheCodeIsWrittenNowhere(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	f.renew(func(string) error { return claudecli.ErrLoginFailed })
	f.h.Tool("a", "session-1", login.OpRenewStart, map[string]any{})
	f.h.Tool("a", "session-2", login.OpRenewCode, map[string]any{"code": theCode}) // not the starter's
	f.h.Tool("a", "session-1", login.OpRenewCode, map[string]any{"code": theCode + " x"})
	for _, r := range f.h.Logs.Records() {
		if strings.Contains(r.Msg+r.Err, "SECRET") || strings.Contains(attrsText(r.Attrs), "SECRET") {
			t.Fatalf("the code is in a log record: %+v", r)
		}
	}
	for _, e := range f.h.Events(true) {
		if strings.Contains(e.What+e.ToDo, "SECRET") {
			t.Fatalf("the code is in an event: %+v", e)
		}
	}
}

func TestOnlyTheSessionThatStartedARenewalGivesItsCodeAndOneRunsAtATime(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	if r := f.h.Tool("a", "session-1", login.OpRenewStart, map[string]any{}); !r.OK {
		t.Fatal(r.Error)
	}
	if r := f.h.Tool("a", "session-2", login.OpRenewStart, map[string]any{}); r.OK || r.Error.Code != "renewal_in_progress" ||
		!strings.Contains(r.Error.Message, "begun by box/a/1 at") {
		t.Fatalf("a second renewal: %+v", r)
	}
	if r := f.h.Call(coretest.Terminal(), true, login.OpRenewStart, nil); r.OK {
		t.Fatal("a terminal's renewal started beside a session's")
	}
	if r := f.h.Tool("a", "session-2", login.OpRenewCode, map[string]any{"code": theCode}); r.OK || r.Error.Code != "not_yours" ||
		!strings.Contains(r.Error.Message, "begun by box/a/1,") {
		t.Fatalf("another session's code: %+v", r)
	}
	// Another process cannot take the lock meanwhile; a usage read sees it.
	if _, err := fsx.TryLock(f.h.Layout.RenewLock()); !errors.Is(err, fsx.ErrLocked) {
		t.Fatalf("lock during a renewal: %v", err)
	}
	// The starter may start again: a fresh URL, the first command ended.
	if r := f.h.Tool("a", "session-1", login.OpRenewStart, map[string]any{}); !r.OK {
		t.Fatal(r.Error)
	}
	f.h.Settle()
	if f.cl.closed != 1 {
		t.Fatalf("login commands ended: %d", f.cl.closed)
	}
}

func TestARenewalWaitingForItsCodeKeepsServicesFromRestartingAtOnce(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	if core.JobRuns(f.w.c, jobs.LoginRenewal) {
		t.Fatal("blocked before any renewal")
	}
	f.h.Tool("a", "session-1", login.OpRenewStart, map[string]any{})
	if !core.JobRuns(f.w.c, jobs.LoginRenewal) {
		t.Fatal("a renewal waiting for its code does not block")
	}
	f.h.Advance(15 * time.Minute)
	if core.JobRuns(f.w.c, jobs.LoginRenewal) {
		t.Fatal("still blocked after the renewal ended")
	}
}

func TestARenewalWithNoCodeIsCancelledAfterTheWaitAndKeepsTheOldLogin(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	before, _ := os.ReadFile(f.cl.creds)
	f.h.Tool("a", "session-1", login.OpRenewStart, map[string]any{})
	if left, _ := filepath.Glob(filepath.Join(f.h.Layout.Secrets(), "login-backup-*")); len(left) != 1 {
		t.Fatalf("copies: %v", left)
	}
	f.h.Advance(15 * time.Minute)
	if f.renewing() || f.cl.closed != 1 {
		t.Fatalf("renewing %v, closed %d", f.renewing(), f.cl.closed)
	}
	if left, _ := filepath.Glob(filepath.Join(f.h.Layout.Secrets(), "login-backup-*")); len(left) != 0 {
		t.Fatalf("copies left: %v", left)
	}
	if now, _ := os.ReadFile(f.cl.creds); string(now) != string(before) {
		t.Fatal("the login changed")
	}
	if r := f.h.Tool("a", "session-1", login.OpRenewCode, map[string]any{"code": theCode}); r.OK || r.Error.Code != "no_renewal" {
		t.Fatalf("a late code: %+v", r)
	}
}

func TestARenewalStartWaitsForAUsageReadUnderWay(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	f.w.jobs.Set(jobs.UsageRead, true)
	f.h.Settle()
	// The tool call is answered only once the read ended.
	resp := f.callAsync(coretest.ToolOf("a", "session-1"), login.OpRenewStart)
	if resp.got {
		t.Fatal("the renewal began while a usage read ran")
	}
	if left, _ := filepath.Glob(filepath.Join(f.h.Layout.Secrets(), "login-backup-*")); len(left) != 0 {
		t.Fatal("the login was copied while a usage read ran")
	}
	f.w.jobs.Set(jobs.UsageRead, false)
	f.h.Settle()
	if !resp.got || !resp.r.OK {
		t.Fatalf("after the read: %+v", resp.r)
	}
}

func TestARenewalAskedForDuringASwitchWaitsForItsEnd(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	j := &switchlog.Journal{ID: "sw-1", Caller: switchlog.CallerUpdate, Kind: switchlog.KindRolling, From: "0.9.0", To: "1.0.0"}
	j.Begin(switchlog.StageStart, f.h.Clock.Now())
	f.w.jobs.Set(jobs.UsageRead, true)
	f.h.Settle()
	before := f.callAsync(coretest.ToolOf("a", "session-1"), login.OpRenewStart) // it waits for the usage read
	f.h.SwitchGoesTo(j)
	f.w.jobs.Set(jobs.UsageRead, false)
	f.h.Settle()
	if !before.got || before.r.WaitingFor != "switch" {
		t.Errorf("one that waited for a usage read: %+v", before.r)
	}
	if r := f.h.Tool("a", "session-1", login.OpRenewStart, map[string]any{}); !r.OK || r.WaitingFor != "switch" {
		t.Errorf("during the switch: %+v", r)
	}
	if left, _ := filepath.Glob(filepath.Join(f.h.Layout.Secrets(), "login-backup-*")); len(left) != 0 {
		t.Error("a renewal began during the switch")
	}
	j.End(switchlog.OutcomeDone, "", "", f.h.Clock.Now())
	f.h.SwitchGoesTo(j)
	if r := f.h.Tool("a", "session-1", login.OpRenewStart, map[string]any{}); !r.OK || r.WaitingFor != "" {
		t.Errorf("after it: %+v", r)
	}
}

func TestTheKeychainLoginIsSaidBeforeRenewing(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	os.Remove(f.cl.creds)
	f.cl.mu.Lock()
	f.cl.keychain = &claudecli.Auth{LoggedIn: true, Method: claudecli.MethodClaudeAI, Earlier: &earlier}
	f.cl.mu.Unlock()
	f.h.Advance(time.Hour)
	start := f.toolText(f.h.Tool("a", "session-1", login.OpRenewStart, map[string]any{}))
	if !strings.Contains(start, "keychain") {
		t.Fatalf("start reply %q", start)
	}
}

func TestAnInvalidLoginHoldsEveryServiceWithOneEventAndEveryFolderReturnsOnceValid(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	f.writeLogin(credFile{LoggedIn: false})
	f.h.Advance(time.Hour)
	holds := f.loginHolds()
	if !holds[core.EntryFolder] || !holds["a"] {
		t.Fatalf("holds %v", holds)
	}
	if valid, known := f.h.W.Facts().Login(); valid || !known {
		t.Fatal("the login fact is not invalid")
	}
	ev := f.open("login_invalid")
	if len(ev) != 1 || ev[0].Fields["host"] != "box" || ev[0].Folder != "" {
		t.Fatalf("events %+v", ev)
	}
	// A crashed service is not started again while held: no spinning.
	f.h.Keeper.Exit("a", 1)
	f.h.Advance(10 * time.Minute)
	if p := f.service("a"); p.State != ipc.StateHeld {
		t.Fatalf("service %+v", p)
	}
	if n := len(f.h.EventsOf("login_invalid")); n != 1 {
		t.Fatalf("%d login_invalid events", n)
	}
	// The user logs in at the host: within a minute every folder runs.
	f.writeLogin(credFile{LoggedIn: true, Method: claudecli.MethodClaudeAI, Earlier: rfc(earlier.Add(30 * 24 * time.Hour)),
		Email: "acct1", Token: "t3"})
	f.h.Advance(time.Minute)
	if len(f.loginHolds()) != 0 || len(f.open("login_invalid")) != 0 {
		t.Fatalf("holds %v events %+v", f.loginHolds(), f.open("login_invalid"))
	}
	if p := f.service("a"); p.State != ipc.StateRunning {
		t.Fatalf("service %+v", p)
	}
}

func TestANonClaudeAILoginIsInvalid(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.writeLogin(credFile{LoggedIn: true, Method: "api_key"})
	f.h.Advance(time.Hour)
	if f.status().Logins[0].State != login.StateInvalid || !f.loginHolds()[core.EntryFolder] {
		t.Fatal("an API key login is not invalid")
	}
}

func TestAFailedReadIsNotAnInvalidLoginAndIsRetriedEveryMinute(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	n := f.cl.readCount()
	f.cl.mu.Lock()
	f.cl.readErr = errors.New("timed out")
	f.cl.mu.Unlock()
	f.h.Advance(time.Hour + 3*time.Minute)
	if f.status().Logins[0].State != login.StateValid || len(f.loginHolds()) != 0 {
		t.Fatal("a failed read changed the state")
	}
	if got := f.cl.readCount() - n; got != 4 {
		t.Fatalf("%d reads in the hour and three minutes after", got)
	}
	if len(f.h.Logs.Find(login.Name, "login.read", "read_failed", "")) == 0 {
		t.Fatal("no log line for the failed read")
	}
}

func TestAServicesLoginErrorOrATurnsAuthenticationErrorReadsAtOnce(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	n := f.cl.readCount()
	f.w.c.Notify(core.NotifyLoginCheck, core.LoginCheck{Folder: "a", Reason: "login_invalid"})
	f.h.Settle()
	f.h.Signal("a", "session-1", "StopFailure", map[string]string{"error": "authentication_failed"})
	f.h.Signal("a", "session-1", "StopFailure", map[string]string{"error": "rate_limit"})
	if got := f.cl.readCount() - n; got != 2 {
		t.Fatalf("%d reads", got)
	}
}

func TestAnotherAccountOpensAccountChangedHoldsNothingAndTheAcknowledgementRecordsIt(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	f.writeLogin(credFile{LoggedIn: true, Method: claudecli.MethodClaudeAI, Earlier: rfc(earlier), Email: "acct2"})
	f.w.c.Notify(core.NotifyLoginCheck, core.LoginCheck{Folder: "a", Reason: "account_changed"})
	f.h.Settle()
	ev := f.open("account_changed")
	if len(ev) != 1 || len(f.loginHolds()) != 0 || !f.status().Logins[0].AccountChanged {
		t.Fatalf("events %+v holds %v", ev, f.loginHolds())
	}
	if err := f.h.W.Events().Ack(t.Context(), ev[0].ID, "terminal"); err != nil {
		t.Fatal(err)
	}
	// The acknowledgement's notification records the account at once,
	// without waiting for the next read.
	f.w.c.Notify(core.NotifyEventAcknowledged, core.EventAcknowledged{ID: ev[0].ID, Code: "account_changed"})
	f.h.Settle()
	if f.status().Logins[0].AccountChanged || len(f.open("account_changed")) != 0 {
		t.Fatal("the acknowledgement did not record the new account")
	}
	f.h.Advance(time.Hour)
	// The new account is the recorded one now: it stays quiet, also after
	// a warden restart.
	f.h.Restart()
	f.h.Advance(time.Hour)
	if n := len(f.h.EventsOf("account_changed")); n != 1 || f.status().Logins[0].AccountChanged {
		t.Fatalf("%d account_changed events", n)
	}
}

// Each change of the account is a matter of its own: once one is acknowledged,
// the next opens an event again.
func TestAnAccountChangeAfterAnAcknowledgedOneOpensAnEventAgain(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	change := func(account string) {
		t.Helper()
		f.writeLogin(credFile{LoggedIn: true, Method: claudecli.MethodClaudeAI, Earlier: rfc(earlier), Email: account})
		f.w.c.Notify(core.NotifyLoginCheck, core.LoginCheck{Folder: "a", Reason: "account_changed"})
		f.h.Settle()
	}
	change("acct2")
	ev := f.open("account_changed")
	if len(ev) != 1 {
		t.Fatalf("the first change: %d open events", len(ev))
	}
	if err := f.h.W.Events().Ack(t.Context(), ev[0].ID, "terminal"); err != nil {
		t.Fatal(err)
	}
	f.w.c.Notify(core.NotifyEventAcknowledged, core.EventAcknowledged{ID: ev[0].ID, Code: "account_changed"})
	f.h.Settle()
	change("acct3")
	if n := len(f.open("account_changed")); n != 1 || !f.status().Logins[0].AccountChanged {
		t.Fatalf("the second change: %d open events", n)
	}
}

func TestAFolderAddedWhileTheLoginIsValidNeedsNoNewLoginAndOneAddedWhileInvalidIsHeld(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.w.add("b")
	f.h.Settle()
	if p := f.service("b"); p.State != ipc.StateRunning || len(f.loginHolds()) != 0 {
		t.Fatalf("service %+v holds %v", p, f.loginHolds())
	}
	f.writeLogin(credFile{LoggedIn: false})
	f.h.Advance(time.Hour)
	f.w.add("c")
	f.h.Settle()
	if !f.loginHolds()["c"] {
		t.Fatal("a folder added while the login is invalid is not held")
	}
}

func TestAfterAWardenRestartTheRecordedStateHoldsUntilTheFirstRead(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	f.writeLogin(credFile{LoggedIn: false})
	f.h.Advance(time.Hour)
	f.cl.mu.Lock()
	f.cl.readErr = errors.New("timed out") // the new warden cannot read at first
	f.cl.mu.Unlock()
	f.h.Restart()
	if valid, known := f.h.W.Facts().Login(); valid || !known || !f.loginHolds()["a"] {
		t.Fatal("the recorded invalid login was not taken up")
	}
	if e := f.status().Logins[0]; e.State != login.StateInvalid {
		t.Fatalf("entry %+v", e)
	}
	f.cl.mu.Lock()
	f.cl.readErr = nil
	f.cl.mu.Unlock()
	f.writeLogin(credFile{LoggedIn: true, Method: claudecli.MethodClaudeAI, Earlier: rfc(earlier.Add(30 * 24 * time.Hour)), Email: "acct1"})
	f.h.Advance(time.Minute)
	if len(f.loginHolds()) != 0 || len(f.open("login_invalid")) != 0 {
		t.Fatal("the holds stay after the login is valid again")
	}
	// A valid login stays valid across a restart, with no hold.
	f.h.Restart()
	if valid, known := f.h.W.Facts().Login(); !valid || !known || len(f.loginHolds()) != 0 {
		t.Fatal("the valid login was not taken up after the restart")
	}
}

func TestAWardenRestartDuringARenewalPutsTheOldLoginBackWhenItWasOverwritten(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	before, _ := os.ReadFile(f.cl.creds)
	f.h.Tool("a", "session-1", login.OpRenewStart, map[string]any{})
	// The warden stops in the middle; the login command had overwritten
	// the file.
	f.writeLogin(credFile{LoggedIn: false})
	f.h.Restart()
	if now, _ := os.ReadFile(f.cl.creds); string(now) != string(before) {
		t.Fatal("the old login was not put back")
	}
	if left, _ := filepath.Glob(filepath.Join(f.h.Layout.Secrets(), "login-backup-*")); len(left) != 0 {
		t.Fatalf("copies left: %v", left)
	}
	if f.status().Logins[0].State != login.StateValid || len(f.loginHolds()) != 0 {
		t.Fatal("the login is not valid after the restart")
	}
	// A renewal that left a valid login (a successful one) is left alone.
	f.h.Tool("a", "session-1", login.OpRenewStart, map[string]any{})
	f.writeLogin(credFile{LoggedIn: true, Method: claudecli.MethodClaudeAI, Earlier: rfc(earlier.Add(time.Hour * 24 * 27)), Email: "acct1", Token: "new"})
	newer, _ := os.ReadFile(f.cl.creds)
	f.h.Restart()
	if now, _ := os.ReadFile(f.cl.creds); string(now) != string(newer) {
		t.Fatal("a valid new login was replaced")
	}
}

func TestATerminalRenewalTakesTheCodeFromTheTerminal(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.cl.mu.Lock()
	f.cl.onCode = func(string) error {
		f.writeLogin(credFile{LoggedIn: true, Method: claudecli.MethodClaudeAI, Earlier: rfc(earlier.Add(27 * 24 * time.Hour)), Email: "acct1", Token: "x"})
		return nil
	}
	f.cl.mu.Unlock()
	var s login.StartReply
	f.h.Decode(f.h.Call(coretest.Terminal(), true, login.OpRenewStart, nil), &s)
	if s.URL == "" || s.CodeOp != login.OpRenewCode {
		t.Fatalf("start %+v", s)
	}
	if r := f.h.Tool(core.EntryFolder, "session-1", login.OpRenewCode, map[string]any{"code": theCode}); r.OK {
		t.Fatal("a session gave the terminal's code")
	}
	var c login.CodeReply
	f.h.Decode(f.h.Call(coretest.Terminal(), true, login.OpRenewCode, login.CodeArgs{Code: theCode}), &c)
	if !c.Renewed {
		t.Fatalf("end %+v", c)
	}
	// A command without a real terminal may not renew.
	if r := f.h.Call(coretest.Other(), false, login.OpRenewStart, nil); r.OK {
		t.Fatal("a caller without a terminal started a renewal")
	}
}

func TestNoURLKeepsTheOldLoginAndFreesTheLock(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	f.cl.mu.Lock()
	f.cl.noURL = claudecli.ErrNoURL
	f.cl.mu.Unlock()
	r := f.h.Tool("a", "session-1", login.OpRenewStart, map[string]any{})
	if r.OK || !strings.Contains(r.Error.Message, "not touched") {
		t.Fatalf("reply %+v", r)
	}
	if left, _ := filepath.Glob(filepath.Join(f.h.Layout.Secrets(), "login-backup-*")); len(left) != 0 {
		t.Fatalf("copies left: %v", left)
	}
	release, err := fsx.TryLock(f.h.Layout.RenewLock())
	if err != nil {
		t.Fatal(err)
	}
	release()
}

func TestACodeNotGivenEndsATerminalRenewalAtOnceAndFreesTheLock(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	before, _ := os.ReadFile(f.cl.creds)
	var s login.StartReply
	f.h.Decode(f.h.Call(coretest.Terminal(), true, login.OpRenewStart, nil), &s)
	if s.CancelOp != login.OpRenewCancel {
		t.Fatalf("start %+v", s)
	}
	if r := f.h.Tool(core.EntryFolder, "session-1", login.OpRenewStart, map[string]any{}); r.OK {
		t.Fatal("a session renewed while the terminal's renewal waited")
	}
	if r := f.h.Tool(core.EntryFolder, "session-1", login.OpRenewCancel, map[string]any{}); r.OK {
		t.Fatal("a session ended the terminal's renewal")
	}
	if r := f.h.Call(coretest.Terminal(), true, login.OpRenewCancel, nil); !r.OK {
		t.Fatalf("cancel refused: %+v", r)
	}
	if f.renewing() || f.cl.closed != 1 {
		t.Fatalf("renewing %v, closed %d", f.renewing(), f.cl.closed)
	}
	if now, _ := os.ReadFile(f.cl.creds); string(now) != string(before) {
		t.Fatal("the login changed")
	}
	if r := f.h.Tool(core.EntryFolder, "session-1", login.OpRenewStart, map[string]any{}); !r.OK {
		t.Fatalf("the lock was not freed: %+v", r)
	}
}

func TestARenewalThatMovedNeitherEndOfTheLoginLaterIsNotJudgedRenewed(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	_, end := f.renew(func(string) error {
		// A valid login again, but it ends when it did: a token refresh, not a
		// renewal.
		f.writeLogin(credFile{LoggedIn: true, Method: claudecli.MethodClaudeAI, Earlier: rfc(earlier), Later: rfc(earlier.Add(48 * time.Hour)),
			Email: "acct1", Token: "t2"})
		return nil
	})
	if strings.Contains(end, "Renewal done") || len(f.h.W.Waits(ipc.Folder("a"))) != 0 {
		t.Fatalf("end reply %q waits %+v", end, f.h.W.Waits(ipc.Folder("a")))
	}
}

// Claude Code gives the earlier end to the day, so a second renewal on one
// day moves only the later end.
func TestARenewalThatMovedOnlyTheLaterEndOfTheLoginIsJudgedRenewed(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	pid := f.service("a").PID
	_, end := f.renew(func(string) error {
		f.writeLogin(credFile{LoggedIn: true, Method: claudecli.MethodClaudeAI, Earlier: rfc(earlier), Later: rfc(earlier.Add(49 * time.Hour)),
			Email: "acct1", Token: "t2"})
		return nil
	})
	f.h.Settle()
	if !strings.Contains(end, "Renewal done") || f.service("a").PID == pid {
		t.Fatalf("end reply %q; the service is %d, was %d", end, f.service("a").PID, pid)
	}
}

func TestTheFirstLoginNeedingTheHostIsAStatedLimit(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	for _, l := range f.w.c.Limits() {
		if l.Name == "login_first_at_host" && strings.Contains(l.Text, "first login") {
			return
		}
	}
	t.Fatal("the limit is not declared")
}

// A login check that gives no answer within its time limit, as a start of
// Claude Code on a loaded host may, says nothing about the login: the
// state stays what it was, also for a new warden whose first check times
// out, no folder is held, no login_invalid opens, and the check is tried
// again a minute later. The error is the one a run past its limit gives.
func TestALoginCheckThatDoesNotAnswerInTimeChangesNothingAndIsTriedAgain(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	timedOut := func(on bool) {
		f.cl.mu.Lock()
		f.cl.readErr = nil
		if on {
			f.cl.readErr = fmt.Errorf("claude auth status --json: %w within 30s", claudecli.ErrNoAnswer)
		}
		f.cl.mu.Unlock()
	}
	quiet := func(when string) {
		t.Helper()
		if s := f.status().Logins[0].State; s != login.StateValid {
			t.Fatalf("%s: the state is %s", when, s)
		}
		if len(f.loginHolds()) != 0 || len(f.open("login_invalid")) != 0 {
			t.Fatalf("%s: a folder is held or login_invalid opened", when)
		}
	}
	timedOut(true)
	n := f.cl.readCount()
	f.h.Advance(time.Hour)
	quiet("after the hourly check timed out")
	if len(f.h.Logs.Find(login.Name, "login.read", "read_failed", "")) == 0 {
		t.Fatal("no log line for the check that timed out")
	}
	f.h.Restart()
	quiet("after a restart whose first check timed out")
	before := f.cl.readCount()
	f.h.Advance(time.Minute)
	if f.cl.readCount() == before {
		t.Fatal("the check was not tried again a minute later")
	}
	timedOut(false)
	f.h.Advance(time.Minute)
	if f.cl.readCount()-n < 4 {
		t.Fatalf("%d checks", f.cl.readCount()-n)
	}
	quiet("after the check answered again")
}

func TestTheAccountsTheLoginWasReadAsAreKnownToOtherModules(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	for _, org := range []string{"org1", "org1", "org2"} {
		f.cl.mu.Lock()
		f.cl.keychain = &claudecli.Auth{LoggedIn: true, Method: claudecli.MethodClaudeAI, EmailHash: "acct2", OrgHash: org}
		f.cl.mu.Unlock()
		f.w.c.Notify(core.NotifyLoginCheck, core.LoginCheck{Folder: "a", Reason: "test"})
		f.h.Settle()
	}
	var got []records.AccountRead
	if err := f.w.c.Tx(func(tx *store.Tx) (err error) { got, err = records.Accounts(f.w.c, tx); return }); err != nil {
		t.Fatal(err)
	}
	if want := []records.AccountRead{{EmailHash: "acct1"}, {EmailHash: "acct2", OrgHash: "org1"}, {EmailHash: "acct2", OrgHash: "org2"}}; !slices.Equal(got, want) {
		t.Fatalf("%+v, want %+v", got, want)
	}
}

func TestARenewalIsAJobWhoseBeginningAndEndAreTold(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	var told []bool
	f.w.c.On(core.OnNotify(jobs.Notify, core.Observe, func(any) { told = append(told, core.JobRuns(f.w.c, jobs.LoginRenewal)) }))
	f.h.Tool("a", "session-1", login.OpRenewStart, map[string]any{})
	f.h.Advance(15 * time.Minute)
	if !slices.Equal(told, []bool{true, false}) {
		t.Errorf("told %v", told)
	}
}

// Who is logged out has no account and no end, neither of which is one that could not be
// read.
func TestALoginThatIsNoneHasNoAccountAndNoEndInTheStatus(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.writeLogin(credFile{LoggedIn: false})
	f.h.Advance(time.Hour)
	rows, _ := f.w.c.Status().Host["logins"].Value.([]map[string]any)
	if len(rows) != 1 || rows[0]["state"] != login.StateInvalid || rows[0]["account"].(*string) != nil || rows[0]["expires"] != (login.Window{}) {
		t.Errorf("host.logins %+v", rows)
	}
}

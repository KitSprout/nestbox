package app

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/claudecli"
	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/facts"
	corejobs "nestbox/internal/core/jobs"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/ipc"
	"nestbox/internal/login"
	"nestbox/internal/logx"
	"nestbox/internal/online"
	"nestbox/internal/status"
	"nestbox/internal/store"
)

// switchedLogin is a Claude Code whose login a test changes, by hand or by a renewal.
type switchedLogin struct {
	*coretest.FakeClaude
	renewsTo claudecli.Auth
	reads    int
}

func (c *switchedLogin) Login(ctx context.Context) (claudecli.Auth, error) {
	c.reads++
	return c.FakeClaude.Login(ctx)
}

func (c *switchedLogin) StartLogin(context.Context) (claudecli.LoginSession, string, error) {
	return renewing{c}, "https://claude.ai/oauth/authorize", nil
}

type renewing struct{ c *switchedLogin }

func (r renewing) Code(context.Context, logx.Secret) (claudecli.LoginResult, error) {
	r.c.SetError(nil) // of a read before the code
	r.c.SetAuth(r.c.renewsTo)
	return claudecli.LoginResult{}, nil
}
func (renewing) Close() {}

// accountHost is a warden with two folders online whose services run under the accounts
// that the login had when they began.
type accountHost struct {
	*coretest.Harness
	t  *testing.T
	m  *hosted
	cl *switchedLogin

	readTakes time.Duration // how long a read of the login takes
}

func loginOf(who string, ends time.Duration) claudecli.Auth {
	earlier, later := coretest.Start.Add(20*24*time.Hour+ends), coretest.Start.Add(21*24*time.Hour+ends)
	return claudecli.Auth{LoggedIn: true, Method: claudecli.MethodClaudeAI, Earlier: &earlier, Later: &later,
		EmailHash: "email-" + who, OrgHash: "org-" + who, Owner: claudecli.Owner{Email: logx.Secret(who + "@example.com"), Organization: "Of " + who}}
}

func newAccountHost(t *testing.T) *accountHost {
	t.Helper()
	a := &accountHost{t: t, m: &hosted{}, cl: &switchedLogin{FakeClaude: coretest.NewFakeClaude("2.1.358")}}
	a.cl.SetAuth(loginOf("sam", 0))
	a.Harness = coretest.New(t, coretest.Options{Folders: []string{"infra", "web"}, WorkerTakes: func(name string) time.Duration {
		if name == "login.login.read" {
			return a.readTakes
		}
		return 0
	}}, a.m, status.New(),
		// New modules at each start, so that a restart forgets what they keep in memory.
		&anew{name: login.Name, mk: func() core.Module {
			return login.New(login.WithClaude(func(core.Core, string, []string) (claudecli.Claude, error) { return a.cl, nil }))
		}},
		&anew{name: online.Name, mk: func() core.Module {
			return online.New(online.WithProbe(func(context.Context, string) error { return nil }),
				online.WithProcesses(online.Processes{Proc: coretest.NewFakeProc(), Cwd: func(int) (string, error) { return "", nil }}))
		}})
	a.Settle()
	for _, f := range a.m.c.Facts().Folders() {
		a.m.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder(f), false))
	}
	a.Advance(time.Minute)
	return a
}

// anew is a module that is made again at each start of the warden.
type anew struct {
	core.Module
	name string
	mk   func() core.Module
}

func (m *anew) Name() string         { return m.name }
func (m *anew) Declare(d *decl.Decl) { m.mk().Declare(d) }
func (m *anew) Start(c core.Core) error {
	m.Module = m.mk()
	return m.Module.Start(c)
}

// marked are the folders that the status marks, and what it writes in their lines.
func (a *accountHost) marked() string {
	a.t.Helper()
	b, err := json.Marshal(status.Build(a.m.c))
	if err != nil {
		a.t.Fatal(err)
	}
	var doc status.Doc
	if err := json.Unmarshal(b, &doc); err != nil {
		a.t.Fatal(err)
	}
	var out []string
	for _, f := range doc.Folders {
		if f["other_account"] == true {
			out = append(out, f["folder"].(string))
		}
	}
	return strings.Join(out, " ")
}

func (a *accountHost) want(when, marked, event string) {
	a.t.Helper()
	if got := a.marked(); got != marked {
		a.t.Errorf("%s: marked %q, want %q", when, got, marked)
	}
	text := ""
	for _, e := range a.EventsOf("account_changed") {
		if e.State == events.Open {
			text += e.Text()
		}
	}
	if text != event {
		a.t.Errorf("%s: the event says\n%q, want\n%q", when, text, event)
	}
}

func (a *accountHost) pids() map[string]int {
	return map[string]int{"entry": a.Keeper.PID("entry"), "infra": a.Keeper.PID("infra"), "web": a.Keeper.PID("web")}
}

func (a *accountHost) restart(folder string) {
	a.t.Helper()
	if r := a.Call(coretest.Terminal(), true, online.OpRestart, online.RestartArgs{Folder: folder, Now: true}); !r.OK {
		a.t.Fatalf("restart %s: %+v", folder, r.Error)
	}
	a.Advance(time.Second)
}

// read has the login read now, as a service's output does.
func (a *accountHost) read() {
	a.Advance(time.Second)
	a.m.c.Notify(core.NotifyLoginCheck, core.LoginCheck{Folder: "web", Reason: "account_changed"})
	a.Settle()
}

const elsewhereAll = "Logged in to a different account, not yet used in entry, infra, web: if intended, acknowledge this and run 'nestbox restart --all'; otherwise run 'nestbox login renew' to log in again."

func TestAFolderIsMarkedWhileItsServiceRunsUnderAnotherAccountThanTheOneInUse(t *testing.T) {
	t.Parallel()
	a := newAccountHost(t)
	a.want("one account", "", "")
	before := a.pids()

	a.cl.SetAuth(loginOf("dana", 0))
	a.Advance(time.Hour) // no query, no start: the read of the hour
	a.want("logged in to another account", "entry infra web", elsewhereAll)
	if now := a.pids(); now["web"] != before["web"] || now["infra"] != before["infra"] || now["entry"] != before["entry"] {
		t.Errorf("services were restarted: %v, before %v", now, before)
	}
	for _, f := range a.m.c.Facts().Folders() {
		if h := a.W.Holds(ipc.Folder(f)); len(h) != 0 {
			t.Errorf("%s is held: %+v", f, h)
		}
	}

	a.restart("web")
	a.restart("entry")
	one := "Logged in to a different account, not yet used in infra: if intended, acknowledge this and run 'nestbox restart infra'; otherwise run 'nestbox login renew' to log in again."
	a.want("two restarted", "infra", one)

	// The warden before knew it of the services that go on.
	a.Restart()
	a.Settle()
	a.want("after a restart of the warden", "infra", one)

	// Back to the first account: the marks change places, nothing restarts.
	a.restart("entry")
	before = a.pids()
	a.cl.SetAuth(loginOf("sam", 0))
	a.read()
	back := "The earlier account is logged in again, but not yet used in entry, web: run 'nestbox restart --all'."
	a.want("the first account again", "entry web", back)
	if now := a.pids(); now["web"] != before["web"] || now["infra"] != before["infra"] {
		t.Errorf("services were restarted: %v, before %v", now, before)
	}
	a.Restart()
	a.Settle()
	a.want("the first account again, after a restart of the warden", "entry web", back)
	a.restart("entry")
	a.want("one of them restarted", "web", "The earlier account is logged in again, but not yet used in web: run 'nestbox restart web'.")
	a.restart("web")
	a.want("both restarted", "", "")
	if n := len(a.EventsOf("account_changed")); n != 1 {
		t.Errorf("%d events for one change", n)
	}
	// The next change is one of its own.
	a.cl.SetAuth(loginOf("dana", 0))
	a.read()
	a.want("another change", "entry infra web", elsewhereAll)
}

func TestAnAcknowledgedAccountLeavesTheMarksAndClosesTheEvent(t *testing.T) {
	t.Parallel()
	a := newAccountHost(t)
	ack := func() {
		t.Helper()
		for _, e := range a.EventsOf("account_changed") {
			if e.State == events.Open {
				if err := a.W.Events().Ack(t.Context(), e.ID, "terminal"); err != nil {
					t.Fatal(err)
				}
				a.m.c.Notify(core.NotifyEventAcknowledged, core.EventAcknowledged{ID: e.ID, Code: e.Code})
				a.Settle()
			}
		}
	}
	a.cl.SetAuth(loginOf("dana", 0))
	a.read()
	ack()
	a.want("acknowledged", "entry infra web", "")
	a.restart("web")
	a.Advance(time.Hour)
	a.want("an hour later", "entry infra", "")

	// The account before is another one than the recorded now.
	a.cl.SetAuth(loginOf("sam", 0))
	a.read()
	a.want("the first account again", "web", "Logged in to a different account, not yet used in web: if intended, acknowledge this and run 'nestbox restart web'; otherwise run 'nestbox login renew' to log in again.")
	// Acknowledged once the recorded account is in use again: it does not come back.
	a.cl.SetAuth(loginOf("dana", 0))
	a.read()
	a.want("the recorded account again", "entry infra", "The earlier account is logged in again, but not yet used in entry, infra: run 'nestbox restart --all'.")
	ack()
	a.Advance(time.Hour)
	a.want("acknowledged there", "entry infra", "")
	a.cl.SetAuth(loginOf("eve", 0))
	a.read()
	a.want("a third account", "entry infra web", elsewhereAll)
}

func (a *accountHost) renew(to claudecli.Auth) string {
	a.t.Helper()
	a.cl.renewsTo = to
	if r := a.Call(coretest.Terminal(), true, login.OpRenewStart, nil); !r.OK {
		a.t.Fatalf("the renewal did not begin: %+v", r.Error)
	}
	r := a.Call(coretest.Terminal(), true, login.OpRenewCode, login.CodeArgs{Code: "c1"})
	if !r.OK {
		return r.Error.Message
	}
	var reply login.CodeReply
	a.Decode(r, &reply)
	a.Advance(time.Second)
	return reply.Text
}

func TestARenewalIntoAnotherAccountRestartsNoServiceOfTheOneBefore(t *testing.T) {
	t.Parallel()
	a := newAccountHost(t)
	before := a.pids()
	said := a.renew(loginOf("dana", time.Hour))
	if want := " It is another account, not yet used in entry, infra, web, where no service was restarted; run 'nestbox restart --all' to use it there."; !strings.HasSuffix(said, want) {
		t.Errorf("the renewal says %q", said)
	}
	a.want("renewed into another account", "entry infra web", elsewhereAll)
	if now := a.pids(); now["web"] != before["web"] || now["infra"] != before["infra"] || now["entry"] != before["entry"] {
		t.Errorf("services were restarted: %v, before %v", now, before)
	}

	// Of the account renewed: every service of it restarts, and no other.
	a.restart("web")
	before = a.pids()
	said = a.renew(loginOf("dana", 2*time.Hour))
	if !strings.Contains(said, "not yet used in entry, infra, where") || !strings.Contains(said, "Each service (web) restarts once") {
		t.Errorf("the second renewal says %q", said)
	}
	if now := a.pids(); now["web"] == before["web"] || now["infra"] != before["infra"] || now["entry"] != before["entry"] {
		t.Errorf("after a renewal of the account in use: %v, before %v", now, before)
	}
	a.want("renewed again", "entry infra", strings.Replace(elsewhereAll, "entry, infra, web", "entry, infra", 1))
}

func TestARenewalOfTheSameAccountRestartsEveryService(t *testing.T) {
	t.Parallel()
	a := newAccountHost(t)
	before := a.pids()
	if said := a.renew(loginOf("sam", time.Hour)); !strings.Contains(said, "Each service (entry, infra, web) restarts once") {
		t.Errorf("the renewal says %q", said)
	}
	for f, pid := range a.pids() {
		if pid == before[f] || pid == 0 {
			t.Errorf("%s was not restarted", f)
		}
	}
	a.want("renewed", "", "")
}

// The login was changed by hand and not read yet when the renewal began.
func TestARenewalAfterAChangeNobodyReadRestartsWhatWasStartedSince(t *testing.T) {
	t.Parallel()
	a := newAccountHost(t)
	a.cl.SetAuth(loginOf("dana", 0))
	if r := a.Call(coretest.Terminal(), true, login.OpRenewStart, nil); !r.OK {
		t.Fatal(r.Error)
	}
	a.Keeper.Exit("web", 1)
	a.Advance(5 * coredecl.RecheckInterval)
	before := a.pids()
	a.cl.renewsTo = loginOf("dana", time.Hour)
	var reply login.CodeReply
	a.Decode(a.Call(coretest.Terminal(), true, login.OpRenewCode, login.CodeArgs{Code: "c1"}), &reply)
	a.Advance(time.Second)
	if now := a.pids(); now["web"] == before["web"] || now["infra"] != before["infra"] || !strings.Contains(reply.Text, "Each service (web) restarts once") {
		t.Errorf("%v, before %v: %q", now, before, reply.Text)
	}
	a.want("renewed", "entry infra", strings.Replace(elsewhereAll, "entry, infra, web", "entry, infra", 1))
}

// A restart asked for at once ends no renewal and waits for none: the service runs anew while
// the renewal still waits for its code, which it takes afterwards.
func TestARestartAskedForAtOnceGoesOnBesideARenewal(t *testing.T) {
	t.Parallel()
	a := newAccountHost(t)
	if r := a.Call(coretest.Terminal(), true, login.OpRenewStart, nil); !r.OK {
		t.Fatal(r.Error)
	}
	if !core.JobRuns(a.m.c, corejobs.LoginRenewal) {
		t.Fatal("no renewal is under way")
	}
	a.m.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder("web"), true)) // else any restart would come at once
	before := a.pids()
	a.restart("web")
	if now := a.pids(); now["web"] == before["web"] || now["web"] == 0 || now["infra"] != before["infra"] {
		t.Errorf("%v, before %v", now, before)
	}
	if !core.JobRuns(a.m.c, corejobs.LoginRenewal) {
		t.Error("the restart ended the renewal")
	}
	a.cl.renewsTo = loginOf("dana", time.Hour)
	if r := a.Call(coretest.Terminal(), true, login.OpRenewCode, login.CodeArgs{Code: "c1"}); !r.OK {
		t.Errorf("the code afterwards: %+v", r.Error)
	}
}

// Two accounts of one organisation are told apart by the address alone.
func TestARenewalIntoAnotherAccountOfTheSameOrganisationRestartsNothing(t *testing.T) {
	t.Parallel()
	a := newAccountHost(t)
	before := a.pids()
	other := loginOf("sam", time.Hour)
	other.EmailHash = "email-dana"
	if said := a.renew(other); strings.Contains(said, "restarts once") {
		t.Errorf("the renewal says %q", said)
	}
	if now := a.pids(); now["web"] != before["web"] {
		t.Error("the service was restarted")
	}
	a.want("the same organisation", "", "Logged in to a different account; the services use it from their next start: if intended, acknowledge this; otherwise run 'nestbox login renew' to log in again.")
}

// A service that starts while a renewal waits for its code runs under the login of
// before, whatever the renewal ends in.
func TestAServiceStartedDuringARenewalIsOfTheAccountBefore(t *testing.T) {
	t.Parallel()
	for name, end := range map[string]func(*accountHost){
		"renewed into another account": func(a *accountHost) {
			a.cl.renewsTo = loginOf("dana", time.Hour)
			if r := a.Call(coretest.Terminal(), true, login.OpRenewCode, login.CodeArgs{Code: "c1"}); !r.OK {
				a.t.Fatal(r.Error)
			}
			a.Advance(time.Second)
			a.want("renewed", "entry infra web", elsewhereAll)
		},
		"renewed, the read before the code failing": func(a *accountHost) {
			a.cl.renewsTo = loginOf("dana", time.Hour)
			a.cl.SetError(errors.New("timed out"))
			if r := a.Call(coretest.Terminal(), true, login.OpRenewCode, login.CodeArgs{Code: "c1"}); !r.OK {
				a.t.Fatal(r.Error)
			}
			a.Advance(time.Hour)
			// What web runs under is not known: no mark, and never the new account.
			a.want("renewed", "entry infra", strings.Replace(elsewhereAll, "entry, infra, web", "entry, infra", 1))
			if got := a.m.c.Facts().StartedUnder(ipc.Folder("web")); got != "" {
				a.t.Errorf("web is told as started under %q", got)
			}
		},
		"cancelled": func(a *accountHost) {
			if r := a.Call(coretest.Terminal(), true, login.OpRenewCancel, nil); !r.OK {
				a.t.Fatal(r.Error)
			}
			a.Settle()
			a.cl.SetAuth(loginOf("dana", time.Hour))
			a.Advance(time.Hour)
			a.want("changed by hand after it", "entry infra web", elsewhereAll)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a := newAccountHost(t)
			if r := a.Call(coretest.Terminal(), true, login.OpRenewStart, nil); !r.OK {
				t.Fatal(r.Error)
			}
			a.Keeper.Exit("web", 1)
			a.Advance(5 * coredecl.RecheckInterval)
			if a.m.c.Facts().StartedUnder(ipc.Folder("web")) != "" {
				t.Fatal("the login was read while the renewal ran")
			}
			pid := a.Keeper.PID("web")
			end(a)
			if now := a.Keeper.PID("web"); now != pid || pid == 0 {
				t.Errorf("the service was restarted: %d, then %d", pid, now)
			}
		})
	}
}

// Nothing of an account stands in an event, in the log or in the status.
func TestNothingOfAnAccountIsToldBesideWhatWasAskedFor(t *testing.T) {
	t.Parallel()
	a := newAccountHost(t)
	a.cl.SetAuth(loginOf("dana", 0))
	a.Advance(time.Hour)
	a.renew(loginOf("eve", time.Hour))
	a.restart("web")
	doc, err := json.Marshal(status.Build(a.m.c))
	if err != nil {
		t.Fatal(err)
	}
	told := map[string]string{"the status": string(doc)}
	for _, e := range a.Events(true) {
		b, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		told["the events"] += string(b)
	}
	for _, r := range a.Logs.Find("", "", "", "") {
		told["the log"] += r.Msg
		for _, at := range r.Attrs {
			told["the log"] += " " + at.String()
		}
	}
	if len(told["the log"]) == 0 || len(told["the events"]) == 0 {
		t.Fatal("nothing was looked at")
	}
	for where, text := range told {
		for _, word := range []string{"email-", "org-", "example.com", "Of dana", "Of eve", "Of sam"} {
			if strings.Contains(text, word) {
				t.Errorf("%s has %q", where, word)
			}
		}
	}
	// The table holds it, for the warden after this one.
	err = a.m.c.Tx(func(tx *store.Tx) error {
		var web, infra string
		if err := tx.QueryRow(`SELECT organization FROM online_runtime WHERE folder = 'web'`).Scan(&web); err != nil {
			return err
		}
		if err := tx.QueryRow(`SELECT organization FROM online_runtime WHERE folder = 'infra'`).Scan(&infra); err != nil {
			return err
		}
		if web != "org-eve" || infra != "org-sam" {
			t.Errorf("recorded: web under %q, infra under %q", web, infra)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// status runs nestbox status, and gives the folders that it marks.
func (a *accountHost) status() string {
	a.t.Helper()
	var doc status.Doc
	a.Decode(a.Call(coretest.Terminal(), true, status.OpStatus, nil), &doc)
	var out []string
	for _, f := range doc.Folders {
		if f["other_account"] == true {
			out = append(out, f["folder"].(string))
		}
	}
	return strings.Join(out, " ")
}

func TestTheFirstStatusAfterAChangeOfTheAccountMarksTheFolders(t *testing.T) {
	t.Parallel()
	a := newAccountHost(t)
	before := a.pids()
	a.cl.SetAuth(loginOf("dana", 0))
	reads := a.cl.reads
	a.Advance(5 * time.Minute) // the file of the status is written ten times
	if a.cl.reads != reads {
		t.Errorf("the login was read %d times without a query", a.cl.reads-reads)
	}
	if got := a.status(); got != "entry infra web" {
		t.Errorf("the first status marks %q", got)
	}
	a.want("the first status", "entry infra web", elsewhereAll)
	a.status()
	if a.cl.reads != reads+1 {
		t.Errorf("%d reads for two queries at once, want 1", a.cl.reads-reads)
	}
	if now := a.pids(); now["web"] != before["web"] || now["infra"] != before["infra"] {
		t.Errorf("services were restarted: %v, before %v", now, before)
	}
	a.restart("web")
	if got := a.status(); got != "entry infra" {
		t.Errorf("one restarted: %q", got)
	}
	a.cl.SetAuth(loginOf("sam", 0))
	a.Advance(10 * time.Second)
	if got := a.status(); got != "web" {
		t.Errorf("the first account again: %q", got)
	}
	a.want("the first account again", "web", "The earlier account is logged in again, but not yet used in web: run 'nestbox restart web'.")
	a.restart("web")
	a.want("restarted", "", "")
}

// An account is known by its organisation: one address can have two, and two addresses of
// one organisation count as one.
func TestAnAccountIsToldByItsOrganisation(t *testing.T) {
	t.Parallel()
	a := newAccountHost(t)
	colleague := loginOf("sam", 0)
	colleague.EmailHash = "email-dana"
	a.cl.SetAuth(colleague)
	a.Advance(10 * time.Second)
	if got := a.status(); got != "" {
		t.Errorf("another address of the organisation marks %q", got)
	}
	own := loginOf("sam", 0)
	own.OrgHash = "org-of-sam-alone"
	a.cl.SetAuth(own)
	a.Advance(10 * time.Second)
	if got := a.status(); got != "entry infra web" {
		t.Errorf("another account of the address marks %q", got)
	}
}

// A login that hangs holds a status up for two seconds, and nothing is wrong in its answer.
func TestAStatusWaitsTwoSecondsForALoginThatHangs(t *testing.T) {
	t.Parallel()
	a := newAccountHost(t)
	a.cl.SetAuth(loginOf("dana", 0))
	a.readTakes = time.Minute
	var got []api.Response
	began := a.Clock.Now()
	var took time.Duration
	for range 2 {
		req, err := api.NewRequest(status.OpStatus, "", status.StatusArgs{Folder: "web"})
		if err != nil {
			t.Fatal(err)
		}
		a.W.Request(coretest.Terminal(), req, func(r api.Response) { got, took = append(got, r), a.Clock.Now().Sub(began) })
	}
	a.Settle()
	if len(got) != 0 {
		t.Fatal("answered before the login was read")
	}
	a.Advance(10 * time.Second)
	if len(got) != 2 || took != 2*time.Second {
		t.Fatalf("%d answers after %s", len(got), took)
	}
	for _, r := range got {
		if !r.OK || strings.Contains(string(r.Data), `"other_account":true`) {
			t.Errorf("the answer of before was wanted: %v %s", r.Error, r.Data)
		}
	}
	a.Advance(time.Minute)
	a.want("once the read has ended", "entry infra web", elsewhereAll)
}

// Before a launch spec names the Claude Code, nothing can read the login.
func TestAStatusOfAHostWithoutAClaudeCodeIsAnsweredAtOnce(t *testing.T) {
	t.Parallel()
	h := coretest.New(t, coretest.Options{Folders: []string{"web"}}, status.New(), login.New())
	if r := h.Call(coretest.Terminal(), true, status.OpStatus, nil); !r.OK {
		t.Fatal(r.Error)
	}
}

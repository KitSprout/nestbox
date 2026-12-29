package login_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"nestbox/internal/claudecli"
	"nestbox/internal/core"
	"nestbox/internal/core/reportdoc"
	"nestbox/internal/coretest"
	"nestbox/internal/logx"
)

// account is a login of an address in an organisation; "" for the
// organisation gives an account without one.
func account(email, org string) claudecli.Auth {
	later := earlier.Add(48 * time.Hour)
	a := claudecli.Auth{LoggedIn: true, Method: claudecli.MethodClaudeAI, Earlier: &earlier, Later: &later,
		EmailHash: claudecli.HashID(email), OrgHash: claudecli.HashID(org),
		Owner: claudecli.Owner{Email: logx.Secret(email)}}
	if org != "" {
		a.Owner.Organization = org + " Inc"
	}
	return a
}

// use has Claude Code logged in as a, and the login read.
func (f *fixture) use(a claudecli.Auth, err error) {
	f.cl.mu.Lock()
	f.cl.keychain, f.cl.readErr = &a, err
	f.cl.mu.Unlock()
	f.w.c.Notify(core.NotifyLoginCheck, core.LoginCheck{Folder: "a", Reason: "test"})
	f.h.Settle()
}

func (f *fixture) report() reportdoc.Accounts { return core.AccountsOfReport(f.w.c) }

func text(s *string) string {
	if s == nil {
		return "null"
	}
	return *s
}

func TestTheReportSaysWhoseEachLoginIsAlsoOfOneNotInUse(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	home, work := account("dana@example.com", ""), account("dana@example.com", "acme")
	f.use(home, nil)
	f.h.Advance(time.Hour)
	f.use(work, nil)
	check := func(when string) {
		t.Helper()
		p := f.report()
		if p.InUse == nil || text(p.InUse.ID) != claudecli.ShortName(work.Account()) || p.InUse.State != "valid" ||
			p.InUse.Expires.Earlier != rfc(earlier) || p.InUse.Expires.Later != rfc(earlier.Add(48*time.Hour)) {
			t.Fatalf("%s: the login in use %+v", when, p.InUse)
		}
		rows := map[string]reportdoc.Login{}
		for _, r := range p.Rows {
			rows[r.Login] = r
		}
		h, w := rows[claudecli.ShortName(home.Account())], rows[claudecli.ShortName(work.Account())]
		if text(h.Email) != "dana@example.com" || h.Organization != nil ||
			text(w.Email) != "dana@example.com" || text(w.Organization) != "acme Inc" {
			t.Fatalf("%s: whose they are: %+v", when, p.Rows)
		}
	}
	check("both read")
	f.use(work, errors.New("timed out"))
	f.h.Restart()
	check("after a restart, before any read")
	// Logged out, the report still says whose the login was.
	f.use(claudecli.Auth{Method: "none"}, nil)
	if p := f.report(); p.InUse.State != "invalid" || text(p.InUse.ID) != claudecli.ShortName(work.Account()) || len(p.Rows) < 2 {
		t.Fatalf("logged out: %+v %+v", p.InUse, p.Rows)
	}
}

func TestBeforeTheFirstReadTheReportNamesNoLoginInUse(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.cl.mu.Lock()
	f.cl.readErr = errors.New("keychain locked")
	f.cl.mu.Unlock()
	// A new data location: nothing recorded, every read fails.
	g := &fixture{t: t, w: &world{}, cl: f.cl}
	g.h = coretest.New(t, coretest.Options{}, g.w, &fresh{cl: f.cl})
	if p := g.report(); p.InUse != nil {
		t.Fatalf("the login in use before any read: %+v", p.InUse)
	}
}

func TestACallIsOfTheAccountItsOrganisationHadThen(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	begin := f.h.Clock.Now()
	dana, eve := account("dana@example.com", "acme"), account("eve@example.com", "acme")
	f.use(dana, nil)
	f.h.Advance(5 * time.Hour) // read each hour
	f.use(eve, nil)
	f.h.Advance(5 * time.Hour)
	of := f.report().LoginOf
	for _, c := range []struct {
		at   time.Duration
		want claudecli.Auth
	}{{0, dana}, {4 * time.Hour, dana}, {6 * time.Hour, eve}, {20 * time.Hour, eve}} {
		if got := of(claudecli.HashID("acme"), begin.Add(c.at)); got != claudecli.ShortName(c.want.Account()) {
			t.Errorf("at %s: %s", c.at, got)
		}
	}
	if got := of(claudecli.HashID("another"), begin) + of("", begin); got != "" {
		t.Errorf("an organisation never read: %q", got)
	}
}

func TestTheLoginQuerySaysWhoseTheLoginInUseIsAndNothingElseDoes(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	home, work := account("dana@example.com", ""), account("dana@example.com", "acme")
	f.use(home, nil)
	f.use(work, nil)
	check := func(when string) {
		t.Helper()
		l := f.status().Logins
		rows, _ := f.w.c.Status().Host["logins"].Value.([]map[string]any)
		if len(rows) != 1 || len(l) == 1 && *rows[0]["account"].(*string) != *l[0].Account {
			t.Errorf("host.logins %+v, the login %+v", rows, l)
		}
		if len(l) != 1 || l[0].Account == nil || *l[0].Account != claudecli.ShortName(work.Account()) ||
			text(l[0].Email) != "dana@example.com" || text(l[0].Organization) != "acme Inc" {
			t.Fatalf("%s: %+v", when, l)
		}
	}
	check("read")
	f.use(work, errors.New("timed out"))
	f.h.Restart()
	check("after a restart, before any read")
	if s := fmt.Sprintf("%+v", f.w.c.Status()); strings.Contains(s, "example.com") {
		t.Errorf("status has the address: %s", s)
	}
	for _, r := range f.h.Logs.Records() {
		if s := r.Msg + r.Err + attrsText(r.Attrs); strings.Contains(s, "example.com") {
			t.Errorf("a log line has the address: %s", s)
		}
	}
	f.use(claudecli.Auth{Method: "none"}, nil)
	if l := f.status().Logins; l[0].State != "invalid" || l[0].Account != nil || l[0].Email != nil || l[0].Organization != nil || l[0].Login != "default" {
		t.Fatalf("logged out: %+v", l)
	}
}

func TestALogoutNamesNoAccountAfterARestartEither(t *testing.T) {
	t.Parallel()
	dana := account("dana@example.com", "acme")
	f := &fixture{t: t, w: &world{}, cl: &claude{FakeClaude: coretest.NewFakeClaude("2.1.350"), keychain: &dana}}
	f.h = coretest.New(t, coretest.Options{}, f.w, &fresh{cl: f.cl})
	f.h.Settle()
	if a := f.status().Logins[0]; a.Account == nil || text(a.Email) != "dana@example.com" {
		t.Fatalf("logged in: %+v", a)
	}
	f.use(claudecli.Auth{Method: "none"}, nil)
	f.use(claudecli.Auth{Method: "none"}, errors.New("timed out"))
	f.h.Restart()
	if l := f.status().Logins; l[0].State != "invalid" || l[0].Account != nil || l[0].Email != nil || l[0].Organization != nil || l[0].Login != "default" {
		t.Fatalf("before any read: %+v", l)
	}
}

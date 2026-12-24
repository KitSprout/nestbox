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
	"nestbox/internal/logx"
	"nestbox/internal/store"
)

// account is a login of an address in an organisation; "" for the
// organisation gives an account without one.
func account(email, org, plan string) claudecli.Auth {
	later := earlier.Add(48 * time.Hour)
	a := claudecli.Auth{LoggedIn: true, Method: claudecli.MethodClaudeAI, Earlier: &earlier, Later: &later,
		EmailHash: claudecli.HashID(email), OrgHash: claudecli.HashID(org),
		Owner: claudecli.Owner{Email: logx.Secret(email), Plan: plan, PlanTier: plan + "_20x"}}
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
	home, work := account("dana@example.com", "", "max"), account("dana@example.com", "acme", "team")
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
		if text(h.Email) != "dana@example.com" || h.Organization != nil || text(h.Plan) != "max" || text(h.PlanTier) != "max_20x" ||
			text(w.Email) != "dana@example.com" || text(w.Organization) != "acme Inc" || text(w.Plan) != "team" {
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

func TestACallIsOfTheAccountItsOrganisationHadThen(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	begin := f.h.Clock.Now()
	dana, eve := account("dana@example.com", "acme", "team"), account("eve@example.com", "acme", "team")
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

func TestTheAddressIsKeptForTheReportOnlyAndInNoLog(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	f.use(account("dana@example.com", "acme", "team"), nil)
	var emails int
	if err := f.w.c.Tx(func(tx *store.Tx) error {
		return tx.QueryRow(`SELECT count(*) FROM login_accounts WHERE email = 'dana@example.com'`).Scan(&emails)
	}); err != nil || emails != 1 {
		t.Fatalf("%d rows, %v", emails, err)
	}
	for _, r := range f.h.Logs.Records() {
		if s := r.Msg + r.Err + attrsText(r.Attrs); strings.Contains(s, "example.com") {
			t.Errorf("a log line has the address: %s", s)
		}
	}
	for _, e := range f.status().Logins {
		if strings.Contains(fmt.Sprintf("%+v", e), "example.com") {
			t.Errorf("the login query gives the address: %+v", e)
		}
	}
}

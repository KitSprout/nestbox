package reports

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"math"
	"os"
	"os/user"
	"slices"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/core"
	"nestbox/internal/core/reportdoc"
	"nestbox/internal/ipc"
	"nestbox/internal/logx"
	"nestbox/internal/store"
)

// wanted is a report to make.
type wanted struct {
	period reportdoc.Period
	every  string    // as extension.ReportChoice.EveryText; "": it was asked for
	live   bool      // with the hour under way
	tokens time.Time // the first hour of tokens
}

// asked is a report somebody asks for, from since on.
func (m *Module) asked(since time.Time) wanted {
	now := m.now().Truncate(time.Second)
	return wanted{period: reportdoc.Period{Since: since.Truncate(time.Second), Until: now}, tokens: since.Truncate(time.Hour)}
}

// endOfTokens is the end of the last hour that has been over for long enough
// at t for every line of its calls to be written.
func endOfTokens(t time.Time) time.Time { return t.Add(-hourWait).Truncate(time.Hour) }

// make makes a report and hands it to done in the loop. What the modules
// keep is read at once; the tokens are counted in a worker.
func (m *Module) make(w wanted, done func(reportdoc.Report)) {
	from, to := w.tokens, endOfTokens(w.period.Until)
	if w.live {
		to = w.period.Until
	}
	switch {
	case !keyTokens.Get(m.c.Settings()):
		done(m.whole(w, reportdoc.NotKept[reportdoc.Tokens]()))
		return
	case !from.Before(to):
		done(m.whole(w, reportdoc.Given[reportdoc.Tokens](nil)))
		return
	}
	core.Go(m.c, "reports.tokens", countTimeout, core.CountTokens(m.c, from, to),
		func(ctx context.Context, count reportdoc.Count) ([]reportdoc.Counted, error) { return count(ctx) },
		func(rows []reportdoc.Counted, err error) {
			if err != nil {
				reason := logx.CodeOf(err)
				if errors.Is(err, context.DeadlineExceeded) {
					reason = "timeout"
				} else if reason == "" {
					reason = "read_failed"
				}
				m.c.Log().WarnErr("reports.tokens", logx.Code(err, reason), "the tokens could not be counted; a later report has them")
				done(m.whole(w, reportdoc.NotRead[reportdoc.Tokens](reason)))
				return
			}
			m.known(rows, func() { done(m.whole(w, m.named(rows))) })
		})
}

// known runs then once every organisation of rows has a login, or the login
// was read once more for the one that has none: somebody can have logged in
// to another account since it was read.
func (m *Module) known(rows []reportdoc.Counted, then func()) {
	if !m.unnamed(rows) {
		then()
		return
	}
	var once func()
	timer := m.c.At(m.c.Now().Add(loginWait), core.Act, "reports.login", func() { once() })
	once = func() {
		if then != nil {
			timer.Stop()
			f := then
			then = nil
			f()
		}
	}
	m.onLogin = append(m.onLogin, once)
	m.c.Notify(core.NotifyLoginCheck, core.LoginCheck{Reason: "report"})
}

// loginRead goes on with the reports that wait for a read of the login.
func (m *Module) loginRead(any) {
	waiting := m.onLogin
	m.onLogin = nil
	for _, f := range waiting {
		f()
	}
}

// unnamed says whether an organisation of rows has no login.
func (m *Module) unnamed(rows []reportdoc.Counted) bool {
	accounts := core.AccountsOfReport(m.c)
	return accounts.Reason == "" && slices.ContainsFunc(rows, func(r reportdoc.Counted) bool { return r.Organization != "" && loginOf(accounts, r) == "" })
}

// loginOf gives the login of a counted row; "" when it has none.
func loginOf(a reportdoc.Accounts, r reportdoc.Counted) string {
	hour, err := time.Parse(time.RFC3339, r.Hour)
	if a.LoginOf == nil || err != nil || r.Organization == "" {
		return ""
	}
	return a.LoginOf(r.Organization, hour)
}

// named is the rows with their logins, those of one hour, login and model
// together: two organisations' can have none.
func (m *Module) named(rows []reportdoc.Counted) reportdoc.Part[reportdoc.Tokens] {
	accounts := core.AccountsOfReport(m.c)
	if accounts.Reason != "" { // whose they are would be lost for good
		return reportdoc.NotRead[reportdoc.Tokens](accounts.Reason)
	}
	var out []reportdoc.Tokens
	at := map[[3]string]int{}
	for _, r := range rows {
		login := loginOf(accounts, r)
		key := [3]string{r.Hour, login, r.Model}
		i, there := at[key]
		if !there {
			at[key] = len(out)
			if r.Login = nil; login != "" {
				r.Login = &login
			}
			out = append(out, r.Tokens)
			continue
		}
		t := &out[i]
		t.Calls += r.Calls
		t.Input += r.Input
		t.Output += r.Output
		t.CacheWrite5m += r.CacheWrite5m
		t.CacheWrite1h += r.CacheWrite1h
		t.CacheRead += r.CacheRead
		t.CostUSD = together(t.CostUSD, r.CostUSD)
	}
	for i := range out {
		out[i].CostUSD = rounded(out[i].CostUSD)
	}
	return reportdoc.Given(out)
}

// together is the cost of two; not known when one's is not.
func together(a, b *float64) *float64 {
	if a == nil || b == nil {
		return nil
	}
	sum := *a + *b
	return &sum
}

// rounded is a cost to the millionth of a dollar, the smallest JSON writes
// without an exponent.
func rounded(usd *float64) *float64 {
	if usd == nil {
		return nil
	}
	r := math.Round(*usd*1e6) / 1e6
	return &r
}

// whole is the report with its tokens.
func (m *Module) whole(w wanted, tokens reportdoc.Part[reportdoc.Tokens]) reportdoc.Report {
	parts, accounts := core.ReportParts(m.c, w.period), core.AccountsOfReport(m.c)
	r := reportdoc.Report{Schema: reportdoc.Schema, Kind: reportdoc.Kind, Since: utc(w.period.Since), Until: utc(w.period.Until),
		TimeZone: clock.ZoneName(m.c.Now().In(time.Local)), Host: m.host(accounts.InUse), Usage: parts.Usage, Tokens: tokens, FolderDays: parts.FolderDays}
	if w.every != "" {
		r.Every = &w.every
	}
	named := map[string]bool{}
	note := func(login *string) {
		if login != nil {
			named[*login] = true
		}
	}
	if accounts.InUse != nil {
		note(accounts.InUse.ID)
	}
	for _, u := range r.Usage.Rows {
		note(u.Login)
	}
	for _, t := range r.Tokens.Rows {
		note(t.Login)
	}
	if accounts.Reason != "" {
		r.Logins = reportdoc.NotRead[reportdoc.Login](accounts.Reason)
		return r
	}
	var logins []reportdoc.Login
	for _, a := range accounts.Rows {
		if named[a.Login] {
			if plan := parts.Plans[a.Login]; plan != "" {
				a.Plan = &plan
			}
			logins = append(logins, a)
		}
	}
	r.Logins = reportdoc.Given(logins)
	return r
}

func utc(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func (m *Module) host(login *reportdoc.HostLogin) reportdoc.Host {
	h := reportdoc.Host{ID: m.id, Name: m.c.Host(), System: m.c.Environment(), User: userName(), Nestbox: m.c.Version(), Login: login}
	f := m.c.Facts()
	for _, folder := range append([]string{core.EntryFolder}, f.Folders()...) {
		if v := f.ClaudeVersion(ipc.Folder(folder)); v != "" {
			h.ClaudeCode = &v
			break
		}
	}
	return h
}

func userName() string {
	if u, err := user.Current(); err == nil && u.Username != "" {
		return u.Username
	}
	return os.Getenv("USER")
}

// installation is the random id of this installation, made once.
func installation(tx *store.Tx) (id string, err error) {
	err = tx.QueryRow(`SELECT id FROM reports_host`).Scan(&id)
	if !errors.Is(err, sql.ErrNoRows) {
		return id, err
	}
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	id = hex.EncodeToString(b)
	_, err = tx.Exec(`INSERT INTO reports_host (id) VALUES (?)`, id)
	return id, err
}

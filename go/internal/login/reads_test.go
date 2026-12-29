package login_test

import (
	"errors"
	"fmt"
	"nestbox/internal/claudetext"
	"os"
	"slices"
	"testing"
	"time"

	"nestbox/internal/claudecli"
	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/coretest"
	"nestbox/internal/login"
	"nestbox/internal/store"
)

// ask asks for a read of the login at once, as a service's output does.
func (f *fixture) ask() {
	f.w.c.Notify(core.NotifyLoginCheck, core.LoginCheck{Folder: "a", Reason: "login_invalid"})
	f.h.Settle()
}

// counted runs do and gives how often the login and its text were read in it.
func (f *fixture) counted(do func()) (reads, texts int) {
	r, x := f.cl.readCount(), f.cl.textCount()
	do()
	return f.cl.readCount() - r, f.cl.textCount() - x
}

func (f *fixture) wantWindow(what, earlier, later string) {
	f.t.Helper()
	if w := f.status().Logins[0].Expires; w.Earlier != earlier || w.Later != later {
		f.t.Errorf("%s: %+v, want %s and %s", what, w, earlier, later)
	}
}

func TestTheTextIsReadOnceAnHourHoweverOftenTheLoginIsRead(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	if f.cl.textCount() == 0 {
		t.Fatal("the text was not read at the start")
	}
	reads, texts := f.counted(func() {
		for range 5 {
			f.h.Advance(10 * time.Minute)
			f.ask()
		}
	})
	if reads != 5 || texts != 0 {
		t.Errorf("%d reads and %d of the text in fifty minutes, want 5 and 0", reads, texts)
	}
	f.wantWindow("between two reads of the text", rfc(earlier), rfc(earlier.Add(48*time.Hour)))
	// The hour of the text goes on from its own last read, not from that of the login.
	if reads, texts = f.counted(func() { f.h.Advance(10 * time.Minute) }); reads != 1 || texts != 1 {
		t.Errorf("%d reads and %d of the text once its hour was over, want 1 and 1", reads, texts)
	}
	if reads, texts = f.counted(func() { f.h.Advance(3 * time.Hour) }); reads != 3 || texts != 3 {
		t.Errorf("%d reads and %d of the text in three quiet hours, want 3 and 3", reads, texts)
	}
}

func TestTheTextIsReadAtOnceWhenTheLoginChanged(t *testing.T) {
	t.Parallel()
	at := func(d time.Duration) string { return rfc(earlier.Add(d)) }
	first := credFile{LoggedIn: true, Method: claudecli.MethodClaudeAI, Earlier: at(0), Later: at(48 * time.Hour), Email: "acct1", Org: "org1"}
	for name, change := range map[string]func(*credFile){
		"renewed":              func(c *credFile) { c.Earlier, c.Later = at(24*time.Hour), at(72*time.Hour) },
		"another address":      func(c *credFile) { c.Email, c.Earlier = "acct2", at(24*time.Hour) },
		"another organisation": func(c *credFile) { c.Org, c.Earlier = "org2", at(24*time.Hour) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, "a")
			f.writeLogin(first)
			f.ask()
			f.h.Advance(time.Minute)
			now := first
			change(&now)
			f.writeLogin(now)
			if reads, texts := f.counted(f.ask); reads != 1 || texts != 1 {
				t.Errorf("%d reads and %d of the text", reads, texts)
			}
			f.wantWindow("changed", at(24*time.Hour), now.Later)
		})
	}
}

func TestTheLaterEndComesFromTheJSONAloneAndFromTheTextWhereItLacksIt(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	later := rfc(earlier.Add(48 * time.Hour))
	f.cl.mu.Lock()
	f.cl.textErr = errors.New("no such option")
	f.cl.mu.Unlock()
	f.h.Advance(time.Hour)
	f.wantWindow("the text of the same login not to be read", rfc(earlier), later)

	// Renewed while the text cannot be read: the end of the JSON, and no earlier end of the login before.
	moved := rfc(earlier.Add(96 * time.Hour))
	f.writeLogin(credFile{LoggedIn: true, Method: claudecli.MethodClaudeAI, Earlier: rfc(earlier.Add(48 * time.Hour)), Later: moved, Email: "acct1"})
	f.ask()
	f.wantWindow("renewed, the text not to be read", login.StateUnknown, moved)
	if reads, texts := f.counted(func() { f.h.Advance(3 * coredecl.RecheckInterval) }); reads != 3 || texts != 3 {
		t.Errorf("%d reads and %d of the text in three minutes, want one of each a minute", reads, texts)
	}
	f.cl.mu.Lock()
	f.cl.textErr, f.cl.noEnd = nil, true
	f.cl.mu.Unlock()
	f.h.Advance(coredecl.RecheckInterval)
	f.wantWindow("the text again, the JSON without the end", rfc(earlier.Add(48*time.Hour)), moved)
	if _, texts := f.counted(f.ask); texts != 0 {
		t.Error("a login whose JSON names no end counts as changed at each read")
	}
	f.wantWindow("between two reads of the text, the JSON without the end", rfc(earlier.Add(48*time.Hour)), moved)
}

func TestNoTextIsAskedForWhileLoggedOut(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	f.writeLogin(credFile{Method: "none"})
	f.ask()
	if reads, texts := f.counted(func() { f.h.Advance(2 * time.Hour) }); reads != 120 || texts != 0 {
		t.Errorf("%d reads and %d of the text in two hours logged out", reads, texts)
	}
	f.wantWindow("logged out", "", "") // it has no end: nothing that could not be read
}

func TestAReadSaysWhenItBeganWhetherItWorkedAndWhichOrganisationItNamed(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	one := credFile{LoggedIn: true, Method: claudecli.MethodClaudeAI, Later: rfc(earlier), Email: "acct1", Org: "org1"}
	key, without, out := one, one, credFile{Method: "none"}
	key.Method, without.Org = "api_key", ""
	for _, c := range []struct {
		what   string
		login  credFile
		err    error
		worked bool
		org    string
	}{
		{"a claude.ai login", one, nil, true, "org1"},
		{"a failed read", one, errors.New("timed out"), false, ""},
		{"a login by a key", key, nil, true, ""},
		{"no organisation", without, nil, true, ""},
		{"logged out", out, nil, true, ""},
	} {
		f.h.Advance(time.Second)
		f.writeLogin(c.login)
		f.cl.mu.Lock()
		f.cl.readErr = c.err
		f.cl.mu.Unlock()
		n, now := len(f.w.told), f.h.Clock.Now()
		f.ask()
		if len(f.w.told) != n+1 {
			t.Fatalf("%s: told %d times", c.what, len(f.w.told)-n)
		}
		if got, want := f.w.told[n], (core.LoginRead{Began: now, Worked: c.worked, Organization: c.org}); got != want {
			t.Errorf("%s: told %+v, want %+v", c.what, got, want)
		}
	}
}

func TestTheRecordNamesTheLoginThatWasRead(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	first, _ := os.ReadFile(f.cl.creds)
	f.writeLogin(credFile{LoggedIn: true, Method: claudecli.MethodClaudeAI, Later: rfc(earlier), Email: "acct2"})
	f.ask()
	// A row of another login is none of this one, whichever was read last.
	err := f.w.c.Tx(func(tx *store.Tx) error {
		var rows, named int
		if err := tx.QueryRow(`SELECT count(*), sum(login = 'default') FROM login_reads`).Scan(&rows, &named); err != nil {
			return err
		}
		if rows != 2 || named != 2 {
			t.Errorf("%d rows, %d of the login default, want 2 and 2", rows, named)
		}
		_, err := tx.Exec(`INSERT INTO login_reads (login, read_at, state, email_hash, org_hash) VALUES ('web', 1, 'invalid', 'acct9', 'org9')`)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	f.ask()
	f.cl.mu.Lock()
	f.cl.readErr = errors.New("timed out")
	f.cl.mu.Unlock()
	f.h.Restart()
	if s := f.status().Logins[0].State; s != login.StateValid {
		t.Errorf("after a restart the login is %s by the row of another", s)
	}
	f.h.Settle()
	err = f.w.c.Tx(func(tx *store.Tx) error {
		var rows int
		if err := tx.QueryRow(`SELECT count(*) FROM login_reads WHERE login = 'default'`).Scan(&rows); err != nil {
			return err
		}
		if rows != 2 {
			t.Errorf("%d rows of the login after reads that found nothing new, want 2", rows)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// The recorded account is that of this login too: it is in use again.
	f.cl.mu.Lock()
	f.cl.readErr = nil
	f.cl.mu.Unlock()
	if err := os.WriteFile(f.cl.creds, first, 0o600); err != nil {
		t.Fatal(err)
	}
	f.ask()
	if n := len(f.open("account_changed")); n != 0 {
		t.Errorf("%d events open with the recorded account in use again", n)
	}
}

func TestTheReadAtTheEndOfARenewalIsToldToo(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	f.h.Advance(time.Minute)
	n, now := len(f.w.told), f.h.Clock.Now()
	f.renew(func(string) error {
		f.writeLogin(credFile{LoggedIn: true, Method: claudecli.MethodClaudeAI, Earlier: rfc(earlier.Add(time.Hour)),
			Later: rfc(earlier.Add(72 * time.Hour)), Email: "acct1", Org: "org1"})
		return nil
	})
	if want := (core.LoginRead{Began: now, Worked: true, Organization: "org1"}); len(f.w.told) <= n || f.w.told[n] != want {
		t.Errorf("told %+v, want %+v first", f.w.told[n:], want)
	}
}

// failText has the text of the login fail, or not.
func (f *fixture) failText(err error) {
	f.cl.mu.Lock()
	f.cl.textErr = err
	f.cl.mu.Unlock()
}

func TestATextThatFailsWithinItsHourIsTriedAgainAfterAMinute(t *testing.T) {
	t.Parallel()
	first, moved := rfc(earlier), rfc(earlier.Add(24*time.Hour))
	renewed := credFile{LoggedIn: true, Method: claudecli.MethodClaudeAI, Earlier: moved, Later: rfc(earlier.Add(72 * time.Hour)), Email: "acct1", Token: "t2"}
	for name, c := range map[string]struct {
		do      func(*fixture)
		earlier string // while the text fails
		after   string
	}{
		"the login changed by hand": {func(f *fixture) { f.writeLogin(renewed); f.ask() }, login.StateUnknown, moved},
		"renewed":                   {func(f *fixture) { f.renew(func(string) error { f.writeLogin(renewed); return nil }) }, login.StateUnknown, moved},
		"a renewal that failed":     {func(f *fixture) { f.renew(func(string) error { return claudecli.ErrLoginFailed }) }, first, first},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, "a")
			f.h.Advance(5 * time.Minute)
			f.failText(errors.New("timed out"))
			c.do(f)
			if got := f.status().Logins[0].Expires.Earlier; got != c.earlier {
				t.Errorf("while the text fails: %s, want %s", got, c.earlier)
			}
			f.failText(nil)
			if _, texts := f.counted(func() { f.h.Advance(coredecl.RecheckInterval) }); texts != 1 {
				t.Errorf("the text was read %d times in the next minute", texts)
			}
			if got := f.status().Logins[0].Expires.Earlier; got != c.after {
				t.Errorf("a minute later: %s, want %s", got, c.after)
			}
		})
	}
}

// A read tells what its answer shows that the version gives; the text only where it
// was read, and a read that failed or an answer that cannot tell nothing.
func TestAReadTellsWhatTheVersionGives(t *testing.T) {
	t.Parallel()
	f := newFixtureOf(t, "2.1.360", coretest.Options{}, "a")
	var got []string
	f.w.c.On(core.OnNotify(core.NotifyCapabilitySeen, core.Report, func(data any) {
		s := data.(core.CapabilitySeen)
		got = append(got, fmt.Sprintf("%s %s %v", s.Version, s.Capability, s.There))
	}))
	want := func(what string, want ...string) {
		t.Helper()
		if !slices.Equal(got, want) {
			t.Errorf("%s: told %q, want %q", what, got, want)
		}
		got = nil
	}
	f.ask()
	want("an answer that tells nothing")
	f.cl.has = func(a *claudecli.Auth) { a.HasEnds, a.HasAccount = claudetext.HasNot, claudetext.HasIt }
	f.cl.early = claudetext.HasNot
	f.ask()
	want("the answer alone", "2.1.360 login_end false", "2.1.360 account_identity true")
	f.h.Advance(time.Hour)
	want("with the text", "2.1.360 login_end false", "2.1.360 login_end_early false", "2.1.360 account_identity true")
	f.cl.readErr = errors.New("no answer in time")
	f.ask()
	want("a read that failed")
}

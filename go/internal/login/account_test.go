package login_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"nestbox/internal/claudecli"
	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/ipc"
)

// logIn writes a login and has it read.
func (f *fixture) logIn(method, email, org string) {
	f.t.Helper()
	f.h.Advance(time.Second)
	f.writeLogin(credFile{LoggedIn: true, Method: method, Earlier: rfc(earlier), Later: rfc(earlier.Add(48 * time.Hour)), Email: email, Org: org})
	f.ask()
}

func TestOnlyAClaudeAILoginThatNamesAnotherAccountIsAChange(t *testing.T) {
	t.Parallel()
	const ai = claudecli.MethodClaudeAI
	for _, c := range []struct {
		what               string
		method, email, org string
		change             bool
		inUse              string
	}{
		{"the same", ai, "acct1", "org1", false, "org1"},
		{"another organisation", ai, "acct1", "org2", true, "org2"},
		{"another address", ai, "acct2", "org1", true, "org1"},
		{"no organisation", ai, "acct1", "", false, "org1"},
		{"no address", ai, "", "org1", false, "org1"},
		{"no address, another organisation", ai, "", "org2", true, "org2"},
		{"no account at all", ai, "", "", false, "org1"},
		{"a key of another organisation", "api_key", "acct2", "org2", false, "org1"},
		{"a token of another organisation", "oauth_token", "acct2", "org2", false, "org1"},
	} {
		t.Run(c.what, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, "a")
			f.logIn(ai, "acct1", "org1")
			f.runsUnder("a", "org1")
			check := func(when string) {
				t.Helper()
				if n := len(f.open("account_changed")); (n == 1) != c.change {
					t.Errorf("%s: %d events open", when, n)
				}
				if got := f.h.W.Facts().Account(); got != c.inUse {
					t.Errorf("%s: in use %q, want %q", when, got, c.inUse)
				}
				if got := f.h.W.Facts().OtherAccount(ipc.Folder("a")); got != (c.inUse != "org1") {
					t.Errorf("%s: marked %v", when, got)
				}
			}
			f.logIn(c.method, c.email, c.org)
			check("read")
			f.h.Restart()
			check("after a restart of the warden")

			// What a read did not name is not forgotten: the next change is seen, and the
			// recorded account is not another one.
			if c.change {
				f.logIn(ai, "acct1", "org1")
				if n := len(f.open("account_changed")); n != 0 {
					t.Errorf("the recorded account again: %d events open", n)
				}
			}
			f.logIn(ai, "", "org9")
			if n := len(f.open("account_changed")); n != 1 {
				t.Errorf("another organisation later: %d events open", n)
			}
		})
	}
}

func TestTheAccountInUseStaysWhileLoggedOut(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	f.logIn(claudecli.MethodClaudeAI, "acct1", "org1")
	f.logIn(claudecli.MethodClaudeAI, "acct2", "org2")
	f.writeLogin(credFile{Method: "none"})
	f.ask()
	if got := f.h.W.Facts().Account(); got != "org2" {
		t.Errorf("logged out: %q", got)
	}
	f.h.Restart()
	if got := f.h.W.Facts().Account(); got != "org2" {
		t.Errorf("logged out, after a restart of the warden: %q", got)
	}
	if n := len(f.open("account_changed")); n != 1 {
		t.Errorf("%d events open", n)
	}
}

func TestAnAcknowledgementWhileTheRecordedAccountIsInUseAgainLetsTheNextChangeOpenAnEvent(t *testing.T) {
	t.Parallel()
	for name, taken := range map[string]func(*fixture){
		"taken up at once": func(f *fixture) {
			f.w.c.Notify(core.NotifyEventAcknowledged, core.EventAcknowledged{Code: "account_changed"})
			f.h.Settle()
		},
		"no warden took it up": func(f *fixture) { f.h.Restart() },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, "a")
			f.logIn(claudecli.MethodClaudeAI, "acct1", "org1")
			f.logIn(claudecli.MethodClaudeAI, "acct2", "org2")
			f.runsUnder("a", "org2")
			f.logIn(claudecli.MethodClaudeAI, "acct1", "org1")
			ev := f.open("account_changed")
			if len(ev) != 1 || ev[0].Fields["folders"] != "a" || ev[0].Fields["command"] != "nestbox restart a" {
				t.Fatalf("%+v", ev)
			}
			f.acknowledge()
			taken(f)
			if n := len(f.open("account_changed")); n != 0 {
				t.Fatalf("%d open after the acknowledgement", n)
			}
			f.logIn(claudecli.MethodClaudeAI, "acct3", "org3")
			if n := len(f.open("account_changed")); n != 1 {
				t.Errorf("the next change: %d open", n)
			}
		})
	}
}

// The event stays while a service runs under the account that was in use meanwhile, whichever
// warden opened it, and closes with the last one's restart.
func TestTheEventOfAnAccountThatIsBackClosesUnderTheNextWarden(t *testing.T) {
	t.Parallel()
	for name, later := range map[string]bool{"while the next one runs": true, "before the next one ran": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, "a", "b")
			f.logIn(claudecli.MethodClaudeAI, "acct1", "org1")
			f.logIn(claudecli.MethodClaudeAI, "acct2", "org2")
			f.runsUnder("a", "org1")
			f.runsUnder("b", "org2")
			f.logIn(claudecli.MethodClaudeAI, "acct1", "org1")
			if ev := f.open("account_changed"); len(ev) != 1 || ev[0].Fields["folders"] != "b" {
				t.Fatalf("%+v", ev)
			}
			if !later {
				f.w.under["b"] = "org1"
			}
			f.h.Restart()
			f.h.Advance(2 * coredecl.RecheckInterval)
			if later {
				if ev := f.open("account_changed"); len(ev) != 1 || ev[0].Fields["folders"] != "b" {
					t.Fatalf("under the next warden: %+v", ev)
				}
				f.runsUnder("b", "org1")
			}
			if ev := f.open("account_changed"); len(ev) != 0 {
				t.Errorf("open though no service runs under another account: %+v", ev)
			}
		})
	}
}

// After a restart of the warden that reads nothing, the account before the renewal is
// the one that was read last.
func TestTheAccountBeforeARenewalIsKnownAfterARestart(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	f.logIn(claudecli.MethodClaudeAI, "acct1", "org1")
	f.runsUnder("a", "org1")
	f.cl.mu.Lock()
	f.cl.readErr = errors.New("timed out")
	f.cl.mu.Unlock()
	f.h.Restart()
	_, end := f.renew(func(string) error {
		f.cl.mu.Lock()
		f.cl.readErr = nil
		f.cl.mu.Unlock()
		f.writeLogin(credFile{LoggedIn: true, Method: claudecli.MethodClaudeAI, Earlier: rfc(earlier.Add(time.Hour)),
			Later: rfc(earlier.Add(72 * time.Hour)), Email: "acct2", Org: "org1"})
		return nil
	})
	if !strings.Contains(end, "not yet used in a") {
		t.Errorf("the renewal says %q", end)
	}
}

// A service that starts while the last read of a renewal runs is read for once more.
func TestAReadAskedForAtTheEndOfARenewalIsMade(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	asked := false
	f.cl.onWindow = func() {
		if !asked {
			asked = true
			f.w.c.Notify(core.NotifyLoginCheck, core.LoginCheck{Folder: "a", Reason: core.ServiceStarted})
		}
	}
	n := len(f.w.told)
	f.renew(func(string) error {
		f.writeLogin(credFile{LoggedIn: true, Method: claudecli.MethodClaudeAI, Earlier: rfc(earlier.Add(time.Hour)),
			Later: rfc(earlier.Add(72 * time.Hour)), Email: "acct1"})
		return nil
	})
	if got := len(f.w.told) - n; !asked || got != 2 {
		t.Errorf("%d reads told, want that of the renewal and one more", got)
	}
}

func TestTheStartOfAServiceIsNoWordOfAFailedLogin(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	reads, _ := f.counted(func() {
		f.w.c.Notify(core.NotifyLoginCheck, core.LoginCheck{Folder: "a", Reason: core.ServiceStarted})
		f.h.Settle()
	})
	if reads != 1 {
		t.Errorf("%d reads", reads)
	}
	if n := len(f.h.Logs.Find("", "login.check", "", "")); n != 0 {
		t.Errorf("%d log lines that a service's output asked", n)
	}
}

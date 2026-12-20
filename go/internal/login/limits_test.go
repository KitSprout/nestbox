package login_test

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/login"
)

func declaredLimits(t *testing.T) map[string]decl.Limit {
	t.Helper()
	d := decl.New(login.Name)
	login.New().Declare(d)
	out := map[string]decl.Limit{}
	for _, l := range d.Limits() {
		out[l.Name] = l
	}
	return out
}

// With a login that has expired, or is about to, nestbox starts no login of
// its own: only a person starting a renewal does, and the code is theirs.
//
//gate:slow it moves the clock through a day and more of the login's checks, each run as the service runs it; the time follows the host's load
func TestNestboxNeverStartsALoginWithoutAPerson(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "web")
	f.jump(earlier.Add(-time.Hour)) // the reminder days pass
	f.writeLogin(credFile{LoggedIn: false})
	f.jump(earlier.Add(time.Hour)) // the login fails: every service is held
	if len(f.open("login_invalid")) != 1 {
		t.Fatalf("the invalid login was not noticed: %+v", f.h.Events(true))
	}
	f.h.Advance(24 * time.Hour)
	f.cl.mu.Lock()
	starts, codes := f.cl.starts, f.cl.codes
	f.cl.mu.Unlock()
	if starts != 0 || codes != 0 {
		t.Fatalf("a login was started by nestbox: %d starts, %d codes", starts, codes)
	}
	// A person asks for the renewal, and only then does one start.
	if r := f.h.Call(coretest.Terminal(), true, login.OpRenewStart, nil); !r.OK {
		t.Fatalf("renewal: %+v", r.Error)
	}
	f.cl.mu.Lock()
	starts = f.cl.starts
	f.cl.mu.Unlock()
	if starts != 1 {
		t.Fatalf("starts after the request: %d", starts)
	}
}

// On a Mac whose login is in the keychain and cannot be read while nobody is
// logged in to the desktop, no read ever works, and the login's entry is
// unknown; the limit is stated for macOS only. A read that fails after an
// earlier one worked leaves the last state, which is the entry's too.
func TestAKeychainLoginThatCannotBeReadShowsAsUnknownAndTheLimitIsMacOnly(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.cl.mu.Lock()
	f.cl.readErr = errors.New("the keychain is locked: nobody is logged in to the desktop")
	f.cl.mu.Unlock()
	g := &fixture{t: t, w: &world{}, cl: f.cl}
	g.h = coretest.New(t, coretest.Options{}, g.w, &fresh{cl: f.cl})
	g.h.Advance(time.Hour)
	if e := g.status().Logins[0]; e.State != login.StateUnknown || e.Expires.Earlier != login.StateUnknown {
		t.Fatalf("the unreadable login: %+v", e)
	}
	if len(g.h.EventsOf("login_invalid")) != 0 {
		t.Fatalf("an unreadable login was taken for an invalid one: %+v", g.h.Events(true))
	}
	l, ok := declaredLimits(t)["login_keychain_locked"]
	if !ok || !slices.Equal(l.Environments, []string{"macos"}) || !strings.Contains(l.Text, "unknown") {
		t.Fatalf("the limit: %+v", l)
	}
}

// Each login needs its own browser login, so several renew one after another;
// logins on different hosts are reminded and renewed separately; commands
// can read the login data while no sandbox contains them. Each is a stated
// limit, and the reminder names its own host.
func TestTheLimitsOfSeveralLoginsOfSeveralHostsAndOfCommandsReadingTheLoginAreStated(t *testing.T) {
	t.Parallel()
	got := declaredLimits(t)
	for name, want := range map[string]string{
		"login_one_at_a_time":       "one after another",
		"login_hosts_separate":      "separately",
		"login_commands_read_login": "ithout a sandbox",
	} {
		l, ok := got[name]
		if !ok || !strings.Contains(l.Text, want) {
			t.Errorf("limit %s: %+v, want a statement with %q", name, l, want)
		}
		if len(l.Environments) != 0 {
			t.Errorf("limit %s is stated for %v only", name, l.Environments)
		}
	}
	if !strings.Contains(got["login_commands_read_login"].Text, "status marks") {
		t.Errorf("the limit does not say where the bypass mark shows: %s", got["login_commands_read_login"].Text)
	}
	f := newFixture(t)
	f.jump(earlier.Add(-7 * 24 * time.Hour))
	ev := f.h.EventsOf("login_expiring")
	if len(ev) != 1 || ev[0].Fields["host"] != "box" || !strings.Contains(ev[0].ToDo, "nestbox login renew") {
		t.Fatalf("the reminder does not name its own host: %+v", ev)
	}
}

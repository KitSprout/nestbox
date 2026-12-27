package setup

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nestbox/internal/claudecli"
	"nestbox/internal/fakeclaude"
	"nestbox/internal/fsx"
	"nestbox/internal/layout"
)

func TestALoggedOutHostIsShownTheLoginAddressAndTakesThePastedCode(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.claude.statuses = []claudecli.Auth{loggedOut, loggedIn}
	m.claude.session = &stubLogin{url: "https://claude.ai/login?x=1"}
	m.in.WriteString("  the-code \n")
	m.mustRun()
	contains(t, m.out.String(), "https://claude.ai/login?x=1")
	contains(t, m.out.String(), "paste the code")
	if got := m.claude.session.codes; len(got) != 1 || got[0] != "the-code" {
		t.Errorf("codes passed on: %q", got)
	}
	if !m.claude.session.closed {
		t.Error("the login session was not closed")
	}
	if strings.Contains(m.out.String()+m.warn.String(), "the-code") {
		t.Error("the code was echoed")
	}
}

func TestALoggedInHostIsNotAskedToLogIn(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.claude.session = nil // StartLogin would fail the run
	m.mustRun()
	if strings.Contains(m.out.String(), "paste the code") {
		t.Errorf("a logged-in host was asked to log in:\n%s", m.out)
	}
}

func TestTheLoginIsReadOnEveryRun(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.mustRun()
	first := m.claude.asked
	m.mustRun()
	if m.claude.asked <= first {
		t.Errorf("the login was not read again (%d reads)", m.claude.asked)
	}
	// a login that was lost since asks again where nestbox does not run
	m.sh.loaded = false
	m.claude.statuses = []claudecli.Auth{loggedOut, loggedIn}
	m.claude.asked = 0
	m.claude.session = &stubLogin{url: "https://claude.ai/login"}
	m.in.WriteString("c\n")
	m.mustRun()
	if len(m.claude.session.codes) != 1 {
		t.Error("a lost login was not asked for again")
	}
}

func TestALoginByApiKeyIsNotEnoughForRemoteControl(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.claude.statuses = []claudecli.Auth{{LoggedIn: true, Method: "api_key"}, loggedIn}
	m.claude.session = &stubLogin{url: "https://claude.ai/login"}
	m.in.WriteString("c\n")
	m.mustRun()
	contains(t, m.out.String(), "needs a claude.ai login")
	if len(m.claude.session.codes) != 1 {
		t.Error("no login was started")
	}
}

func TestALoginThatCannotBeReadStopsInstall(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.claude.authErr = errors.New("auth status did not answer")
	err := m.run()
	if err == nil {
		t.Fatal("install went on")
	}
	contains(t, err.Error(), "not known whether this host is logged in")
	if m.rows("")[stepLogin] != "" {
		t.Error("the login step was recorded")
	}
	if _, err := os.Lstat(m.lay.Shortcut()); err == nil {
		t.Error("a step after the login ran")
	}
}

func TestACodeThatIsNotAcceptedStopsInstallAndSaysWhy(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.claude.statuses = []claudecli.Auth{loggedOut}
	m.claude.session = &stubLogin{url: "https://claude.ai/login", err: claudecli.ErrLoginFailed}
	m.in.WriteString("secret-wrong\n")
	err := m.run()
	if err == nil {
		t.Fatal("install went on")
	}
	contains(t, err.Error(), "the code was not accepted")
	if strings.Contains(err.Error()+m.out.String(), "secret-wrong") {
		t.Error("the code appears in the output")
	}
}

func TestAnEndOfInputWithoutACodeStopsInstall(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.claude.statuses = []claudecli.Auth{loggedOut}
	m.claude.session = &stubLogin{url: "https://claude.ai/login"}
	err := m.run()
	if err == nil {
		t.Fatal("install went on")
	}
	contains(t, err.Error(), "no code was entered")
	if len(m.claude.session.codes) != 0 || !m.claude.session.closed {
		t.Error("the login was not abandoned")
	}
}

func TestALoginThatStaysInvalidAfterTheCodeStopsInstall(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.claude.statuses = []claudecli.Auth{loggedOut}
	m.claude.session = &stubLogin{url: "https://claude.ai/login"}
	m.in.WriteString("c\n")
	err := m.run()
	if err == nil {
		t.Fatal("install went on")
	}
	contains(t, err.Error(), "still not a claude.ai login")
}

// The stand-in executable of the release site is a script that runs this
// test binary as the stand-in Claude Code; install then verifies it through
// the real command runner and reads its login.
//
//gate:slow starts the stand-in Claude Code as three processes
func TestClaudeCodeIsVerifiedAndTheLoginReadThroughTheStandIn(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	m.site.AddVersion(t, claudeVersion, "linux-x64", []byte("#!/bin/sh\nexec '"+self+"' \"$@\"\n"))
	_, env := fakeclaude.Setup(t, fakeclaude.Control{Version: claudeVersion,
		Auth: map[string]any{"loggedIn": true, "authMethod": "claude.ai"}})
	m.cfg.Claude = func(exe string, _ []string) (claudecli.Claude, error) { return claudecli.New(exe, env, m.clk, nil) }
	m.mustRun()
	contains(t, m.warn.String(), "Downloading Claude Code "+claudeVersion+"...\n")
	if filepath.Base(m.rows("")["claude:info"]) == "" {
		t.Error("the verified version is not recorded")
	}
}

func TestInstallsLoginWaitsForARenewalUnderWay(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.claude.statuses = []claudecli.Auth{loggedOut, loggedIn}
	m.claude.session = &stubLogin{url: "https://claude.ai/login"}
	m.in.WriteString("c\n")
	if err := os.MkdirAll(filepath.Dir(m.lay.RenewLock()), 0o700); err != nil {
		t.Fatal(err)
	}
	release, err := fsx.TryLock(m.lay.RenewLock())
	if err != nil {
		t.Fatal(err)
	}
	err = m.run()
	release()
	if err == nil || !strings.Contains(err.Error(), "renewal is under way") || len(m.claude.session.codes) != 0 {
		t.Fatalf("err %v, codes %v", err, m.claude.session.codes)
	}
}

// On a host with no login, the system service, whose warden would start the
// entry's service and find no login, starts only once the login is done, so
// the entry is not held for the login install is itself about to ask for.
func TestTheSystemServiceStartsOnlyAfterTheLoginOfAFirstInstall(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.claude.statuses = []claudecli.Auth{loggedOut, loggedIn}
	m.claude.session = &stubLogin{url: "https://claude.ai/login"}
	m.in.WriteString("c\n")
	codesAtStart := -1
	m.sh.onLoad = func() { codesAtStart = len(m.claude.session.codes) }
	m.mustRun()
	if codesAtStart != 1 {
		t.Errorf("the system service started with %d login codes given, not after the login", codesAtStart)
	}
	if strings.Contains(m.out.String()+m.warn.String(), "needs_action") {
		t.Errorf("a first install printed a needs-action line:\n%s%s", m.out, m.warn)
	}
}

// A first install stopped at the login leaves no system service running: it
// would only hold the entry for a login that is not there.
func TestAnInstallStoppedAtTheLoginHasNotStartedTheSystemService(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.claude.statuses = []claudecli.Auth{loggedOut}
	m.claude.session = &stubLogin{url: "https://claude.ai/login"}
	if err := m.run(); err == nil {
		t.Fatal("install passed without a login code")
	}
	if n := m.sh.count("systemctl --user enable --now"); n != 0 {
		t.Errorf("the system service was started %d times before the login", n)
	}
	if rows := m.rows(""); rows[stepClaude] != "done" || rows[stepSystemService] != "" {
		t.Errorf("rows after the stop at the login: %v", rows)
	}
}

package setup

import (
	"context"
	"errors"
	"testing"

	"nestbox/internal/api"
	"nestbox/internal/claudecli"
	"nestbox/internal/layout"
)

const restartCall = "systemctl --user restart"

func (m *host) wantRestarts(when string, want int) {
	m.t.Helper()
	if n := m.sh.count(restartCall); n != want {
		m.t.Fatalf("%s: %d restarts of the system service, want %d\n%s%s", when, n, want, m.out, m.warn)
	}
}

// upgradeStopped is a host whose install of 1.1.0 over a running 1.0.0
// stopped at the login: bin/nestbox names 1.1.0, the system service runs
// 1.0.0.
func upgradeStopped(t *testing.T) *host {
	t.Helper()
	m := newHost(t, layout.Linux)
	m.warden.version = "1.0.0"
	m.mustRun()
	m.setSelf("nestbox program, build 2")
	m.cfg.Version = "1.1.0"
	m.claude.statuses, m.claude.asked = []claudecli.Auth{loggedOut}, 0
	if err := m.run(); err == nil {
		t.Fatal("the install did not stop at the login")
	}
	m.wantRestarts("after the install that stopped", 0)
	m.claude.statuses, m.claude.asked = []claudecli.Auth{loggedIn}, 0
	return m
}

//gate:slow several installs in one test, each recording and fsyncing its steps; the time follows the host's load
func TestAnInstallAfterOneThatStoppedBeforeItsRestartMakesTheRestart(t *testing.T) {
	t.Parallel()
	m := upgradeStopped(t)
	m.mustRun()
	m.wantRestarts("while 1.0.0 runs", 1)
	contains(t, m.out.String(), "Restarting the system service to run the new program")
	m.warden.version = "1.1.0"
	m.mustRun()
	m.wantRestarts("once 1.1.0 runs", 1)
	contains(t, m.out.String(), "nestbox is already installed")
}

//gate:slow several installs in one test, each recording and fsyncing its steps; the time follows the host's load
func TestAnInstallDoesNotRestartAServiceThatRunsItsVersionOrALaterOne(t *testing.T) {
	t.Parallel()
	for _, runs := range []string{"1.1.0", "1.2.0", "", "devel"} {
		m := upgradeStopped(t)
		m.warden.version = runs
		m.mustRun()
		m.wantRestarts("while "+runs+" runs", 0)
	}
}

//gate:slow several installs in one test, each recording and fsyncing its steps; the time follows the host's load
func TestARestartThatFailedIsMadeByTheNextInstall(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.warden.version = "1.0.0"
	m.mustRun()
	m.setSelf("nestbox program, build 2")
	m.cfg.Version = "1.1.0"
	m.sh.fail[restartCall] = errors.New("no bus")
	if err := m.run(); err == nil {
		t.Fatal("a failed restart was not reported")
	}
	delete(m.sh.fail, restartCall)
	m.mustRun()
	m.wantRestarts("after the next install", 2)
}

// apartPlatform is a platform whose restart from inside is ask.
type apartPlatform struct {
	Platform
	ask func() error
}

func (p apartPlatform) RestartApart(context.Context) error { return p.ask() }

//gate:slow several installs in one test, each recording and fsyncing its steps; the time follows the host's load
func TestARestartFromInsideThatCouldNotBeAskedForIsAskedForAgain(t *testing.T) {
	t.Parallel()
	m := upgradeStopped(t)
	m.cfg.Environ = append(m.cfg.Environ, serviceRoleEnv+"=folder")
	asked, answer := 0, errors.New("cannot ask")
	m.cfg.Platform = apartPlatform{m.cfg.Platform, func() error { asked++; return answer }}
	if err := m.run(); err == nil {
		t.Fatal("a restart that could not be asked for was not reported")
	}
	answer = nil
	m.mustRun()
	if asked != 2 {
		t.Fatalf("the restart was asked for %d times, want 2", asked)
	}
}

//gate:slow several installs in one test, each recording and fsyncing its steps; the time follows the host's load
func TestAnInstallThatCannotReadTheRunningVersionSaysSoAndDoesNotRestart(t *testing.T) {
	t.Parallel()
	m := upgradeStopped(t)
	for _, c := range []struct {
		err  error
		says string
	}{{errors.New("no answer"), "no answer"}, {api.ErrNoWarden, "the warden is not answering yet"}} {
		w := &failingWarden{err: c.err}
		m.cfg.Warden = w
		m.mustRun()
		m.wantRestarts("with no answer", 0)
		if want := "nestbox is already installed. The entry's state is unknown: " + c.says + ".\n"; m.out.String() != want {
			t.Errorf("the output is %q, want %q", m.out, want)
		}
		contains(t, m.warn.String(), "It is not known which nestbox version runs. If it is an earlier one, 1.1.0 runs from the "+
			"system service's next start, such as after a restart of this host.")
		if n := w.calls.Load(); n != 1 {
			t.Errorf("the warden was asked %d times", n)
		}
	}
}

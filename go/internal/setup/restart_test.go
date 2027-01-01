package setup

import (
	"context"
	"errors"
	"strings"
	"testing"

	"nestbox/internal/api"
	"nestbox/internal/claudecli"
	"nestbox/internal/layout"
	"nestbox/internal/setup/config"
	"nestbox/internal/setup/outcome"
	"nestbox/internal/switchlog"
)

const restartCall = "systemctl --user restart"

// The switch to another version is made whole before the login is asked for, so
// no question stands between its stages.
//
//gate:slow two installs in one test, each recording and fsyncing its steps; the time follows the host's load
func TestAnInstallWithoutALoginHasChangedTheVersionBefore(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.warden.version = "1.0.0"
	m.mustRun()
	m.setSelf("nestbox program, build 2")
	m.cfg.Version = "1.1.0"
	m.claude.statuses, m.claude.asked = []claudecli.Auth{loggedOut}, 0
	m.claude.session = &stubLogin{url: "https://login.example"}
	report, err := Run(context.Background(), m.cfg)
	if err != nil || report.Outcome != outcome.Installed || report.Exit != api.ExitOK {
		t.Fatalf("install without a login: %v, %+v", err, report)
	}
	if j := m.journal(); j.From != "1.0.0" || j.To != "1.1.0" || j.Result == nil || j.Result.Outcome != switchlog.OutcomeDone {
		t.Errorf("the journal is %+v", j)
	}
	m.wantLink("1.1.0")
}

// A warden of another version than the one in place is a reason to switch; one
// that names none, or cannot be asked, is not, and the latter is said.
//
//gate:slow several installs in one test, each recording and fsyncing its steps; the time follows the host's load
func TestARerunSwitchesOnlyWhereAnotherVersionIsKnownToRun(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.cfg.Version = "1.1.0"
	m.mustRun()
	for _, c := range []struct {
		runs     string
		switches bool
	}{{"1.1.0", false}, {"", false}, {"devel", false}, {"1.0.0", true}, {"1.2.0", true}} {
		m.clearJournal()
		m.warden.version = c.runs
		m.mustRun()
		j := m.journal()
		if (j != nil) != c.switches || j != nil && (j.From != c.runs || j.To != "1.1.0") {
			t.Errorf("while %q runs: the journal is %+v", c.runs, j)
		}
	}
	m.clearJournal()
	for _, c := range []struct {
		err  error
		says string
	}{{errors.New("no answer"), "no answer"}, {api.ErrNoWarden, "nestbox's background process is not answering yet"}} {
		w := &failingWarden{err: c.err}
		m.cfg.Warden = w
		m.out.Reset()
		m.warn.Reset()
		report, err := Run(context.Background(), m.cfg)
		if err != nil {
			t.Fatal(err)
		}
		if m.journal() != nil {
			t.Errorf("%v: a switch was made", c.err)
		}
		if want := "nestbox is already installed. The entry's state is unknown: " + c.says + ".\n"; m.out.String() != want {
			t.Errorf("the output is %q, want %q", m.out, want)
		}
		contains(t, m.warn.String(), "It is not known which nestbox version runs. If it is an earlier one, 1.1.0 runs from the "+
			"system service's next start, such as after a restart of this host.")
		if report.Exit != api.ExitWardenDown || report.Outcome != outcome.AlreadyInstalled {
			t.Errorf("exit %d, outcome %s", report.Exit, report.Outcome)
		}
		if n := w.calls.Load(); n != 1 {
			t.Errorf("the warden was asked %d times", n)
		}
	}
	if n := m.sh.count(restartCall); n != 0 {
		t.Errorf("%d restarts of the system service", n)
	}
}

// apartPlatform is a platform whose restart from inside is ask.
type apartPlatform struct {
	config.Platform
	ask func() error
}

func (p apartPlatform) RestartApart(context.Context) error { return p.ask() }

func TestARestartFromInsideThatCouldNotBeAskedForIsAskedForAgain(t *testing.T) {
	t.Parallel()
	m := placed(t, layout.Linux)
	m.warden.begin = nil
	m.cfg.Environ = append(m.cfg.Environ, config.ServiceRoleEnv+"=folder")
	asked, answer := 0, errors.New("cannot ask")
	m.cfg.Platform = apartPlatform{m.cfg.Platform, func() error { asked++; return answer }}
	if _, err := m.change(); err == nil || !strings.Contains(err.Error(), "cannot ask") {
		t.Fatalf("a restart that could not be asked for was not reported: %v", err)
	}
	answer = nil
	if ended, err := m.change(); err != nil || !ended {
		t.Fatal(ended, err)
	}
	if asked != 2 {
		t.Fatalf("the restart was asked for %d times, want 2", asked)
	}
	if j := m.journal(); j.Driver != nil || j.Result != nil {
		t.Errorf("the switch is not left to the keeper: %+v", j)
	}
}

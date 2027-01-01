package setup

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nestbox/internal/layout"
	"nestbox/internal/setup/config"
	"nestbox/internal/setup/hostswitch"
	"nestbox/internal/sysservice"
)

func (m *host) bootPlist() string { return filepath.Join(m.sh.sysDir, "nestbox.boot.plist") }

// autostart runs nestbox autostart on or off on the host.
func (m *host) autostart(on bool) (string, error) {
	m.t.Helper()
	cfg := m.cfg
	cfg.Terminal = true
	var out bytes.Buffer
	cfg.Out = &out
	err := Autostart(context.Background(), cfg, on)
	return out.String(), err
}

//gate:slow two or three installs in one test, each recording and fsyncing its steps; the time follows the host's load
func TestInstallAsksNoQuestionButTheLoginAndLeavesTheUserSettingsAlone(t *testing.T) {
	t.Parallel()
	for _, env := range []layout.Env{layout.Linux, layout.MacOS} {
		m := newHost(t, env)
		m.mustRun()
		for _, q := range []string{"[y/N]", "[Y/n]", "?", "Start at boot"} {
			if strings.Contains(m.out.String(), q) {
				t.Errorf("env %v: install asked or hinted %q:\n%s", env, q, m.out)
			}
		}
		if hostswitch.FileExists(m.bootPlist()) || m.userSettings()["autoUpdatesChannel"] != nil || m.userSettings()["minimumVersion"] != nil {
			t.Errorf("env %v: install wrote a boot system service or a setting: %v", env, m.userSettings())
		}
	}
}

//gate:slow two or three installs in one test, each recording and fsyncing its steps; the time follows the host's load
func TestAutostartOnInstallsTheMacBootServiceAndOffRemovesIt(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.MacOS)
	m.mustRun()
	out, err := m.autostart(true)
	if err != nil {
		t.Fatalf("autostart on: %v\n%s", err, out)
	}
	if !hostswitch.FileExists(m.bootPlist()) {
		t.Fatal("the boot system service was not installed")
	}
	if m.sh.count("sudo /usr/bin/install") != 1 {
		t.Errorf("the administrator password was not asked once: %v", m.sh.calls)
	}
	if _, ok := m.rows("")[rowAutostart]; !ok {
		t.Errorf("the boot system service is not recorded: %v", m.rows(""))
	}
	got := m.rows(sysservice.BootFilePrefix)
	b, _ := os.ReadFile(m.bootPlist())
	if len(got) != 2 || got[m.bootPlist()] != sysservice.Hash(b) {
		t.Errorf("hashes recorded: %v", got)
	}
	if out, err = m.autostart(false); err != nil {
		t.Fatalf("autostart off: %v\n%s", err, out)
	}
	if hostswitch.FileExists(m.bootPlist()) {
		t.Error("the boot system service is still there")
	}
	if _, ok := m.rows("")[rowAutostart]; ok {
		t.Error("the record of the boot system service is still there")
	}
	if got := m.rows(sysservice.BootFilePrefix); len(got) != 1 {
		t.Errorf("hashes recorded after off: %v", got)
	}
}

func TestAutostartElsewhereSaysItComesWithTheSystemServiceAndChangesNothing(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.mustRun()
	calls := len(m.sh.calls)
	for _, on := range []bool{true, false} {
		out, err := m.autostart(on)
		if err != nil {
			t.Fatalf("on=%v: %v", on, err)
		}
		contains(t, out, "comes with the system service")
	}
	if len(m.sh.calls) != calls {
		t.Errorf("a command ran: %v", m.sh.calls[calls:])
	}
}

// otherStarter has the tests' systemd run nestbox without a unit file of nestbox's.
type otherStarter struct{ m *host }

func (o otherStarter) do(ctx context.Context, verb ...string) error {
	_, err := o.m.sh.run(ctx, "systemctl", append(append([]string{"--user"}, verb...), sysservice.SystemdUnit)...)
	return err
}
func (otherStarter) Name() string                        { return "Claude Code" }
func (o otherStarter) Start(ctx context.Context) error   { return o.do(ctx, "enable", "--now") }
func (o otherStarter) Stop(ctx context.Context) error    { return o.do(ctx, "stop") }
func (o otherStarter) Restart(ctx context.Context) error { return o.do(ctx, "restart") }
func (o otherStarter) Running(ctx context.Context) (bool, error) {
	return o.do(ctx, "is-active", "--quiet") == nil, nil
}

func TestInstallWritesNoStartAtBootFileWhereAnotherStartsNestboxWithTheHost(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	own := m.cfg.Platform
	other, err := sysservice.New(sysservice.Config{Layout: m.cfg.Layout, Env: layout.Linux, Run: m.sh.run, RunTTY: m.sh.run,
		AccountHome: m.cfg.Layout.Home, User: "tester", LingerDir: m.sh.lingerDir, Starter: otherStarter{m}})
	if err != nil {
		t.Fatal(err)
	}
	m.cfg.Platform = other
	m.mustRun()
	contains(t, m.out.String(), "nestbox is installed. Its own folder, the entry, is online")
	for _, f := range own.Files(sysservice.Spec{}) {
		if hostswitch.FileExists(f.Path) {
			t.Errorf("%s was written", f.Path)
		}
	}
	if rows := m.rows(sysservice.BootFilePrefix); len(rows) != 0 {
		t.Errorf("start-at-boot files recorded: %v", rows)
	}
	for _, on := range []bool{true, false} {
		if out, err := m.autostart(on); err != nil || out != "Start at boot comes with Claude Code on this host; nothing to change.\n" {
			t.Errorf("autostart, on %v: %q, %v", on, out, err)
		}
	}
}

// startedByOther is the host's system service manager where another starts nestbox.
type startedByOther struct{ config.Platform }

func (startedByOther) StartsAtBoot() (string, bool)            { return "Claude Code", false }
func (startedByOther) Files(sysservice.Spec) []sysservice.File { return nil }

//gate:slow an install that records and fsyncs its steps; the time follows the host's load
func TestAutostartOnAMacWhereAnotherStartsNestboxOnlyTakesNestboxsOwnAway(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.MacOS)
	m.mustRun()
	if out, err := m.autostart(true); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	m.cfg.Platform = startedByOther{m.cfg.Platform}
	calls := len(m.sh.calls)
	if out, err := m.autostart(true); err != nil || !strings.Contains(out, "comes with Claude Code") || len(m.sh.calls) != calls {
		t.Errorf("on: %q, %v, commands %q", out, err, m.sh.calls[calls:])
	}
	out, err := m.autostart(false)
	if err != nil || out != "nestbox's own start at boot is off; Claude Code starts nestbox with this host.\n" || hostswitch.FileExists(m.bootPlist()) {
		t.Errorf("off: %q, %v", out, err)
	}
	if _, ok := m.rows(sysservice.BootFilePrefix)[m.bootPlist()]; ok {
		t.Error("the record of the boot system service is still there")
	}
}

// systemd starts a user's services with the host, and keeps them after the
// logout, only for an account that lingers; a user may not be allowed to ask
// for it.
func TestARefusedLingeringIsToldWithWhatToRun(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.sh.fail["loginctl enable-linger"] = &sysservice.ExitError{Code: 1}
	m.mustRun()
	const run = "sudo loginctl enable-linger tester"
	contains(t, m.warn.String(), "nestbox ends when you log out of this host and does not start with it. To change that: "+run+"\n")
	contains(t, m.out.String(), "nestbox is installed. Its own folder, the entry, is online")
	if _, err := m.autostart(true); err == nil || !strings.Contains(err.Error(), "run '"+run+"'") {
		t.Errorf("autostart on: %v", err)
	}
	if _, err := os.Create(filepath.Join(m.sh.lingerDir, "tester")); err != nil { // run by the administrator
		t.Fatal(err)
	}
	if out, err := m.autostart(true); err != nil || !strings.Contains(out, "comes with the system service") {
		t.Errorf("autostart on with lingering: %q, %v", out, err)
	}
}

func TestAutostartNeedsARealTerminalAndAnInstalledHost(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.MacOS)
	m.mustRun()
	cfg := m.cfg
	cfg.Terminal = false
	for on, want := range map[bool]string{
		true:  "nestbox autostart on runs in a terminal: it asks for the administrator password",
		false: "nestbox autostart off runs in a terminal: it asks for the administrator password",
	} {
		if err := Autostart(context.Background(), cfg, on); !errors.Is(err, ErrNoTerminal) || err.Error() != want {
			t.Errorf("err = %v, want %s", err, want)
		}
	}
	if hostswitch.FileExists(m.bootPlist()) {
		t.Error("installed without a terminal")
	}
}

func TestARefusedAdministratorPasswordFailsAutostartAndRecordsNothing(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.MacOS)
	m.mustRun()
	m.sh.fail["sudo /usr/bin/install"] = &sysservice.ExitError{Code: 1}
	if _, err := m.autostart(true); err == nil {
		t.Fatal("a refused password is not an error")
	}
	if _, ok := m.rows("")[rowAutostart]; ok {
		t.Error("recorded for a system service that did not install")
	}
}

//gate:slow two or three installs in one test, each recording and fsyncing its steps; the time follows the host's load
func TestAnInstallThatRecordedTheOldQuestionsRerunsAndUninstallsWithoutTakingBackTheUsersChoices(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.MacOS)
	m.mustRun()
	// what an earlier install left: an accepted boot system service, an accepted
	// suggestion whose keys the user's file holds
	if _, err := m.autostart(true); err != nil {
		t.Fatal(err)
	}
	m.putRow(legacyBootAnswer, "accepted")
	m.putRow("answer:suggested_settings", "accepted")
	writeJSON(t, m.lay.UserSettings(), map[string]any{"autoUpdatesChannel": "stable", "minimumVersion": claudeVersion})
	m.setSelf("nestbox program, build 2") // makes the system service step run again
	m.mustRun()
	if strings.Contains(m.out.String(), "?") {
		t.Errorf("a rerun asked:\n%s", m.out)
	}
	out, err := m.uninstall(config.UninstallOptions{}, "y")
	if err != nil {
		t.Fatalf("uninstall: %v\n%s", err, out)
	}
	if doc := m.userSettings(); doc["autoUpdatesChannel"] != "stable" || doc["minimumVersion"] != claudeVersion {
		t.Errorf("the user's settings were changed: %v", doc)
	}
	if hostswitch.FileExists(m.bootPlist()) {
		t.Error("the boot system service was not removed")
	}
}

func TestTheMacAgentIsLoadedAndItsDefinitionHashed(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.MacOS)
	m.mustRun()
	agent := filepath.Join(m.home, "Library", "LaunchAgents", "nestbox.keeper.plist")
	b, err := os.ReadFile(agent)
	if err != nil {
		t.Fatal(err)
	}
	if got := m.rows(sysservice.BootFilePrefix)[agent]; got != sysservice.Hash(b) {
		t.Errorf("hash %q", got)
	}
}

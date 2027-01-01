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
	"nestbox/internal/setup/answers"
	"nestbox/internal/setup/config"
	"nestbox/internal/setup/hostswitch"
	"nestbox/internal/sysservice"
)

// uninstall runs uninstall on the host with the lines as the user's input.
func (m *host) uninstall(opt config.UninstallOptions, lines ...string) (string, error) {
	m.t.Helper()
	return m.uninstallIn(context.Background(), opt, lines...)
}

func (m *host) uninstallIn(ctx context.Context, opt config.UninstallOptions, lines ...string) (string, error) {
	m.t.Helper()
	cfg := m.cfg
	cfg.Terminal = true
	cfg.In = strings.NewReader(strings.Join(lines, "\n") + "\n")
	var out, warn bytes.Buffer
	cfg.Out, cfg.Err = &out, &warn
	err := Uninstall(ctx, cfg, opt)
	return out.String() + warn.String(), err
}

//gate:slow two or three installs in one test, each recording and fsyncing its steps; the time follows the host's load
func TestUninstallTakesBackOnlyTheConsentAndTrustInstallWroteAndTheSystemServiceAndTheLink(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	stableSite(m)
	stableSite(m)
	writeJSON(t, m.lay.UserSettings(), map[string]any{"autoUpdatesChannel": "stable"}) // a setting the user confirmed: it stays
	m.mustRun()
	out, err := m.uninstall(config.UninstallOptions{}, "y")
	if err != nil {
		t.Fatalf("uninstall: %v\n%s", err, out)
	}
	doc := m.globalDoc()
	if _, ok := doc["remoteDialogSeen"]; ok || m.trusted(m.entryKey()) {
		t.Fatalf("the consent or the trust is still there: %v", doc)
	}
	if m.sh.count("systemctl --user disable --now") == 0 {
		t.Errorf("the system service was not removed: %v", m.sh.calls)
	}
	if _, err := os.Lstat(m.lay.Shortcut()); !os.IsNotExist(err) {
		t.Error("the shortcut is still there")
	}
	if doc := m.userSettings(); doc["autoUpdatesChannel"] != "stable" {
		t.Errorf("an accepted suggestion was taken back: %v", doc)
	}
	if !hostswitch.FileExists(m.lay.Data) || !hostswitch.FileExists(m.lay.Entry) {
		t.Error("the data location or the entry's folder is gone without --purge")
	}
	for _, name := range []string{sysservice.SpecRow, answers.WrittenConsent, answers.WrittenEntryTrust, stepSystemService} {
		if _, ok := m.rows("")[name]; ok {
			t.Errorf("the row %s is still recorded after uninstall", name)
		}
	}
}

func TestUninstallLeavesAShortcutNameThatIsAnotherProgramsLink(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	if err := os.MkdirAll(filepath.Dir(m.lay.Shortcut()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/somewhere/else", m.lay.Shortcut()); err != nil {
		t.Fatal(err)
	}
	m.mustRun()
	if out, err := m.uninstall(config.UninstallOptions{}, "y"); err != nil {
		t.Fatalf("uninstall: %v\n%s", err, out)
	}
	if link, err := os.Readlink(m.lay.Shortcut()); err != nil || link != "/somewhere/else" {
		t.Fatalf("another program's link was removed or changed: %q, %v", link, err)
	}
}

func TestUninstallLeavesWhatWasThereBeforeAndWhatTheUserConfirmed(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	if err := os.MkdirAll(m.lay.Entry, 0o755); err != nil {
		t.Fatal(err)
	}
	m.writeGlobal(`{"remoteDialogSeen": true, "projects": {"` + m.entryKey() + `": {"hasTrustDialogAccepted": true}}}` + "\n")
	m.mustRun()
	if out, err := m.uninstall(config.UninstallOptions{}, "y"); err != nil {
		t.Fatalf("uninstall: %v\n%s", err, out)
	}
	if m.globalDoc()["remoteDialogSeen"] != true || !m.trusted(m.entryKey()) {
		t.Fatalf("a consent and a trust that were there before were taken back: %v", m.globalDoc())
	}
}

func TestUninstallLeavesAFolderTrustAndOtherKeysOfTheGlobalFile(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.writeGlobal(`{"projects": {"/work/app": {"hasTrustDialogAccepted": true}}, "numStartups": 3}` + "\n")
	m.mustRun()
	if out, err := m.uninstall(config.UninstallOptions{}, "y"); err != nil {
		t.Fatalf("uninstall: %v\n%s", err, out)
	}
	if !m.trusted("/work/app") || m.globalDoc()["numStartups"] != float64(3) {
		t.Fatalf("the global file after uninstall: %v", m.globalDoc())
	}
}

func TestUninstallLeavesAConsentValueThatIsNoLongerTrue(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.mustRun()
	// the value was changed since install wrote it: it is not install's to
	// take back any more
	m.writeGlobal(`{"remoteDialogSeen": "yes"}` + "\n")
	if out, err := m.uninstall(config.UninstallOptions{}, "y"); err != nil {
		t.Fatalf("uninstall: %v\n%s", err, out)
	}
	if m.globalDoc()["remoteDialogSeen"] != "yes" {
		t.Fatalf("a changed value was removed: %v", m.globalDoc())
	}
}

func TestUninstallListsWhatItWillDoAndAnythingButYesCancels(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.mustRun()
	calls := len(m.sh.calls)
	out, err := m.uninstall(config.UninstallOptions{}, "uninstall")
	if err != nil {
		t.Fatalf("a cancelled uninstall is not an error: %v", err)
	}
	want := "Uninstall nestbox: stops 1 service and removes the nestbox command and its system service.\n" +
		"Kept: your data (~/.local/share/nestbox), the folders' trust, Claude Code settings.\n" +
		// The answer and its Enter are the terminal's echo, not output.
		"Continue? [y/N] " +
		"Not uninstalled.\n"
	if out != want {
		t.Errorf("got:\n%s\nwant:\n%s", out, want)
	}
	// Only the question which install the system service is reads the manager.
	if len(m.acted(calls)) != 0 || !m.trusted(m.entryKey()) || m.globalDoc()["remoteDialogSeen"] != true {
		t.Fatal("a cancelled uninstall changed something")
	}
	if _, err := os.Lstat(m.lay.Shortcut()); err != nil {
		t.Fatal("a cancelled uninstall removed the shortcut")
	}
}

func TestUninstallWithoutAnAnswerCancels(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.mustRun()
	cfg := m.cfg
	cfg.Terminal, cfg.In = true, strings.NewReader("")
	var out bytes.Buffer
	cfg.Out = &out
	if err := Uninstall(context.Background(), cfg, config.UninstallOptions{}); err != nil {
		t.Fatal(err)
	}
	contains(t, out.String(), "Not uninstalled.\n")
	if m.globalDoc()["remoteDialogSeen"] != true {
		t.Fatal("something was taken back")
	}
}

func TestUninstallNeedsARealTerminal(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.mustRun()
	cfg := m.cfg
	cfg.Terminal, cfg.In = false, strings.NewReader("y"+"\n")
	if err := Uninstall(context.Background(), cfg, config.UninstallOptions{}); !errors.Is(err, ErrNoTerminal) {
		t.Fatalf("err = %v, want ErrNoTerminal", err)
	}
	if m.globalDoc()["remoteDialogSeen"] != true {
		t.Fatal("something was taken back without a terminal")
	}
}

func TestPurgeDeletesTheDataLocationAndTheEntryFolderButNotTheLoginOrClaudeSettings(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.mustRun()
	out, err := m.uninstall(config.UninstallOptions{Purge: true}, "y")
	if err != nil {
		t.Fatalf("uninstall --purge: %v\n%s", err, out)
	}
	if hostswitch.FileExists(m.lay.Data) || hostswitch.FileExists(m.lay.Entry) {
		t.Error("the data location or the entry's folder is still there after --purge")
	}
	if !hostswitch.FileExists(m.lay.GlobalConfig()) {
		t.Error("Claude Code's global file was deleted")
	}
	contains(t, out, "Uninstall nestbox and delete its data: stops 1 service, removes ")
	contains(t, out, ", and deletes ~/.local/share/nestbox and the entry folder ~/.local/share/nestbox-entry.\n"+
		"Kept: the folders' trust, Claude Code settings.\n")
	contains(t, out, "nestbox and its data are deleted.\n")
}

// A purge that could not delete everything may leave a data location without its
// records: run again, it does not take a folder at the default place for one that
// nestbox created.
func TestAPurgeRunAgainKeepsAFolderThatNoRecordNames(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		text  string // the CLAUDE.md of the folder at the entry's default place
		stays bool
	}{
		"the user's":    {"my own notes\n", true},
		"nestbox's own": {"what the entry is\n", false},
	} {
		m := newHost(t, layout.Linux)
		m.cfg.EntryText = []byte("what the entry is\n")
		m.mustRun()
		m.write(filepath.Join(m.lay.Entry, "CLAUDE.md"), c.text)
		if err := os.RemoveAll(filepath.Dir(m.lay.DB())); err != nil {
			t.Fatal(err)
		}
		out, err := m.uninstall(config.UninstallOptions{Purge: true}, "y")
		if err != nil || hostswitch.FileExists(m.lay.Data) || hostswitch.FileExists(m.lay.Entry) != c.stays {
			t.Errorf("%s: %v, the folder stays %v\n%s", name, err, hostswitch.FileExists(m.lay.Entry), out)
		}
		if b, _ := os.ReadFile(filepath.Join(m.lay.Entry, "CLAUDE.md")); c.stays && string(b) != c.text {
			t.Errorf("%s: the folder that stays has lost its CLAUDE.md: %q", name, b)
		}
		if strings.Contains(out, "nestbox-entry (nothing says that nestbox created it)") != c.stays {
			t.Errorf("%s: it says\n%s", name, out)
		}
	}
}

func TestUninstallOnAHostWithoutNestboxDoesNothing(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	out, err := m.uninstall(config.UninstallOptions{}, "y")
	if err != nil {
		t.Fatal(err)
	}
	contains(t, out, "not installed")
	if len(m.sh.calls) != 0 {
		t.Errorf("system service commands ran: %v", m.sh.calls)
	}
}

// removeFails is a system service manager that cannot remove the system service.
type removeFails struct{ config.Platform }

func (removeFails) Remove(context.Context) error { return os.ErrPermission }

// removedAnyway is a service manager that reports a failed removal while it
// no longer has the system service.
type removedAnyway struct{ removeFails }

func (removedAnyway) Running(context.Context) (bool, error) { return false, nil }

func TestAFailingPartDoesNotStopTheRestAndIsReported(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.mustRun()
	m.cfg.Platform = removedAnyway{removeFails{m.svc}}
	out, err := m.uninstall(config.UninstallOptions{}, "y")
	if err == nil || !strings.Contains(err.Error(), "remove nestbox's system service") {
		t.Fatalf("err = %v\n%s", err, out)
	}
	if m.trusted(m.entryKey()) {
		t.Error("the trust was not taken back although only the system service failed and nothing runs")
	}
}

// The link stays too: the command is needed to finish it.
func TestAFailedStopLeavesWhatWaitsForIt(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.mustRun()
	m.cfg.Platform = removeFails{m.svc}
	out, err := m.uninstall(config.UninstallOptions{Purge: true}, "y")
	if err == nil || !strings.Contains(err.Error(), "nothing was deleted") {
		t.Fatalf("err = %v\n%s", err, out)
	}
	if !m.trusted(m.entryKey()) || !hostswitch.FileExists(m.lay.Data) {
		t.Error("the trust was taken back, or the data deleted, while the system service still runs")
	}
	if _, err := os.Lstat(m.lay.Shortcut()); err != nil {
		t.Error("the link was removed")
	}
}

//gate:slow two or three installs in one test, each recording and fsyncing its steps; the time follows the host's load
func TestTheBootServiceIsRemovedOnMacOSOnlyWhenItIsOn(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		on   bool
		want bool
	}{"on": {true, true}, "off": {false, false}} {
		t.Run(name, func(t *testing.T) {
			m := newHost(t, layout.MacOS)
			m.mustRun()
			if c.on {
				if _, err := m.autostart(true); err != nil {
					t.Fatal(err)
				}
			}
			out, err := m.uninstall(config.UninstallOptions{}, "y")
			if err != nil {
				t.Fatalf("uninstall: %v\n%s", err, out)
			}
			got := strings.Contains(out, "removes the nestbox command and its system service, and turns off start at boot "+
				"(asks for the administrator password).")
			if got != c.want {
				t.Errorf("the boot system service was listed = %v, want %v:\n%s", got, c.want, out)
			}
			if c.want && m.sh.count("sudo") < 2 {
				t.Errorf("no sudo call to remove the boot system service: %v", m.sh.calls)
			}
		})
	}
}

//gate:slow two or three installs in one test, each recording and fsyncing its steps; the time follows the host's load
func TestUninstallAcceptsYesInAnyCaseAndPrintsTheListOnce(t *testing.T) {
	t.Parallel()
	for _, answer := range []string{"y", "Y", "yes", " YES "} {
		m := newHost(t, layout.Linux)
		m.mustRun()
		out, err := m.uninstall(config.UninstallOptions{}, answer)
		if err != nil {
			t.Fatalf("%q: %v\n%s", answer, err, out)
		}
		if strings.Contains(out, "Not uninstalled") || m.globalDoc()["remoteDialogSeen"] == true {
			t.Errorf("%q did not go ahead:\n%s", answer, out)
		}
		if n := strings.Count(out, "Uninstall nestbox: "); n != 1 {
			t.Errorf("%q: the system service line is printed %d times:\n%s", answer, n, out)
		}
		if strings.Contains(out, "...") {
			t.Errorf("%q: progress lines are printed:\n%s", answer, out)
		}
		// The list is printed once: no result line repeats an item of it.
		if strings.Contains(out, "Took back") || strings.Contains(out, "forget what install did") {
			t.Errorf("%q: a result line repeats the list, or the list is unclear:\n%s", answer, out)
		}
		contains(t, out, "nestbox is uninstalled. Your data is kept. To delete it, run: ~/.local/share/nestbox/bin/nestbox uninstall --purge\n")
	}
}

// An answer cut off by the end of input leaves no Enter echoed, so the
// output goes on on a new line of its own.
func TestAnAnswerWithoutEnterIsFollowedByANewLine(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.mustRun()
	cfg := m.cfg
	cfg.Terminal, cfg.In = true, strings.NewReader("n")
	var out bytes.Buffer
	cfg.Out = &out
	if err := Uninstall(context.Background(), cfg, config.UninstallOptions{}); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(out.String(), "Continue? [y/N] \nNot uninstalled.\n") {
		t.Errorf("%q", out.String())
	}
}

// endedOutput records that it was told the terminal's echo ended its line.
type endedOutput struct {
	bytes.Buffer
	ended int
}

func (e *endedOutput) LineEnded() { e.ended++ }

// An output that lays out whole lines is told when the Enter that answered
// the question ended its open line, so the next line is laid out too.
func TestTheAnswersEnterIsToldToAnOutputThatLaysOutLines(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.mustRun()
	cfg := m.cfg
	cfg.Terminal, cfg.In = true, strings.NewReader("n\n")
	out := &endedOutput{}
	cfg.Out = out
	if err := Uninstall(context.Background(), cfg, config.UninstallOptions{}); err != nil {
		t.Fatal(err)
	}
	if out.ended != 1 {
		t.Errorf("told %d times, want 1:\n%s", out.ended, out.String())
	}
}

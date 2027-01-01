package setup

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nestbox/internal/claudecheck"
	"nestbox/internal/claudecli"
	"nestbox/internal/clock"
	"nestbox/internal/download"
	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/setup/hostswitch"
	"nestbox/internal/store"
	"nestbox/internal/switchlog"
	"nestbox/internal/sysservice"
)

func TestFreshInstallPlacesTheProgramTheSystemServiceClaudeCodeAndTheShortcut(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.mustRun()

	dest := m.lay.NestboxExe("1.0.0")
	if b, err := os.ReadFile(dest); err != nil || string(b) != "nestbox program, build 1" {
		t.Fatalf("copy = %q, %v", b, err)
	}
	if fi, _ := os.Stat(dest); fi.Mode().Perm() != 0o755 {
		t.Errorf("mode %v", fi.Mode())
	}
	if link, _ := os.Readlink(m.lay.Bin()); link != dest {
		t.Errorf("bin/nestbox -> %q, want %q", link, dest)
	}
	unit := filepath.Join(m.home, ".config", "systemd", "user", "nestbox.service")
	b, err := os.ReadFile(unit)
	if err != nil {
		t.Fatal(err)
	}
	contains(t, string(b), "ExecStart=\""+m.lay.Bin()+"\" keeper")
	if m.sh.count("systemctl --user enable --now") != 1 {
		t.Errorf("system service calls: %v", m.sh.calls)
	}
	if !hostswitch.FileExists(m.lay.ClaudeExe(claudeVersion)) {
		t.Error("Claude Code is not in the versions folder")
	}
	if link, _ := os.Readlink(m.lay.Shortcut()); link != m.lay.Bin() {
		t.Errorf("shortcut -> %q", link)
	}
	rows := m.rows("")
	for _, name := range []string{hostswitch.StepCopy, stepSystemService, stepClaude, stepLogin, stepShortcut} {
		if rows[name] != "done" {
			t.Errorf("step %s is not recorded: %v", name, rows)
		}
	}
}

func TestEachStepReportsItsResultInOneLineAndARerunSaysOnlyThatNestboxIsInstalled(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.mustRun()
	first := m.out.String() + m.warn.String()
	// The result on standard output; the progress and the next step on
	// standard error.
	contains(t, m.out.String(), "nestbox is installed. Its own folder, the entry, is online in the Claude app: Code, Devices, this computer, ")
	for _, want := range []string{"Downloading Claude Code 2.1.347...\n", "Next: ~/.local/bin/nestbox add <path>\n"} {
		contains(t, m.warn.String(), want)
	}
	// A step that went as expected prints nothing of its own.
	for _, not := range []string{"Placed", "verified", "Logged in", "Entry online", "Linked", "...\n· ", "· ", "done earlier", "skipped"} {
		if strings.Contains(first, not) {
			t.Errorf("the output has %q:\n%s", not, first)
		}
	}
	m.mustRun()
	again := m.out.String() + m.warn.String()
	const first1 = "nestbox is already installed. The entry is online.\n"
	// the link's folder is off PATH here, so the hint of how to run it follows
	if hint := first[strings.Index(first, "\n\n")+1 : strings.Index(first, "Next: ")]; again != first1+hint {
		t.Errorf("a rerun prints\n%s\nnot the line that nestbox is installed and the hint\n%s", again, hint)
	}
}

func TestTheSystemServiceDefinitionCarriesTheConfigFolderGivenAtInstall(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	cfgDir := filepath.Join(t.TempDir(), "claude-config")
	lay, err := layout.New(layout.Linux, m.home, func(k string) string {
		if k == "CLAUDE_CONFIG_DIR" {
			return cfgDir
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}
	m.cfg.Layout = lay
	var envSeen []string
	m.cfg.Claude = func(exe string, env []string) (claudecli.Claude, error) {
		envSeen = env
		m.claude.exe = exe
		return m.claude, nil
	}
	m.svc, _ = sysservice.New(sysservice.Config{Layout: lay, Env: layout.Linux, Run: m.sh.run, RunTTY: m.sh.run, AccountHome: m.home})
	m.cfg.Platform = m.svc
	m.mustRun()
	b, _ := os.ReadFile(filepath.Join(m.home, ".config", "systemd", "user", "nestbox.service"))
	contains(t, string(b), "CLAUDE_CONFIG_DIR="+cfgDir)
	if !strings.Contains(strings.Join(envSeen, "\n"), "CLAUDE_CONFIG_DIR="+cfgDir) {
		t.Errorf("Claude Code ran without the config folder: %v", envSeen)
	}
}

func TestTheHashOfEachStartAtBootFileIsRecorded(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.mustRun()
	got := m.rows(sysservice.BootFilePrefix)
	files := m.svc.Files(m.systemServiceSpecForTest())
	if len(got) != 1 || got[files[0].Path] != sysservice.Hash(files[0].Content) {
		t.Errorf("recorded %v, want %s = %s", got, files[0].Path, sysservice.Hash(files[0].Content))
	}
	// the recorded hashes are what the check reads back
	findings, err := m.svc.Check(m.systemServiceSpecForTest(), sysservice.Recorded(got))
	if err != nil || len(findings) != 1 || findings[0].State != sysservice.Match {
		t.Errorf("check = %+v, %v", findings, err)
	}
}

func (m *host) systemServiceSpecForTest() sysservice.Spec {
	st := &state{Change: hostswitch.Change{Cfg: m.cfg}}
	return st.SystemServiceSpec()
}

func TestARerunSkipsFinishedStepsAndPrintsNothingForThem(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.mustRun()
	installs := m.sh.count("systemctl --user enable --now")
	hits := m.site.Hits("/" + claudeVersion + "/linux-x64/claude")

	m.mustRun()
	lacks := func(s string) {
		if strings.Contains(m.out.String(), s) {
			t.Errorf("a rerun prints %q:\n%s", s, m.out)
		}
	}
	lacks("nestbox is installed.")
	lacks("Downloading Claude Code")
	lacks("Boot service installed")
	if n := m.sh.count("systemctl --user enable --now"); n != installs {
		t.Errorf("the system service was installed again (%d -> %d)", installs, n)
	}
	if n := m.site.Hits("/" + claudeVersion + "/linux-x64/claude"); n != hits {
		t.Errorf("Claude Code was downloaded again")
	}
	if m.sh.count("systemctl --user restart") != 0 {
		t.Error("an unchanged install restarted the system service")
	}
}

func TestAnInterruptedInstallResumesAtTheStepThatFailed(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.cfg.Log = nil
	m.site.SetChannel("latest", "") // the channel cannot be read
	err := m.run()
	if err == nil {
		t.Fatal("install passed without a readable channel")
	}
	contains(t, err.Error(), "downloading and verifying Claude Code")
	contains(t, err.Error(), "run ~/.local/share/nestbox/bin/nestbox install again")
	if _, err := os.Lstat(m.lay.Shortcut()); err == nil {
		t.Error("a step after the failed one ran")
	}
	rows := m.rows("")
	if rows[hostswitch.StepCopy] != "done" || rows[stepAnswers] != "done" || rows[stepClaude] != "" || rows[stepSystemService] != "" {
		t.Errorf("rows after the failure: %v", rows)
	}

	m.site.SetChannel("latest", claudeVersion)
	m.mustRun()
	answers := 0
	for _, r := range m.installLog() {
		if r.Op == "install.step" && r.Attr("step") == stepAnswers && r.Attr("result") == "done" {
			answers++
		}
	}
	if answers != 1 {
		t.Errorf("the finished answers step ran %d times", answers)
	}
	if n := m.sh.count("systemctl --user enable --now"); n != 1 {
		t.Errorf("the system service was started %d times", n)
	}
	if !hostswitch.FileExists(m.lay.ClaudeExe(claudeVersion)) || hostswitch.FileExists(m.lay.ClaudeExe(claudeVersion)+".partial") {
		t.Error("Claude Code is not in place")
	}
	if m.rows("")[stepClaude] != "done" {
		t.Error("the claude step is not recorded after the rerun")
	}
}

func TestAnInstallOfTheVersionInPlaceWithAnotherFileIsASwitch(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.mustRun()
	m.setSelf("nestbox program, build 2")
	m.mustRun()
	if b, _ := os.ReadFile(m.lay.NestboxExe("1.0.0")); string(b) != "nestbox program, build 2" {
		t.Errorf("the copy was not replaced: %q", b)
	}
	sum := sha256.Sum256([]byte("nestbox program, build 2"))
	if b, _ := os.ReadFile(m.lay.NestboxInstalledSum("1.0.0")); string(b) != hex.EncodeToString(sum[:]) {
		t.Errorf("the recorded SHA-256 is not the new copy's: %q", b)
	}
	if j := m.journal(); j.From != "1.0.0" || j.To != "1.0.0" || j.Result == nil || j.Result.Outcome != switchlog.OutcomeDone {
		t.Errorf("the journal is %+v", j)
	}
	if n := m.sh.count("systemctl --user restart"); n != 0 {
		t.Errorf("install restarted the system service beside the keeper: %v", m.sh.calls)
	}
	if len((&state{Change: hostswitch.Change{Cfg: m.cfg}}).Program().KeptOf("1.0.0")) > 0 {
		t.Error("the program before is still kept")
	}
	contains(t, m.warn.String(), "Changing to nestbox 1.0.0; all services restart...")
}

//gate:slow two or three installs in one test, each recording and fsyncing its steps; the time follows the host's load
func TestASystemServiceThatWasNotRunningIsStartedOnAChangedProgram(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.mustRun()
	m.setSelf("nestbox program, build 2")
	m.sh.loaded = false // stopped since
	m.mustRun()
	if n := m.sh.count("systemctl --user restart"); n != 0 {
		t.Errorf("restarts = %d", n)
	}
	if n := m.sh.count("systemctl --user start"); n != 1 {
		t.Errorf("the system service was started %d times: %v", n, m.sh.calls)
	}
}

//gate:slow two or three installs in one test, each recording and fsyncing its steps; the time follows the host's load
func TestARerunPutsBackAMissingOrChangedSystemServiceDefinition(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.mustRun()
	unit := filepath.Join(m.home, ".config", "systemd", "user", "nestbox.service")
	want, _ := os.ReadFile(unit)
	if err := os.WriteFile(unit, []byte("edited"), 0o644); err != nil {
		t.Fatal(err)
	}
	m.mustRun()
	if got, _ := os.ReadFile(unit); string(got) != string(want) {
		t.Errorf("the definition was not rewritten: %q", got)
	}
	if err := os.Remove(unit); err != nil {
		t.Fatal(err)
	}
	m.mustRun()
	if got, _ := os.ReadFile(unit); string(got) != string(want) {
		t.Errorf("the missing definition was not written: %q", got)
	}
	if m.sh.count("systemctl --user restart") != 0 {
		t.Error("a definition put back restarted the system service")
	}
}

func TestARerunPlacesAnExecutableLinkThatPointsElsewhere(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.mustRun()
	other := filepath.Join(t.TempDir(), "other")
	if err := os.WriteFile(other, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(m.lay.Bin()); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, m.lay.Bin()); err != nil {
		t.Fatal(err)
	}
	m.mustRun()
	if link, _ := os.Readlink(m.lay.Bin()); link != m.lay.NestboxExe("1.0.0") {
		t.Errorf("bin/nestbox -> %q", link)
	}
	if j := m.journal(); j.From != "" || j.To != "1.0.0" || j.Result == nil {
		t.Errorf("the changed executable is no switch: %+v", j)
	}
}

func TestClaudeCodeFollowsTheChannelOfTheUserSettings(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.site.SetChannel("latest", "2.9.9")
	m.site.SetChannel("stable", claudeVersion)
	if err := os.MkdirAll(m.lay.ConfigDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(m.lay.UserSettings(), []byte(`{"autoUpdatesChannel": "stable"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	m.mustRun()
	if !hostswitch.FileExists(m.lay.ClaudeExe(claudeVersion)) || hostswitch.FileExists(m.lay.ClaudeExe("2.9.9")) {
		t.Error("the stable channel was not followed")
	}
	contains(t, m.rows(stepClaude + ":")["info"], `"channel":"stable"`)
}

func TestAChannelThatCannotBeReadStopsTheStep(t *testing.T) {
	t.Parallel()
	for name, content := range map[string]string{"not json": `{"autoUpdatesChannel": `, "unknown": `{"autoUpdatesChannel": "beta"}`} {
		t.Run(name, func(t *testing.T) {
			m := newHost(t, layout.Linux)
			if err := os.MkdirAll(m.lay.ConfigDir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(m.lay.UserSettings(), []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			err := m.run()
			if err == nil {
				t.Fatal("install went on")
			}
			contains(t, err.Error(), "downloading and verifying Claude Code")
			if m.site.Hits("/latest")+m.site.Hits("/stable") != 0 {
				t.Error("a channel was asked for anyway")
			}
		})
	}
}

func TestAClaudeCodeThatFailsVerificationIsNotRecorded(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.claude.verify = claudecli.ErrNoAnswer
	if err := m.run(); err == nil || !strings.Contains(err.Error(), "did not answer in time") {
		t.Fatalf("without an answer: %v", err)
	}
	m.claude.verify = errors.New("no service options")
	err := m.run()
	if err == nil {
		t.Fatal("install went on")
	}
	contains(t, err.Error(), "failed verification")
	if rows := m.rows(""); rows[stepClaude] != "" || rows[stepClaude+":info"] != "" {
		t.Errorf("recorded: %v", rows)
	}
}

// A version that lacks what the settings need is not taken, and the user is told
// which setting needs it.
func TestAClaudeCodeThatLacksWhatASettingNeedsIsNotTaken(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.cfg.Needs = []claudecheck.Need{{Capability: "permission_mode", Item: "wild", Key: "entry.permission_mode"}}
	err := m.run()
	if err == nil {
		t.Fatal("install went on")
	}
	contains(t, err.Error(), "is not used: it lacks the permission mode wild, which entry.permission_mode needs")
	if rows := m.rows(""); rows[stepClaude] != "" {
		t.Errorf("recorded: %v", rows)
	}
}

func TestAManifestOfAnotherSignerIsRefused(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	replaceWithOtherSigner(t, m)
	err := m.run()
	if err == nil {
		t.Fatal("install went on with an unsigned manifest")
	}
	if hostswitch.FileExists(m.lay.ClaudeExe(claudeVersion)) {
		t.Error("an executable of an unverified manifest was placed")
	}
}

func TestInstallWithNoUsableDataLocationFails(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	if err := os.MkdirAll(filepath.Dir(m.lay.Data), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(m.lay.Data, []byte("a file"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := Run(context.Background(), m.cfg)
	if err == nil {
		t.Fatal("install went on")
	}
	contains(t, err.Error(), "creating the data location failed")
}

func TestTheSystemServiceDefinitionCarriesTheDataLocationGivenAtInstall(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	xdg, err := os.MkdirTemp("/tmp", "nbx")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(xdg) })
	getenv := func(k string) string {
		if k == "XDG_DATA_HOME" {
			return xdg
		}
		return ""
	}
	lay, err := layout.New(layout.Linux, m.home, getenv)
	if err != nil {
		t.Fatal(err)
	}
	m.cfg.Layout = lay
	m.svc, _ = sysservice.New(sysservice.Config{Layout: lay, Env: layout.Linux, Run: m.sh.run, RunTTY: m.sh.run, AccountHome: m.home})
	m.cfg.Platform = m.svc
	m.mustRun()
	// Another data location: the system service has a name of its own.
	name, unit := m.svc.Definition()
	if name == sysservice.SystemdUnit || filepath.Base(unit) != name {
		t.Errorf("the system service at another data location is %s in %s", name, unit)
	}
	b, _ := os.ReadFile(unit)
	contains(t, string(b), "XDG_DATA_HOME="+xdg)
	// a keeper started with the definition's environment finds install's location
	spec := m.systemServiceSpecForTest()
	again, err := layout.New(layout.Linux, m.home, func(k string) string { return spec.Env[k] })
	if err != nil {
		t.Fatal(err)
	}
	if again.Data != lay.Data {
		t.Errorf("the system service computes %s, install used %s", again.Data, lay.Data)
	}
}

func TestADefaultDataLocationAddsNoVariableToTheSystemServiceDefinition(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	if _, ok := m.systemServiceSpecForTest().Env["XDG_DATA_HOME"]; ok {
		t.Error("XDG_DATA_HOME was added though install was not given one")
	}
}

func TestTheWholeSystemServiceSpecIsRecordedBesideTheHashes(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.mustRun()
	text, ok := m.rows("service:")["spec"]
	if !ok {
		t.Fatalf("no spec row: %v", m.rows(""))
	}
	got, err := sysservice.DecodeSpec(text)
	want := m.systemServiceSpecForTest()
	if err != nil || got.Exe != want.Exe || got.User != want.User || got.Env["PATH"] != want.Env["PATH"] {
		t.Errorf("recorded %+v (%v), want %+v", got, err, want)
	}
}

func TestARerunFromAShellWithAnotherPathKeepsTheDefinition(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.mustRun()
	unit := filepath.Join(m.home, ".config", "systemd", "user", "nestbox.service")
	before, _ := os.ReadFile(unit)
	m.cfg.Environ = []string{"PATH=/usr/sbin:/sbin", "HOME=" + m.home}
	m.mustRun()
	after, _ := os.ReadFile(unit)
	if string(before) != string(after) {
		t.Errorf("the definition changed with the shell's PATH:\n%s\nbecame\n%s", before, after)
	}
	if n := m.sh.count("systemctl --user enable --now"); n != 1 {
		t.Errorf("the system service step ran again: %v", m.sh.calls)
	}
}

func TestARerunWithAnotherConfigFolderWritesTheDefinitionAgain(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.mustRun()
	cfgDir := filepath.Join(t.TempDir(), "claude-config")
	lay, err := layout.New(layout.Linux, m.home, func(k string) string {
		if k == "CLAUDE_CONFIG_DIR" {
			return cfgDir
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}
	m.cfg.Layout = lay
	m.svc, _ = sysservice.New(sysservice.Config{Layout: lay, Env: layout.Linux, Run: m.sh.run, RunTTY: m.sh.run, AccountHome: m.home})
	m.cfg.Platform = m.svc
	m.mustRun()
	b, _ := os.ReadFile(filepath.Join(m.home, ".config", "systemd", "user", "nestbox.service"))
	contains(t, string(b), "CLAUDE_CONFIG_DIR="+cfgDir)
	spec, _ := sysservice.DecodeSpec(m.rows("service:")["spec"])
	if spec.Env["CLAUDE_CONFIG_DIR"] != cfgDir {
		t.Errorf("the recorded spec was not updated: %+v", spec)
	}
}

// installLog reads the records install wrote to its log file.
func (m *host) installLog() []logx.Record {
	m.t.Helper()
	b, err := os.ReadFile(m.lay.InstallLog())
	if err != nil {
		m.t.Fatalf("no install log: %v", err)
	}
	var out []logx.Record
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		r, err := logx.Decode([]byte(line))
		if err != nil {
			m.t.Fatalf("log line %q: %v", line, err)
		}
		out = append(out, r)
	}
	return out
}

func TestInstallWritesALogOfItsSteps(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.cfg.Log = nil
	m.mustRun()
	steps := map[string]string{}
	for _, r := range m.installLog() {
		if r.Op == "install.step" {
			steps[r.Attr("step")] = r.Attr("result")
		}
	}
	for _, name := range []string{hostswitch.StepCopy, stepSystemService, stepClaude, stepLogin, stepShortcut} {
		if steps[name] != "done" {
			t.Errorf("step %s logged as %q; log %v", name, steps[name], steps)
		}
	}
	m.mustRun()
	skipped := 0
	for _, r := range m.installLog() {
		if r.Op == "install.step" && r.Attr("result") == "skipped" {
			skipped++
		}
	}
	if skipped == 0 {
		t.Error("the rerun did not log the steps it skipped")
	}
}

func TestAFailedStepIsInTheInstallLog(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.cfg.Log = nil
	m.site.SetChannel("latest", "")
	if err := m.run(); err == nil {
		t.Fatal("install passed without a readable channel")
	}
	var failed bool
	for _, r := range m.installLog() {
		if r.Level == logx.Error && r.Op == "install.step" && r.Attr("step") == stepClaude && r.Err != "" {
			failed = true
		}
	}
	if !failed {
		t.Errorf("no error record for the failed step: %v", m.installLog())
	}
}

func TestTheSystemServiceSpecKeepsTheNamesOfTheAddOnOrPluginInstallation(t *testing.T) {
	m := newHost(t, layout.Linux)
	m.cfg.Environ = []string{"PATH=/usr/bin", "NESTBOX_SYSTEM_SERVICE=unraid", "NESTBOX_UNRAID_PLUGIN=nestbox-test", "SECRET=x"}
	env := m.systemServiceSpecForTest().Env
	if env["NESTBOX_SYSTEM_SERVICE"] != "unraid" || env["NESTBOX_UNRAID_PLUGIN"] != "nestbox-test" || env["PATH"] != "/usr/bin" || len(env) != 3 {
		t.Errorf("env %v", env)
	}
}

// A host.toml written before the first install (to set the host's name) is
// no sign of a lost database: install starts one with no warning.
func TestAFirstInstallWithAPreparedSettingsFileSaysNothingOfTheDatabase(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	if err := os.MkdirAll(filepath.Dir(m.lay.HostSettings()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(m.lay.HostSettings(), []byte("host_name = \"nb-test\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	m.mustRun()
	if strings.Contains(m.warn.String(), "database") {
		t.Fatalf("a first install warned about the database:\n%s", m.warn)
	}
}

// A database that is gone while a copy of it exists is said to be missing,
// not damaged, and the copy it was restored from is named.
func TestADatabaseMissingAtInstallIsSaidToBeMissing(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.mustRun()
	db, err := store.Open(m.lay, store.Options{Reader: 1, Version: "1.0.0", Clock: m.clk})
	if err != nil {
		t.Fatal(err)
	}
	err = db.BackupIfDue()
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	copies, _ := fsx.Match(m.lay.DBBackups(), "daily-*")
	if len(copies) != 1 {
		t.Fatalf("copies %v", copies)
	}
	copyName := filepath.Base(copies[0])
	for _, f := range []string{m.lay.DB(), m.lay.DB() + "-wal", m.lay.DB() + "-shm"} {
		_ = os.Remove(f)
	}
	m.mustRun()
	want := "warning: the database was missing and was restored from the copy " + copyName +
		"; steps finished earlier may run again\n"
	if !strings.Contains(m.warn.String(), want) {
		t.Fatalf("got:\n%s\nwant a line:\n%s", m.warn, want)
	}
}

// The copy step writes versions/nestbox/<version>/ and moves bin/nestbox to
// it under the lock of the versions folder, so the warden's sweep, which
// works under that lock, never deletes a version before the link names it.
func TestTheCopyStepPlacesTheProgramUnderTheLockOfTheVersionsFolder(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	held := false
	m.cfg.WritePlugin = func(dir, exe, version string) error {
		release, err := fsx.TryLock(m.lay.NestboxVersionsLock())
		if err == nil {
			release()
		}
		held = errors.Is(err, fsx.ErrLocked)
		return nil
	}
	m.mustRun()
	if !held {
		t.Error("the program was placed without the lock of the versions folder")
	}
	release, err := fsx.TryLock(m.lay.NestboxVersionsLock())
	if err != nil {
		t.Fatalf("the lock is still held after install: %v", err)
	}
	release()
}

// The Claude Code step keeps the install lock of the versions folder from
// before the download until it has recorded the version it verified, so a
// running warden's sweep, which works under that lock, cannot delete it in
// between.
func TestTheClaudeStepHoldsTheInstallLockUntilItRecordedTheVersion(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	held := false
	m.claude.onVerify = func() {
		held = errors.Is(download.Locked(m.lay, func() error { return nil }), download.ErrBusy)
	}
	m.mustRun()
	if !held {
		t.Error("the version was verified without the install lock")
	}
	if err := download.Locked(m.lay, func() error { return nil }); err != nil {
		t.Fatalf("the install lock after install: %v", err)
	}
	if _, ok := m.rows("")[sysservice.ClaudeRow]; !ok {
		t.Fatal("no record of the version")
	}
}

// The warden's sweep holds the lock of nestbox's versions folder only for a
// moment: the copy step waits for it instead of failing.
func TestTheCopyStepWaitsForASweepsShortHoldOfTheVersionsLock(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	release, err := fsx.TryLock(m.lay.NestboxVersionsLock())
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		_ = clock.Sleep(context.Background(), clock.Real(), 200*time.Millisecond)
		release()
	}()
	m.mustRun()
}

// An install run from a session of one of this host's services lives in
// the system service's process tree: the restart that a new version needs
// ends it. Where the warden does not take the switch, it stays in the journal
// without a driver, and the restart is asked for last, apart from the caller.
//
//gate:slow four installs in one test, each recording and fsyncing its steps; the time follows the host's load
func TestAnInstallInsideTheSystemServiceRestartsItLastAndApart(t *testing.T) {
	t.Parallel()
	for _, env := range []layout.Env{layout.Linux, layout.MacOS} {
		m := newHost(t, env)
		m.mustRun()
		m.setSelf("nestbox program, build 2")
		m.cfg.Environ = append(m.cfg.Environ, "NESTBOX_ROLE=folder")
		m.warden.begin = nil
		m.mustRun()
		last := m.sh.calls[len(m.sh.calls)-1]
		want := map[layout.Env]string{layout.Linux: "systemctl --user restart --no-block ", layout.MacOS: "launchctl kickstart -k "}[env]
		if !strings.HasPrefix(last, want) || m.sh.count(want) != 1 {
			t.Errorf("%v: the last call is %q, want the one restart %q; calls %v", env, last, want, m.sh.calls)
		}
		log, _ := os.ReadFile(m.lay.InstallLog())
		if !strings.Contains(string(log), `"install.restart"`) || strings.Contains(string(log), `"lvl":"error"`) {
			t.Errorf("%v: the log does not record the restart:\n%s", env, log)
		}
		if j := m.journal(); j.Driver != nil || j.Result != nil || j.Stage != switchlog.StageKeeper || j.AskedBy.Type != switchlog.AskedBySession {
			t.Errorf("%v: the switch is not left to the keeper: %+v", env, j)
		}
		contains(t, m.out.String(), "The services restart now; 'nestbox version' shows the result.")
	}
}

// The system service's stop ends what install started to ask for the restart
// as well, before it can report: a signal ends the request's command at
// once. The request was made; that end is not a failure of the restart.
//
//gate:slow four installs in one test, each recording and fsyncing its steps; the time follows the host's load
func TestARestartRequestEndedWithTheSystemServiceIsNoFailure(t *testing.T) {
	t.Parallel()
	for _, env := range []layout.Env{layout.Linux, layout.MacOS} {
		m := newHost(t, env)
		m.mustRun()
		var asked []string
		apart := func(ctx context.Context, name string, args ...string) ([]byte, error) {
			_, _ = m.sh.run(ctx, name, args...)
			asked = append(asked, strings.Join(append([]string{name}, args...), " "))
			// The stand-in for the request: a real command ended by a signal
			// right after it starts.
			return sysservice.ApartRunner(ctx, "sh", "-c", "kill -KILL $$")
		}
		svc, err := sysservice.New(sysservice.Config{Layout: m.lay, Env: env, Run: m.sh.run, RunTTY: m.sh.run, Apart: apart,
			UID: 501, SystemDir: m.sh.sysDir, AccountHome: m.home})
		if err != nil {
			t.Fatal(err)
		}
		m.cfg.Platform = svc
		m.setSelf("nestbox program, build 2")
		m.warden.begin = nil
		m.cfg.Environ = append(m.cfg.Environ, "NESTBOX_ROLE=folder")
		if err := m.run(); err != nil {
			t.Errorf("%v: install failed: %v", env, err)
		}
		if len(asked) != 1 {
			t.Errorf("%v: the restart was asked for %d times apart, want once: %v", env, len(asked), asked)
		}
		log, _ := os.ReadFile(m.lay.InstallLog())
		if strings.Contains(string(log), `"lvl":"error"`) || strings.Contains(string(log), `"result":"failed"`) {
			t.Errorf("%v: the log records a failure:\n%s", env, log)
		}
	}
}

func TestAStoppedStepSaysToRunInstallAgainOnce(t *testing.T) {
	t.Parallel()
	s := step{name: stepLogin, text: "checking the login"}
	for _, inner := range []error{
		errors.New("no login code was entered; run nestbox install again"),
		errors.New("loading the startup entry failed: the settings are already written; run install again once the problem is solved"),
		errors.New("the disk is full"),
		errors.New("the package could not install again over the old one"),
	} {
		msg := stoppedAt(s, inner).Error()
		low := strings.ToLower(msg)
		if n := strings.Count(low, "run nestbox install again") + strings.Count(low, "run install again"); n != 1 {
			t.Errorf("%q says to run install again %d times", msg, n)
		}
		contains(t, msg, `install stopped at the step "checking the login" (login)`)
		contains(t, msg, "steps already done are skipped")
	}
}

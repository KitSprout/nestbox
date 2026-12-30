package launch_test

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/whenidle"
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/ipc"
	"nestbox/internal/launch"
)

func TestAServiceStartsWithItsCommandLineAndItsSettingsFile(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "alpha")
	s := w.spec("alpha")
	l := w.h.Layout
	want := []string{"remote-control", "--name", "box/alpha", "--remote-control-session-name-prefix", "box-alpha",
		"--settings", l.ServiceSettings(ipc.Folder("alpha").Parts()), "--debug-file", l.ServiceDebugLog("folder", "alpha")}
	if strings.Join(s.Args, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("args %q\nwant %q", s.Args, want)
	}
	if s.TTY {
		t.Error("a service has no terminal")
	}
	if s.Exe != "/c/claude" || s.Cwd == "" {
		t.Errorf("the executable and the folder are the other modules' and stay: %+v", s)
	}
	if hasArg(s.Args, "--permission-mode") || hasArg(s.Args, "--capacity") || hasArg(s.Args, "--spawn") {
		t.Error("options nobody set are not passed")
	}
	if _, err := os.Stat(l.ServiceSettings(ipc.Folder("alpha").Parts())); err != nil {
		t.Fatal("the settings file is there before the service starts")
	}
	if s := w.service("alpha"); s.State != ipc.StateRunning {
		t.Fatalf("service %+v", s)
	}
}

// A new host's service settings file denies reading the login data and
// secrets/ and editing the data location (the file protections are on).
func TestANewServicesFileDeniesTheLoginDataAndTheDataLocation(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "alpha")
	l := w.h.Layout
	got := map[string]bool{}
	for _, r := range w.denyRules("alpha") {
		got[r.(string)] = true
	}
	for _, want := range []string{
		"Read(/" + filepath.Join(l.ConfigDir, ".credentials.json") + ")",
		"Read(/" + filepath.Join(l.Data, "secrets", "**") + ")",
		"Edit(/" + filepath.Join(l.Data, "**") + ")"} {
		if !got[want] {
			t.Errorf("no deny rule %q in %v", want, got)
		}
	}
	perms := w.file("alpha")["permissions"].(map[string]any)
	if len(perms) != 2 {
		t.Errorf("the file holds allow and deny rules only: %v", perms)
	}
	for _, k := range []string{"model", "sandbox", "hooks"} {
		if _, ok := w.file("alpha")[k]; ok {
			t.Errorf("the user's %s is not in the service file", k)
		}
	}
}

// The data location's deny rule covers every service's own settings file, and
// the rule of the login data names the file, so a file tool cannot reach
// them (a session's own try waits for a real Claude Code).
func TestTheDataLocationRuleCoversTheServiceSettingsFiles(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "alpha")
	var edit string
	for _, r := range w.denyRules("alpha") {
		if s := r.(string); strings.HasPrefix(s, "Edit(") {
			edit = strings.TrimSuffix(strings.TrimPrefix(s, "Edit(/"), ")")
		}
	}
	dir := strings.TrimSuffix(edit, "**")
	if !strings.HasPrefix(w.h.Layout.ServiceSettings(ipc.Folder("alpha").Parts()), dir) || !strings.HasSuffix(edit, "/**") {
		t.Fatalf("rule %q does not cover %s", edit, w.h.Layout.ServiceSettings(ipc.Folder("alpha").Parts()))
	}
}

//gate:slow a whole warden with its database, a fake keeper and several fsynced file writes, run beside other tests
func TestTheFileProtectionsSetOffReachAServiceAtItsNextStart(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "alpha")
	before := w.spec("alpha")
	pid := w.service("alpha").PID
	if len(w.denyRules("alpha")) == 0 {
		t.Fatal("the protections are on by default")
	}
	w.writeSettings("[protect]\nfiles = false\n", "")
	if got := w.spec("alpha").SpecID; got != before.SpecID {
		t.Fatal("a running service's spec is not replaced by a change of the file protections")
	}
	if len(w.denyRules("alpha")) == 0 {
		t.Fatal("the running service's settings file is never edited")
	}
	next := w.fileText(w.h.Layout.ServiceSettingsNext(ipc.Folder("alpha").Parts()))
	if next == "" || strings.Contains(next, "deny") {
		t.Fatalf("the next file waits beside it, without deny rules:\n%s", next)
	}
	if s := w.service("alpha"); s.PID != pid {
		t.Fatal("no restart is arranged")
	}
	w.restartNow("alpha")
	if len(w.denyRules("alpha")) != 0 {
		t.Fatal("the next start has no deny rules")
	}
	if !strings.Contains(w.fileText(w.h.Layout.ServiceSettingsPrev(ipc.Folder("alpha").Parts())), "deny") {
		t.Fatal("the file before is kept as settings.prev.json")
	}
	if _, err := os.Stat(w.h.Layout.ServiceSettingsNext(ipc.Folder("alpha").Parts())); err == nil {
		t.Fatal("the next file was swapped in")
	}
	if s := w.service("alpha"); s.PID == pid || s.State != ipc.StateRunning {
		t.Fatalf("the service restarted: %+v", s)
	}
	if w.spec("alpha").SpecID == before.SpecID {
		t.Fatal("the spec the keeper holds now names the new file")
	}
}

//gate:slow a whole warden with its database, a fake keeper and several fsynced file writes, run beside other tests
func TestOnlyTheServiceOfAStartModeOfBypassGetsIt(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "alpha", "beta")
	w.writeSettings("", "[[folder]]\nshort = \"alpha\"\npath = \"/p/alpha\"\npermission_mode = \"bypassPermissions\"\n"+
		"[[folder]]\nshort = \"beta\"\npath = \"/p/beta\"\n")
	w.restartNow("alpha")
	if m, _ := argAfter(w.spec("alpha").Args, "--permission-mode"); m != "bypassPermissions" {
		t.Fatalf("alpha: %q", w.spec("alpha").Args)
	}
	if w.file("alpha")["skipDangerousModePermissionPrompt"] != true {
		t.Error("the warning prompt is skipped in alpha's file")
	}
	for _, f := range []string{"beta", core.EntryFolder} {
		if hasArg(w.spec(f).Args, "--permission-mode") {
			t.Errorf("%s got a mode", f)
		}
		if _, ok := w.file(f)["skipDangerousModePermissionPrompt"]; ok {
			t.Errorf("%s skips the warning", f)
		}
		if _, ok := w.file(f)["permissions"].(map[string]any)["defaultMode"]; ok {
			t.Errorf("%s: no mode in the file", f)
		}
	}
	w.writeSettings("", "[[folder]]\nshort = \"alpha\"\npath = \"/p/alpha\"\n")
	w.restartNow("alpha")
	if _, ok := w.file("alpha")["skipDangerousModePermissionPrompt"]; ok {
		t.Error("the skip ends when the mode changes back")
	}
}

func TestNoLimitIsAddedAndACapacityIsPassedWhenSet(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "alpha", "beta")
	if hasArg(w.spec("alpha").Args, "--capacity") {
		t.Fatal("nestbox adds no session limit of its own")
	}
	w.writeSettings("[defaults]\ncapacity = 8\nspawn = \"worktree\"\n[entry]\ncapacity = 2\n",
		"[[folder]]\nshort = \"alpha\"\npath = \"/p/alpha\"\ncapacity = 5\n[[folder]]\nshort = \"beta\"\npath = \"/p/beta\"\n")
	for f, want := range map[string]string{"alpha": "5", "beta": "8", core.EntryFolder: "2"} {
		w.restartNow(f)
		if got, _ := argAfter(w.spec(f).Args, "--capacity"); got != want {
			t.Errorf("%s: capacity %q, want %s", f, got, want)
		}
	}
	if got, _ := argAfter(w.spec("beta").Args, "--spawn"); got != "worktree" {
		t.Errorf("the host default of spawn: %q", got)
	}
}

func TestExtraFlagsAreAppendedMinusTheBlacklistAndNestboxsOwn(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "alpha")
	w.writeSettings("[blacklist]\nflags = [\"--chrome\"]\n",
		"[[folder]]\nshort = \"alpha\"\npath = \"/p/alpha\"\n[folder.service]\nextra_flags = [\"--verbose\", \"--chrome\"]\n")
	w.restartNow("alpha")
	args := w.spec("alpha").Args
	if args[len(args)-1] != "--verbose" || hasArg(args, "--chrome") {
		t.Fatalf("args %q", args)
	}
}

func TestAServiceGetsTheLoginShellsEnvironmentAndNestboxsVariables(t *testing.T) {
	t.Parallel()
	w := newWorldWith(t, []string{"alpha"}, func(w *world) {
		w.login = []string{"PATH=/usr/bin", "KEEP=1", "DROP_ME=1", "NESTBOX_ROLE=entry", "DISABLE_UPDATES=0"}
	})
	w.writeSettings("[env]\nexclude = [\"DROP_ME\"]\n", "")
	w.restartNow("alpha")
	env := w.env("alpha")
	if env["KEEP"] != "1" || env["PATH"] != "/usr/bin" {
		t.Errorf("profile variables are passed: %v", env)
	}
	if _, ok := env["DROP_ME"]; ok {
		t.Error("an excluded variable is passed")
	}
	if env["NESTBOX_ROLE"] != "folder" || env["DISABLE_UPDATES"] != "1" || env["DISABLE_AUTOUPDATER"] != "1" ||
		env["FORCE_AUTOUPDATE_PLUGINS"] != "1" {
		t.Errorf("nestbox's variables keep nestbox's values: %v", env)
	}
	if env["CLAUDE_CODE_PLUGIN_DIRS"] != w.h.Layout.NestboxPlugin("1.0.0") {
		t.Errorf("plugin dirs %q", env["CLAUDE_CODE_PLUGIN_DIRS"])
	}
	if w.env(core.EntryFolder)["NESTBOX_ROLE"] != "entry" {
		t.Error("the entry's role")
	}
	// A variable the folder's own env names too is settled in the file's env
	// block, which Claude Code lets override the folder's.
	block := w.file("alpha")["env"].(map[string]any)
	for _, k := range []string{"NESTBOX_ROLE", "DISABLE_UPDATES", "CLAUDE_CODE_PLUGIN_DIRS"} {
		if block[k] == nil {
			t.Errorf("%s is not in the file's env block", k)
		}
	}
	if _, ok := block["KEEP"]; ok {
		t.Error("the user's variables stay out of the file")
	}
}

func TestAnUnreadableLoginShellStillStartsTheServiceAndIsLogged(t *testing.T) {
	t.Parallel()
	w := newWorldWith(t, []string{"alpha"}, func(w *world) { w.loginErr = errShell })
	env := w.env("alpha")
	if env["SERVICE"] != "1" || env["PATH"] != "/service/bin" {
		t.Fatalf("the system service manager's environment is used: %v", env)
	}
	if env["NESTBOX_ROLE"] != "folder" {
		t.Errorf("nestbox's variables are still set: %v", env)
	}
	logged := false
	for _, r := range w.h.Logs.Records() {
		if r.Code == "login_shell_unreadable" {
			logged = true
		}
	}
	if !logged {
		t.Error("the fall-back is logged")
	}
}

func TestTheLoginShellIsReadAgainBeforeAStartOnlyAfterTheReusePeriod(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "alpha")
	first := w.reads
	if first == 0 {
		t.Fatal("the environment is read at start")
	}
	w.restartNow("alpha")
	if w.reads != first {
		t.Fatalf("a read of less than a minute ago is reused (%d reads)", w.reads)
	}
	w.h.Clock.Advance(2 * time.Minute)
	w.restartNow("alpha")
	if w.reads == first {
		t.Fatal("an old read is not reused for a start")
	}
}

// profile changes the user's profile once the last read of it is too old to be
// reused.
func (w *world) profile() {
	w.h.Clock.Advance(2 * time.Minute)
	w.h.Settle()
	w.mu.Lock()
	w.login = append([]string{"NEWVAR=1"}, baseLogin...)
	w.mu.Unlock()
}

// wantOneStartWithTheNewProfile checks that the folder's service has started
// once since it ran as pid, with the profile's new variable.
func (w *world) wantOneStartWithTheNewProfile(when string, pid int) {
	w.t.Helper()
	s := w.service("alpha")
	if s.State != ipc.StateRunning || s.PID == pid {
		w.t.Fatalf("%s: the service did not start: %+v", when, s)
	}
	if w.env("alpha")["NEWVAR"] != "1" {
		w.t.Fatalf("%s: the service started with the profile of before: %v", when, w.env("alpha"))
	}
	w.h.Advance(2 * time.Minute)
	if again := w.service("alpha"); again.PID != s.PID {
		w.t.Fatalf("%s: the service started twice", when)
	}
}

func TestARestartStartsTheServiceWithTheProfileOfNow(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "alpha")
	pid := w.service("alpha").PID
	w.profile()
	w.restartNow("alpha")
	w.wantOneStartWithTheNewProfile("a restart at once", pid)
}

func TestARestartThatWaitedForIdleStartsTheServiceWithTheProfileOfThen(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "alpha")
	pid := w.service("alpha").PID
	w.setBusy("alpha", true)
	w.c.Services().WhenIdle(ipc.Folder("alpha"), whenidle.Action{Kind: whenidle.Restart, Reason: "apply"})
	w.h.Settle()
	w.profile()
	w.setBusy("alpha", false)
	w.wantOneStartWithTheNewProfile("a restart at idle", pid)
}

func TestAFolderEnabledAgainStartsWithTheProfileOfNow(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "alpha")
	pid := w.service("alpha").PID
	w.h.SetEnabled("alpha", false)
	w.h.Settle()
	w.profile()
	w.h.SetEnabled("alpha", true)
	w.h.Settle()
	w.wantOneStartWithTheNewProfile("a folder enabled again", pid)
}

func TestAnAddedFolderStartsWithTheProfileOfNow(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "beta")
	w.profile()
	w.h.SetEnabled("alpha", true)
	w.wantOneStartWithTheNewProfile("an added folder", 0)
}

func TestAFolderNoLongerHeldStartsWithTheProfileOfNow(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "alpha")
	pid := w.service("alpha").PID
	w.c.Services().Hold(ipc.Folder("alpha"), "login_invalid")
	w.h.Settle()
	w.h.Keeper.Exit("alpha", 1)
	w.h.Settle()
	w.profile()
	w.c.Services().Release(ipc.Folder("alpha"), "login_invalid")
	w.h.Settle()
	w.wantOneStartWithTheNewProfile("a hold that ended", pid)
}

func TestARestartGoesOnWhenTheProfileCannotBeRead(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "alpha")
	pid := w.service("alpha").PID
	w.profile()
	w.mu.Lock()
	w.loginErr = errShell
	w.mu.Unlock()
	w.restartNow("alpha")
	if s := w.service("alpha"); s.State != ipc.StateRunning || s.PID == pid {
		t.Fatalf("the service was not restarted: %+v", s)
	}
}

// A folder whose login environment is not read yet keeps the spec its service
// runs, and a spec that is never ready for a new folder is not sent.
func TestAServiceKeepsRunningWhileTheLoginShellIsReadAgain(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "alpha")
	before := w.service("alpha")
	w.login = append([]string{"NEWVAR=1"}, baseLogin...)
	w.h.Clock.Advance(2 * time.Minute)
	w.h.Settle()
	if s := w.service("alpha"); s.PID != before.PID || s.State != ipc.StateRunning {
		t.Fatalf("a running service is not touched by a new read: %+v", s)
	}
}

//gate:slow a whole warden with its database, a fake keeper and several fsynced file writes, run beside other tests
func TestAChangedServiceFileIsPutBackAndRecorded(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "alpha")
	path := w.h.Layout.ServiceSettings(ipc.Folder("alpha").Parts())
	good := w.fileText(path)
	pid := w.service("alpha").PID
	if err := os.WriteFile(path, []byte("{\"permissions\":{\"deny\":[]}}"), 0o600); err != nil {
		t.Fatal(err)
	}
	w.advance(time.Minute)
	if w.fileText(path) != good {
		t.Fatalf("the file was not put back:\n%s", w.fileText(path))
	}
	ev := w.h.EventsOf("service_settings_restored")
	if len(ev) != 1 || ev[0].Folder != "alpha" || ev[0].Kind != events.Record || ev[0].State == events.Open {
		t.Fatalf("events %+v", ev)
	}
	if n := len(w.h.EventsOf("unconfirmed_change_detected")); n != 0 {
		t.Fatalf("a restored file raises %d unconfirmed-change events", n)
	}
	if s := w.service("alpha"); s.PID == pid {
		t.Fatal("the service restarts once the folder is idle, to read the file again")
	}
	// Removed altogether counts as a change.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	w.advance(time.Minute)
	if w.fileText(path) != good {
		t.Fatal("a removed file is put back")
	}
	if n := len(w.h.EventsOf("service_settings_restored")); n != 2 {
		t.Fatalf("each restoring is a record of its own, not %d in all", n)
	}
}

func TestAChangedFileOfABusyFolderRestartsItWhenItGoesIdle(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "alpha")
	w.setBusy("alpha", true)
	pid := w.service("alpha").PID
	if err := os.WriteFile(w.h.Layout.ServiceSettings(ipc.Folder("alpha").Parts()), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	w.advance(time.Minute)
	if w.service("alpha").PID != pid {
		t.Fatal("a busy folder is not restarted")
	}
	w.setBusy("alpha", false)
	if w.service("alpha").PID == pid {
		t.Fatal("the restart waited for idle")
	}
}

//gate:slow a whole warden with its database, a fake keeper and several fsynced file writes, run beside other tests
func TestTheWardenKnowsAfterARestartWhatToPutBack(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "alpha")
	path := w.h.Layout.ServiceSettings(ipc.Folder("alpha").Parts())
	good := w.fileText(path)
	w.h.Restart()
	if err := os.WriteFile(path, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	w.advance(time.Minute)
	if w.fileText(path) != good {
		t.Fatal("a file changed after a warden restart is put back from the record")
	}
}

func TestARemovedFoldersFilesAreTakenAway(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "alpha")
	if _, err := os.Stat(w.h.Layout.ServiceFiles(ipc.Folder("alpha").Parts())); err != nil {
		t.Fatal(err)
	}
	w.c.Notify(core.NotifyFolderRemoved, core.FolderRemoved{Short: "alpha", Path: "/p/alpha"})
	w.h.Settle()
	if _, err := os.Stat(w.h.Layout.ServiceFiles(ipc.Folder("alpha").Parts())); err == nil {
		t.Fatal("the folder's generated files remain")
	}
}

//gate:slow a whole warden with its database, a fake keeper and several fsynced file writes, run beside other tests
func TestAFailedWriteKeepsTheSpecAndIsTriedAgain(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "alpha")
	before := w.spec("alpha")
	prev := w.h.Layout.ServiceSettingsPrev(ipc.Folder("alpha").Parts())
	w.writeSettings("[protect]\nfiles = false\n", "")
	// A folder where the previous file belongs makes the step fail.
	if err := os.MkdirAll(filepath.Join(prev, "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	w.restartNow("alpha")
	if w.spec("alpha").SpecID != before.SpecID {
		t.Fatal("a spec whose file cannot be written is not sent")
	}
	if err := os.RemoveAll(prev); err != nil {
		t.Fatal(err)
	}
	w.advance(time.Minute)
	if len(w.denyRules("alpha")) != 0 {
		t.Fatal("the step is tried again and the file put in place")
	}
}

// stepWaits are the times between the tries of a file step that keeps failing.
var stepWaits = []time.Duration{30 * time.Second, time.Minute, 2 * time.Minute, 4 * time.Minute, 5 * time.Minute,
	5 * time.Minute, 5 * time.Minute}

// wantStepWaits checks these times in a world for each number of failures: the
// step fails while a folder stands at path, first at fail; once the folder is
// gone, the next try does it, not a second before its time.
func wantStepWaits(t *testing.T, path func(*world) string, fail func(*world), done func(*world) bool) {
	t.Helper()
	for i, wait := range stepWaits {
		t.Run(fmt.Sprintf("after failure %d", i+1), func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, "alpha")
			w.block(path(w))
			fail(w)
			for _, earlier := range stepWaits[:i] {
				w.advance(earlier)
			}
			w.unblock(path(w))
			w.advance(wait - time.Second)
			if done(w) {
				t.Fatalf("tried again within %v", wait-time.Second)
			}
			w.advance(time.Second)
			if !done(w) {
				t.Fatalf("not tried again after %v", wait)
			}
		})
	}
}

// block has a write of the file at path fail: a folder with something in it
// stands there.
func (w *world) block(path string) {
	w.t.Helper()
	if err := os.MkdirAll(filepath.Join(path, "x"), 0o700); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) unblock(path string) {
	w.t.Helper()
	if err := os.RemoveAll(path); err != nil {
		w.t.Fatal(err)
	}
}

//gate:slow seven whole wardens, each with its database, a fake keeper and several fsynced file writes
func TestAWaitingFileThatCannotBeWrittenIsTriedLessAndLessOften(t *testing.T) {
	t.Parallel()
	next := func(w *world) string { return w.h.Layout.ServiceSettingsNext(ipc.Folder("alpha").Parts()) }
	wantStepWaits(t, next, func(w *world) { w.writeSettings("[protect]\nfiles = false\n", "") },
		func(w *world) bool { return w.fileText(next(w)) != "" })
}

// protectionsOff changes the service settings file of alpha, which waits for
// the next restart, and restarts at once.
func (w *world) protectionsOff() {
	w.writeSettings("[protect]\nfiles = false\n", "")
	w.restartNow("alpha")
}

func prevFile(w *world) string { return w.h.Layout.ServiceSettingsPrev(ipc.Folder("alpha").Parts()) }

//gate:slow seven whole wardens, each with its database, a fake keeper and several fsynced file writes
func TestARestartWhoseFileCannotBePutInPlaceIsTriedLessAndLessOften(t *testing.T) {
	t.Parallel()
	wantStepWaits(t, prevFile, (*world).protectionsOff, func(w *world) bool { return len(w.denyRules("alpha")) == 0 })
}

// writeFailures counts the warnings that a run of failures began.
func (w *world) writeFailures() int {
	n := 0
	for _, r := range w.h.Logs.Records() {
		if r.Op == "launch.file" && strings.Contains(r.Msg, "could not be written") {
			n++
		}
	}
	return n
}

// runsEnded are the failures of each run that the log says has ended.
func (w *world) runsEnded() []string {
	var out []string
	for _, r := range w.h.Logs.Records() {
		if r.Op == "launch.file" && strings.Contains(r.Msg, "after tries that failed") {
			out = append(out, r.Folder+" "+r.Attr("failures"))
		}
	}
	return out
}

//gate:slow a whole warden with its database, a fake keeper and several fsynced file writes, run beside other tests
func TestTheEndOfARunOfFailuresIsLoggedOnceWithTheirNumber(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "alpha")
	next := w.h.Layout.ServiceSettingsNext(ipc.Folder("alpha").Parts())
	w.block(next)
	w.writeSettings("[protect]\nfiles = false\n", "") // a file that waits for its restart
	w.advance(stepWaits[0])
	w.advance(stepWaits[1])
	w.unblock(next)
	if n := w.runsEnded(); len(n) != 0 {
		t.Fatalf("a run that goes on is logged as ended: %v", n)
	}
	w.advance(stepWaits[2])
	if w.fileText(next) == "" {
		t.Fatal("the file waits now")
	}
	if n := w.runsEnded(); !slices.Equal(n, []string{"alpha 3"}) {
		t.Fatalf("runs ended after %v failures, want one after 3", n)
	}

	w.block(prevFile(w))
	w.restartNow("alpha") // the file cannot be put in place
	w.unblock(prevFile(w))
	w.advance(stepWaits[0])
	w.restartNow("alpha") // and steps that did not fail say nothing
	w.advance(10 * time.Minute)
	if n := w.runsEnded(); !slices.Equal(n, []string{"alpha 3", "alpha 1"}) {
		t.Fatalf("runs ended after %v failures, want 3 and 1", n)
	}
}

//gate:slow a whole warden with its database, a fake keeper and several fsynced file writes, run beside other tests
func TestARunOfFailuresIsLoggedOnceAndEndsWithTheRestartThatSucceeds(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "alpha")
	w.block(prevFile(w))
	w.protectionsOff()
	for _, wait := range stepWaits[:4] {
		w.advance(wait)
	}
	w.advance(time.Minute)
	w.restartNow("alpha") // tried at once, and it changes no later try
	if n := w.writeFailures(); n != 1 {
		t.Fatalf("%d warnings for one run of failures", n)
	}
	w.unblock(prevFile(w))
	w.restartNow("alpha")
	if len(w.denyRules("alpha")) != 0 {
		t.Fatal("a restart asked for now tries the step at once")
	}
	pid := w.service("alpha").PID
	w.advance(10 * time.Minute)
	if got := w.service("alpha").PID; got != pid {
		t.Fatal("the service restarted again for a step that had succeeded")
	}

	// The next failure is another run: logged, and tried again after 30 seconds.
	if err := os.Remove(prevFile(w)); err != nil {
		t.Fatal(err)
	}
	w.block(prevFile(w))
	w.writeSettings("", "")
	w.restartNow("alpha")
	if n := w.writeFailures(); n != 2 {
		t.Fatalf("%d warnings for two runs of failures", n)
	}
	w.unblock(prevFile(w))
	w.advance(stepWaits[0])
	if len(w.denyRules("alpha")) == 0 {
		t.Fatal("a new run of failures begins with the first wait")
	}
}

func TestTheModulesDeclarationsAreValidAndTheKeysHaveTheirDefaults(t *testing.T) {
	t.Parallel()
	d := decl.New(launch.Name)
	launch.New().Declare(d)
	if errs := decl.Check(append(core.Decls(), d)...); len(errs) != 0 {
		t.Fatal(errs)
	}
	got := map[string]string{}
	for _, k := range d.Keys() {
		got[k.Name()] = k.Confirm().String() + "/" + k.Effect().String() + "/" + k.Default()
	}
	for key, want := range map[string]string{
		"protect.files":              "C/s/true",
		"env.exclude":                "A/s/[]",
		"folder.service.extra_flags": "C/r/[]",
		"folder.capacity":            "C/r/",
	} {
		if !strings.HasPrefix(got[key], want) {
			t.Errorf("%s: %q, want %q", key, got[key], want)
		}
	}
	if len(d.Limits()) == 0 || len(d.Tables()) != 2 {
		t.Error("limits and the tables are declared")
	}
}

func TestTheEntryUsesItsOwnKeysAndNotAFoldersOrTheHostsPermissionMode(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "alpha")
	w.writeSettings("[entry]\npermission_mode = \"dontAsk\"\nservice.extra_flags = [\"--verbose\"]\n",
		"[[folder]]\nshort = \"alpha\"\npath = \"/p/alpha\"\n")
	w.restartNow(core.EntryFolder)
	w.restartNow("alpha")
	if m, _ := argAfter(w.spec(core.EntryFolder).Args, "--permission-mode"); m != "dontAsk" || !hasArg(w.spec(core.EntryFolder).Args, "--verbose") {
		t.Errorf("entry args %q", w.spec(core.EntryFolder).Args)
	}
	if hasArg(w.spec("alpha").Args, "--permission-mode") || hasArg(w.spec("alpha").Args, "--verbose") {
		t.Errorf("alpha args %q", w.spec("alpha").Args)
	}
}

func TestTheStatedLimitsOfStartingAServiceAreDeclared(t *testing.T) {
	d := decl.New(launch.Name)
	launch.New().Declare(d)
	text := map[string]string{}
	for _, l := range d.Limits() {
		text[l.Name] = l.Text
	}
	for name, want := range map[string]string{
		"launch_other_folders_records_readable": "records are readable",
		"launch_start_mode_by_restart":          "applies by restart",
		"launch_project_session_settings":       "claude.ai project",
		"launch_login_values":                   "SSH_AUTH_SOCK",
	} {
		if !strings.Contains(text[name], want) {
			t.Errorf("limit %s says %q, want a statement with %q", name, text[name], want)
		}
	}
	for _, want := range []string{"returns to the folder's model", "switched mode is kept", `may stay "plan"`} {
		if !strings.Contains(text["launch_start_mode_by_restart"], want) {
			t.Errorf("start mode limit lacks %q", want)
		}
	}
}

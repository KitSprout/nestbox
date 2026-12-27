package integration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"

	"nestbox/internal/clock"
	"nestbox/internal/fakeclaude"
	"nestbox/internal/fakerelease"
	"nestbox/internal/proc"
	"nestbox/internal/releases"
	"nestbox/internal/switching"
)

// The scenarios of this file switch from oldVersion to newVersion, whose data
// has another form, so that all services stop: by update run, over the warden
// and the keeper of this source, to the stand-in of a newer version
// (switchtarget_test.go).

// switchingHost is a host with oldVersion installed and online, whose release
// site has newVersion.
type switchingHost struct {
	*host
	records string // of the stand-in Claude Code
	session string // the folder of its sessions' requests
	target  string // the folder that steers the newer version
}

// switchHost makes one. plant runs before the second start of its service.
func switchHost(t *testing.T, plant func(m *host)) *switchingHost {
	t.Helper()
	return switchHostFor(t, "", nil, plant)
}

// switchHostFor is switchHost whose newVersion needs Claude Code claudeMinimum
// or newer, "" for any; before runs before the first start of its service.
func switchHostFor(t *testing.T, claudeMinimum string, before, plant func(m *host)) *switchingHost {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	newer, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	site := fakerelease.NewNestbox(t)
	site.PublishInfo(releases.Info{Version: newVersion, MinimumCompatible: newVersion, ConvertsFrom: oldVersion,
		ClaudeMinimum: claudeMinimum, Reads: map[string]int{"database": 2}}, newer)
	m, records, exe := claudeFiles(t, fakeclaude.Control{}, "NESTBOX_TEST_KEEPER_TIMER_SCALE="+selfUpdateScale,
		"NESTBOX_TEST_WARDEN_TIMER_SCALE="+selfUpdateWardenScale)
	h := &switchingHost{host: m, records: records, session: filepath.Join(m.home, "session"), target: targetDir(m.data())}
	if err := os.MkdirAll(h.target, 0o700); err != nil {
		t.Fatal(err)
	}
	// update run stays until the new version, a file that never ran, has said
	// what it is, which macOS checks at that first start.
	m.termTime = 2 * patience
	placeProgram(t, versioned[newVersion], filepath.Join(h.target, "nestbox"))
	placed := m.placeVersion(oldVersion, versioned[oldVersion])
	if err := os.MkdirAll(m.data("bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(placed, m.data("bin", "nestbox")); err != nil {
		t.Fatal(err)
	}
	steer(t, m, records, fakeclaude.Control{Service: fakeclaude.Service{Register: true,
		Session: &fakeclaude.Session{Dir: h.session, Command: []string{placed, "mcp"}, Env: m.p.env(m.home)}}})
	m.p = program{exe: m.data("bin", "nestbox")}
	if before != nil {
		before(m)
	}
	m.startSystemService()
	m.waitStatus()
	m.stopSystemService()
	m.p.plantVerifiedClaude(t, m.home, exe)
	// A setting of the user's, so that there is a file to convert.
	if err := os.WriteFile(m.data("config", "host.toml"), []byte("limits.disk_free_pct = \"off\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if plant != nil {
		plant(m)
	}
	m.extraEnv = append(m.extraEnv, "NESTBOX_TEST_RELEASE_SITE="+site.URL,
		"NESTBOX_TEST_RELEASE_REPO="+fakerelease.NestboxRepo, "NESTBOX_TEST_RELEASE_KEY="+site.KeyBase64())
	m.startSystemService()
	m.waitEntryOnline("online", isOnline)
	return h
}

// placeVersion places the executable exe as version v, as install does, and
// returns its place.
func (m *host) placeVersion(v, exe string) string {
	m.t.Helper()
	placed := m.data("versions", "nestbox", v, "nestbox")
	b, err := os.ReadFile(exe)
	if err != nil {
		m.t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(placed), 0o755); err != nil {
		m.t.Fatal(err)
	}
	if err := os.WriteFile(placed, b, 0o755); err != nil {
		m.t.Fatal(err)
	}
	return placed
}

// beginTurn begins a turn in a session of the service pid.
func (h *switchingHost) beginTurn(pid int) {
	h.t.Helper()
	hookAs(h.t, h.session, pid, "SessionStart", "s-work")
	hookAs(h.t, h.session, pid, "UserPromptSubmit", "s-work")
	if !eventually(func() bool { return strings.Contains(h.command("sessions").stdout, "working") }) {
		h.t.Fatalf("no turn runs: %s", h.command("sessions"))
	}
}

// tell writes the file name that steers the newer version.
func (h *switchingHost) tell(name, text string) {
	h.t.Helper()
	path := filepath.Join(h.target, name)
	if err := os.WriteFile(path+".tmp", []byte(text), 0o600); err != nil {
		h.t.Fatal(err)
	}
	if err := os.Rename(path+".tmp", path); err != nil {
		h.t.Fatal(err)
	}
}

// updateRun runs `nestbox update run` at a terminal and checks that it prints
// want, in this order, and last that the update goes on without it.
func (h *switchingHost) updateRun(want ...string) {
	h.t.Helper()
	out, code := h.onTerminal("update", "run")
	want = append(want, "nestbox updates to "+newVersion+" now and goes on without this command. Run 'nestbox version' to see which version runs.")
	unwrapped, at := strings.Join(strings.Fields(out), " "), 0
	for _, w := range want {
		i := strings.Index(unwrapped[at:], w)
		if i < 0 {
			h.t.Fatalf("the update does not print %q in its place: exit %d\n%s\n%s", w, code, out, h.switchLines())
		}
		at += i
	}
	if code != 0 {
		h.t.Fatalf("the update: exit %d\n%s", code, out)
	}
}

// waitHeld waits until the newer version's command part is held.
func (h *switchingHost) waitHeld(part string) {
	h.t.Helper()
	held := filepath.Join(h.target, part+".held")
	if !eventually(func() bool { _, err := os.Stat(held); return err == nil }) {
		h.t.Fatalf("the switch never came to the %s\n%s", part, h.switchLines())
	}
}

func (h *switchingHost) journal() *switching.Journal {
	h.t.Helper()
	j, err := switching.Read(h.data("state", "switch.json"))
	if err != nil {
		h.t.Fatal(err)
	}
	return j
}

// waitReturned waits for the end of a switch that returned and checks it.
func (h *switchingHost) waitReturned(stage, code, detail string) *switching.Journal {
	h.t.Helper()
	var j *switching.Journal
	if !eventually(func() bool { j = h.journal(); return j.Ended() }) {
		h.t.Fatalf("the switch never ended: %+v\n%s", j, h.switchLines())
	}
	if r := *j.Result; r.Outcome != switching.OutcomeReturned || r.Stage != stage || r.Code != code || r.Detail != detail {
		h.t.Errorf("the switch ended with %+v", r)
	}
	h.versionSays("the switch to " + newVersion + " failed: " + stage + ", " + code)
	return j
}

// versionSays checks what nestbox version of the version before says of the
// switch, where the update sends the user.
func (h *switchingHost) versionSays(want string) {
	h.t.Helper()
	// While the script of keepDataAtStart stands in the program's place, a
	// command could be started as the script and read as the program.
	own := h.data("versions", "nestbox", oldVersion, "nestbox") + ".own"
	if !eventually(func() bool { _, err := os.Lstat(own); return errors.Is(err, os.ErrNotExist) }) {
		h.t.Fatalf("the program of %s is not back in its place\n%s", oldVersion, h.switchLines())
	}
	if r := h.command("version"); r.code != 0 || r.stdout != "nestbox "+oldVersion+" ("+want+")\n" || r.stderr != "" {
		h.t.Errorf("version, want %q: %s", want, r)
	}
}

func (h *switchingHost) switchLines() string {
	return h.logLines("keeper.switch", "keeper.exec", "keeper.stop", "selfupdate", "warden.start") + h.systemServiceOutput()
}

// keepDataAtStart has the program of oldVersion copy the data once, before
// it starts as role, and gives the function that waits for that copy and checks
// that every file is, byte for byte, as the switch had found it.
func (h *switchingHost) keepDataAtStart(role string) (check func()) {
	h.t.Helper()
	exe, kept := h.data("versions", "nestbox", oldVersion, "nestbox"), filepath.Join(h.home, "kept")
	if err := os.RemoveAll(kept); err != nil {
		h.t.Fatal(err)
	}
	q := func(p string) string { return shellQuote(p) }
	script := "#!/bin/sh\n[ \"$1\" = " + role + " ] || exec " + q(exe+".own") + " \"$@\"\n" +
		"mkdir " + q(kept+".new") + "\ncp -Rp " + q(h.data("state")) + " " + q(h.data("config")) + " " + q(h.data("extensions")) + " " + q(kept+".new") + "\n" +
		"mv " + q(kept+".new") + " " + q(kept) + "\nmv -f " + q(exe+".own") + " " + q(exe) + "\nexec " + q(exe) + " \"$@\"\n"
	if err := os.WriteFile(exe+".new", []byte(script), 0o755); err != nil {
		h.t.Fatal(err)
	}
	if err := os.Link(exe, exe+".own"); err != nil {
		h.t.Fatal(err)
	}
	if err := os.Rename(exe+".new", exe); err != nil {
		h.t.Fatal(err)
	}
	return func() {
		h.t.Helper()
		if !eventually(func() bool { _, err := os.Stat(kept); return err == nil }) {
			h.t.Fatalf("the version before never started its %s\n%s", role, h.switchLines())
		}
		before, err := os.ReadFile(filepath.Join(h.target, "before"))
		if err != nil {
			h.t.Fatal(err)
		}
		after, err := dataSums(kept)
		if err != nil {
			h.t.Fatal(err)
		}
		if got := sumLines(after); got != string(before) || after["state/nestbox.db"] == "" || after["config/host.toml"] == "" {
			h.t.Errorf("the data is not as before:\n%s\nbefore:\n%s", got, before)
		}
		if sets, _ := filepath.Glob(filepath.Join(kept, "state", "backups", "set-*")); len(sets) > 0 {
			h.t.Errorf("the copy made for the switch is still there: %v", sets)
		}
	}
}

// running are the services that run, by their pids, oldest first.
func (h *switchingHost) running() []int {
	h.t.Helper()
	var out []int
	for _, r := range h.services(h.records) {
		if syscall.Kill(r.PID, 0) == nil && alive(r.PID) {
			out = append(out, r.PID)
		}
	}
	return out
}

// updateSays is the line of `nestbox update` about nestbox.
func (h *switchingHost) updateSays() string {
	h.t.Helper()
	r := h.command("update")
	for _, l := range strings.Split(r.stdout, "\n") {
		if strings.HasPrefix(l, "nestbox ") {
			return l
		}
	}
	h.t.Fatalf("update: %s", r)
	return ""
}

// waitTold waits until the version before tells how the switch ended: by one
// event for it and in the update list. listed says whether the version is set
// aside, which ends the notice that it waits.
func (h *switchingHost) waitTold(why string, events int, listed bool) {
	h.t.Helper()
	var told []map[string]any
	if !eventually(func() bool { told = h.recordedEvents("nestbox_rolled_back"); return len(told) == events }) {
		h.t.Fatalf("%d events, want %d: %v\n%s", len(told), events, told, h.switchLines())
	}
	want := "nestbox " + newVersion + " could not take over (" + why + "); nestbox " + oldVersion + " runs again."
	if !slices.ContainsFunc(told, func(e map[string]any) bool { b, _ := json.Marshal(e); return strings.Contains(string(b), want) }) {
		h.t.Errorf("no event says %q: %v", want, told)
	}
	waits := newVersion + " needs 'nestbox update run'"
	if says := h.updateSays(); !strings.Contains(says, "the switch to "+newVersion+" failed ("+why+")") || strings.Contains(says, waits) == listed {
		h.t.Errorf("update says %q", says)
	}
	if n := len(h.openEvents("nestbox_update_waiting")); (n == 0) != listed {
		h.t.Errorf("%d notices that it waits, set aside %v", n, listed)
	}
	if v := h.nestboxVersion(); v != oldVersion {
		h.t.Errorf("%s runs", v)
	}
}

// names are the names of the members of a JSON object, and of those of the
// objects in it.
func names(v map[string]any) map[string]any {
	out := map[string]any{}
	for k, x := range v {
		out[k] = nil
		if l, ok := x.([]any); ok && len(l) > 0 {
			x = l[0]
		}
		if o, ok := x.(map[string]any); ok {
			out[k] = names(o)
		}
	}
	return out
}

// The user runs the update while a turn runs in one folder and an extension
// is installed that the new version cannot run: both are named without a
// question. The services run on, untouched, through the copy and the
// conversion, during which commands say what goes on and those that write or
// remove data are refused. Then everything switches in the same process, whose
// journal has the agreed form, and the new version runs on the converted data.
func TestUpdateRunSwitchesToAVersionThatConvertsTheData(t *testing.T) {
	scenario(t)
	h := switchHost(t, nil)
	_, folders := folderServices(t, h.host, h.records, "web")
	h.confirmAtTerminal("extensions", "add", exampleDir())
	h.beginTurn(folders["web"])
	if says := h.updateSays(); !strings.Contains(says, newVersion+" needs 'nestbox update run'") || len(h.openEvents("nestbox_update_waiting")) != 1 {
		t.Fatalf("before the update: %q", says)
	}
	keeper, services := h.systemServicePID(), h.running()
	h.tell("convert.do", "hold")

	h.updateRun("notes 1.0.0 rests until it is changed: interface 1 is not served by this version. It runs in place from ",
		"Working now and interrupted by the update: web.")
	h.waitHeld("convert")
	if now := h.running(); len(now) != 2 || !slices.Equal(now, services) {
		t.Errorf("the services %v run, before %v", now, services)
	}
	updating := "nestbox is updating to " + newVersion + " (convert)"
	if r := h.command("status"); r.code != 4 || r.stderr != "error: "+updating+"\n" {
		t.Errorf("status: %s", r)
	}
	h.versionSays("switching to " + newVersion + ": convert")
	h.termAnswer = "n"
	for _, args := range [][]string{{"extensions", "add", exampleDir(), "--as", "more"}, {"uninstall"}} {
		if out, code := h.onTerminal(args...); code != 4 || !strings.Contains(out, updating) {
			t.Errorf("%v: exit %d\n%s", args, code, out)
		}
	}
	h.tell("convert.go", "")

	h.waitEntryOnline("online under the new version", func(e map[string]any) bool { return isOnline(e) && h.nestboxVersion() == newVersion })
	h.waitFolderOnline("web")
	var took tookOver
	var state struct {
		Services map[string]any
		Desired  struct{ Specs []any }
	}
	var journal, sample map[string]any
	for path, v := range map[string]any{filepath.Join(h.target, "keeper.json"): &took, filepath.Join(h.target, "keeper-state.json"): &state,
		filepath.Join(h.target, "switch.json"): &journal, "../../switching/testdata/switch.json": &sample} {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(b, v); err != nil {
			t.Fatal(err)
		}
	}
	if took.PID != keeper || !took.Converted || h.systemServicePID() != keeper {
		t.Errorf("the new keeper is %+v, the keeper was %d", took, keeper)
	}
	if len(state.Services) != 0 || len(state.Desired.Specs) != 2 {
		t.Errorf("the new keeper finds the state %+v", state)
	}
	sample["asked_by"] = map[string]any{"type": "terminal"} // the sample's is a session
	if got, want := names(journal), names(sample); !reflect.DeepEqual(got, want) {
		t.Errorf("the journal at the hand-over has the fields\n%v, want\n%v", got, want)
	}
	for _, f := range []string{"schema", "caller", "kind", "from", "to", "stage", "on_failure", "asked_by", "extensions"} {
		if f == "extensions" {
			path(sample, f).([]any)[0].(map[string]any)["version"] = "1.0.0"
		}
		if !reflect.DeepEqual(journal[f], sample[f]) {
			t.Errorf("the journal's %s is %v, want %v", f, journal[f], sample[f])
		}
	}
	self, err := proc.System().Get(keeper)
	if err != nil || path(journal, "driver", "pid") != float64(keeper) || path(journal, "driver", "run") != self.Run {
		t.Errorf("the journal's driver is %v, the keeper %+v (%v)", journal["driver"], self, err)
	}
	for _, pid := range services {
		if slices.Contains(h.running(), pid) {
			t.Errorf("the service %d still runs", pid)
		}
	}
	if j := h.journal(); !eventually(func() bool { j = h.journal(); return j.Ended() }) || j.Result.Outcome != switching.OutcomeDone {
		t.Errorf("the switch ended with %+v", j.Result)
	}
	if l, _ := os.Readlink(h.data("bin", "nestbox")); l != h.data("versions", "nestbox", newVersion, "nestbox") {
		t.Errorf("bin/nestbox names %s", l)
	}
	if n := len(h.openEvents("nestbox_update_waiting")); n != 0 {
		t.Error("the notice is still open")
	}
	if says := h.updateSays(); !strings.Contains(says, "switched from "+oldVersion+" on ") {
		t.Errorf("update says %q", says)
	}
	h.stopSystemService()
}

// A conversion that fails brings the version before back on its data, byte for
// byte, with its services never stopped, and one event says why; that
// version is set aside. Asked for again it converts, its keeper cannot start
// and hands the process back, and the version before runs on its data again.
func TestAFailedConversionAndAFailedStartLeaveTheVersionBeforeOnItsData(t *testing.T) {
	scenario(t)
	h := switchHost(t, nil)
	h.confirmAtTerminal("extensions", "add", exampleDir())
	keeper, services := h.systemServicePID(), h.running()
	h.tell("convert.do", "hold")
	h.updateRun()
	h.waitHeld("convert")
	check := h.keepDataAtStart("warden")
	h.tell("convert.go", "fail the inbox has a row without a state")
	h.waitReturned("convert", switching.CodeConvertFailed, "the inbox has a row without a state")
	check()
	h.waitTold("convert: the inbox has a row without a state", 1, true)
	h.waitEntryOnline("online", isOnline)
	if now := h.running(); len(now) != 1 || !slices.Equal(now, services) || len(h.services(h.records)) != 1 {
		t.Errorf("the services %v run, before %v", now, services)
	}

	check = h.keepDataAtStart("keeper")
	h.tell("convert.do", "")
	h.tell("keeper.do", "fail its warden said no hello")
	h.updateRun()
	h.waitReturned("start", switching.CodeStartFailed, "its warden said no hello")
	check()
	h.waitTold("start: its warden said no hello", 2, true)
	h.waitEntryOnline("online again", func(e map[string]any) bool { return isOnline(e) && len(h.services(h.records)) == 2 })
	if b, err := os.ReadFile(filepath.Join(h.target, "keeper.json")); err != nil || !strings.Contains(string(b), `"Converted":true`) {
		t.Errorf("the new keeper found %s (%v)", b, err)
	}
	if info, err := proc.System().Get(keeper); err != nil || !runsVersion(info, oldVersion) {
		t.Errorf("the system service's process %d runs %q (%v)", keeper, info.Exe, err)
	}
	h.stopSystemService()
}

// The keeper is killed during the conversion, and the next time everything
// is stopped as the system service manager does it, with the signal to every
// process: the keeper started after it waits until nothing holds the data,
// puts it back byte for byte and goes on with the version before. The switch
// was cut off, which says nothing of the new version: it still waits.
func TestASwitchCutOffInTheConversionLeavesTheVersionBeforeOnItsData(t *testing.T) {
	scenario(t)
	h := switchHost(t, nil)
	h.tell("convert.do", "hold")
	for i, cut := range []func(){
		func() { _ = h.signalSystemService(syscall.SIGKILL) },
		func() {
			for _, p := range h.group() {
				_ = syscall.Kill(p.PID, syscall.SIGTERM)
			}
			h.waitSystemServiceEnd()
		},
	} {
		_ = os.Remove(filepath.Join(h.target, "convert.held"))
		h.updateRun()
		h.waitHeld("convert")
		h.adopt() // the conversion's own group
		cut()
		// The command ends by itself; the lock is taken here so that the
		// data is watched before the keeper that starts can put it back.
		ctx, cancel := clock.WithTimeout(context.Background(), realClock, patience)
		release, err := switching.Lock(ctx, realClock, h.p.layout(h.home))
		cancel()
		if err != nil {
			t.Fatalf("the conversion outlives its keeper: %v", err)
		}
		if h.journal().Ended() {
			t.Fatalf("the switch ended with %+v", h.journal().Result)
		}
		h.startSystemService()
		const waits = "still holds the lock over the data"
		if !eventually(func() bool { return strings.Count(h.logLines(waits), "\n") == i+1 }) {
			t.Fatalf("the keeper does not wait for the lock\n%s", h.switchLines())
		}
		check := h.keepDataAtStart("warden")
		release()
		h.waitReturned("convert", switching.CodeCutOff, "")
		check()
		h.waitTold("convert: the switch was cut off", i+1, false)
		h.waitEntryOnline("online", isOnline)
		if now := h.running(); len(now) != 1 {
			t.Errorf("the services %v run", now)
		}
	}
	h.stopSystemService()
}

// The same with the system service stopped after the keeper was killed, so that
// nothing drives the switch any more: commands say what to do, and install has
// the keeper settle the switch before it goes on as usual. So does uninstall,
// after its question.
func TestASwitchThatNothingDrivesIsSettledByInstallAndUninstall(t *testing.T) {
	scenario(t)
	h := switchHost(t, func(m *host) { m.plantStep(t, "claude", "done") })
	sys := newSysManager(t, h.host)
	installer := &host{t: t, p: program{exe: versioned[oldVersion]}, home: h.home, cmdEnv: h.cmdEnv}
	if r := installer.command("install"); r.code != 0 {
		t.Fatalf("install: %s\n%s", r, h.systemServiceOutput())
	}
	h.tell("convert.do", "hold")
	cut := func() {
		_ = os.Remove(filepath.Join(h.target, "convert.held"))
		h.updateRun()
		h.waitHeld("convert")
		h.adopt() // the conversion's own group
		sys.kill(syscall.SIGKILL)
		sys.down()
		if _, err := os.Stat(h.data("config", "rules.toml")); err != nil {
			t.Fatalf("the data is not converted: %v", err)
		}
	}
	settled := func(command string, args ...string) string {
		t.Helper()
		out, code := installer.onTerminal(append([]string{command}, args...)...)
		out = strings.Join(strings.Fields(out), " ")
		if code != 0 || !strings.Contains(out, "Settling the switch to "+newVersion+" that was cut off.") {
			t.Fatalf("%s: exit %d\n%s\n%s", command, code, out, h.switchLines())
		}
		h.waitReturned("convert", switching.CodeCutOff, "")
		if _, err := os.Stat(h.data("config", "rules.toml")); err == nil {
			t.Errorf("%s: the data is still converted", command)
		}
		return out
	}

	cut()
	stuck := "nestbox is updating to " + newVersion + " (convert), and nothing drives it: run 'nestbox install' to settle it"
	if r := h.command("status"); r.code != 4 || r.stderr != "error: "+stuck+"\n" {
		t.Errorf("status: %s", r)
	}
	if out := settled("install"); !strings.Contains(out, "nestbox is already installed.") {
		t.Errorf("install went on with %q", out)
	}
	h.waitEntryOnline("online", isOnline)
	h.waitTold("convert: the switch was cut off", 1, false)

	cut()
	out := settled("uninstall")
	if asked, settling := strings.Index(out, "Continue? [y/N]"), strings.Index(out, "Settling"); asked < 0 || settling < asked || !strings.Contains(out, "nestbox is uninstalled.") {
		t.Errorf("uninstall says %q", out)
	}
	if now := h.running(); len(now) != 0 || sys.runs() {
		t.Errorf("the services %v run", now)
	}
}

// The new version needs a newer Claude Code than the one in use: the same
// command has it fetched and the service switched to it, and only then
// everything switches to the new version.
func TestAVersionThatNeedsANewerClaudeCodeGetsItFirst(t *testing.T) {
	scenario(t)
	var site *fakerelease.ClaudeSite
	h := switchHostFor(t, nextClaude, func(m *host) {
		site, _ = claudeSite(t, m)
		site.SetChannel("latest", activeClaude)
		m.extraEnv = append(m.extraEnv, "NESTBOX_TEST_WARDEN_TIMER_SCALE="+versionScale) // the wait until it counts as good
	}, nil)
	h.beginTurn(h.running()[0])
	site.SetChannel("latest", nextClaude)
	h.tell("backup.do", "hold")
	h.updateRun("Updating Claude Code first: nestbox "+newVersion+" needs "+nextClaude+" or newer.", "Working now and interrupted by the update: entry.")
	h.waitHeld("backup")
	// The one service that runs, by the plugin and the program it has.
	runs := func(plugin string) bool {
		all, now := h.services(h.records), h.running()
		if len(now) != 1 || all[len(all)-1].PID != now[0] || servicePlugin(all[len(all)-1]) != plugin {
			return false
		}
		info, err := proc.System().Get(now[0])
		return err == nil && filepath.Base(filepath.Dir(info.Exe)) == nextClaude
	}
	if n := len(h.services(h.records)); n != 2 || !runs(oldVersion) {
		t.Errorf("as the switch begins %d services were started, and %v run", n, h.running())
	}
	h.tell("backup.go", "")
	if !eventually(func() bool { return runs(newVersion) && h.nestboxVersion() == newVersion }) {
		var all []string
		for _, r := range h.services(h.records) {
			info, _ := proc.System().Get(r.PID)
			all = append(all, fmt.Sprintf("%d with the plugin of %s, now %q", r.PID, servicePlugin(r), info.Exe))
		}
		t.Errorf("no service runs under the new version; %v run of %q\n%s", h.running(), all, h.logLines("claudever", "core.wait", "service.", "selfupdate", "online", "launch"))
	}
	h.waitEntryOnline("online under the new version", isOnline)
	h.stopSystemService()
}

// servicePlugin is the version of nestbox whose plugin a service was started
// with.
func servicePlugin(r fakeclaude.Record) string {
	for _, kv := range r.Env {
		if dir, ok := strings.CutPrefix(kv, "CLAUDE_CODE_PLUGIN_DIRS="); ok {
			return filepath.Base(filepath.Dir(dir))
		}
	}
	return ""
}

// The keeper is still the one of the release before, which knows no such
// switch: the update names the folder at work, brings the keeper to this
// version, which restarts everything, and goes on by itself.
func TestAnUpdateBringsAKeeperThatKnowsNoSwitchUpFirst(t *testing.T) {
	scenario(t)
	needTagged(t)
	h := switchHost(t, func(m *host) {
		// As the release before leaves a host whose folders were never idle
		// since its warden was updated; the mode off keeps this warden from
		// taking the keeper along by itself.
		settings := m.data("config", "host.toml")
		b, _ := os.ReadFile(settings)
		if err := os.WriteFile(settings, append([]byte("update.nestbox = \"off\"\n"), b...), 0o600); err != nil {
			t.Fatal(err)
		}
		old := m.placeVersion(taggedVersion, tagged)
		if err := os.Remove(m.data("bin", "nestbox")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(old, m.data("bin", "nestbox")); err != nil {
			t.Fatal(err)
		}
		state := m.data("run", "keeper-state.json")
		var st map[string]any
		b, err := os.ReadFile(state)
		if err == nil {
			err = json.Unmarshal(b, &st)
		}
		if err != nil {
			t.Fatal(err)
		}
		path(st, "warden_versions", "known_good").(map[string]any)["keeper"] = taggedVersion
		b, _ = json.Marshal(st)
		if err := os.WriteFile(state, b, 0o600); err != nil {
			t.Fatal(err)
		}
	})
	keeper := h.systemServicePID()
	if info, err := proc.System().Get(keeper); err != nil || !runsVersion(info, taggedVersion) || h.nestboxVersion() != oldVersion {
		t.Fatalf("the keeper is %q (%v), the warden of %s", info.Exe, err, h.nestboxVersion())
	}
	// The command of the running warden's version: bin/nestbox is still the
	// keeper's, whose update run does not stay with the update.
	h.p = program{exe: h.data("versions", "nestbox", oldVersion, "nestbox")}
	h.termEnv = []string{"NESTBOX_TEST_APPLY_FOLLOW_SCALE=0.2"} // all services restart meanwhile
	h.beginTurn(h.running()[0])
	h.updateRun("Working now and interrupted by the update: entry.", "Bringing the keeper to "+oldVersion+" first; all services restart.")
	h.waitEntryOnline("online under the new version", func(e map[string]any) bool { return isOnline(e) && h.nestboxVersion() == newVersion })
	if b, err := os.ReadFile(filepath.Join(h.target, "keeper.json")); err != nil || !strings.Contains(string(b), `"Converted":true`) {
		t.Errorf("the new keeper found %s (%v)", b, err)
	}
	if h.systemServicePID() != keeper {
		t.Errorf("the system service's process is %d, before %d", h.systemServicePID(), keeper)
	}
	h.stopSystemService()
}

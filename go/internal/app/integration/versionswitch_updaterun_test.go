package integration

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"nestbox/internal/claudecli"
	"nestbox/internal/coretest/extdir"
	"nestbox/internal/fakerelease"
	"nestbox/internal/fsx"
	"nestbox/internal/proc"
	"nestbox/internal/releases"
	"nestbox/internal/switchlog"
)

// The scenarios of this file begin with "nestbox update" on the version
// before, whose release site has newVersion, to which a host comes only with
// all services stopped.

// released restarts the host with the release site named and waits until its
// warden has found newVersion, which needs Claude Code claudeMinimum or newer,
// "" for any.
func (o *older) released(claudeMinimum string) {
	o.t.Helper()
	b, err := os.ReadFile(versioned[newVersion])
	if err != nil {
		o.t.Fatal(err)
	}
	site := fakerelease.NewNestbox(o.t)
	site.PublishInfo(releases.Info{Version: newVersion, MinimumCompatible: newVersion, ConvertsFrom: oldVersion,
		ClaudeMinimum: claudeMinimum, Reads: map[string]int{"database": 2}}, b)
	o.restartWith("NESTBOX_TEST_RELEASE_SITE="+site.URL, "NESTBOX_TEST_RELEASE_REPO="+fakerelease.NestboxRepo,
		"NESTBOX_TEST_RELEASE_KEY="+site.KeyBase64())
	// nestbox update stays until the new version, a file that never ran, has said
	// what it is, which macOS checks at that first start.
	o.termTime = 2 * patience
	says := ""
	if !eventually(func() bool {
		says = o.updateSays()
		return strings.Contains(says, newVersion+" needs 'nestbox update")
	}) {
		o.t.Fatalf("the release is not found: %q\n%s", says, o.logLines("nestbox.", "releases."))
	}
	if n := len(o.openEvents("nestbox_update_waiting")); n != 1 {
		o.t.Errorf("%d notices are open", n)
	}
}

// restartWith gives the system service these variables too and restarts it.
func (o *older) restartWith(env ...string) {
	o.t.Helper()
	o.sys.mu.Lock()
	o.extraEnv = append(o.extraEnv, env...)
	o.sys.mu.Unlock()
	o.sys.kill(syscall.SIGTERM)
	o.sys.up()
	o.onlineOn(oldVersion)
	o.look()
}

// updateSays is how the versions stand, in one line: by "nestbox version", and in the
// release before by its "nestbox update".
func (o *older) updateSays() string {
	command := "version"
	if o.before != versioned[oldVersion] && o.nestboxVersion() != newVersion {
		command = "update"
	}
	return strings.Join(strings.Fields(o.command(command).stdout), " ")
}

// interrupts begins the line that names the folders an update interrupts.
const interrupts = "Working now and interrupted by the update: "

// saidOf is want without that line where all of out lacks it: the background process says it
// as it ends, and nobody hears it where the command is between two questions then. That it is
// told where the command waits for an answer is judged by the command's own tests.
func saidOf(t *testing.T, out string, want []string) []string {
	if strings.Contains(out, interrupts) {
		return want
	}
	return slices.DeleteFunc(slices.Clone(want), func(w string) bool {
		lacks := strings.HasPrefix(w, interrupts)
		if lacks {
			t.Logf("not heard: %s", w)
		}
		return lacks
	})
}

// beginTurn begins a turn in a session of the folder's service.
func (o *older) beginTurn(folder string) {
	o.t.Helper()
	hookAs(o.t, o.session, o.pids[folder], "SessionStart", "s-work")
	hookAs(o.t, o.session, o.pids[folder], "UserPromptSubmit", "s-work")
	if !eventually(func() bool { return strings.Contains(o.command("sessions").stdout, "working") }) {
		o.t.Fatalf("no turn runs: %s", o.command("sessions"))
	}
}

// updateRun begins "nestbox update" at a terminal and returns once the keeper has the
// switch. ends waits for the command and checks that it printed want, in this order, and
// last that the host is on the new version, or, of the release before, that the update goes
// on without it.
func (o *older) updateRun(want ...string) (ends func() string) {
	o.t.Helper()
	before := ""
	if j := o.journal(); j != nil {
		before = j.ID
	}
	last := "nestbox is updated from " + oldVersion + " to " + newVersion + "."
	if o.before != versioned[oldVersion] {
		last = "nestbox updates to " + newVersion + " now and goes on without this command."
	}
	type said struct {
		out  string
		code int
	}
	got := make(chan said, 1)
	go func() {
		defer close(got)
		command := []string{"update"}
		if o.before != versioned[oldVersion] { // as the release before has it
			command = append(command, "run")
		}
		out, code := o.onTerminal(command...)
		got <- said{out, code}
	}()
	var end *said
	begun := within(2*patience, func() bool {
		select {
		case s := <-got:
			end = &s
			return true
		default:
		}
		j := o.journal()
		return j != nil && j.ID != before && j.Caller == switchlog.CallerUpdate && taken(j)
	})
	if !begun {
		o.t.Fatalf("no switch began\n%s", o.logLines("nestbox.", "claude.", "switch.", "keeper."))
	}
	ends = func() string {
		o.t.Helper()
		if end == nil {
			s := <-got
			end = &s
		}
		unwrapped, at := strings.Join(strings.Fields(end.out), " "), 0
		for _, w := range append(saidOf(o.t, unwrapped, want), last) {
			i := strings.Index(unwrapped[at:], w)
			if i < 0 {
				o.t.Fatalf("the update does not print %q in its place: exit %d\n%s\n%s", w, end.code, end.out, o.logLines("nestbox.", "claude.", "switch.", "keeper."))
			}
			at += i
		}
		if end.code != 0 {
			o.t.Fatalf("the update: exit %d\n%s", end.code, end.out)
		}
		return unwrapped
	}
	if end != nil {
		ends()
	}
	return ends
}

// holdBackup keeps the first step of a switch waiting, before it has read
// anything, until goOn is called.
func (o *older) holdBackup() (goOn func()) {
	o.t.Helper()
	unlock, err := fsx.LockWithin(context.Background(), realClock, o.p.layout(o.home).ExtensionsLock(), patience)
	if err != nil {
		o.t.Fatal(err)
	}
	return unlock
}

// The user runs the update while a turn runs in one folder and an extension is
// installed that the new version cannot run: both are named without a question.
// The services run on, untouched, through the copy and the conversion. Then
// everything switches once, and the new version runs on the converted data.
func TestUpdateRunSwitchesToAVersionThatConvertsTheData(t *testing.T) {
	scenario(t)
	o := newOlder(t, "web")
	ci := addCI(t, o, extdir.Interface)
	o.released("")
	// Its author's folder has changed since: it is checked as it is now.
	manifest := filepath.Join(ci.dir, "nestbox-extension.json")
	b, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Replace(string(b), `"brief"`, `"needs": {"programs": ["no-such-program"]}, "brief"`, 1)
	if err := os.WriteFile(manifest, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	o.beginTurn("web")

	goOn := o.holdBackup()
	o.steerSwitch("convert/in the database hold")
	ends := o.updateRun("ci 1.0.0 cannot run until it is changed: ", "Its files are in ", interrupts+"web.")
	o.waitLocked()
	o.sameServices("while the data is saved")
	j := o.journal()
	if j == nil || j.Caller != switchlog.CallerUpdate || j.Kind != switchlog.KindConversion || j.From != oldVersion || j.To != newVersion ||
		j.AskedBy == nil || j.AskedBy.Type != switchlog.AskedByTerminal || len(j.Extensions) != 1 || j.Extensions[0].Name != "ci" {
		t.Fatalf("the journal is %+v", j)
	}
	o.plantFormOne() // what the version before really leaves
	if r := o.command("status"); r.code != 4 || r.stderr != "error: nestbox is updating to "+newVersion+" (backup)\n" {
		t.Errorf("status meanwhile: %s", r)
	}
	goOn()
	o.waitHeld()
	o.sameServices("while the data is converted")
	o.steerSwitch("")

	o.wantResult(j.ID, switchlog.OutcomeDone, switchlog.StageDone, "")
	if out := ends(); !strings.Contains(out, "ci cannot run: ") || !strings.Contains(out, "change them there.") {
		t.Errorf("the command does not say what became of the extension:\n%s", out)
	}
	o.startedOnceOn(newVersion)
	if says := o.updateSays(); !strings.Contains(says, "last update: "+oldVersion+" to "+newVersion+", ") {
		t.Errorf("update says %q", says)
	}
	if n := len(o.recordedEvents("nestbox_rolled_back")); n != 0 {
		t.Errorf("events of a switch that succeeded: %s", o.command("events", "--all"))
	}
	o.sys.down()
}

// The new version needs a newer Claude Code than the one in use: the same command has it
// fetched, and every service starts once, on both.
func TestAVersionThatNeedsANewerClaudeCodeBringsItAlong(t *testing.T) {
	scenario(t)
	o := newOlder(t)
	site := o.claudeSite(activeClaude)
	o.hurry()
	o.released(nextClaude)
	o.beginTurn("entry")
	site.SetChannel("latest", nextClaude)

	goOn := o.holdBackup()
	ends := o.updateRun(interrupts + "entry.")
	o.waitLocked()
	o.sameServices("while the data is saved")
	o.look()
	j := o.journal()
	if j.Claude == nil || j.Claude.From != activeClaude || j.Claude.To != nextClaude {
		t.Errorf("the journal names %+v", j.Claude)
	}
	goOn()
	o.wantResult(j.ID, switchlog.OutcomeDone, switchlog.StageDone, "")
	if out, want := ends(), "Claude Code is updated from "+activeClaude+" to "+nextClaude+"."; !strings.Contains(out, want) {
		t.Errorf("the command does not say %q:\n%s", want, out)
	}
	o.startedOnceOn(newVersion)
	o.runsClaude("entry", nextClaude, newVersion, "after it")
	o.sys.down()
}

// The release before does it in two steps: it takes the Claude Code first, and only then
// everything switches to the new version. The Claude Code before is too old for this
// version: no service is left without a usable one.
func TestTheReleaseBeforeTakesANewerClaudeCodeWithThisOne(t *testing.T) {
	before := releaseProgram(t)
	scenario(t)
	o, site := releaseOnOlderClaude(t, before)
	o.takesClaudeFirst(site, claudecli.MinVersion.String())
}

// runsClaude checks which Claude Code the folder's service runs, and with whose plugin.
func (o *older) runsClaude(folder, claude, plugin, when string) {
	o.t.Helper()
	r := o.running()[folder]
	info, err := proc.System().Get(r.PID)
	if err != nil || pluginOf(r) != plugin || filepath.Base(filepath.Dir(info.Exe)) != claude {
		o.t.Errorf("%s the service of %s runs %q with the plugin of %s (%v)\n%s", when, folder, info.Exe, pluginOf(r), err, o.logLines("claude.", "core.wait", "service."))
	}
}

// takesClaudeFirst updates the host to the new version, which needs that Claude
// Code or newer, while the site gets nextClaude.
func (o *older) takesClaudeFirst(site *fakerelease.ClaudeSite, needed string) {
	t := o.t
	t.Helper()
	o.hurry()
	o.released(needed)
	o.beginTurn("entry")
	site.SetChannel("latest", nextClaude)

	goOn := o.holdBackup()
	ends := o.updateRun("Updating Claude Code first: nestbox "+newVersion+" needs "+needed+" or newer.", interrupts+"entry.")
	o.waitLocked()
	o.runsClaude("entry", nextClaude, oldVersion, "as the switch begins")
	o.look()
	j := o.journal()
	goOn()
	o.wantResult(j.ID, switchlog.OutcomeDone, switchlog.StageDone, "")
	ends()
	o.startedOnceOn(newVersion)
	o.runsClaude("entry", nextClaude, newVersion, "after it")
	if ev := o.command("events", "--all", "--json"); ev.code != 0 || strings.Contains(ev.stdout, "claude_unavailable") {
		t.Errorf("a service had no usable Claude Code: %s", ev)
	}
	o.sys.down()
}

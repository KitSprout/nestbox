package integration

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/coretest/formone"
	"nestbox/internal/fakerelease"
	"nestbox/internal/releases"
	"nestbox/internal/switchlog"
)

// atTerminal runs nestbox install of version v on a terminal while the test
// goes on; what comes back is its output, laid out in one line, and its exit code.
func (o *older) atTerminal(v string) <-chan result {
	c := o.version(v)
	c.termTime = 2 * patience // it stays until every service is online on the new version
	done := make(chan result, 1)
	go func() {
		r := result{code: -1}
		defer func() { done <- r }() // also where onTerminal has failed the test, which ends this goroutine
		out, code := c.onTerminal("install")
		r = result{stdout: unwrapped(stripEscapes(out)), code: code}
	}()
	return done
}

// inSession has the session of folder run nestbox install of version v as a
// command of its own, and returns once it has ended. A restart of the system
// service that it asks for comes only then: a real one ends the session, install
// in it included, however far install is, so no exit code is sure to be seen. The switch
// restarts the session's service too: in a process group of its own install outlives that.
// That the keeper leaves such a command a moment to end is judged by the keeper's own tests.
func (o *older) inSession(t *testing.T, folder, v string) result {
	t.Helper()
	name := fmt.Sprintf("run.install-%d", dropSeq.Add(1))
	out, code := filepath.Join(o.home, name), filepath.Join(o.home, name+".code")
	line := "exec /bin/bash -c " + shellQuote(fmt.Sprintf("set -m; { PATH=%s:/usr/bin:/bin %s install > %s 2>&1; echo $? > %s; } & wait",
		shellQuote(o.sys.dir), shellQuote(versioned[v]), shellQuote(out), shellQuote(code))) + "\n"
	dir := filepath.Join(o.session, fmt.Sprint(o.pids[folder]))
	if !within(commandTime, func() bool { _, err := os.Stat(dir); return err == nil }) {
		t.Fatalf("no session of %s", folder)
	}
	o.sys.restartAfter(code)
	defer o.sys.restartAfter("")
	in := filepath.Join(dir, name+".in")
	if err := os.WriteFile(in+".tmp", []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(in+".tmp", in); err != nil {
		t.Fatal(err)
	}
	r := result{code: -1}
	if !within(commandTime, func() bool {
		b, err := os.ReadFile(code)
		_, serr := fmt.Sscan(string(b), &r.code)
		return err == nil && serr == nil
	}) {
		b, _ := os.ReadFile(out)
		t.Fatalf("install in the session of %s did not end: %s", folder, b)
	}
	b, _ := os.ReadFile(out)
	r.stdout = unwrapped(string(b))
	return r
}

func says(t *testing.T, what string, r result, code int, words ...string) {
	t.Helper()
	at := 0
	for _, w := range words { // in their order
		i := strings.Index(r.stdout[at:], w)
		if i < 0 {
			t.Errorf("%s: it does not say %q there", what, w)
			continue
		}
		at += i + len(w)
	}
	if r.code != code || t.Failed() {
		t.Fatalf("%s: want exit %d, %s", what, code, r)
	}
}

// change writes into the database directly.
func (o *older) change(query string) {
	o.t.Helper()
	db, err := sql.Open("sqlite", "file:"+o.p.layout(o.home).DB()+"?_pragma=busy_timeout(5000)")
	if err != nil {
		o.t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(query); err != nil {
		o.t.Fatal(err)
	}
}

// waitServices waits until the keeper runs every folder's service by its stored
// state, as it does under a warden that manages nothing.
func (o *older) waitServices(v string) {
	o.t.Helper()
	if !within(onlinePatience, func() bool {
		now := o.running()
		for _, f := range append([]string{"entry"}, o.folders...) {
			if pluginOf(now[f]) != v {
				return false
			}
		}
		return true
	}) {
		o.t.Fatalf("not every service runs with %s: %v\n%s", v, o.running(), o.logLines("switch.", "keeper."))
	}
	o.look()
}

// onFormOne brings the host down, plants data of form 1 and starts it again: its
// warden answers no request but says why.
func (o *older) onFormOne() map[string]string {
	o.t.Helper()
	o.sys.down()
	o.plantFormOne()
	want := o.stored()
	o.sys.up()
	if !eventually(func() bool { return strings.Contains(o.command("folders").stderr, "manages nothing") }) {
		o.t.Fatalf("the warden does not say that the data is of an earlier form: %s", o.command("folders"))
	}
	return want
}

const (
	saysChecking   = "Checking this host for nestbox " + newVersion + "..."
	saysPlacing    = "Placing nestbox " + newVersion + "..."
	saysCopying    = "Copying the stored data before nestbox " + newVersion + " converts it..."
	saysConverting = "Converting the stored data for nestbox " + newVersion + "..."
	saysChanging   = "Changing to nestbox " + newVersion + "; all services restart..."
	saysStarting   = "Starting nestbox " + newVersion + "..."
	saysInstalled  = "nestbox is installed. Its own folder, the entry, is online"
	saysHandedOn   = "nestbox " + newVersion + " is in place. The services restart now; 'nestbox version' shows the result."
)

// nestbox install of a later version on a terminal, over a host that runs: the
// keeper drives the switch, the services run until the change itself, that of a
// folder whose session is at work too, and install says each stage and ends when
// everything is online.
func TestInstallOfALaterVersionConvertsARunningHostInOneOutage(t *testing.T) {
	scenario(t)
	o := newOlder(t, "web", "docs", "api")
	o.beginTurn("web")
	atWork := o.sessionStates("web")
	if len(atWork) != 1 {
		t.Fatalf("the sessions of web: %v", atWork)
	}
	o.change(formone.Back) // the warden runs on
	o.steerSwitch("convert/in the database hold")
	done := o.atTerminal(newVersion)
	o.waitHeld()
	o.sameServices("while the data is converted")
	o.steerSwitch("")
	says(t, "install", <-done, 0, saysChecking, saysPlacing, saysCopying, saysConverting, saysChanging, saysStarting, saysInstalled)
	j := o.journal()
	o.wantResult(j.ID, switchlog.OutcomeDone, "done", "")
	if j.Caller != "install" || j.Kind != switchlog.KindConversion || j.AskedBy == nil || j.AskedBy.Type != "terminal" {
		t.Errorf("the journal: %+v", j)
	}
	o.startedOnceOn(newVersion)
	for id := range atWork { // its service was replaced in the middle of its turn
		o.waitState("web", id, "ended")
	}
	if b, _ := os.ReadFile(o.p.layout(o.home).HostSettings()); string(b) != hostSettings {
		t.Errorf("host.toml after:\n%s", b)
	}
	says(t, "once more", <-o.atTerminal(newVersion), 0, "nestbox is already installed. The entry is online.")
	o.sys.down()
}

// The same from a session of a folder: install hands the switch on and ends,
// and the journal says which session asked.
func TestInstallFromASessionHandsTheSwitchOnAndNamesTheSession(t *testing.T) {
	scenario(t)
	o := newOlder(t, "web", "docs")
	var asker string
	for id := range o.sessionStates("web") {
		asker = id
	}
	says(t, "install in a session", o.inSession(t, "web", newVersion), 0, saysChecking, saysPlacing, saysHandedOn)
	j := o.journal()
	o.wantResult(j.ID, switchlog.OutcomeDone, "done", "")
	if a := j.AskedBy; j.Kind != switchlog.KindRolling || a == nil || a.Type != "session" || a.Folder != "web" || a.Session != asker || a.Address == "" {
		t.Errorf("the journal: %+v, asked by %+v, want the session %s", j, a, asker)
	}
	o.startedOnceOn(newVersion)

	// Its user is shown the result in the next turn that they begin there, once.
	o.look()
	want := `"systemMessage":"nestbox was updated from ` + oldVersion + " to " + newVersion + `."`
	if other := hookAs(t, o.session, o.pids["docs"], "UserPromptSubmit", "s-docs"); strings.Contains(other, "was updated") {
		t.Errorf("in a session of another folder: %s", other)
	}
	if start := hookAs(t, o.session, o.pids["web"], "SessionStart", asker); strings.Contains(start, "was updated") {
		t.Errorf("as the session starts: %s", start)
	}
	if turn := hookAs(t, o.session, o.pids["web"], "UserPromptSubmit", asker); !strings.Contains(turn, want) || !strings.Contains(turn, "nestbox has shown the user this: nestbox was updated from") {
		t.Errorf("in the user's turn: %s", turn)
	}
	if again := hookAs(t, o.session, o.pids["web"], "UserPromptSubmit", asker); strings.Contains(again, "was updated") {
		t.Errorf("once more: %s", again)
	}
	o.sys.down()
}

// Where the warden does not answer, install on a terminal goes through the
// switch itself. One that fails before the version is in place puts everything
// back and starts the version before again; one that was killed is settled by
// the next.
func TestInstallBesideAWardenThatDoesNotAnswerDrivesTheSwitchItself(t *testing.T) {
	scenario(t)
	o := newOlder(t, "web")
	want := o.onFormOne()

	o.steerSwitch("convert/converting settings full")
	says(t, "a full disk", <-o.atTerminal(newVersion), 1, saysChecking, saysPlacing, saysCopying, saysConverting,
		"error: nestbox "+newVersion+" is not installed: converting the stored data failed (convert):", "no space left on device",
		"nestbox "+oldVersion+" runs on")
	o.asBefore("a full disk", want)
	if r := o.journal().Result; r == nil || r.Outcome != "returned" || r.Stage != "convert" || r.Code != "no_space" {
		t.Errorf("the result: %+v", r)
	}
	if !eventually(func() bool { return o.wardenPID() != 0 }) {
		t.Errorf("the version before does not run\n%s", o.logLines("keeper."))
	}

	o.steerSwitch("convert/in the database hold")
	first := exec.Command(versioned[newVersion], "install")
	first.Env = append(o.p.env(o.home), o.cmdEnv...)
	if err := first.Start(); err != nil {
		t.Fatal(err)
	}
	o.waitHeld()
	_ = first.Process.Kill()
	_ = first.Wait()
	if !eventually(func() bool { return o.stepPID() == 0 }) {
		t.Fatal("the converting command outlives install")
	}
	o.steerSwitch("")
	says(t, "after a kill", <-o.atTerminal(newVersion), 0, "A switch to nestbox "+newVersion+" was cut off; the stored data is as it was before it.",
		saysChecking, saysPlacing, saysCopying, saysConverting, saysInstalled)
	o.onlineOn(newVersion)
	o.sys.down()
}

// An install whose version does not start stays in place, says so and how to go
// back, and its keeper goes on trying. Going back gives the data of before, byte
// for byte. The next install, from a session beside a warden that does not
// answer, is taken to its end by the keepers alone, one of which is killed as
// the new version starts.
func TestAnInstallThatDoesNotStartStaysAndTheHostCanGoBackAndForthAgain(t *testing.T) {
	scenario(t)
	o := newOlder(t, "web")
	want := o.onFormOne()
	lay := o.p.layout(o.home)
	left, err := os.ReadFile(lay.KeeperState())
	if err != nil {
		t.Fatal(err)
	}
	own, err := os.ReadFile(lay.KeeperFile())
	if err != nil {
		t.Fatal(err)
	}

	o.steerSwitch("convert/recording hold")
	done := o.atTerminal(newVersion)
	o.waitHeld()
	// The new warden cannot open the database: a folder lies in its place.
	aside := filepath.Join(o.home, "database")
	if err := errors.Join(os.Rename(lay.DB(), aside), os.Mkdir(lay.DB(), 0o700)); err != nil {
		t.Fatal(err)
	}
	o.steerSwitch("")
	says(t, "a version that does not start", <-done, 4, saysConverting, saysStarting,
		"error: nestbox "+newVersion+" is in place but does not run: starting it failed (start):",
		"to go back, run 'nestbox install --version "+oldVersion+"'")
	j := o.journal()
	o.wantResult(j.ID, switchlog.OutcomeFailed, "start", "start_failed")
	if err := errors.Join(os.Remove(lay.DB()), os.Rename(aside, lay.DB())); err != nil {
		t.Fatal(err)
	}
	o.onlineOn(newVersion)

	back := &switchlog.Journal{ID: switchlog.NewID(realClock.Now(), oldVersion), Caller: switchlog.CallerInstall, Kind: switchlog.KindRestore,
		From: newVersion, To: oldVersion, OnFailure: switchlog.OnFailureReport, Set: j.Set}
	back.Begin(switchlog.StageBackup, realClock.Now())
	o.writeJournal(back)
	o.handOver()
	o.wantResult(back.ID, switchlog.OutcomeDone, "done", "")
	o.asBefore("going back", want)
	if l, _ := os.Readlink(lay.Bin()); l != lay.NestboxExe(oldVersion) {
		t.Errorf("bin/nestbox names %s", l)
	}
	// The keeper of that release finds the file of its state as it left it. The
	// one that plays it reads the other file, so it is given that as it was.
	if b, err := os.ReadFile(lay.KeeperState()); err != nil || string(b) != string(left) {
		t.Errorf("the keeper's state of before is not as it was: %v", err)
	}
	o.sys.down()
	if err := os.WriteFile(lay.KeeperFile(), own, 0o600); err != nil {
		t.Fatal(err)
	}
	o.sys.up()
	o.waitServices(oldVersion)

	says(t, "install in a session", o.inSession(t, "web", newVersion), 0, saysChecking, saysPlacing, saysHandedOn)
	j = o.journal()
	// Its start is over with the hello of the warden, and nothing holds that: where the
	// scenario comes too late there is no cut, and the switch is done all the same.
	for deadline := realClock.Now().Add(patience); ; _ = clock.Sleep(t.Context(), realClock, 2*time.Millisecond) {
		now := o.journal()
		if now.Result != nil {
			t.Log("the new version had started before its keeper could be killed")
		}
		if now.Result != nil || now.Stage == switchlog.StageStart {
			break
		}
		if realClock.Now().After(deadline) {
			t.Fatalf("the new version does not start: %+v\n%s", now, o.logLines("switch.", "keeper."))
		}
	}
	o.sys.kill(syscall.SIGKILL)
	o.sys.up()
	o.wantResult(j.ID, switchlog.OutcomeDone, "done", "")
	o.onlineOn(newVersion)
	o.sys.down()
}

// nestbox install --version, of a program that is another version: it fetches the release
// and has the host switch to it. Once that is in place, its own install goes on in the
// place of the command.
func TestInstallBringsAPublishedVersionToARunningHost(t *testing.T) {
	scenario(t)
	o := newOlder(t, "web")
	b, err := os.ReadFile(versioned[newVersion])
	if err != nil {
		t.Fatal(err)
	}
	site := fakerelease.NewNestbox(t)
	site.PublishInfo(releases.Info{Version: newVersion, MinimumCompatible: oldVersion, ConvertsFrom: oldVersion,
		Reads: map[string]int{"database": 2, "settings": 2}}, b)
	c := o.version(oldVersion)
	c.cmdEnv = append(slices.Clone(c.cmdEnv), "NESTBOX_TEST_RELEASE_SITE="+site.URL, "NESTBOX_TEST_RELEASE_REPO="+fakerelease.NestboxRepo,
		"NESTBOX_TEST_RELEASE_KEY="+site.KeyBase64())
	c.termTime = 2 * patience
	brings := func() result {
		out, code := c.onTerminal("install", "--version", newVersion)
		return result{stdout: unwrapped(stripEscapes(out)), code: code}
	}
	says(t, "install --version", brings(), 0, "Downloading nestbox "+newVersion, saysChecking, saysPlacing, saysInstalled)
	j := o.journal()
	o.wantResult(j.ID, switchlog.OutcomeDone, "done", "")
	if j.Caller != "install" || j.From != oldVersion || j.To != newVersion {
		t.Errorf("the journal: %+v", j)
	}
	o.startedOnceOn(newVersion)
	says(t, "once more", brings(), 0, "nestbox is already installed. The entry is online.")
	if n := site.Hits(newVersion, fakerelease.Named(newVersion)); n != 1 {
		t.Errorf("it was fetched %d times", n)
	}
	o.sys.down()
}

// Going back to a version that reads the data asks nothing and keeps the data; that
// version then does not take the one it was left for by itself again, at its next start
// neither. The user can go forward to it again, from a program without a terminal too, which
// interrupts a turn. The tools of a session opened by hand before all of that answer to the end.
func TestAVersionThatWasGoneBackFromIsNotTakenByItselfAgain(t *testing.T) {
	scenario(t)
	o := newOlder(t, "web")
	site := fakerelease.NewNestbox(t)
	for _, v := range []string{oldVersion, newVersion} {
		b, err := os.ReadFile(versioned[v])
		if err != nil {
			t.Fatal(err)
		}
		site.PublishInfo(releases.Info{Version: v, MinimumCompatible: oldVersion, ConvertsFrom: oldVersion,
			Reads: map[string]int{"database": 2, "settings": 2, "switch": 1, "backup_set": 1, "spool": 1, "session_backup": 1}}, b)
	}
	tool := o.stayOpen(filepath.Join(o.home, "web"))
	answers := func(when string) {
		t.Helper()
		if text, isErr := tool("whoami"); isErr || !strings.Contains(text, "Folder:      web\n") {
			t.Errorf("%s the tool of a session opened by hand says %q\n%s", when, text, o.logLines("core.refuse"))
		}
	}
	answers("before the update")
	says(t, "install", <-o.atTerminal(newVersion), 0, saysInstalled)
	o.onlineOn(newVersion)
	answers("after the update")
	env := []string{"NESTBOX_TEST_RELEASE_SITE=" + site.URL, "NESTBOX_TEST_RELEASE_REPO=" + fakerelease.NestboxRepo, "NESTBOX_TEST_RELEASE_KEY=" + site.KeyBase64()}
	c := o.version(newVersion)
	c.cmdEnv = append(slices.Clone(c.cmdEnv), env...)
	c.termTime = 2 * patience
	out, code := c.onTerminal("install", "--version", oldVersion)
	says(t, "going back", result{stdout: unwrapped(stripEscapes(out)), code: code}, 0, "Checking this host for nestbox "+oldVersion+"...", "nestbox is installed. Its own folder, the entry, is online")
	j := o.journal()
	if strings.Contains(out, "[y/N]") || j.Kind != switchlog.KindRolling || j.From != newVersion || j.To != oldVersion {
		t.Errorf("the journal: %+v; it says\n%s", j, out)
	}
	o.wantResult(j.ID, switchlog.OutcomeDone, "done", "")
	o.onlineOn(oldVersion)
	o.restartWith(env...)
	last := ""
	if !eventually(func() bool {
		last = o.command("version", "--json", "--verbose").stdout
		return strings.Contains(last, `"outcome": "held"`) || strings.Contains(last, `"outcome":"held"`)
	}) {
		t.Errorf("the check that follows says %q\n%s", last, o.logLines("nestbox.", "releases."))
	}
	if now := o.journal(); now.ID != j.ID {
		t.Errorf("another switch began: %+v", now)
	}

	o.confirmAtTerminal("settings", "set", "actions.unattended", "true")
	o.beginTurn("web")
	c = o.version(oldVersion)
	c.termTime = 2 * patience
	r := c.command("update")
	r.stdout = unwrapped(r.stdout)
	says(t, "nestbox update", r, 0, saidOf(t, r.stdout, []string{interrupts + "web.", "Trying nestbox " + newVersion + " in one folder first...", "nestbox is updated from " + oldVersion + " to " + newVersion + "."})...)
	now := o.journal()
	if now.ID == j.ID || now.Kind != switchlog.KindRolling || now.Caller != switchlog.CallerUpdate || now.To != newVersion {
		t.Fatalf("the journal: %+v", now)
	}
	if now.AskedBy == nil || now.AskedBy.Type != switchlog.AskedByProgram {
		t.Errorf("asked by %+v", now.AskedBy)
	}
	o.wantResult(now.ID, switchlog.OutcomeDone, "done", "")
	o.onlineOn(newVersion)
	answers("after the second update")
	o.sys.down()
}

// An install over the release before, whose services run a Claude Code that is too old for
// this version: a newer one is fetched while they run, and each starts once, on both.
// Without one that is new enough the install ends and changes nothing. One whose warden does
// not start stays in place, and its own program brings the host back to that release and to
// the Claude Code of then.
func TestInstallBringsANewerClaudeCodeAlongWhereItNeedsOne(t *testing.T) {
	before := releaseProgram(t)
	scenario(t)
	o, site := releaseOnOlderClaude(t, before, "web")
	o.sys.down() // for the site
	o.sys.up()
	o.onlineOn(oldVersion)
	o.look()
	c := o.version(newVersion)
	c.cmdEnv = append(slices.Clone(c.cmdEnv), o.extraEnv...)
	c.termTime = 2 * patience
	install := func() result {
		out, code := c.onTerminal("install")
		return result{stdout: unwrapped(stripEscapes(out)), code: code}
	}
	says(t, "without a newer one", install(), 1, saysChecking, "nestbox "+newVersion+" is not installed: ",
		"it needs Claude Code ", olderClaude+" is in use: the newest on the channel latest is "+olderClaude, "nestbox "+oldVersion+" runs on")
	o.sameServices("after an install that was refused")

	site.SetChannel("latest", nextClaude)
	says(t, "install", install(), 0, saysChecking, "Downloading Claude Code "+nextClaude, saysPlacing, saysCopying, saysStarting, saysInstalled)
	j := o.journal()
	o.wantResult(j.ID, switchlog.OutcomeDone, switchlog.StageDone, "")
	if j.Claude == nil || j.Claude.From != olderClaude || j.Claude.To != nextClaude {
		t.Errorf("the journal names %+v", j.Claude)
	}
	o.startedOnceOn(newVersion)
	o.onClaude(nextClaude)
	if n := len(o.openEvents("claude_unavailable")); n != 0 {
		t.Errorf("%d events are open", n)
	}

	placed := o.version(newVersion)
	placed.p = program{exe: o.p.layout(o.home).NestboxExe(newVersion)}
	placed.cmdEnv = append(slices.Clone(placed.cmdEnv), o.oldRelease()...)
	placed.termTime = 2 * patience
	goBack := func() {
		t.Helper()
		out, code := placed.onTerminal("install", "--version", oldVersion)
		says(t, "going back", result{stdout: unwrapped(stripEscapes(out)), code: code}, 0, "The data goes back to the copy of ",
			"Go back to "+oldVersion+"? [y/N]", saysInstalled)
		o.onlineOn(oldVersion)
		o.backOnClaude(olderClaude)
		o.look()
	}
	goBack()

	// Once more, and the new warden cannot work with the data: a step of its conversion is missing.
	o.steerSwitch("convert/recording hold")
	failed := make(chan result, 1)
	go func() {
		r := result{code: -1}
		defer func() { failed <- r }() // also where onTerminal has failed the test
		r = install()
	}()
	o.waitHeld()
	o.change(`UPDATE schema SET version = 1 WHERE module = 'inbox'`)
	o.steerSwitch("")
	says(t, "a version that does not start", <-failed, 4, saysChecking, saysPlacing, saysCopying, saysStarting,
		"The last lines of ", "keeper.jsonl:", "error: nestbox "+newVersion+" is in place but does not run: starting it failed (start): the warden ended",
		"to go back, run 'nestbox install --version "+oldVersion+"'")
	o.wantResult(o.journal().ID, switchlog.OutcomeFailed, switchlog.StageStart, "start_failed")
	goBack()
	o.sys.down()
}

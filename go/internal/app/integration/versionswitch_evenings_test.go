package integration

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"

	"nestbox/internal/fakerelease"
	"nestbox/internal/releases"
	"nestbox/internal/switchlog"
)

// anUpdateIsOut gives the host a release site with newVersion, which a host comes to with
// its services running, and restarts it with the updates off.
func (o *older) anUpdateIsOut() *fakerelease.NestboxSite {
	o.t.Helper()
	b, err := os.ReadFile(versioned[newVersion])
	if err != nil {
		o.t.Fatal(err)
	}
	o.confirmAtTerminal("settings", "set", "update.nestbox", "off")
	site := fakerelease.NewNestbox(o.t)
	site.PublishInfo(releases.Info{Version: newVersion, MinimumCompatible: oldVersion, ConvertsFrom: oldVersion,
		Reads: map[string]int{"database": 2, "settings": 2}}, b)
	o.restartWith("NESTBOX_TEST_RELEASE_SITE="+site.URL, "NESTBOX_TEST_RELEASE_REPO="+fakerelease.NestboxRepo,
		"NESTBOX_TEST_RELEASE_KEY="+site.KeyBase64())
	return site
}

// An update by itself waits for a folder at work and the host is shut down in the evening.
// In the morning no service runs that it had to wait for: every one starts on the new
// version, once. The evenings that follow change nothing, and nothing speaks against the
// version.
func TestAnUpdateThatWaitsIsMadeAtTheFirstStartInTheMorning(t *testing.T) {
	scenario(t)
	o := newOlder(t, "web", "docs")
	o.anUpdateIsOut()
	o.beginTurn("web")
	o.confirmAtTerminal("settings", "set", "update.nestbox", "auto")
	if !eventually(func() bool { j := o.journal(); return j != nil && j.WaitsIdle() }) {
		t.Fatalf("no update waits for idle folders: %+v\n%s", o.journal(), o.logLines("nestbox.", "switch.", "keeper."))
	}
	j := o.journal()
	if j.Caller != switchlog.CallerAutomatic || j.Kind != switchlog.KindRolling {
		t.Errorf("the journal: %+v", j)
	}
	if !eventually(func() bool { // both, or the later one starts as the host is shut down
		r := o.running()
		return pluginOf(r["docs"]) == newVersion && pluginOf(r["entry"]) == newVersion
	}) {
		t.Errorf("the idle folders do not come over: %v\n%s", o.running(), o.logLines("nestbox.", "core.wait"))
	}
	if r := o.running()["web"]; r.PID != o.pids["web"] {
		t.Errorf("the turn was cut: %+v", r)
	}
	for evening := range 5 {
		o.look()
		o.sys.down()
		o.sys.up()
		if evening == 0 {
			o.wantResult(j.ID, switchlog.OutcomeDone, switchlog.StageDone, "")
		}
		o.startedOnceOn(newVersion)
		if now := o.journal(); now.ID != j.ID || now.Result == nil || now.Result.Outcome != switchlog.OutcomeDone {
			t.Fatalf("after evening %d the journal is %+v", evening+1, now)
		}
	}
	if ev := o.recordedEvents("nestbox_rolled_back"); len(ev) != 0 {
		t.Errorf("something speaks against the version: %v", ev)
	}
	o.sys.down()
	o.noneIsBad()
}

// A folder that is at work all day holds an update by itself up for as long as
// update.idle_limit says: the idle ones come over before that, and then it and the keeper are
// switched at once, its turn with them.
func TestAFolderAtWorkIsWaitedForNoLongerThanTheLimit(t *testing.T) {
	scenario(t)
	o := newOlder(t, "web", "docs")
	o.hurry()
	o.anUpdateIsOut()
	o.beginTurn("web")
	o.confirmAtTerminal("settings", "set", "update.idle_limit", "10m") // of this host's time
	o.confirmAtTerminal("settings", "set", "update.nestbox", "auto")
	if !eventually(func() bool { return pluginOf(o.running()["docs"]) == newVersion }) {
		t.Fatalf("the idle folder does not come over: %v\n%s", o.running(), o.logLines("nestbox.", "core.wait"))
	}
	j := o.journal()
	if r := o.running()["web"]; r.PID != o.pids["web"] || j == nil || !j.WaitsIdle() {
		t.Errorf("the turn was cut before the limit: %+v, %+v", r, j)
	}
	o.wantResult(j.ID, switchlog.OutcomeDone, switchlog.StageDone, "")
	if v := pluginOf(o.running()["web"]); v != newVersion {
		t.Errorf("the folder at work runs the plugin of %s", v)
	}
	if j = o.journal(); j.AskedBy != nil || j.Caller != switchlog.CallerAutomatic {
		t.Errorf("the journal: %+v", j)
	}
	o.sys.down()
	o.noneIsBad()
}

// The download of an update is cut off by the power, or by the end of the keeper alone. The
// version before goes on, nothing goes on by itself, and it says so; asked for again the
// update is made.
func TestAnUpdateCutOffWhileItIsFetchedIsDroppedAndAskedForAgain(t *testing.T) {
	scenario(t)
	for name, cut := range map[string]func(o *older){
		"the power goes":       func(o *older) { o.sys.powerLoss() },
		"the keeper is killed": func(o *older) { o.sys.kill(syscall.SIGKILL) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			o := newOlder(t, "web")
			site := o.anUpdateIsOut()
			goOn := site.Hold(newVersion, fakerelease.Named(newVersion))
			t.Cleanup(goOn) // before the site is closed, which waits for its requests
			ended := make(chan result, 1)
			typed := o.version(oldVersion) // of a file that the cut does not end, so that its last words are seen
			typed.termTime = patience
			go func() {
				r := result{code: -1}
				defer func() { ended <- r }() // also where onTerminal has failed the test
				out, code := typed.onTerminal("update")
				r = result{stdout: unwrapped(stripEscapes(out)), code: code}
			}()
			if !eventually(func() bool {
				j := o.journal()
				return j != nil && j.Stage == switchlog.StageFetch && site.Hits(newVersion, fakerelease.Named(newVersion)) > 0
			}) {
				t.Fatalf("nothing is fetched: %+v\n%s", o.journal(), o.logLines("nestbox."))
			}
			o.sameServices("while it is fetched")
			cut(o)
			o.sys.up()
			if r := <-ended; r.code != 1 || !strings.Contains(r.stdout, "nestbox restarted before the update began") {
				t.Errorf("the command ends with %s", r)
			}
			o.onlineOn(oldVersion)
			const said = "the update to " + newVersion + " was dropped: nestbox restarted before it began"
			if s := o.updateSays(); !strings.Contains(s, said) {
				t.Errorf("version says %q, want %q", s, said)
			}
			goOn()
			if j := o.journal(); j != nil && j.UnderWay() {
				t.Errorf("a switch is under way: %+v", j)
			}
			o.termTime = 2 * patience
			if out, code := o.onTerminal("update"); code != 0 {
				t.Fatalf("asked for again: exit %d\n%s", code, out)
			}
			o.onlineOn(newVersion)
			o.sys.down()
		})
	}
}

// reConverts finds the version whose program converted the data in a line of the keeper's log.
var reConverts = regexp.MustCompile(`"verb":"convert","exe":"[^"]*/nestbox/([^/"]+)/nestbox"`)

// A host whose data the highest release does not convert goes by way of the one that does:
// both convert, one after the other, only the highest is started, and the services stop once.
func TestAHostFarBehindGoesByWayOfTheReleaseThatConvertsItsData(t *testing.T) {
	scenario(t)
	o := newOlder(t, "web")
	const way = "0.4.6"
	wayExe := builtAs(t, way)
	site := fakerelease.NewNestbox(t)
	for _, r := range []struct{ version, from, exe string }{
		{"0.4.2", oldVersion, ""}, {"0.4.3", oldVersion, ""}, {"0.4.5", oldVersion, ""},
		{way, oldVersion, wayExe}, {newVersion, way, versioned[newVersion]},
	} {
		b := []byte("not to be fetched")
		if r.exe != "" {
			var err error
			if b, err = os.ReadFile(r.exe); err != nil {
				t.Fatal(err)
			}
		}
		site.PublishInfo(releases.Info{Version: r.version, MinimumCompatible: r.version, ConvertsFrom: r.from,
			Reads: map[string]int{"database": 2, "settings": 2}}, b)
	}
	o.restartWith("NESTBOX_TEST_RELEASE_SITE="+site.URL, "NESTBOX_TEST_RELEASE_REPO="+fakerelease.NestboxRepo,
		"NESTBOX_TEST_RELEASE_KEY="+site.KeyBase64())
	goOn := o.holdBackup()
	ends := o.updateRun()
	o.waitLocked()
	o.plantFormOne()
	j := o.journal()
	if !slices.Equal(j.ByWay, []string{way}) || j.To != newVersion {
		t.Errorf("the journal: %+v", j)
	}
	goOn()
	o.wantResult(j.ID, switchlog.OutcomeDone, switchlog.StageDone, "")
	ends()
	o.startedOnceOn(newVersion)
	var ran []string
	for _, m := range reConverts.FindAllStringSubmatch(o.logLines("switch.run"), -1) {
		ran = append(ran, m[1])
	}
	if !slices.Equal(ran, []string{way, newVersion}) {
		t.Errorf("converted by %q\n%s", ran, o.logLines("switch."))
	}
	if started := o.logLines("keeper.start", "warden.start", "service.start"); strings.Contains(started, way) {
		t.Errorf("%s was started: %s", way, started)
	}
	for _, v := range []string{"0.4.2", "0.4.3", "0.4.5"} {
		if n := site.Hits(v, fakerelease.Named(v)); n != 0 {
			t.Errorf("%s was fetched", v)
		}
	}
	o.sys.down()
}

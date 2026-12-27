package selfupdate

import (
	"crypto/ed25519"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/clocktest"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/coretest"
	"nestbox/internal/events"
	"nestbox/internal/extension"
	"nestbox/internal/fakerelease"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/releases"
)

// info is the release.json of version: from minimum on a host comes to it
// with its services running, and it converts the data of converts and later.
func info(version, minimum, converts string) releases.Info {
	return releases.Info{Version: version, MinimumCompatible: minimum, ConvertsFrom: converts, Reads: map[string]int{"database": 1}}
}

// hourly has the automatic check run every hour.
const hourly = "check_interval = \"1h\"\n"

// publish publishes each release with its executable.
func publish(s *fakerelease.NestboxSite, infos ...releases.Info) {
	for _, i := range infos {
		s.PublishInfo(i, script(i.Version))
	}
}

// waits is the version of the one open notice, "" when none is open.
func (e *env) waits() string {
	e.T.Helper()
	v := ""
	for _, ev := range e.Events(false) {
		if ev.Code == "nestbox_update_waiting" {
			if v != "" {
				e.T.Fatalf("two notices are open, for %s and %s", v, ev.Fields["version"])
			}
			v = ev.Fields["version"]
		}
	}
	return v
}

// tried are the versions the keeper was asked to try as the warden.
func (e *env) tried() []string {
	var out []string
	for _, m := range e.upgrades(ipc.TypeUpgradeWarden) {
		out = append(out, m.Version)
	}
	return out
}

func TestAReleaseWithNewFileNamesIsPlacedAndTriedWhenTheHostIsNotBelowItsMinimum(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{before: func(s *fakerelease.NestboxSite) { publish(s, info("1.1.0", "1.0.0", "1.0.0")) }})
	if !slices.Equal(e.tried(), []string{"1.1.0"}) || e.waits() != "" {
		t.Fatalf("tried %v, waits %q, %+v", e.tried(), e.waits(), e.nestboxUpdate())
	}
}

func TestAReleaseThatTheHostIsBelowWaitsWithOneNoticeAndWithoutItsExecutable(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{update: hourly, before: func(s *fakerelease.NestboxSite) { publish(s, info("1.1.0", "1.1.0", "1.0.0")) }})
	look := func(when string) {
		t.Helper()
		ev := e.EventsOf("nestbox_update_waiting")
		if len(ev) != 1 || ev[0].State != events.Open || ev[0].Kind != events.Action {
			t.Fatalf("%s: %+v", when, ev)
		}
		if ev[0].Fields["version"] != "1.1.0" || ev[0].Fields["reason"] != "conversion" ||
			ev[0].What+" "+ev[0].ToDo != "nestbox 1.1.0 is available and needs all services to stop briefly. Download nestbox 1.1.0 and run its 'install'." {
			t.Errorf("%s: %+v", when, ev[0])
		}
		if s := e.switchText(); s != "1.1.0 needs all services to stop" || e.nestboxUpdate()["last_outcome"] != outcomeWaiting {
			t.Errorf("%s: shown as %q, %+v", when, s, e.nestboxUpdate())
		}
		if n := e.site.Hits("1.1.0", fakerelease.Named("1.1.0")); n != 0 || len(e.tried()) != 0 {
			t.Errorf("%s: the executable was fetched %d times, tried %v", when, n, e.tried())
		}
	}
	look("the first check")
	e.Advance(3 * time.Hour)
	look("later checks")
	e.Restart()
	look("a warden's restart")
	e.Advance(3 * time.Hour)
	look("checks after it")
	if e.m.st.Forced != "" {
		t.Errorf("an update to %s goes on by itself", e.m.st.Forced)
	}
}

func TestTheNoticeSaysThatExtensionsMayRestWhereOneIsInstalled(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	if err := extension.Save(e.Layout, "notes", extension.Record{}); err != nil {
		t.Fatal(err)
	}
	publish(e.site, info("1.1.0", "1.1.0", "1.0.0"))
	e.updateNow()
	ev := e.EventsOf("nestbox_update_waiting")
	if len(ev) != 1 || ev[0].ToDo != "Download nestbox 1.1.0 and run its 'install'. "+
		"Extensions that do not run on it rest until they are updated; install names them." {
		t.Fatalf("%+v", ev)
	}
	if err := extension.Remove(e.Layout, "notes"); err != nil {
		t.Fatal(err)
	}
	e.updateNow()
	if ev := e.EventsOf("nestbox_update_waiting"); len(ev) != 1 || strings.Contains(ev[0].ToDo, "Extensions") {
		t.Fatalf("once none is installed: %+v", ev)
	}
}

func TestTheNoticeClosesOnceItsVersionRunsOrIsNoLongerFound(t *testing.T) {
	t.Parallel()
	gone := newEnv(t, setup{update: hourly, before: func(s *fakerelease.NestboxSite) { publish(s, info("1.1.0", "1.1.0", "1.0.0")) }})
	gone.site.Withdraw("1.1.0")
	gone.site.Publish("1.0.0", script("1.0.0"))
	gone.Advance(time.Hour)
	if gone.waits() != "" || gone.switchText() != "up to date" {
		t.Errorf("gone from the site: waits %q, shown as %q", gone.waits(), gone.switchText())
	}

	// The warden before this one left the notice open.
	for _, v := range []string{"1.1.0", "1.0.5"} {
		runs := newEnv(t, setup{version: "1.1.0"})
		i := info(v, "2.0.0", "1.0.0")
		runs.m.conversionFound(&conversion{Target: releases.Contents{Release: releases.Release{Version: v}, Info: &i}})
		runs.Settle()
		if runs.waits() != v {
			t.Fatalf("no notice for %s", v)
		}
		runs.Restart()
		if runs.waits() != "" || runs.m.st.Waiting != "" {
			t.Errorf("1.1.0 runs: %q waits", runs.waits())
		}
	}
}

func TestANewerReleaseTakesTheNoticeOverUnlessItIsRefused(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{update: hourly, before: func(s *fakerelease.NestboxSite) { publish(s, info("1.1.0", "1.1.0", "1.0.0")) }})
	publish(e.site, info("1.2.0", "1.1.0", "1.0.0"))
	e.site.SetAsset("1.2.0", releases.InfoAsset, []byte("{}"))
	e.Advance(time.Hour)
	if ev := e.EventsOf("nestbox_update_refused"); len(ev) != 1 || ev[0].Fields["reason"] != releases.RefusedInfo {
		t.Errorf("refused %+v", ev)
	}
	if e.waits() != "1.1.0" {
		t.Errorf("a refused release: %q waits", e.waits())
	}
	publish(e.site, info("1.3.0", "1.1.0", "1.0.0"))
	e.Advance(time.Hour)
	if e.waits() != "1.3.0" || e.switchText() != "1.3.0 needs all services to stop" {
		t.Errorf("a newer release: %q waits, shown as %q", e.waits(), e.switchText())
	}
}

func TestALowerReleaseIsTakenMeanwhile(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{before: func(s *fakerelease.NestboxSite) {
		publish(s, info("1.2.0", "1.1.0", "1.0.0"), info("1.1.0", "1.1.0", "1.0.0"), info("1.0.2", "1.0.0", "1.0.0"))
		s.Publish("1.0.1", script("1.0.1"))
	}})
	if !slices.Equal(e.tried(), []string{"1.0.2"}) || e.waits() != "1.2.0" {
		t.Fatalf("tried %v, waits %q", e.tried(), e.waits())
	}
	for _, v := range []string{"1.2.0", "1.1.0"} {
		if n := e.site.Hits(v, fakerelease.Named(v)); n != 0 {
			t.Errorf("the executable of %s was fetched %d times", v, n)
		}
	}
	if s := e.switchText(); s != "new version placed" {
		t.Errorf("shown as %q", s)
	}
	e.rolledBack("1.0.2")
	if s := e.switchText(); s != "1.2.0 needs all services to stop" {
		t.Errorf("after the lower one failed its trial: shown as %q", s)
	}
}

func TestARefusedLowerReleaseIsNotPassedOverForOneBelowIt(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{update: hourly, before: func(s *fakerelease.NestboxSite) {
		publish(s, info("1.2.0", "1.1.0", "1.0.0"), info("1.0.2", "1.0.0", "1.0.0"))
		s.SetAsset("1.0.2", releases.InfoAsset, []byte("{}"))
		s.Publish("1.0.1", script("1.0.1"))
	}})
	e.Advance(2 * time.Hour)
	if n := len(e.EventsOf("nestbox_update_refused")); n != 1 || len(e.tried()) != 0 || e.waits() != "1.2.0" ||
		e.switchText() != "1.2.0 needs all services to stop" {
		t.Fatalf("%d refused, tried %v, waits %q, shown as %q", n, e.tried(), e.waits(), e.switchText())
	}
}

func TestAReleaseThatDidNotRunHereIsNotOfferedByItselfAndALowerOneIsStillTaken(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{update: hourly, before: func(s *fakerelease.NestboxSite) { publish(s, info("1.1.0", "1.1.0", "1.0.0")) }})
	e.m.setVersion("1.1.0", stateBad, "convert", "")
	e.Advance(time.Hour)
	if e.waits() != "" || e.switchText() != outcomeWords[outcomeBad] {
		t.Errorf("waits %q, shown as %q", e.waits(), e.switchText())
	}
	publish(e.site, info("1.0.1", "1.0.0", "1.0.0"))
	e.Advance(time.Hour)
	if !slices.Equal(e.tried(), []string{"1.0.1"}) {
		t.Errorf("tried %v", e.tried())
	}
	e.updateNow()
	if e.waits() != "1.1.0" {
		t.Errorf("after update run: waits %q", e.waits())
	}
}

// The minimum of a release is held against the oldest part that runs, the
// keeper and the services' plugins included.
func TestTheOldestRunningPartDecides(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{update: hourly, plugin: "0.9.0"})
	for _, c := range []struct{ name, keeper, plugin, oldest string }{
		{"a service with an older plugin", "1.0.0", "0.9.0", "0.9.0"},
		{"an older keeper", "0.9.0", "1.0.0", "0.9.0"},
		{"a keeper whose version is no release's", "dev", "1.0.0", "1.0.0"},
		{"a service whose plugin is of no version", "1.0.0", "../../elsewhere", "1.0.0"},
		{"all parts are of this version", "1.0.0", "1.0.0", "1.0.0"},
	} {
		if e.w.plugin != c.plugin {
			e.w.plugin = c.plugin
			e.Restart()
		}
		e.health(c.keeper, "1.0.0", nil)
		if got := e.m.oldestPart(); got != c.oldest {
			t.Errorf("%s: the oldest part is %q, want %q", c.name, got, c.oldest)
		}
	}
	publish(e.site, info("1.1.0", "1.0.0", "0.9.0"))
	e.health("0.9.0", "1.0.0", nil)
	e.Advance(time.Hour)
	if e.waits() != "1.1.0" || len(e.tried()) != 0 {
		t.Errorf("below its minimum: waits %q, tried %v", e.waits(), e.tried())
	}
	e.health("1.0.0", "1.0.0", nil)
	e.Advance(time.Hour)
	if e.waits() != "" || !slices.Equal(e.tried(), []string{"1.1.0"}) {
		t.Errorf("all of this version: waits %q, tried %v", e.waits(), e.tried())
	}
}

func TestACheckWaitsUntilTheKeeperHasSaidWhatRuns(t *testing.T) {
	t.Parallel()
	for _, asked := range []bool{false, true} {
		e := newEnv(t, setup{silent: true, before: func(s *fakerelease.NestboxSite) { publish(s, info("1.1.0", "1.0.0", "0.9.0")) }})
		if asked {
			e.updateNow()
		}
		if e.site.Hits("1.1.0", "SHA256SUMS") != 0 {
			t.Fatal("checked before the keeper's hello")
		}
		e.W.KeeperMessage(ipc.Message{V: ipc.ProtocolVersion, Type: ipc.TypeHello, Version: "0.9.0", KnownGoodWarden: "1.0.0"})
		e.Settle()
		if e.waits() != "1.1.0" || e.m.asked != nil {
			t.Fatalf("update run %v: waits %q, %+v", asked, e.waits(), e.nestboxUpdate())
		}
	}
}

// What a check finds of the way the data goes to a release that waits, and
// which version a user installs first.
func TestTheWayOfAConversionGoesByTheHighestReleasesThatConvert(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		lower []releases.Info
		wrong string // its release.json is another one than the signed
		from  string // what the target 1.9.0 converts from
		byWay []string
		code  string
		first string
	}{
		{"the target converts it", []releases.Info{info("1.5.0", "1.5.0", "1.0.0")}, "", "1.0.0", nil, "", ""},
		{"by way of the highest one that does", []releases.Info{info("1.5.0", "1.5.0", "1.2.0"), info("1.4.0", "1.4.0", "1.0.0"),
			info("1.3.0", "1.3.0", "1.0.0")}, "", "1.3.0", []string{"1.4.0"}, "", "1.4.0"},
		{"by way of two", []releases.Info{info("1.6.0", "1.6.0", "1.3.0"), info("1.5.0", "1.5.0", "1.4.0"), info("1.3.0", "1.3.0", "1.0.0")},
			"", "1.6.0", []string{"1.3.0", "1.6.0"}, "", "1.3.0"},
		{"no release between", nil, "", "1.3.0", nil, dataTooOld, "1.3.0"},
		{"none that converts it", []releases.Info{info("1.5.0", "1.5.0", "1.2.0")}, "", "1.3.0", nil, dataTooOld, "1.3.0"},
		{"a way that ends below", []releases.Info{info("1.2.0", "1.2.0", "1.0.0")}, "", "1.3.0", nil, dataTooOld, "1.3.0"},
		{"a refused one on the way", []releases.Info{info("1.4.0", "1.4.0", "1.0.0"), info("1.3.0", "1.3.0", "1.0.0")},
			"1.4.0", "1.3.0", nil, releases.RefusedInfo, "1.3.0"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			site, lay, clk := fakerelease.NewNestbox(t), layout.Layout{Data: t.TempDir()}, clocktest.New(time.Unix(1796115600, 0))
			publish(site, c.lower...)
			publish(site, info("1.9.0", "1.9.0", c.from))
			site.Publish("0.9.9", script("0.9.9")) // below this version, which counts for nothing
			if c.wrong != "" {
				site.SetAsset(c.wrong, releases.InfoAsset, []byte("{}"))
			}
			src, err := releases.New(releases.Config{Repo: fakerelease.NestboxRepo, APIBase: site.URL, DownloadBase: site.URL,
				Keys: []ed25519.PublicKey{site.Pub}, HTTP: site.Client(), AllowHTTP: true, Clock: clk})
			if err != nil {
				t.Fatal(err)
			}
			out, err := runCheck(t.Context(), checkIn{src: src, lay: lay, running: "1.0.0", oldest: "1.0.0", clk: clk, readExe: fakeReadExe})
			if err != nil || out.Waiting == nil {
				t.Fatalf("%+v, %v", out, err)
			}
			w := out.Waiting
			var way []string
			for _, r := range w.ByWay {
				way = append(way, r.Version)
			}
			if w.Target.Version != "1.9.0" || w.Target.Info == nil || !slices.Equal(way, c.byWay) || w.Code != c.code || w.First != c.first {
				t.Errorf("to %s by way of %v, %q, first %q; want by way of %v, %q, first %q",
					w.Target.Version, way, w.Code, w.First, c.byWay, c.code, c.first)
			}
			if entries, _ := os.ReadDir(lay.NestboxVersions()); len(entries) != 0 {
				t.Errorf("placed %v", entries)
			}
		})
	}
}

// An install of the release that waits would be refused here, so the notice
// and the answer name the one to install first.
func TestWhereAReleaseDoesNotConvertThisHostsDataTheOneToInstallFirstIsNamed(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{update: hourly, before: func(s *fakerelease.NestboxSite) { publish(s, info("1.9.0", "1.9.0", "1.3.0")) }})
	const what = "nestbox 1.9.0 is available, needs all services to stop briefly and does not convert this host's data."
	page := func(v string) string { return e.site.URL + "/" + fakerelease.NestboxRepo + "/releases/tag/v" + v }
	look := func(first, code, rest string) {
		t.Helper()
		todo := "Download nestbox " + first + " from " + page(first) + " and run its 'install' first."
		ev := e.EventsOf("nestbox_update_waiting")
		if len(ev) != 1 || ev[0].What != what || ev[0].ToDo != todo+rest || ev[0].Fields["first"] != first ||
			ev[0].Fields["address"] != page(first) || ev[0].Fields["code"] != code {
			t.Errorf("the notice: %+v", ev)
		}
		var u coredecl.UpdateReply
		e.Decode(e.Call(coretest.Terminal(), true, coredecl.OpUpdateNw, struct{}{}), &u)
		if len(u.Parts) != 1 || !strings.HasSuffix(u.Parts[0].Text, "new version. "+what+" "+todo) {
			t.Errorf("answered %+v", u.Parts)
		}
		e.Settle()
	}
	look("1.3.0", dataTooOld, "")
	e.Restart()
	look("1.3.0", dataTooOld, "")

	publish(e.site, info("1.4.0", "1.4.0", "1.0.0"))
	if err := extension.Save(e.Layout, "notes", extension.Record{}); err != nil {
		t.Fatal(err)
	}
	e.Advance(time.Hour)
	look("1.4.0", "", " Extensions that do not run on it rest until they are updated; install names them.")
}

func TestAReleaseWithoutAReleaseJSONIsRefusedAndNotPassedOver(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{update: hourly, before: func(s *fakerelease.NestboxSite) {
		s.PublishSigned("1.1.0", map[string][]byte{fakerelease.Asset(): script("1.1.0")})
		s.Publish("1.0.1", script("1.0.1"))
	}})
	e.Advance(2 * time.Hour)
	ev := e.EventsOf("nestbox_update_refused")
	if len(ev) != 1 || ev[0].Fields["version"] != "1.1.0" || ev[0].Fields["reason"] != "no_such_version" ||
		len(e.tried()) != 0 || e.site.Hits("1.1.0", fakerelease.Asset()) != 0 {
		t.Fatalf("%+v, tried %v", ev, e.tried())
	}
}

func TestTurningTheUpdatesOffClosesTheNoticeAndOnAgainOpensItAnew(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{update: hourly, before: func(s *fakerelease.NestboxSite) { publish(s, info("1.1.0", "1.1.0", "1.0.0")) }})
	set := func(lines string) {
		e.w.update = lines // a restart reads them again
		e.w.set(lines)
		e.Settle()
	}
	if e.waits() != "1.1.0" {
		t.Fatalf("waits %q", e.waits())
	}
	set(hourly + "nestbox = \"off\"\n")
	if e.waits() != "" {
		t.Errorf("turned off: %q waits", e.waits())
	}
	e.Advance(3 * time.Hour)
	if e.waits() != "" {
		t.Errorf("while off: %q waits", e.waits())
	}
	set(hourly)
	e.Advance(time.Hour)
	if e.waits() != "1.1.0" {
		t.Errorf("turned on again: %q waits", e.waits())
	}
	// What update run found in off mode stays when another setting changes.
	set(hourly + "nestbox = \"off\"\n")
	e.updateNow()
	set("check_interval = \"2h\"\nnestbox = \"off\"\n")
	if e.waits() != "1.1.0" {
		t.Errorf("found by update run: %q waits", e.waits())
	}
	// Turned off while no warden ran.
	e.Restart()
	if e.waits() != "" {
		t.Errorf("off at the start: %q waits", e.waits())
	}
}

func TestAnUnreachableSiteChangesNothingAboutAReleaseThatWaits(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{update: hourly, before: func(s *fakerelease.NestboxSite) { publish(s, info("1.1.0", "1.1.0", "1.0.0")) }})
	e.site.Close()
	e.Advance(time.Hour)
	if e.waits() != "1.1.0" || e.nestboxUpdate()["last_outcome"] != outcomeFailed || len(e.EventsOf("nestbox_update_refused")) != 0 {
		t.Fatalf("waits %q, %+v", e.waits(), e.nestboxUpdate())
	}
}

func TestADamagedExecutableOfAReleaseWithNewFileNamesIsFetchedAgain(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{before: func(s *fakerelease.NestboxSite) { publish(s, info("1.0.0", "0.9.0", "0.9.0")) }})
	exe := e.Layout.NestboxExe("1.0.0")
	if err := os.MkdirAll(filepath.Dir(exe), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, script("1.0.0"), 0o755); err != nil {
		t.Fatal(err)
	}
	e.Advance(repairCheckInterval) // first sight records the SHA-256
	if err := os.WriteFile(exe, []byte("broken"), 0o755); err != nil {
		t.Fatal(err)
	}
	e.Advance(repairCheckInterval)
	if b, _ := os.ReadFile(exe); string(b) != string(script("1.0.0")) || e.open("nestbox_damaged") != 0 {
		t.Fatalf("after repair %q, %+v", b, e.EventsOf("nestbox_damaged"))
	}
}

// Update run switches with the services running only: the release that needs
// them stopped is told, and the highest one below that is taken.
func TestUpdateRunTakesTheLowerReleaseAndSaysWhatTheHigherOneNeeds(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{update: "nestbox = \"off\"\n"})
	publish(e.site, info("1.1.0", "1.1.0", "1.0.0"), info("1.0.1", "1.0.0", "1.0.0"))
	e.updateRun(coredecl.UpdateArgs{Now: true})
	if !slices.Equal(e.tried(), []string{"1.0.1"}) || e.waits() != "1.1.0" || !e.m.optsFor("1.0.1").Now {
		t.Fatalf("tried %v, waits %q, %+v", e.tried(), e.waits(), e.m.st)
	}
	var u coredecl.UpdateReply
	e.Decode(e.Call(coretest.Terminal(), true, coredecl.OpUpdateNw, struct{}{}), &u)
	if len(u.Parts) != 1 || u.Parts[0].Text != "nestbox is being checked for a new version. nestbox 1.1.0 is available and needs all "+
		"services to stop briefly. Download nestbox 1.1.0 and run its 'install'." {
		t.Errorf("answered %+v", u.Parts)
	}
	e.Settle()
}

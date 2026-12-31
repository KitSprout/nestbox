package nestbox

import (
	"crypto/ed25519"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/clocktest"
	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/coretest"
	"nestbox/internal/events"
	"nestbox/internal/fakerelease"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/releases"
	"nestbox/internal/releases/choice"
	"nestbox/internal/versions/items"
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

// tried are the versions whose update the keeper was handed.
func (e *env) tried() []string {
	var out []string
	for _, j := range e.handed() {
		out = append(out, j.To)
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
			ev[0].What+" "+ev[0].ToDo != "nestbox 1.1.0 is available and needs all services to stop briefly. Run 'nestbox update' to update." {
			t.Errorf("%s: %+v", when, ev[0])
		}
		if s := e.switchText(); s != "1.1.0 needs 'nestbox update'" || e.nestboxUpdate()["last_outcome"] != api.OutcomeWaiting {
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
	e.installExtension("notes", "1.0.0", 2)
	publish(e.site, info("1.1.0", "1.1.0", "1.0.0"))
	e.updateNow()
	ev := e.EventsOf("nestbox_update_waiting")
	if len(ev) != 1 || ev[0].ToDo != "Run 'nestbox update' to update. "+
		"Extensions that do not run on it stay stopped until they are updated; the command lists them." {
		t.Fatalf("%+v", ev)
	}
	if err := coretest.RemoveExtension(e.Layout, "notes"); err != nil {
		t.Fatal(err)
	}
	core.Extensions(e.m.c).Changed("notes")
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
		runs.m.conversionFound(&choice.Conversion{Target: releases.Contents{Release: releases.Release{Version: v}, Info: &i}}, false)
		runs.Settle()
		if runs.waits() != v {
			t.Fatalf("no notice for %s", v)
		}
		runs.Restart()
		if runs.waits() != "" || runs.m.st.Waits != nil {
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
	if e.waits() != "1.3.0" || e.switchText() != "1.3.0 needs 'nestbox update'" {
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
	if s := e.switchText(); s != "switching to 1.0.2: starting its background process" {
		t.Errorf("shown as %q", s)
	}
	e.returned()
	if s := e.switchText(); s != "1.2.0 needs 'nestbox update'" || !strings.HasPrefix(e.lastSwitch(), "last update: 1.0.0 to 1.0.2, ") || !strings.Contains(e.lastSwitch(), "it failed while starting its background process (no hello)") {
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
		e.switchText() != "1.2.0 needs 'nestbox update'" {
		t.Fatalf("%d refused, tried %v, waits %q, shown as %q", n, e.tried(), e.waits(), e.switchText())
	}
}

func TestAReleaseThatDidNotRunHereIsNotOfferedByItselfAndALowerOneIsStillTaken(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{update: hourly, before: func(s *fakerelease.NestboxSite) { publish(s, info("1.1.0", "1.1.0", "1.0.0")) }})
	e.m.setVersion("1.1.0", items.Bad, "convert", "")
	e.Advance(time.Hour)
	if e.waits() != "" || e.switchText() != "1.1.0 did not run here" {
		t.Errorf("waits %q, shown as %q", e.waits(), e.switchText())
	}
	publish(e.site, info("1.0.1", "1.0.0", "1.0.0"))
	e.Advance(time.Hour)
	if !slices.Equal(e.tried(), []string{"1.0.1"}) {
		t.Errorf("tried %v", e.tried())
	}
	e.updateNow()
	if e.waits() != "1.1.0" {
		t.Errorf("after nestbox update: waits %q", e.waits())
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
		e.health(c.keeper, "1.0.0")
		if got := e.m.oldestPart(); got != c.oldest {
			t.Errorf("%s: the oldest part is %q, want %q", c.name, got, c.oldest)
		}
	}
	publish(e.site, info("1.1.0", "1.0.0", "0.9.0"))
	e.health("0.9.0", "1.0.0")
	e.Advance(time.Hour)
	if e.waits() != "1.1.0" || len(e.tried()) != 0 {
		t.Errorf("below its minimum: waits %q, tried %v", e.waits(), e.tried())
	}
	e.health("1.0.0", "1.0.0")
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
		if e.waits() != "1.1.0" || e.m.asked {
			t.Fatalf("nestbox update %v: waits %q, %+v", asked, e.waits(), e.nestboxUpdate())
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
			info("1.3.0", "1.3.0", "1.0.0")}, "", "1.3.0", []string{"1.4.0"}, "", ""},
		{"by way of two", []releases.Info{info("1.6.0", "1.6.0", "1.3.0"), info("1.5.0", "1.5.0", "1.4.0"), info("1.3.0", "1.3.0", "1.0.0")},
			"", "1.6.0", []string{"1.3.0", "1.6.0"}, "", ""},
		{"no release between", nil, "", "1.3.0", nil, choice.DataTooOld, "1.3.0"},
		{"none that converts it", []releases.Info{info("1.5.0", "1.5.0", "1.2.0")}, "", "1.3.0", nil, choice.DataTooOld, "1.3.0"},
		{"a way that ends below", []releases.Info{info("1.2.0", "1.2.0", "1.0.0")}, "", "1.3.0", nil, choice.DataTooOld, "1.3.0"},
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
				Keys: []ed25519.PublicKey{site.Pub}, Client: site.Downloads(t, clk)})
			if err != nil {
				t.Fatal(err)
			}
			out, err := runCheck(t.Context(), checkIn{In: choice.In{Src: src, Extensions: func() bool { return false }, Running: "1.0.0", Oldest: "1.0.0"}})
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

// Update run does not take such a release, so the notice, the list and the
// answer name the version to install first; one between that converts the data
// makes that needless.
func TestWhereNothingConvertsThisHostsDataTheOneToInstallFirstIsNamed(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{update: hourly, before: func(s *fakerelease.NestboxSite) { publish(s, info("1.9.0", "1.9.0", "1.3.0")) }})
	e.installExtension("notes", "1.0.0", 2)
	page := e.site.URL + "/" + fakerelease.NestboxRepo + "/releases/tag/v1.3.0"
	look := func(rest string) {
		t.Helper()
		ev := e.EventsOf("nestbox_update_waiting")
		if len(ev) != 1 || ev[0].What != "nestbox 1.9.0 is available, needs all services to stop briefly and does not convert this host's data." ||
			ev[0].ToDo != "Download nestbox 1.3.0 from "+page+" and run its 'install' first."+rest ||
			ev[0].Fields["first"] != "1.3.0" || ev[0].Fields["address"] != page || ev[0].Fields["code"] != choice.DataTooOld {
			t.Errorf("the notice: %+v", ev)
		}
		if s := e.switchText(); !strings.HasPrefix(s, "1.9.0 needs nestbox 1.3.0 first") {
			t.Errorf("shown as %q", s)
		}
	}
	look("")
	e.Restart()
	look("")
	e.updateNow()
	look(" Extensions that do not run on it stay stopped until they are updated; install names them.")
	if p := e.progress(); p.Error != "nestbox 1.9.0 does not convert the data of 1.0.0: download nestbox 1.3.0 from "+page+" and run its 'install' first." {
		t.Errorf("nestbox update: %+v", p)
	}

	publish(e.site, info("1.4.0", "1.4.0", "1.0.0"))
	e.Advance(time.Hour)
	if ev := e.EventsOf("nestbox_update_waiting"); len(ev) != 1 || !strings.HasPrefix(ev[0].ToDo, "Run 'nestbox update' to update.") || ev[0].Fields["first"] != "" {
		t.Errorf("with a release between: %+v", ev)
	}
}

// Where a release on the way was refused, that is the reason that is told, and the way out
// is the same.
func TestARefusedReleaseOnTheWayIsNamedAsTheReason(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{update: hourly, before: func(s *fakerelease.NestboxSite) {
		publish(s, info("1.3.0", "1.3.0", "1.0.0"), info("1.4.0", "1.4.0", "1.0.0"), info("1.9.0", "1.9.0", "1.3.0"))
		s.SetAsset("1.4.0", releases.InfoAsset, []byte("{}"))
	}})
	first := "ownload nestbox 1.3.0 from " + e.site.URL + "/" + fakerelease.NestboxRepo + "/releases/tag/v1.3.0 and run its 'install' first."
	why := strings.ReplaceAll(releases.RefusedInfo, "_", " ")
	if ev := e.EventsOf("nestbox_update_waiting"); len(ev) != 1 || ev[0].ToDo != "D"+first ||
		ev[0].What != "nestbox 1.9.0 is available and needs all services to stop briefly, and the way to it goes by a release that was refused ("+why+")." {
		t.Errorf("the notice: %+v", ev)
	}
	e.updateNow()
	if p := e.progress(); p.Error != "The way to nestbox 1.9.0 goes by a release that was refused ("+releases.RefusedInfo+"): d"+first {
		t.Errorf("nestbox update: %+v", p)
	}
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
	// What nestbox update found in off mode stays when another setting changes.
	set(hourly + "nestbox = \"off\"\n")
	e.updateNow()
	set("check_interval = \"2h\"\nnestbox = \"off\"\n")
	if e.waits() != "1.1.0" {
		t.Errorf("found by nestbox update: %q waits", e.waits())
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
	e.offline()
	e.Advance(time.Hour)
	if e.waits() != "1.1.0" || e.nestboxUpdate()["last_outcome"] != api.OutcomeCheckFailed || len(e.EventsOf("nestbox_update_refused")) != 0 {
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
	e.Advance(coredecl.RepairCheckInterval) // first sight records the SHA-256
	if err := os.WriteFile(exe, []byte("broken"), 0o755); err != nil {
		t.Fatal(err)
	}
	e.Advance(coredecl.RepairCheckInterval)
	if b, _ := os.ReadFile(exe); string(b) != string(script("1.0.0")) || e.open("nestbox_damaged") != 0 {
		t.Fatalf("after repair %q, %+v", b, e.EventsOf("nestbox_damaged"))
	}
}

func TestUpdateRunTakesTheHighestReleaseAndNoLowerOneBesideIt(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{update: "nestbox = \"off\"\n"})
	publish(e.site, info("1.1.0", "1.1.0", "1.0.0"), info("1.0.1", "1.0.0", "1.0.0"))
	e.updateNow()
	if j := e.journal(); len(e.tried()) != 0 || j == nil || j.To != "1.1.0" {
		t.Fatalf("tried %v, journal %+v", e.tried(), j)
	}
}

// A lower release that the site names and does not serve fails the automatic
// check, which would take it, but not nestbox update, which takes the highest one,
// also where that goes on after a restart.
func TestUpdateRunDoesNotNeedALowerReleaseToBeReadable(t *testing.T) {
	t.Parallel()
	unread := func(s *fakerelease.NestboxSite) {
		s.PublishAssets("1.0.5", map[string][]byte{"SHA256SUMS": nil, "SHA256SUMS.sig": nil, releases.InfoAsset: nil, fakerelease.Asset(): nil})
	}
	e := convertEnv(t, setup{}, toOne())
	unread(e.site)
	e.updateNow()
	if p := e.progress(); p.To != "1.1.0" || p.Outcome != outcomeStarted {
		t.Errorf("nestbox update: %+v", p)
	}
	if j := e.journal(); j == nil || j.To != "1.1.0" {
		t.Errorf("the journal: %+v", j)
	}

	e = newEnv(t, setup{update: hourly, before: func(s *fakerelease.NestboxSite) { publish(s, toOne()); unread(s) }})
	if e.waits() != "1.1.0" || e.nestboxUpdate()["last_outcome"] != api.OutcomeCheckFailed {
		t.Errorf("the automatic check: %q waits, %+v", e.waits(), e.nestboxUpdate())
	}
}

package nestbox

import (
	"context"
	"errors"
	"nestbox/internal/clock"
	"os"
	"slices"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/coretest"
	"nestbox/internal/fakerelease"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/releases"
	"nestbox/internal/releases/choice"
	"nestbox/internal/versions/asked"
	"nestbox/internal/versions/items"
)

// A release refused stays so while the site has the same for it, with one event and
// one fetch of its executable; put right, it is taken by the next check.
func TestARefusedReleaseIsTakenByItselfOnceItWasPutRight(t *testing.T) {
	t.Parallel()
	one := info("1.1.0", "1.0.0", "1.0.0")
	for name, c := range map[string]struct {
		wrong  func(*fakerelease.NestboxSite)
		reason string
		text   string
		hits   int // of the executable
	}{
		"its files are not all there yet": {func(s *fakerelease.NestboxSite) {
			s.PublishAssets("1.1.0", map[string][]byte{fakerelease.Named("1.1.0"): script("1.1.0")})
		}, releases.RefusedMissingAssets, "a file of the release is missing", 0},
		"not signed": {func(s *fakerelease.NestboxSite) {
			s.SetAsset("1.1.0", "SHA256SUMS.sig", []byte("ed25519 0000000000000000 AAAA\n"))
		}, releases.RefusedUnsigned, "it is not signed with a known key", 0},
		"its release.json is wrong": {func(s *fakerelease.NestboxSite) { s.SetAsset("1.1.0", releases.InfoAsset, []byte("{}")) },
			releases.RefusedInfo, "its release.json cannot be read", 0},
		"its executable is another file": {func(s *fakerelease.NestboxSite) {
			s.SetAsset("1.1.0", fakerelease.Named("1.1.0"), []byte("something else"))
		}, releases.RefusedHashMismatch, "a file is not the one that was signed", 2},
		"its executable names another version": {func(s *fakerelease.NestboxSite) { s.PublishInfo(one, script("1.0.9")) },
			releases.RefusedUnreadable, "it is not the version it says, or does not say one", 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, setup{update: hourly, before: func(s *fakerelease.NestboxSite) { publish(s, one); c.wrong(s) }})
			for range 3 {
				u, ev := e.nestboxUpdate(), e.EventsOf("nestbox_update_refused")
				if u["last_outcome"] != api.OutcomeRefused || u["last_reason"] != c.reason || u["last_found"] != "1.1.0" || len(ev) != 1 {
					t.Fatalf("%+v, told %+v", u, ev)
				}
				if got := e.switchText(); got != "1.1.0 refused: "+c.text {
					t.Errorf("shown as %q", got)
				}
				if n := e.site.Hits("1.1.0", fakerelease.Named("1.1.0")); n != c.hits || len(e.tried()) != 0 {
					t.Fatalf("the executable was fetched %d times, tried %v", n, e.tried())
				}
				e.Advance(time.Hour)
			}
			right := one
			right.Reads = map[string]int{"database": 2} // so that what is signed is another
			publish(e.site, right)
			e.Advance(time.Hour)
			if !slices.Equal(e.tried(), []string{"1.1.0"}) || e.m.st.Forced != "" {
				t.Errorf("put right: tried %v, asked for %q, %+v", e.tried(), e.m.st.Forced, e.nestboxUpdate())
			}
		})
	}
}

// The list of files alone can tell that a release was put right, with what is signed as
// it was; and while the site cannot be read nothing says that it was.
func TestARefusedReleaseIsHeldAgainstItsListOfFilesToo(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{update: hourly, before: func(s *fakerelease.NestboxSite) {
		publish(s, info("1.1.0", "1.0.0", "1.0.0"))
		s.SetAsset("1.1.0", fakerelease.Named("1.1.0"), nil)
	}})
	if u := e.nestboxUpdate(); u["last_reason"] != releases.RefusedMissingAssets {
		t.Fatalf("%+v", u)
	}
	list, err := e.m.src.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	aside := choice.Aside{State: items.Refused, Mark: e.m.vers["1.1.0"].SHA}
	src := e.m.src
	e.offline()
	if _, err := e.m.src.Mark(t.Context(), list[0]); err == nil {
		t.Error("a mark without the network")
	}
	in := e.m.checkIn(false)
	in.Src = e.m.src
	if !in.AsRefused(t.Context(), list[0], aside) {
		t.Error("taken as put right while it cannot be read")
	}
	e.m.src = src
	e.site.SetAsset("1.1.0", fakerelease.Named("1.1.0"), script("1.1.0"))
	e.Advance(time.Hour)
	if !slices.Equal(e.tried(), []string{"1.1.0"}) {
		t.Errorf("tried %v, %+v", e.tried(), e.nestboxUpdate())
	}
}

// Neither the network nor this host sets a release aside.
func TestAReleaseThatCouldNotBeFetchedOrRunIsNotRefused(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		wrong  func(*fakerelease.NestboxSite)
		reason string
	}{
		"its executable does not start": {func(s *fakerelease.NestboxSite) { s.PublishInfo(info("1.1.0", "1.0.0", "1.0.0"), []byte("no program")) }, "check_failed"},
	} {
		e := newEnv(t, setup{update: hourly, before: c.wrong})
		if u := e.nestboxUpdate(); u["last_outcome"] != api.OutcomeCheckFailed || u["last_reason"] != c.reason || e.m.vers["1.1.0"].SetAside() ||
			e.switchText() != "last check failed" {
			t.Errorf("%s: %+v, %+v, %q", name, u, e.m.vers["1.1.0"], e.switchText())
		}
	}
	e := newEnv(t, setup{update: hourly})
	e.offline()
	e.Advance(time.Hour)
	if u := e.nestboxUpdate(); u["last_outcome"] != api.OutcomeCheckFailed || u["last_reason"] != "fetch_failed" {
		t.Errorf("without the network: %+v", u)
	}
}

func TestUpdateRunSaysWhyAReleaseWasSetAside(t *testing.T) {
	t.Parallel()
	for state, want := range map[string]string{
		items.Refused: "1.1.0 refused: its signature is wrong; if it is still the newest, it is tried once more.",
		items.Bad:     "1.1.0 did not run here; if it is still the newest, it is tried once more.",
	} {
		e := newEnv(t, setup{})
		publish(e.site, info("1.1.0", "1.0.0", "1.0.0"))
		e.m.setVersion("1.1.0", state, "bad_signature", "")
		e.m.st.LastCheck, e.m.st.Outcome, e.m.st.Reason, e.m.st.Found = e.Clock.Now(), state, "bad_signature", "1.1.0"
		var u answered
		e.Decode(e.Call(coretest.Terminal(), true, asked.OpUpdate, struct{}{}), &u)
		e.Settle()
		if got := u.Text; got != "nestbox is being checked for a new version. "+want || !slices.Equal(e.tried(), []string{"1.1.0"}) {
			t.Errorf("%s: %q, tried %v", state, got, e.tried())
		}
	}
}

// What waits is told with its reason: an extension's name, or the stop of all services.
func TestAReleaseThatWaitsSaysForWhat(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{update: hourly})
	e.installExtension("notes", "1.0.0", 2)
	publish(e.site, info("1.1.0", "1.0.0", "1.0.0")) // it has a command of that name
	e.Advance(time.Hour)
	if u := e.nestboxUpdate(); u["last_outcome"] != api.OutcomeWaiting || u["last_reason"] != api.ReasonExtension ||
		e.switchText() != "1.1.0 waits: notes has the name of one of its commands" {
		t.Errorf("%+v, shown as %q", u, e.switchText())
	}
	publish(e.site, info("1.2.0", "1.2.0", "1.0.0"))
	e.Advance(time.Hour)
	if u := e.nestboxUpdate(); u["last_outcome"] != api.OutcomeWaiting || u["last_reason"] != api.ReasonConversion || u["last_found"] != "1.2.0" ||
		e.switchText() != "1.2.0 needs 'nestbox update'" {
		t.Errorf("%+v, shown as %q", u, e.switchText())
	}
}

// With the updates turned off nothing is checked, whatever was found before; what
// nestbox update finds then is shown.
func TestInOffModeNothingIsCheckedButWhatUpdateRunFindsIsShown(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{update: hourly, before: func(s *fakerelease.NestboxSite) { publish(s, info("1.0.0", "1.0.0", "1.0.0")) }})
	if got := e.switchText(); got != "up to date" {
		t.Fatalf("%q", got)
	}
	e.w.update = hourly + "nestbox = \"off\"\n"
	e.w.set(e.w.update)
	e.Settle()
	for range 2 {
		if u := e.nestboxUpdate(); u["last_outcome"] != api.OutcomeNotChecked || u["last_reason"] != "" || e.switchText() != "not checked" {
			t.Errorf("%+v, shown as %q", u, e.switchText())
		}
		e.Restart()
	}
	e.updateNow()
	if u := e.nestboxUpdate(); u["last_outcome"] != api.OutcomeUpToDate {
		t.Errorf("after nestbox update: %+v", u)
	}
}

// A host whose platform installs the updates looks for none.
func TestWhereThePlatformUpdatesNothingIsChecked(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{env: layout.HAAddon})
	if u := e.nestboxUpdate(); u["last_outcome"] != api.OutcomeNotChecked || u["last_reason"] != api.ReasonPlatform ||
		e.switchText() != "not checked: the platform installs the updates" {
		t.Errorf("%+v, shown as %q", u, e.switchText())
	}
}

// Nothing of nestbox is deleted while it is not known what runs: before the keeper has said
// so, and while a service ends that was being replaced when this warden came. The row of a
// version set aside outlasts its files.
func TestTheSweepWaitsUntilWhatRunsIsKnownAndLeavesTheRowsOfVersionsSetAside(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{silent: true})
	for _, v := range []string{"0.7.0", "0.8.0"} {
		if err := os.MkdirAll(e.Layout.NestboxDir(v), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	e.m.setVersion("0.7.0", items.Bad, "warden", "aa")
	e.m.setVersion("0.8.0", items.Verified, "", "bb")
	there := func(v string) bool { _, err := os.Stat(e.Layout.NestboxDir(v)); return err == nil }
	e.sweep("")
	if !there("0.7.0") || !there("0.8.0") {
		t.Fatal("swept before the keeper said what runs")
	}
	e.W.KeeperMessage(ipc.Message{V: ipc.ProtocolVersion, Type: ipc.TypeHello, Version: "1.0.0", KnownGoodWarden: "1.0.0"})
	e.Settle()
	e.sweep("0.8.0")
	if there("0.7.0") || there("0.8.0") || e.m.vers["0.8.0"] != nil || e.m.vers["0.7.0"] == nil {
		t.Errorf("after it: %v %v, rows %+v", there("0.7.0"), there("0.8.0"), e.m.vers)
	}
	k := updated(t, setup{update: "restart = \"now\"\n"})
	k.Keeper.Lingers = true
	k.busy(false, "a", "entry")
	k.health("1.1.0", "1.1.0")
	if g := k.m.grounds(); g.Unknown != "" || !slices.Contains(g.Running, "1.0.0") {
		t.Fatalf("while a service this warden knew ends: %+v", g)
	}
	clear(k.m.running)
	if g := k.m.grounds(); g.Unknown == "" {
		t.Errorf("while one ends that it did not know: %+v", g)
	}
}

// A look at the releases fetches and begins nothing, in either mode, and says what a check
// would.
func TestALookBeginsNoUpdateOfNestbox(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"auto", "off"} {
		e := newEnv(t, setup{update: hourly + "nestbox = \"" + mode + "\"\n"})
		look := func() *api.NestboxVersions {
			t.Helper()
			done := false
			e.m.Look(func() { done = true })
			e.Settle()
			if !done {
				t.Fatal("not told of the end")
			}
			return e.m.Versions()
		}
		if v := look(); v.Outcome != "up_to_date" || v.Version != "1.0.0" || v.Mode != mode || v.UpdatedBy != "nestbox" || v.LastCheckAt == "" {
			t.Errorf("%s: %+v", mode, v)
		}
		publish(e.site, info("1.1.0", "1.0.0", "1.0.0"))
		if v := look(); v.Outcome != "new_version" || v.Available != "1.1.0" || v.Switch != nil {
			t.Errorf("%s: %+v", mode, v)
		}
		publish(e.site, info("1.2.0", "1.2.0", "1.0.0"))
		e.site.Withdraw("1.1.0")
		if v := look(); v.Outcome != "waiting" || v.Reason != "conversion" || v.Available != "1.2.0" {
			t.Errorf("%s: %+v", mode, v)
		}
		if got := e.waits(); (got == "1.2.0") != (mode == "auto") {
			t.Errorf("%s: the notice is open for %q", mode, got)
		}
		for _, r := range []string{"1.1.0", "1.2.0"} {
			if n := e.site.Hits(r, fakerelease.Named(r)); n != 0 || len(e.tried()) != 0 {
				t.Errorf("%s: %s was fetched %d times, tried %v", mode, r, n, e.tried())
			}
		}
		e.offline()
		if v := look(); v.Outcome != "check_failed" || v.CheckFailedSince == "" {
			t.Errorf("%s: %+v", mode, v)
		}
	}
	if v := newEnv(t, setup{env: layout.HAAddon}).m.Versions(); v.UpdatedBy != "platform" || v.Outcome != "not_checked" || v.Reason != "platform_updates" {
		t.Errorf("where the platform updates: %+v", v)
	}
}

// An extension that the version in use does not run either holds no update up, whatever the
// reason; one that it runs and the release does not is named, and an update of it lets the
// release be taken. Both are asked with the environment of the login shell.
func TestOnlyAnExtensionThatRunsTodayHoldsAnUpdateUp(t *testing.T) {
	t.Parallel()
	const old = "interface 1 is not served by this version"
	for name, c := range map[string]struct {
		now, then []string // what the version in use and the release say of feeds 1.4.0
		err       error    // the version in use gives no answer
		waits     bool
	}{
		"it runs on both":       {nil, nil, nil, false},
		"it runs today alone":   {nil, []string{old}, nil, true},
		"it is broken anyway":   {[]string{"needs the program \"uv\", which is not in PATH"}, []string{"needs the program \"uv\", which is not in PATH"}, nil, false},
		"broken in another way": {[]string{"go.sh is missing"}, []string{old}, nil, false},
		"it would run then":     {[]string{old}, nil, nil, false},
		"it cannot be said":     {nil, []string{old}, errors.New("no answer"), true},
	} {
		e := newEnv(t, setup{update: hourly})
		then := c.then
		e.m.checked = func(_ context.Context, _ clock.Clock, environ []string, exe, dir string) ([]string, error) {
			if !slices.Equal(environ, []string{"PATH=" + loginPath}) || dir != e.Layout.ExtensionVersion("feeds", "1.4.0") && dir != e.Layout.ExtensionVersion("feeds", "1.5.0") {
				t.Errorf("%s: %s is asked about %s with %q", name, exe, dir, environ)
			}
			if exe == e.Layout.NestboxExe("1.0.0") {
				return c.now, c.err
			}
			return then, nil
		}
		e.fetched("feeds", "1.4.0", 1)
		publish(e.site, info("1.1.0", "1.0.0", "1.0.0"))
		e.Advance(time.Hour)
		if (e.waits() == "1.1.0") != c.waits || (len(e.tried()) == 1) == c.waits {
			t.Errorf("%s: %q waits, tried %v", name, e.waits(), e.tried())
		}
		if !c.waits {
			continue
		}
		if got := e.switchText(); got != "1.1.0 waits: feeds 1.4.0 does not run on it" {
			t.Errorf("%s: shown as %q", name, got)
		}
		then = nil
		e.fetched("feeds", "1.5.0", 2)
		if e.Settle(); e.waits() != "" || len(e.tried()) != 1 {
			t.Errorf("%s: once it is updated %q waits, tried %v", name, e.waits(), e.tried())
		}
	}
}

// Which extensions run is judged once the login shell's environment is read, and after a
// minute in any case.
func TestAnUpdateByItselfWaitsForTheEnvironmentToJudgeTheExtensions(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	e.fetched("feeds", "1.4.0", 2)
	e.w.unread = true
	publish(e.site, info("1.1.0", "1.0.0", "1.0.0"))
	e.Restart()
	e.m.check(false)
	if e.Settle(); len(e.tried()) != 0 || e.site.Hits("1.1.0", fakerelease.Named("1.1.0")) != 0 {
		t.Errorf("before it is read: tried %v", e.tried())
	}
	e.Advance(2 * time.Minute)
	if !slices.Equal(e.tried(), []string{"1.1.0"}) {
		t.Errorf("after a minute: tried %v", e.tried())
	}
}

package claude

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/claudecli"
	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/coretest"
	"nestbox/internal/download"
	"nestbox/internal/fakerelease"
	"nestbox/internal/versions/claude/rollout"
	"nestbox/internal/versions/items"
)

const (
	manifestPath = "/" + newV + "/manifest.json"
	exePath      = "/" + newV + "/" + platform + "/claude"
)

// refusals are the events that told of the new version's wrong content.
func (e *env) refusals() (told []string) {
	for _, ev := range e.EventsOf("claude_check_failed") {
		if ev.Key == newV {
			told = append(told, ev.Fields["reason"])
		}
	}
	return told
}

// failing is a program that answers its version and fails the rest of the check, or
// one that gives another version.
type failing struct {
	claudecli.Claude
	err error
}

func (f failing) Version(context.Context) (claudecli.Version, error) {
	return claudecli.Version{}, f.err
}

// What is wrong with a release refuses the version, once and with its code; anything
// else says nothing of it, and it is tried again at the next check. Each case is seen
// in the row, the answer, its text and the events, over three checks.
func TestWhatEachFailureOfANewVersionBecomes(t *testing.T) {
	t.Parallel()
	other := fakerelease.NewKey(t, "other")
	program := func(err error) func(core.Core, string) (claudecli.Claude, error) {
		return func(_ core.Core, exe string) (claudecli.Claude, error) {
			if filepath.Base(filepath.Dir(exe)) != newV {
				return coretest.NewFakeClaude(filepath.Base(filepath.Dir(exe))), nil
			}
			return failing{coretest.NewFakeClaude(newV), err}, nil
		}
	}
	for name, c := range map[string]struct {
		site    func(*env)
		claude  func(core.Core, string) (claudecli.Claude, error)
		code    string // it is refused with; "" where it is not
		reason  string // of the check that failed, where it is not
		words   string
		fetched int // how often the executable is asked for in three checks
	}{
		"signed by another key": {site: func(e *env) { e.site.AddVersionSignedBy(e.T, newV, platform, content(newV), other) },
			code: "unsigned", words: "it is not signed with a known key"},
		"a wrong signature": {site: func(e *env) { e.site.Set(manifestPath+".sig", e.site.Get("/"+oldV+"/manifest.json.sig")) },
			code: "bad_signature", words: "its signature is wrong"},
		"a manifest that does not read": {site: func(e *env) {
			b := []byte("{")
			e.site.Set(manifestPath, b)
			e.site.Set(manifestPath+".sig", fakerelease.Sign(e.T, e.site.Key, b))
		}, code: "unreadable", words: "it is not the version it says, or does not say one"},
		"another version's manifest": {site: func(e *env) {
			for _, x := range []string{"", ".sig"} {
				e.site.Set(manifestPath+x, e.site.Get("/"+oldV+"/manifest.json"+x))
			}
		}, code: "unreadable", words: "it is not the version it says, or does not say one"},
		"a manifest over its size": {site: func(e *env) { e.site.Set(manifestPath, make([]byte, 1<<20+1)) },
			code: "unreadable", words: "it is not the version it says, or does not say one"},
		"nothing for this platform": {site: func(e *env) { e.site.AddVersion(e.T, newV, "linux-x64", content(newV)) },
			code: "missing_assets", words: "a file of the release is missing"},
		"another SHA-256": {site: func(e *env) { b := content(newV); b[0]++; e.site.Set(exePath, b) },
			code: "hash_mismatch", words: "a file is not the one that was signed", fetched: 2},
		"a larger size": {site: func(e *env) { e.site.Set(exePath, append(content(newV), "more"...)) },
			code: "hash_mismatch", words: "a file is not the one that was signed", fetched: 2},
		"a program of another version": {claude: func(core.Core, string) (claudecli.Claude, error) { return coretest.NewFakeClaude("2.1.349"), nil },
			code: "unreadable", words: "it is not the version it says, or does not say one", fetched: 1},

		"no manifest yet":                {site: func(e *env) { e.site.Set(manifestPath, nil) }, reason: "fetch_failed"},
		"no signature yet":               {site: func(e *env) { e.site.Set(manifestPath+".sig", nil) }, reason: "fetch_failed"},
		"no executable yet":              {site: func(e *env) { e.site.Set(exePath, nil) }, reason: "fetch_failed", fetched: 3},
		"a folder that takes no write":   {site: func(e *env) { e.blockVersions() }, reason: "fetch_failed"},
		"a program that does not start":  {claude: program(claudecli.ErrStart), reason: "check_failed", fetched: 1},
		"a program that gives an error":  {claude: program(errors.New("--version exited 3")), reason: "check_failed", fetched: 1},
		"a program that does not answer": {claude: program(claudecli.ErrNoAnswer), reason: "check_failed", fetched: 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if name == "a folder that takes no write" && os.Getuid() == 0 {
				t.Skip("root writes where the mode forbids it")
			}
			e := newEnv(t, setup{claude: c.claude})
			e.publish(oldV)
			e.publish(newV)
			if c.site != nil {
				c.site(e)
			}
			state, outcome, text, reason := "none", api.OutcomeCheckFailed, "last check failed", c.reason
			if c.code != "" {
				state, outcome, text, reason = items.Refused, api.OutcomeRefused, newV+" refused: "+c.words, c.code
			}
			look := func(when string) {
				t.Helper()
				if got := e.versionState(newV); got != state {
					t.Fatalf("%s: the version is %s, want %s", when, got, state)
				}
				if u := e.claudeUpdate(); u["last_outcome"] != outcome || u["last_reason"] != reason {
					t.Errorf("%s: %+v", when, u)
				}
				if got := e.m.stateWords(); got != text {
					t.Errorf("%s: %q, want %q", when, got, text)
				}
				if told := e.refusals(); strings.Join(told, " ") != c.code {
					t.Errorf("%s: told of %q", when, told)
				}
				if e.exeOf("a") != e.Layout.ClaudeExe(oldV) {
					t.Errorf("%s: a runs %s", when, e.exeOf("a"))
				}
			}
			e.m.check(false)
			e.Settle()
			look("the first check")
			for _, when := range []string{"the second", "the third, by the next warden"} {
				e.w.c.Notify(core.NotifySweep, core.Sweep{At: e.Clock.Now()})
				e.Settle()
				if strings.HasPrefix(when, "the third") {
					e.Restart()
					e.Keeper.Hello()
				}
				e.m.check(false)
				e.Settle()
				look(when)
			}
			if n := e.site.Hits(exePath); n != c.fetched {
				t.Errorf("the executable was asked for %d times, want %d", n, c.fetched)
			}
			if failing := !e.m.chk.failingSince.IsZero(); failing == (c.code != "") {
				t.Errorf("counts as a check that failed: %v", failing)
			}
		})
	}
}

// A disk that gets full is this host's, with its own code and words.
func TestAFullDiskSaysNothingAgainstAVersion(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	cfg := e.site.Config(t, e.Layout, platform, e.Clock, e.w.c.Log())
	cfg.Create = func(string) (download.NewFile, error) { return nil, syscall.ENOSPC }
	full, err := download.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	was := e.m.dist
	e.m.dist = full
	e.publish(newV)
	e.m.check(false)
	e.Settle()
	if u := e.claudeUpdate(); u["last_reason"] != "no_space" || e.m.stateWords() != "last check failed: the disk is full" || e.versionState(newV) != "none" {
		t.Fatalf("%+v, %q, the version is %s", u, e.m.stateWords(), e.versionState(newV))
	}
	e.m.dist = was
	hits := e.site.Hits("/latest")
	if e.Advance(23 * time.Hour); e.site.Hits("/latest") != hits {
		t.Errorf("a large file that does not get through is fetched again before the interval is over")
	}
	e.Advance(time.Hour)
	if e.m.ro.Version != newV {
		t.Errorf("not tried a day later: %+v", e.claudeUpdate())
	}
}

// blockVersions has no folder of a version made any more.
func (e *env) blockVersions() {
	e.T.Helper()
	folder := e.Layout.ClaudeVersions()
	release, err := download.Lock(e.Layout) // whose file is there from now on
	if err != nil {
		e.T.Fatal(err)
	}
	release()
	if err := os.Chmod(folder, 0o500); err != nil {
		e.T.Fatal(err)
	}
	e.T.Cleanup(func() { _ = os.Chmod(folder, 0o700) })
}

// The site puts a refused version right under the same number: the next check takes
// it by itself, and the event of before is over.
func TestARefusedVersionWithAnotherManifestIsTriedByItself(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{world: func(w *world) { w.update = fast }})
	e.publish(newV)
	e.site.Set(exePath, []byte("something else"))
	e.Advance(time.Hour)
	if e.versionState(newV) != items.Refused || e.site.Hits(exePath) != 2 {
		t.Fatalf("%s, fetched %d times", e.versionState(newV), e.site.Hits(exePath))
	}
	// The right file alone is not looked for: the manifest is what it was.
	e.site.Set(exePath, content(newV))
	e.Advance(2 * time.Hour)
	if e.versionState(newV) != items.Refused || e.site.Hits(exePath) != 2 {
		t.Fatalf("with the manifest as it was: %s, fetched %d times", e.versionState(newV), e.site.Hits(exePath))
	}
	// Another manifest, wrong again: a release of its own, told once more.
	e.site.AddVersion(t, newV, platform, append(content(newV), '#'))
	e.site.Set(exePath, []byte("wrong again"))
	e.Advance(2 * time.Hour)
	if e.versionState(newV) != items.Refused || e.site.Hits(exePath) != 4 || len(e.refusals()) != 1 {
		t.Fatalf("with another wrong one: %s, fetched %d times, told %q", e.versionState(newV), e.site.Hits(exePath), e.refusals())
	}
	e.site.Set(exePath, append(content(newV), '#'))
	e.site.AddManifest(t, newV, e.site.Key, map[string]any{"version": newV, "buildDate": "later", "platforms": map[string]any{platform: map[string]any{
		"binary": "claude", "checksum": sum(append(content(newV), '#')), "size": len(content(newV)) + 1}}})
	e.Advance(time.Hour)
	if e.exeOf("a") != e.Layout.ClaudeExe(newV) || e.m.ro.By != nil {
		t.Fatalf("put right: a runs %s, %+v", e.exeOf("a"), e.m.ro)
	}
	for _, ev := range e.EventsOf("claude_check_failed") {
		if ev.State == "open" {
			t.Errorf("still told: %+v", ev)
		}
	}
}

// The files of a refused version stand in the way of the ones published in their place
// until the next sweep, not for good.
func TestTheFilesOfARefusedVersionGiveWayToTheOnesPublishedInTheirPlace(t *testing.T) {
	t.Parallel()
	says := "2.1.349"
	e := newEnv(t, setup{world: func(w *world) { w.update = fast }, claude: func(_ core.Core, exe string) (claudecli.Claude, error) {
		return coretest.NewFakeClaude(says), nil
	}})
	e.publish(newV)
	e.updateNow()
	if e.versionState(newV) != items.Refused {
		t.Fatalf("%s, %+v", e.versionState(newV), e.claudeUpdate())
	}
	says = newV
	e.site.AddVersion(t, newV, platform, append(content(newV), '#'))
	for range 2 {
		e.Advance(time.Hour)
		e.w.c.Notify(core.NotifySweep, core.Sweep{At: e.Clock.Now()})
		e.Settle()
	}
	if e.exeOf("a") != e.Layout.ClaudeExe(newV) {
		t.Errorf("a runs %s, %+v", e.exeOf("a"), e.claudeUpdate())
	}
}

// Whether a refused version was put right cannot be read now: it stays refused, and
// no executable is fetched for it.
func TestARefusedVersionStaysSoWhileItsManifestCannotBeRead(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	e.publish(newV)
	e.site.Set(exePath, []byte("something else"))
	e.m.check(false)
	e.Settle()
	e.site.Set(manifestPath, nil)
	e.m.check(false)
	e.Settle()
	if e.versionState(newV) != items.Refused || e.claudeUpdate()["last_outcome"] != api.OutcomeRefused || e.site.Hits(exePath) != 2 {
		t.Errorf("%s, %+v", e.versionState(newV), e.claudeUpdate())
	}
}

// Update now reads a refused version again and says so; still wrong it is not told a
// second time, and a try that does not come to the end leaves it refused.
func TestUpdateNowReadsARefusedVersionAgainAndSaysSo(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	e.publish(newV)
	right := e.site.Get(exePath)
	e.site.Set(exePath, []byte("something else"))
	e.updateNow()
	says := func() string {
		t.Helper()
		var u coredecl.UpdateReply
		e.Decode(e.Call(coretest.Terminal(), true, coredecl.OpUpdateNw, nil), &u)
		e.Settle()
		return u.Parts[0].Text
	}
	const again = "Claude Code is being checked for a new version. " + newV +
		" refused: a file is not the one that was signed; if it is still the newest, it is tried once more."
	if got := says(); got != again || e.site.Hits(exePath) != 4 || len(e.refusals()) != 1 || e.versionState(newV) != items.Refused {
		t.Fatalf("%q, fetched %d times, told %q, %s", got, e.site.Hits(exePath), e.refusals(), e.versionState(newV))
	}
	e.site.Set(exePath, nil)
	if says(); e.versionState(newV) != items.Refused || e.claudeUpdate()["last_outcome"] != api.OutcomeCheckFailed || e.m.vers[newV].Asked != nil {
		t.Fatalf("not fetched: %s, %+v", e.versionState(newV), e.claudeUpdate())
	}
	hits := e.site.Hits(exePath)
	e.site.Set(exePath, right)
	e.m.check(false)
	e.Settle()
	if e.versionState(newV) != items.Refused || e.site.Hits(exePath) != hits {
		t.Fatalf("fetched by itself after a try that failed: %s", e.versionState(newV))
	}
	if says(); e.exeOf("a") != e.Layout.ClaudeExe(newV) || e.m.ro.By == nil {
		t.Fatalf("put right: a runs %s, %+v", e.exeOf("a"), e.m.ro)
	}
}

// A version that did not run here, and one held, are named with why when update now
// tries them once more; what 0.4.1 set aside as unverified is tried too.
func TestUpdateNowSaysWhyAVersionWasSetAside(t *testing.T) {
	t.Parallel()
	for row, want := range map[string]string{
		`('` + newV + `', 'bad', 'not_online', '', 0, 0)`: " did not run here;",
		`('` + newV + `', 'bad', 'unverified', '', 0, 0)`: " did not run here;",
		`('` + newV + `', 'held', 'limited', '', 0, 0)`:   " held: its status cannot be read;",
	} {
		e := newEnv(t, setup{world: func(w *world) { w.rows = []string{row} }})
		e.publish(newV)
		e.m.vers[newV].HeldBy = e.w.c.Version()
		e.m.check(false)
		e.Settle()
		if e.exeOf("a") != e.Layout.ClaudeExe(oldV) {
			t.Fatalf("%s: tried by itself", row)
		}
		var u coredecl.UpdateReply
		e.Decode(e.Call(coretest.Terminal(), true, coredecl.OpUpdateNw, nil), &u)
		e.Settle()
		if !strings.Contains(u.Parts[0].Text, newV+want) || e.exeOf("a") != e.Layout.ClaudeExe(newV) {
			t.Errorf("%s: %q, a runs %s", row, u.Parts[0].Text, e.exeOf("a"))
		}
	}
}

// Update now comes while the periodic check looks at a refused version: it is not lost.
func TestUpdateNowDuringALookAtARefusedVersionIsCarriedOut(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	e.publish(newV)
	right := e.site.Get(exePath)
	e.site.Set(exePath, []byte("something else"))
	e.m.check(false)
	e.Settle()
	e.site.Set(exePath, right)
	e.m.taking.Store(true)
	e.updateNow()
	e.m.taking.Store(false)
	e.m.lookAgain(newV, "")
	e.Settle()
	if e.exeOf("a") != e.Layout.ClaudeExe(newV) || e.m.ro.By == nil {
		t.Errorf("a runs %s, %+v", e.exeOf("a"), e.m.ro)
	}
}

// Another nestbox may read a release as this one does not.
func TestARefusedVersionIsReadAnewByAnotherNestbox(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	e.publish(newV)
	right := e.site.Get(exePath)
	e.site.Set(exePath, []byte("something else"))
	e.m.check(false)
	e.Settle()
	e.site.Set(exePath, right)
	e.m.vers[newV].HeldBy = "0.9.0"
	e.m.saveVersion(newV)
	e.Restart()
	e.Keeper.Hello()
	e.m.check(false)
	e.Settle()
	if e.exeOf("a") != e.Layout.ClaudeExe(newV) {
		t.Errorf("a runs %s, %s", e.exeOf("a"), e.versionState(newV))
	}
}

// The channel names a version whose files never come: no check succeeds, which is
// told once the limit is reached, and is over with the version.
func TestAVersionWhoseFilesNeverComeCountsAsFailingChecks(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{world: func(w *world) { w.update = fast }})
	e.publish(newV)
	exe := e.site.Get(exePath)
	e.site.Set(exePath, nil)
	open := func() (n int) {
		for _, ev := range e.Events(false) {
			if ev.Code == "claude_check_failed" && ev.Key == "box" {
				n++
			}
		}
		return n
	}
	e.Advance(3*time.Hour - time.Second)
	if open() != 0 {
		t.Fatal("told before the limit")
	}
	e.Advance(time.Second)
	if open() != 1 || e.claudeUpdate()["check_warning"] != true {
		t.Fatalf("%d told, %+v", open(), e.claudeUpdate())
	}
	e.site.Set(exePath, exe)
	e.Advance(time.Hour)
	if open() != 0 || e.exeOf("a") != e.Layout.ClaudeExe(newV) {
		t.Errorf("once they came: %d open, %+v", open(), e.claudeUpdate())
	}
}

// The channel's newest is below the user's own minimum: refused by the check, with no
// row, and taken once the setting allows it.
func TestAVersionBelowTheUsersMinimumIsRefusedWithoutARow(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	e.publish(newV)
	userSettings(t, e.Layout, `{"minimumVersion": "2.1.400"}`)
	e.updateNow()
	u := e.claudeUpdate()
	if got := e.m.stateWords(); got != newV+" refused: below the minimum version in Claude Code's settings" || u["last_outcome"] != "refused" || u["last_reason"] != "below_minimum" {
		t.Errorf("%q, %+v", got, u)
	}
	if e.versionState(newV) != "none" || len(e.EventsOf("claude_check_failed")) != 0 || u["last_success_at"] == "" {
		t.Errorf("the version is %s, told %+v", e.versionState(newV), e.EventsOf("claude_check_failed"))
	}
	userSettings(t, e.Layout, `{}`)
	e.updateNow()
	if e.exeOf("a") != e.Layout.ClaudeExe(newV) {
		t.Errorf("not taken: %+v", e.claudeUpdate())
	}
}

// With the updates turned off nothing is checked, whatever was found before; what
// update now finds then is shown, also by the next warden.
func TestInOffModeNothingIsCheckedButWhatUpdateNowFindsIsShown(t *testing.T) {
	t.Parallel()
	const off = fast + "claude = \"off\"\n"
	e := newEnv(t, setup{world: func(w *world) { w.update = fast }})
	if never := newEnv(t, setup{world: func(w *world) { w.update = off }}); never.m.stateWords() != "not checked" || never.claudeUpdate()["last_outcome"] != api.OutcomeNotChecked {
		t.Errorf("never checked: %q, %+v", never.m.stateWords(), never.claudeUpdate())
	}
	e.publish(oldV)
	e.updateNow()
	if got := e.m.stateWords(); got != "up to date" {
		t.Fatalf("%q", got)
	}
	e.w.update = off
	e.setUpdate(off)
	if u := e.claudeUpdate(); u["last_outcome"] != api.OutcomeNotChecked || e.m.stateWords() != "not checked" {
		t.Errorf("turned off: %+v, %q", u, e.m.stateWords())
	}
	e.Restart()
	if u := e.claudeUpdate(); u["last_outcome"] != api.OutcomeNotChecked {
		t.Errorf("by the next warden: %+v", u)
	}
	e.publish(newV)
	e.site.Set(exePath, []byte("something else"))
	e.updateNow()
	e.Restart()
	if u := e.claudeUpdate(); u["last_outcome"] != api.OutcomeRefused {
		t.Errorf("after update now: %+v", u)
	}
}

// Files in a version's folder that are not the published ones go with the next sweep,
// whatever left them there, and the version is taken after it.
func TestFilesThatAreNotThePublishedOnesDoNotKeepAVersionOut(t *testing.T) {
	t.Parallel()
	for name, starts := range map[string]bool{"a damaged file": true, "a program that did not start, published anew": false} {
		works := starts
		e := newEnv(t, setup{world: func(w *world) { w.update = fast }, claude: func(_ core.Core, exe string) (claudecli.Claude, error) {
			if !works {
				return failing{coretest.NewFakeClaude(newV), claudecli.ErrStart}, nil
			}
			return coretest.NewFakeClaude(newV), nil
		}})
		e.publish(newV)
		if starts {
			plant(t, e.Layout, newV, []byte("damaged"))
		}
		e.m.check(false)
		e.Settle()
		if u := e.claudeUpdate(); u["last_outcome"] != api.OutcomeCheckFailed {
			t.Fatalf("%s: %+v", name, u)
		}
		if works = true; !starts {
			e.site.AddVersion(t, newV, platform, append(content(newV), '#'))
		}
		for range 3 {
			e.w.c.Notify(core.NotifySweep, core.Sweep{At: e.Clock.Now()})
			e.Advance(time.Hour)
		}
		if e.exeOf("a") != e.Layout.ClaudeExe(newV) {
			t.Errorf("%s: a runs %s, %+v", name, e.exeOf("a"), e.claudeUpdate())
		}
	}
}

// Update now comes while a version that an earlier nestbox set aside is being fetched by
// itself: it goes on as asked for.
func TestUpdateNowDuringTheFetchOfAVersionSetAsideIsKeptWithIt(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{world: func(w *world) {
		w.busy["b"] = true
		w.rows = []string{`('` + newV + `', 'held', 'limited', '', 0, 0)`} // by no nestbox that runs
	}})
	e.publish(newV)
	release := e.site.Hold(exePath)
	defer release()
	e.m.chk.found, e.m.chk.outcome = newV, api.OutcomeHeld
	e.m.fetching = newV
	if got := e.m.stateWords(); got != "new version "+newV {
		t.Errorf("while it is fetched: %q", got)
	}
	e.m.taking.Store(true)
	if r := e.Call(coretest.Terminal(), true, coredecl.OpUpdateNw, coredecl.UpdateArgs{Now: true}); !r.OK {
		t.Fatalf("%+v", r.Error)
	}
	if a := e.m.vers[newV].Asked; a == nil || !a.Now || a.By == nil {
		t.Errorf("the request is %+v", a)
	}
	e.m.taking.Store(false)
}

// While services go back from a version, update now does not promise to try it.
func TestUpdateNowDuringAWayBackPromisesNothing(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	e.failsInTheEntry(func() { e.w.setBusy("a", true) })
	var u coredecl.UpdateReply
	e.Decode(e.Call(coretest.Terminal(), true, coredecl.OpUpdateNw, nil), &u)
	if got := u.Parts[0].Text; e.m.ro.Over() || got != "Claude Code is being checked for a new version. "+newV+" did not run here." {
		t.Errorf("%q, %+v", got, e.m.ro)
	}
}

// A refused version whose files are still there is none to start, a check that refused
// it reached the site, and none is looked at while services are switched.
func TestARefusedVersionIsNotUsableAndItsCheckSucceeded(t *testing.T) {
	t.Parallel()
	h := &hearer{}
	e := newEnv(t, setup{after: h, claude: func(_ core.Core, exe string) (claudecli.Claude, error) {
		return coretest.NewFakeClaude("2.1.349"), nil
	}})
	e.publish(newV)
	e.m.check(false)
	e.Settle()
	for _, v := range h.last(t) {
		if v.Version == newV && v.Usable {
			t.Error("told as usable")
		}
	}
	if e.m.chk.lastSuccess.IsZero() || !e.m.chk.failingSince.IsZero() {
		t.Errorf("the check: %+v", e.m.chk)
	}
	hits := e.site.Hits(manifestPath)
	e.m.ro = rollout.New("2.1.352", oldV, e.Clock.Now())
	if o, _ := e.m.take(newV, "", false); o != api.OutcomeRefused || e.m.taking.Load() || e.site.Hits(manifestPath) != hits {
		t.Errorf("during a rollout: %q, looked at", o)
	}
}

func TestARequestWithAVersionThatIsNotTriedEndsWithTheCheck(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{world: func(w *world) { w.rows = []string{`('` + newV + `', 'bad', 'not_online', '', 0, 0)`} }})
	e.m.vers[newV].Asked = &items.Asked{Now: true}
	e.publish(oldV)
	e.m.check(false)
	e.Settle()
	if e.m.vers[newV].Asked != nil {
		t.Error("the request stays with a version that the channel no longer names")
	}
}

package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// updateFake plays an instance installed with an older version that is updated, taken back
// and updated again: what the commands of both versions do, by the version that
// bin/nestbox is.
type updateFake struct {
	oldV, newV string
	moves      []string // the versions it came to
	served     bool     // the service was started with the variables of the site
	// Faults to play: plain is a build that is none for tests; fails has the update
	// end with a failure; stays keeps a service on another version; loses drops the
	// messages at the update; left keeps a process of the version before; asks has a way
	// back ask.
	plain, fails, stays, loses, left, asks bool
	opens                                  string // an event the update opens
}

// version is the one of the executable a command names.
func (u *updateFake) version(w *world, exe string) string {
	switch exe {
	case w.l.cfg.From:
		return u.oldV
	case w.l.cfg.Exe:
		return u.newV
	}
	link, err := os.Readlink(exe)
	must(w.t, err)
	return filepath.Base(filepath.Dir(link))
}

// link points bin/nestbox at a version, whose executable is there.
func (u *updateFake) link(w *world, version string) {
	exe := w.l.placed(version)
	must(w.t, os.MkdirAll(filepath.Dir(exe), 0o755))
	must(w.t, os.WriteFile(exe, []byte("#!/bin/sh\n"), 0o755))
	_ = os.Remove(w.l.p.Bin)
	must(w.t, os.Symlink(exe, w.l.p.Bin))
}

// booted is a start of the system service: the variables of the site are in its definition
// at the one start that is for them.
func (u *updateFake) booted(w *world) {
	if w.l.cfg.From == "" || u.served {
		return
	}
	b, err := os.ReadFile(w.l.p.Plist)
	must(w.t, err)
	u.served = strings.Contains(string(b), "<key>NESTBOX_TEST_RELEASE_SITE</key>\n\t\t<string>http://127.0.0.1:")
	if !u.served {
		w.t.Errorf("the service was started with the definition\n%s", b)
	}
}

// processes are what ps shows of the versions.
func (u *updateFake) processes(w *world, roots []string) []string {
	if w.l.cfg.From == "" || !slices.Contains(roots, w.l.p.Versions) {
		return nil
	}
	at := u.version(w, w.l.p.Bin)
	out := []string{"21 " + w.l.placed(at) + " keeper", "22 " + w.l.placed(at) + " warden"}
	if u.left && len(u.moves) == 1 {
		out = append(out, "23 "+w.l.placed(u.oldV)+" mcp")
	}
	return out
}

func asJSON(t *testing.T, v any) Result {
	b, err := json.Marshal(v)
	must(t, err)
	return Result{Stdout: string(b)}
}

// takes is what a version takes from the site: the command names it, and it has the
// release that nestbox looks for.
func (u *updateFake) takes(w *world, c Cmd, version string) {
	site := ""
	for _, kv := range c.Env {
		if v, ok := strings.CutPrefix(kv, "NESTBOX_TEST_RELEASE_SITE="); ok {
			site = v
		}
	}
	if site == "" || !u.served {
		w.t.Errorf("%v: the site is %q, the service knows it: %v", c.Args, site, u.served)
		return
	}
	for path, want := range map[string]string{
		"/repos/" + siteRepo + "/releases?per_page=100":                       `"tag_name":"v` + version + `"`,
		"/" + siteRepo + "/releases/download/v" + version + "/release.json":   `"minimum_compatible": "` + u.oldV + `"`,
		"/" + siteRepo + "/releases/download/v" + version + "/SHA256SUMS.sig": "ed25519 ",
	} {
		r, err := http.Get(site + path)
		must(w.t, err)
		b, _ := io.ReadAll(r.Body)
		r.Body.Close()
		if r.StatusCode != http.StatusOK || !strings.Contains(string(b), want) {
			w.t.Errorf("%s: %s, without %s:\n%s", path, r.Status, want, b)
		}
	}
	u.link(w, version)
	u.moves = append(u.moves, version)
	if u.loses {
		w.ext.msgs = nil
	}
	if u.opens != "" {
		w.openEvent = u.opens
	}
}

// run answers a command of either version.
func (u *updateFake) run(w *world, c Cmd) Result {
	line := strings.Join(c.Args[1:], " ")
	switch {
	case line == "update":
		w.note("nestbox " + line)
		if u.fails {
			return Result{Code: 1, Stdout: "Updating nestbox...\r\n", Stderr: "error: nestbox was not updated\n"}
		}
		u.takes(w, c, u.newV)
		return Result{Stdout: "Trying nestbox " + u.newV + " in one folder first...\r\nnestbox is updated from " + u.oldV + " to\r\n  " + u.newV + ".\r\n"}
	case strings.HasPrefix(line, "install --version "):
		w.note("nestbox " + line)
		u.takes(w, c, c.Args[3])
		r := Result{Stdout: "nestbox is installed. The entry is online as nb-live/entry in the Claude app.\r\n"}
		if u.asks {
			r.Answered = 1
		}
		return r
	case strings.HasPrefix(line, "install"):
		again := len(u.moves) > 0
		at := ""
		if again {
			at = u.version(w, w.l.p.Bin)
		}
		r := w.play(c)
		must(w.t, os.WriteFile(w.l.p.Plist, []byte("<dict>\n\t<key>EnvironmentVariables</key>\n\t<dict>\n\t</dict>\n</dict>\n"), 0o644))
		if !again {
			at = u.oldV
		}
		if r.Code == 0 {
			u.link(w, at)
		}
		return r
	case strings.HasPrefix(line, "uninstall"):
		return w.play(c)
	}
	version := u.version(w, c.Args[0])
	switch line {
	case "version --json":
		w.note("nestbox " + version + " " + line)
		others := []any{}
		if u.stays && len(u.moves) > 0 {
			others = append(others, map[string]any{"folder": workName, "version": u.oldV})
		}
		return asJSON(w.t, map[string]any{"version": version, "test": !u.plain, "schema": 2, "nestbox": map[string]any{"switch": nil, "folders_on_other_version": others}})
	case "folders history --json":
		return asJSON(w.t, map[string]any{"schema": 3, "rows": []any{map[string]any{"day": "2027-01-15", "folder": entryName}}})
	case "status --verbose --json":
		r := w.play(c)
		var doc map[string]any
		if json.Unmarshal([]byte(r.Stdout), &doc) == nil {
			doc["nestbox"] = map[string]any{"version": version}
			return asJSON(w.t, doc)
		}
		return r
	}
	return w.play(c)
}

// newUpdateWorld is a world whose run starts with an older version.
func newUpdateWorld(t *testing.T) (*world, *live) {
	w, l := newWorld(t)
	l.cfg.From = filepath.Join(t.TempDir(), "nestbox-older")
	must(t, os.WriteFile(l.cfg.From, []byte("#!/bin/sh\n"), 0o755))
	w.up.oldV, w.up.newV = "0.5.0", "0.5.1"
	return w, l
}

// With --from the older version installs the instance and gives it a folder, an extension
// and a message; it takes the new one from the run's site, goes back and there again, and
// the rest of the run is the new version's, the extension not added twice.
func TestAnUpdateInAWholeRun(t *testing.T) {
	w, l := newUpdateWorld(t)
	if code := l.Run(context.Background()); code != 0 {
		t.Fatalf("exit %d; failed: %v", code, l.failed)
	}
	order := []string{"nestbox 0.5.0 version --json", "nestbox 0.5.1 version --json", "nestbox install --entry", "nestbox add " + l.p.Work,
		"nestbox extensions add", "nestbox api send --extension livecheck --to work --source-msg-id notice-1", "nestbox inbox --all --json", "launchctl bootout",
		"launchctl bootstrap", "nestbox update", "nestbox 0.5.1 version --json", "nestbox inbox --all --json",
		"nestbox install --version 0.5.0", "nestbox 0.5.0 version --json", "nestbox inbox --all --json",
		"nestbox install --version 0.5.1", "nestbox 0.5.1 version --json", "nestbox inbox --all --json", "nestbox extensions remove", "nestbox uninstall --purge"}
	if at := inOrder(w.calls, order); at != "" {
		t.Fatalf("out of order at %q:\n%s", at, strings.Join(w.calls, "\n"))
	}
	for _, once := range []string{"nestbox extensions add", "nestbox add " + l.p.Work, "nestbox update"} {
		n := 0
		for _, c := range w.calls {
			if strings.HasPrefix(c, once) {
				n++
			}
		}
		if n != 1 {
			t.Errorf("%s ran %d times", once, n)
		}
	}
	if !strings.Contains(captureOf(l), "inbox --all --json: 1 rows kept") {
		t.Error("the capture does not say what was kept")
	}
	if _, err := http.Get(l.site.url); err == nil {
		t.Error("the site outlives the run")
	}
	if _, err := os.Lstat(l.p.Root); err == nil {
		t.Errorf("the run folder is still there")
	}
}

// Install's own text of the definition is back as soon as the service is loaded.
func TestTheDefinitionIsInstallsOwnAfterTheVariables(t *testing.T) {
	w, l := newUpdateWorld(t)
	at := ""
	w.extra = func(line string) (Result, bool) {
		if line == "update" || at != "" {
			return Result{}, false
		}
		if b, err := os.ReadFile(l.p.Plist); err == nil && w.up.served {
			at = string(b)
		}
		return Result{}, false
	}
	l.Run(context.Background())
	if at == "" || strings.Contains(at, "NESTBOX_TEST") {
		t.Errorf("the definition after it: %q", at)
	}
}

// What an update breaks fails its step; one that does not come through ends the steps, and
// the instance is removed all the same.
func TestAnUpdateThatGoesWrongFails(t *testing.T) {
	for name, c := range map[string]struct {
		fault func(u *updateFake)
		want  string
		ends  bool
	}{
		"it fails":                             {func(u *updateFake) { u.fails = true }, "the update: exit code 1, expected 0", true},
		"a service stays on the older version": {func(u *updateFake) { u.stays = true }, "the service of work runs another version", true},
		"a way back asks":                      {func(u *updateFake) { u.asks = true }, "back to the older version: it asked a question", true},
		"a message is lost":                    {func(u *updateFake) { u.loses = true }, "inbox --all --json no longer holds msg-01EXT01", false},
		"a process of the older one is left":   {func(u *updateFake) { u.left = true }, "a process of 0.5.0 still runs", false},
		"the build is not above the older one": {func(u *updateFake) { u.newV = "0.5.0" }, "the build under test is 0.5.0, not above 0.5.0", true},
		"the build has no version":             {func(u *updateFake) { u.newV = "0.0.0-dev" }, "is not a build for tests of the form X.Y.Z", true},
		"it is no build for tests":             {func(u *updateFake) { u.plain = true }, "is not a build for tests of the form X.Y.Z", true},
		"the older one has data of before":     {func(u *updateFake) { u.oldV = "0.4.1" }, "--from takes a version from 0.5.0 on, not 0.4.1", true},
	} {
		t.Run(name, func(t *testing.T) {
			w, l := newUpdateWorld(t)
			c.fault(&w.up)
			if code := l.Run(context.Background()); code != 1 || !strings.Contains(strings.Join(l.failed, "\n"), c.want) {
				t.Errorf("exit %d; no failure saying %q: %v", code, c.want, l.failed)
			}
			if w.called("nestbox restart work") == c.ends {
				t.Errorf("the steps ended: %v, expected %v", !c.ends, c.ends)
			}
			if w.called("nestbox install") && !w.called("nestbox uninstall --purge") {
				t.Error("the instance was not removed")
			}
			if strings.Contains(strings.Join(l.failed, "\n"), "clean-up") {
				t.Errorf("the clean-up left something: %v", l.failed)
			}
		})
	}
}

// An event that was open before the update is not the update's; one opened by it is.
func TestTheEventsOfAnUpdate(t *testing.T) {
	const told = "after the update: open event evt-1 disk_low"
	for _, before := range []bool{true, false} {
		w, l := newUpdateWorld(t)
		w.up.opens = "disk_low"
		if before {
			w.openEvent = w.up.opens
		}
		l.Run(context.Background())
		if strings.Contains(strings.Join(l.failed, "\n"), told) == before {
			t.Errorf("open before the update: %v; failures %v", before, l.failed)
		}
	}
}

// An older executable that cannot be used refuses the run.
func TestAnUnusableOlderExecutableIsRefused(t *testing.T) {
	for _, from := range []string{"/nonexistent/nestbox", "nestbox"} {
		w, l := newUpdateWorld(t)
		l.cfg.From = from
		if code := l.Run(context.Background()); code != 2 || !strings.Contains(strings.Join(l.failed, "\n"), "the older executable") || len(w.calls) > 0 {
			t.Errorf("%s: exit %d, %v, ran %v", from, code, l.failed, w.calls)
		}
	}
}

// The dry run shows the update's steps and what it writes, and without --from none of it but
// an update of the instance as it is.
func TestThePlanOfAnUpdate(t *testing.T) {
	args := []string{"--nestbox", "/x/nestbox", "--root", "/tmp/nblive-dry", "--dry-run"}
	var with, without, errb strings.Builder
	if code := mainWith(append([]string{"--from", "/x/older"}, args...), &with, &errb); code != 0 {
		t.Fatalf("exit %d: %s", code, errb.String())
	}
	mainWith(args, &without, &errb)
	for _, want := range []string{"/x/older install --entry", "install --version <older>", "install --version <new>", "the two versions", "the release site", "after the update", `[update] nestbox = "off"`} {
		if !strings.Contains(with.String(), want) {
			t.Errorf("the plan lacks %q", want)
		}
		if strings.Contains(without.String(), want) {
			t.Errorf("the plan without --from holds %q", want)
		}
	}
	const alone = "an update with nothing newer"
	if strings.Contains(with.String(), alone) || !strings.Contains(without.String(), alone) {
		t.Errorf("the step %q belongs to the run without --from", alone)
	}
}

// The variables go into a definition of either system service manager.
func TestTheVariablesInADefinition(t *testing.T) {
	vars := []string{"A=1&2", "B=50%"}
	for was, want := range map[string]string{
		"<dict>\n\t<key>EnvironmentVariables</key>\n\t<dict>\n\t\t<key>X</key>\n\t</dict>\n</dict>\n": "<dict>\n\t<key>EnvironmentVariables</key>\n\t<dict>\n\t\t<key>A</key>\n\t\t<string>1&amp;2</string>\n" +
			"\t\t<key>B</key>\n\t\t<string>50%</string>\n\t\t<key>X</key>\n\t</dict>\n</dict>\n",
		"[Unit]\n[Service]\nExecStart=x\n": "[Unit]\n[Service]\nEnvironment=\"A=1&2\"\nEnvironment=\"B=50%%\"\nExecStart=x\n",
	} {
		if got, err := withVariables(was, vars); err != nil || got != want {
			t.Errorf("%v\n%s\nwant\n%s", err, got, want)
		}
	}
	if _, err := withVariables("<dict/>", vars); err == nil {
		t.Error("a definition without variables was taken")
	}
}

func TestNewer(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{{"0.5.0", "0.4.0", true}, {"0.10.0", "0.9.9", true}, {"0.4.0", "0.4.0", false}, {"0.4.9", "0.5.0", false}, {"1.0.0", "0.9.0", true}} {
		if newer(c.a, c.b) != c.want {
			t.Errorf("newer(%s, %s) is not %v", c.a, c.b, c.want)
		}
	}
}

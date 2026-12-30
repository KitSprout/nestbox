package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// updateFake plays an instance installed with an older version and its update:
// what the keeper, the wardens and the commands of both versions do from the
// files the run writes.
type updateFake struct {
	oldV, newV string
	// trial: the keeper started with a trial in its state file. answers
	// counts the new warden's status answers, auto those since the mode was
	// set to auto.
	trial   bool
	answers int
	auto    int
	moved   bool // the services run the new version
	// Faults to play: stays keeps the services on the older version, fails
	// rolls the new version back, empty has the older command show no folder
	// once the new warden answers, loses drops the messages at the update,
	// left keeps a process of the older version.
	stays, fails, empty, loses, left bool
	opens                            string // an event the update opens
}

// version is the one of the executable a command names.
func (u *updateFake) version(w *world, exe string) string {
	switch exe {
	case w.l.cfg.From:
		return u.oldV
	case w.l.cfg.Exe:
		return u.newV
	case w.l.p.Bin:
		link, err := os.Readlink(exe)
		must(w.t, err)
		exe = link
	}
	return filepath.Base(filepath.Dir(exe))
}

// link points bin/nestbox at a version, whose executable is there.
func (u *updateFake) link(w *world, version string) {
	exe := w.l.placed(version)
	must(w.t, os.MkdirAll(filepath.Dir(exe), 0o755))
	if _, err := os.Stat(exe); err != nil {
		must(w.t, os.WriteFile(exe, []byte("#!/bin/sh\n"), 0o755))
	}
	_ = os.Remove(w.l.p.Bin)
	must(w.t, os.Symlink(exe, w.l.p.Bin))
}

// state writes the keeper's state file.
func (u *updateFake) state(w *world, warden string, services map[string]any, bad ...string) {
	path, form := w.l.p.KeeperState, 1
	held := any(services)
	if !newer("0.5.0", warden) { // the present form, in a file of its own
		var list []any
		for name, s := range services {
			list = append(list, map[string]any{"kind": "folder", "name": name, "pid": s.(map[string]any)["pid"]})
		}
		path, form, held = w.l.p.KeeperFile, 2, list
	}
	b, err := json.Marshal(map[string]any{"schema": form, "desired": map[string]any{"specs": []any{"kept"}}, "services": held,
		"warden_versions": map[string]any{"known_good": map[string]any{"exe": w.l.placed(warden), "version": warden, "keeper": u.oldV}, "bad": bad}})
	must(w.t, err)
	must(w.t, os.MkdirAll(filepath.Dir(path), 0o700))
	must(w.t, os.WriteFile(path, b, 0o600))
	if path == w.l.p.KeeperFile {
		must(w.t, os.WriteFile(w.l.p.KeeperState, []byte("{"), 0o600)) // of an older version, from before
	}
}

// booted is the older keeper's start: it goes on with the trial its state file
// holds, whose program says nothing yet, and starts the services itself.
func (u *updateFake) booted(w *world) {
	if w.l.cfg.From == "" || u.moved {
		return
	}
	var st struct {
		Desired        map[string]any `json:"desired"`
		WardenVersions struct {
			KnownGood map[string]any `json:"known_good"`
			Trial     struct {
				Exe, Version string
				Time         string `json:"trial_time"`
			} `json:"trial"`
		} `json:"warden_versions"`
	}
	path := w.l.p.KeeperState
	if !newer("0.5.0", u.oldV) {
		path = w.l.p.KeeperFile
	}
	b, err := os.ReadFile(path)
	must(w.t, err)
	must(w.t, json.Unmarshal(b, &st))
	tr := st.WardenVersions.Trial
	if d, err := time.ParseDuration(tr.Time); err != nil || d != time.Minute || tr.Version != u.newV || st.Desired == nil || st.WardenVersions.KnownGood == nil {
		w.t.Errorf("the keeper's state is %s", b)
	}
	for _, f := range []string{tr.Exe, w.l.placed(u.newV)} {
		if fi, err := os.Stat(f); err != nil || fi.Mode().Perm()&0o100 == 0 || fi.Mode().Perm()&0o022 != 0 {
			w.t.Errorf("the keeper would not start %s: %v", f, err)
		}
	}
	u.trial = true
	u.state(w, u.oldV, map[string]any{entryName: map[string]any{"pid": 11}, workName: map[string]any{"pid": 12}})
}

// processes are what ps shows of the versions.
func (u *updateFake) processes(w *world, roots []string) []string {
	if w.l.cfg.From == "" || !slices.Contains(roots, w.l.p.Versions) {
		return nil
	}
	exe := w.l.placed(u.version(w, w.l.p.Bin))
	out := []string{"21 " + exe + " keeper", "22 " + exe + " warden"}
	if u.left {
		out = append(out, "23 "+w.l.placed(u.oldV)+" mcp")
	}
	return out
}

func asJSON(t *testing.T, v any) Result {
	b, err := json.Marshal(v)
	must(t, err)
	return Result{Stdout: string(b)}
}

// run answers a command of either version.
func (u *updateFake) run(w *world, c Cmd) Result {
	line, version := strings.Join(c.Args[1:], " "), ""
	switch {
	case strings.HasPrefix(line, "install"):
		again := u.moved
		r := w.play(c)
		if !again && r.Code == 0 {
			u.link(w, u.oldV)
			u.state(w, u.oldV, map[string]any{})
		} else if again {
			u.link(w, u.newV)
		}
		return r
	case strings.HasPrefix(line, "uninstall"):
		return w.play(c)
	}
	if version = u.version(w, c.Args[0]); line == "version --json" {
		w.note("nestbox " + version + " " + line)
		doc := map[string]any{"version": version, "schema": 1, "switching_to": "", "switching_done_at": ""}
		if version == u.oldV && u.auto > 0 && c.Args[0] == w.l.p.Bin {
			doc["switching_to"] = u.newV
		}
		if version == u.newV { // which answers in the form after that of 0.4
			doc = map[string]any{"version": version, "schema": 2, "nestbox": map[string]any{"switch": nil, "folders_on_other_version": []any{}}}
		}
		return asJSON(w.t, doc)
	}
	if line == "folders history --json" {
		rows := []any{map[string]any{"day": "2027-01-15", "folder": entryName}}
		return asJSON(w.t, map[string]any{"schema": 3, map[bool]string{true: "days", false: "rows"}[version == u.oldV]: rows})
	}
	if version != u.oldV {
		r := w.play(c)
		if line == "status --verbose --json" && r.Code == 0 {
			doc := u.decode(w, r)
			doc["nestbox"] = map[string]any{"version": u.newV}
			return asJSON(w.t, doc)
		}
		return r
	}
	return u.older(w, line, c)
}

func (u *updateFake) decode(w *world, r Result) map[string]any {
	var doc map[string]any
	if err := json.Unmarshal([]byte(r.Stdout), &doc); err != nil {
		w.t.Errorf("%v: %s%s", err, r.Stdout, r.Stderr)
	}
	return doc
}

// older answers a command of the older version, in its form of JSON.
func (u *updateFake) older(w *world, line string, c Cmd) Result {
	if strings.Contains(line, "--verbose") {
		w.t.Errorf("the older command has no --verbose: %s", line)
		return Result{Code: 2, Stdout: `{"error":{"code":"bad_arguments","message":"unknown option --verbose","exit":2}}`}
	}
	if _, err := os.Stat(w.l.goFile(u.newV)); u.trial && err != nil {
		return Result{Code: 4, Stdout: `{"error":{"code":"warden_down","message":"the nestbox warden is not running","exit":4}}`}
	}
	switch {
	case line == "status --json":
		return u.olderStatus(w, c)
	case line == "settings --json":
		w.note("nestbox " + line)
		return asJSON(w.t, map[string]any{"schema": 1, "nestbox": []any{map[string]any{"key": trialKey, "scope": "host", "set": true, "value": `"1m"`}}})
	case line == "settings set "+modeKey+" auto":
		w.note("nestbox " + line)
		u.auto = 1
		return Result{Stdout: modeKey + " is auto.\r\n"}
	case strings.HasSuffix(line, "--json"):
		r := w.play(c)
		doc := u.decode(w, r)
		name := map[string]string{"inbox": "messages"}[c.Args[1]]
		if name == "" {
			name = c.Args[1]
		}
		if doc[name], doc["schema"] = doc["rows"], 1; u.trial && u.empty {
			doc[name] = []any{}
		}
		delete(doc, "rows")
		if rows, _ := doc[name].([]any); name == "folders" {
			for _, f := range rows {
				f := f.(map[string]any)
				f["short"] = f["folder"]
				delete(f, "folder")
			}
		}
		return asJSON(w.t, doc)
	}
	return w.play(c)
}

// olderStatus is status --json of the older command. Each answer of the new
// warden takes the update a step further.
func (u *updateFake) olderStatus(w *world, c Cmd) Result {
	c.Args = []string{c.Args[0], "status", "--verbose", "--json"}
	r := w.play(c)
	if r.Code != 0 {
		return r
	}
	doc := u.decode(w, r)
	runs, other, why := u.oldV, "", "system_service"
	if u.trial {
		runs = u.newV
		if u.answers++; u.answers < 4 || u.stays {
			other = u.oldV
		} else {
			u.moved, why = true, updateReason
			if u.opens != "" {
				w.openEvent = u.opens
			}
		}
		if u.auto > 0 {
			u.auto++
		}
	}
	if u.auto > 4 {
		if u.fails {
			runs = u.oldV
			u.state(w, u.oldV, map[string]any{}, u.newV)
		} else {
			u.link(w, u.newV)
			u.state(w, u.newV, map[string]any{})
			if u.loses {
				w.ext.msgs = nil
			}
		}
	}
	folders := []any{}
	for short, st := range w.states {
		folders = append(folders, map[string]any{"short": short, "state": st, "other_nestbox_version": other,
			"last_restart": map[string]any{"at": "2027-01-15T08:00:00Z", "reason": why}})
	}
	if u.trial && u.empty {
		folders = []any{}
	}
	return asJSON(w.t, map[string]any{"schema": 1, "folders": folders, "events": doc["events"],
		"host": map[string]any{"name": doc["host"], "nestbox_version": runs, "system_service": doc["install"].(map[string]any)["system_service"]}})
}

// newUpdateWorld is a world whose run starts with an older version.
func newUpdateWorld(t *testing.T) (*world, *live) {
	w, l := newWorld(t)
	l.cfg.From = filepath.Join(t.TempDir(), "nestbox-older")
	must(t, os.WriteFile(l.cfg.From, []byte("#!/bin/sh\n"), 0o755))
	w.up.oldV, w.up.newV = "0.4.0", "0.5.0"
	return w, l
}

// With --from the older version installs the instance and gives it a folder, an
// extension and a message; the update goes through to bin/nestbox, and the
// rest of the run is the new version's, the extension not added twice.
func TestAnUpdateInAWholeRun(t *testing.T) {
	w, l := newUpdateWorld(t)
	cfg := l.cfg
	if code := l.Run(context.Background()); code != 0 {
		t.Fatalf("exit %d; failed: %v", code, l.failed)
	}
	order := []string{"nestbox 0.4.0 version --json", "nestbox 0.5.0 version --json", "nestbox install --entry", "nestbox add " + l.p.Work,
		"nestbox extensions add", "nestbox api send --from livecheck --to work --id notice-1", "nestbox inbox --all --json", "launchctl bootout",
		"nestbox 0.5.0 version --json", "launchctl bootstrap", "nestbox folders --json", "nestbox settings set update.nestbox auto",
		"nestbox 0.4.0 version --json", "nestbox 0.5.0 version --json", "nestbox status --verbose --json", "nestbox inbox --all --json",
		"nestbox extensions --json", "nestbox help all", "nestbox add " + l.p.Expire, "nestbox api send --from livecheck --to work --id notice-1",
		"nestbox extensions remove", "nestbox restart work", "nestbox install", "nestbox uninstall --purge"}
	if at := inOrder(w.calls, order); at != "" {
		t.Fatalf("out of order at %q:\n%s", at, strings.Join(w.calls, "\n"))
	}
	for _, once := range []string{"nestbox extensions add", "nestbox add " + l.p.Work} {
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
	cap := captureOf(l)
	for _, want := range []string{cfg.From + " install --entry " + l.p.Entry, "entry online, its service of 0.4.0", "status --json of 0.4.0 has the schema 1",
		"the older command shows the new warden's status in its own form", "inbox --all --json: 1 rows kept", "bin/nestbox is 0.5.0"} {
		if !strings.Contains(cap, want) {
			t.Errorf("the capture lacks %q", want)
		}
	}
	if _, err := os.Lstat(l.p.Root); err == nil {
		t.Errorf("the run folder is still there")
	}
}

// The same between two versions whose keepers write their state in the present
// form, in a file of its own. One of an older version that lies beside it, from
// before, is not looked at.
func TestAnUpdateBetweenVersionsOfThePresentState(t *testing.T) {
	w, l := newUpdateWorld(t)
	w.up.oldV, w.up.newV = "0.5.0", "0.6.0"
	if code := l.Run(context.Background()); code != 0 {
		t.Fatalf("exit %d; failed: %v", code, l.failed)
	}
}

// What an update breaks fails its step; one that does not come through ends
// the steps, and the instance is removed all the same.
func TestAnUpdateThatGoesWrongFails(t *testing.T) {
	for name, c := range map[string]struct {
		fault func(u *updateFake)
		want  string
		ends  bool
	}{
		"a service stays on the older version": {func(u *updateFake) { u.stays = true }, "every service runs 0.5.0 not within", true},
		"the new version is rolled back":       {func(u *updateFake) { u.fails = true }, "0.5.0 failed its trial and was rolled back", true},
		"the older command shows no folder":    {func(u *updateFake) { u.empty = true }, "folders --json does not list entry and work", true},
		"a message is lost":                    {func(u *updateFake) { u.loses = true }, "inbox --all --json no longer holds msg-01EXT01", false},
		"a process of the older one is left":   {func(u *updateFake) { u.left = true }, "a process of 0.4.0 still runs", false},
		"the build is not above the older one": {func(u *updateFake) { u.newV = "0.3.9" }, "the build under test is 0.3.9, not above 0.4.0", true},
		"the build has no version":             {func(u *updateFake) { u.newV = "0.0.0-dev" }, "is not of the form X.Y.Z", true},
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

// An event that was open before the update is not the update's; one opened by it
// is.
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

// The dry run shows the update's steps and what it writes, and without --from
// none of it.
func TestThePlanOfAnUpdate(t *testing.T) {
	args := []string{"--nestbox", "/x/nestbox", "--root", "/tmp/nblive-dry", "--dry-run"}
	var with, without, errb strings.Builder
	if code := mainWith(append([]string{"--from", "/x/older"}, args...), &with, &errb); code != 0 {
		t.Fatalf("exit %d: %s", code, errb.String())
	}
	mainWith(args, &without, &errb)
	for _, want := range []string{"/x/older install --entry", "as warden_versions.trial", "the two versions", "after the update", `[update] nestbox = "off" trial = "1m"`} {
		if !strings.Contains(with.String(), want) {
			t.Errorf("the plan lacks %q", want)
		}
		if strings.Contains(without.String(), want) {
			t.Errorf("the plan without --from holds %q", want)
		}
	}
}

// An extension's service with a folder's name is not taken for the folder's.
func TestTheServicesOfTheKeepersState(t *testing.T) {
	for form, services := range map[string]string{
		"the present form": `[{"kind":"entry","name":"entry","pid":7},{"kind":"folder","name":"notes","pid":8},{"kind":"extension","name":"notes","pid":9},{"kind":"extension","name":"web","pid":10}]`,
		"the older form":   `{"entry":{"pid":7},"notes":{"pid":8}}`,
	} {
		var st keeperState
		err := json.Unmarshal([]byte(`{"services":`+services+`}`), &st)
		if err != nil || len(st.Services) != 2 || st.Services["entry"].PID != 7 || st.Services["notes"].PID != 8 {
			t.Errorf("%s: %+v, %v", form, st.Services, err)
		}
	}
}

// The trial goes into the state file beside what is there.
func TestTheTrialInTheKeepersState(t *testing.T) {
	got, err := addTrial([]byte(`{"schema":1,"later":[1.50],"warden_versions":{"known_good":{"version":"0.4.0"},"bad":["0.3.0"]}}`), "/d/start", "0.5.0")
	want := `{"later":[1.50],"schema":1,"warden_versions":{"bad":["0.3.0"],"known_good":{"version":"0.4.0"},"trial":{"attempts":0,"exe":"/d/start","trial_time":"1m0s","version":"0.5.0"}}}`
	if err != nil || strings.Join(strings.Fields(string(got)), "") != strings.ReplaceAll(want, " ", "") {
		t.Errorf("%v\n%s", err, got)
	}
	for _, bad := range []string{`{`, `{"schema":1}`, `{"warden_versions":{}}`} {
		if _, err := addTrial([]byte(bad), "/d/start", "0.5.0"); err == nil {
			t.Errorf("%s was taken", bad)
		}
	}
}

// The trial's program ends without a word once the go file appears, and with
// it there runs the new version with its arguments.
func TestTheTrialsProgram(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "it's here")
	must(t, os.MkdirAll(dir, 0o700))
	goFile, exe, script := filepath.Join(dir, "go"), filepath.Join(dir, "nestbox"), filepath.Join(dir, "start")
	must(t, os.WriteFile(exe, []byte("#!/bin/sh\necho \"runs $*\"\n"), 0o755))
	must(t, os.WriteFile(script, []byte(scriptText(goFile, exe)), 0o700))
	cmd := exec.Command(script, "warden")
	var out strings.Builder
	cmd.Stdout = &out
	must(t, cmd.Start())
	must(t, os.WriteFile(goFile, nil, 0o600))
	// Started before the file was there it says nothing; the system may also
	// start it only after.
	if err := cmd.Wait(); (err == nil) != (out.String() == "runs warden\n") {
		t.Errorf("%v, said %q", err, out.String())
	}
	if b, err := exec.Command(script, "warden").Output(); err != nil || string(b) != "runs warden\n" {
		t.Errorf("%v, said %q", err, b)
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

func TestVersionIsReadFromTheFormOfBeforeAndTheOneAfter(t *testing.T) {
	for text, want := range map[string]versionDoc{
		`{"version":"0.4.1","switching_to":"0.5.0","other_version_in":["web"]}`:                                                   {"0.4.1", "0.5.0", []string{"web"}},
		`{"version":"0.5.0","nestbox":{"switch":{"to":"0.5.1"},"folders_on_other_version":[{"folder":"web","version":"0.4.1"}]}}`: {"0.5.0", "0.5.1", []string{"web"}},
		`{"version":"0.5.0","nestbox":null}`: {"0.5.0", "", nil},
	} {
		var got versionDoc
		if err := json.Unmarshal([]byte(text), &got); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %+v, %v", text, got, err)
		}
	}
}

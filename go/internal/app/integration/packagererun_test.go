package integration

import (
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/fakeclaude"
	"nestbox/internal/switchlog"
)

// files are all files of the data location with their modes, but for the logs.
func (p *packaged) files() map[string]string {
	p.t.Helper()
	out := map[string]string{}
	root := p.p.layout(p.home).Data
	err := filepath.WalkDir(root, func(at string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, at)
		if e.IsDir() && rel == "logs" {
			return fs.SkipDir
		}
		info, err := e.Info()
		if err != nil || !info.Mode().IsRegular() {
			return err
		}
		b, err := os.ReadFile(at)
		out[rel] = info.Mode().String() + " " + string(b)
		return err
	})
	if err != nil {
		p.t.Fatal(err)
	}
	return out
}

// At each start of its container a package runs install, mostly of the version that is
// in place: that ends at once and starts nothing, since the package's supervisor starts
// the keeper after it. So it is where the switch to that version waits for the keeper,
// and where the login has ended: nobody could answer a login there. What is missing is
// put back, and run twice it changes nothing. The keeper comes up by the supervisor
// alone each time.
func TestAPackageThatRunsInstallOfTheSameVersionStartsNothing(t *testing.T) {
	exes := packagePrograms(t)
	scenario(t)
	p := newPackaged(t, exes, "web")
	p.containerEnds()
	again := func(when string, want map[string]any) {
		t.Helper()
		answer, r := p.handOver(newVersion)
		p.wantAnswer(when, answer, r, 0, want)
		if told := p.toldS6(); len(told) != 0 || p.sys.runs() {
			t.Fatalf("%s: install started nestbox itself: %q", when, told)
		}
	}
	twice := func(when string, want map[string]any) {
		t.Helper()
		again(when, want)
		first := p.files()
		_ = clock.Sleep(t.Context(), realClock, 1100*time.Millisecond) // records have their time in seconds
		again(when+", once more", want)
		second := p.files()
		if !maps.Equal(first, second) {
			for name := range second {
				if first[name] != second[name] {
					t.Errorf("%s: %s was changed", when, name)
				}
			}
			t.Errorf("%s: %d files, then %d", when, len(first), len(second))
		}
	}
	handedOn := map[string]any{"outcome": "installed", "stage": switchlog.StageKeeper, "from": oldVersion, "version": newVersion}
	inPlace := map[string]any{"outcome": "already_installed", "stage": nil, "from": nil, "version": newVersion, "code": nil}

	again("the new version", handedOn)
	twice("with the switch waiting for the keeper", handedOn)
	p.sys.up()
	p.wantResult(p.journal().ID, switchlog.OutcomeDone, switchlog.StageDone, "")
	p.startedOnceOn(newVersion)

	p.containerEnds()
	twice("at the next start", inPlace)
	env := p.p.layout(p.home).S6KeeperEnv()
	was, err := os.ReadFile(env)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(p.home, ".local", "bin", "nestbox")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(env, []byte(strings.Replace(string(was), "export ", "export BROKEN=1 ", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	again("with a file changed", inPlace)
	if err := os.Remove(env); err != nil {
		t.Fatal(err)
	}
	again("with files missing", inPlace)
	if now, err := os.ReadFile(env); err != nil || string(now) != string(was) {
		t.Errorf("the keeper's file is not put back: %v\n%s", err, now)
	}
	if _, err := os.Stat(filepath.Join(p.home, ".local", "bin", "nestbox")); err != nil {
		t.Errorf("the link is not put back: %v", err)
	}
	p.sys.up()
	p.startedOnceOn(newVersion)

	p.containerEnds()
	steerAs(t, p.host, p.records, fakeclaude.Control{Auth: map[string]any{"loggedIn": false, "authMethod": "none"}})
	twice("where the login has ended", inPlace)
	for _, run := range p.p.claudeRecords(t, p.records) {
		if hasArgs(run, "auth", "login") {
			t.Errorf("a login was begun, whose address nobody sees: %q", run.Args)
		}
	}
	p.sys.up()
	if !eventually(func() bool { return p.wardenPID() != 0 }) {
		t.Errorf("the warden does not run\n%s", p.logLines("keeper."))
	}
	p.sys.down()
}

package integration

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"nestbox/internal/layout"
	"nestbox/internal/switchlog"
)

// A package, as the app of Home Assistant is one, brings the program with it and has
// a supervisor of its own, s6, which starts the keeper by a script. At each start of its
// container it runs "nestbox install --json" first and starts the keeper then. Such an
// installation has its data in a fixed place at the top of the file system, where no
// scenario can put any: the programs here are built with one line of the sources changed,
// which has them read that place from a variable. All else is the program's own.

// packageDataEnv is that variable.
const packageDataEnv = "NESTBOX_TEST_PACKAGE_DATA"

// s6Service is the folder of the keeper's service, as the program names it to s6.
const s6Service = "/run/service/nestbox"

// placedByVariable is the source of package layout with the fixed place read from the
// variable.
func placedByVariable(source string) (string, error) {
	for _, r := range [][2]string{
		{"\t\"path/filepath\"\n", "\t\"os\"\n\t\"path/filepath\"\n"},
		{"base, configDir = haData, haConfigDir\n", fmt.Sprintf("base, configDir = os.Getenv(%q), os.Getenv(%[1]q)+\"/claude-config\"\n", packageDataEnv)},
	} {
		if n := strings.Count(source, r[0]); n != 1 {
			return "", fmt.Errorf("package layout has %d times the line that the tests' build of a package changes: %s", n, r[0])
		}
		source = strings.Replace(source, r[0], r[1], 1)
	}
	return source, nil
}

// buildPackage are the programs of a package of the release before and of this version,
// by version, made when the first scenario asks for them.
var buildPackage = sync.OnceValues(func() (map[string]string, error) {
	if _, err := buildRelease(); err != nil { // its sources lie there then
		return nil, err
	}
	here, err := filepath.Abs("../../..")
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for v, dir := range map[string]string{oldVersion: filepath.Join(buildDir, "release", "go"), newVersion: here} {
		file := filepath.Join(dir, "internal", "layout", "layout.go")
		b, err := os.ReadFile(file)
		if err != nil {
			return nil, err
		}
		text, err := placedByVariable(string(b))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", v, err)
		}
		changed, overlay := filepath.Join(buildDir, "layout-"+v+".go"), filepath.Join(buildDir, "overlay-"+v+".json")
		replace, err := json.Marshal(map[string]map[string]string{"Replace": {file: changed}})
		if err != nil {
			return nil, err
		}
		for p, text := range map[string]string{changed: text, overlay: string(replace)} {
			if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
				return nil, err
			}
		}
		exe := filepath.Join(buildDir, "nestbox-package-"+v)
		cmd := exec.Command("go", "build", "-trimpath", "-overlay", overlay, "-o", exe, "-ldflags",
			"-X nestbox/internal/app.testBuild=1 -X nestbox/internal/app.version="+v, "nestbox")
		cmd.Dir = dir
		if said, err := cmd.CombinedOutput(); err != nil {
			return nil, fmt.Errorf("the package's program %s: %w\n%s", v, err, said)
		}
		if err := writableByOwnerAlone(exe); err != nil {
			return nil, err
		}
		out[v] = exe
	}
	return out, nil
})

// packagePrograms gives them; nil where the layer is switched off. A scenario asks
// before it goes on beside the others.
func packagePrograms(t *testing.T) map[string]string {
	t.Helper()
	if under.exe == "" {
		return nil
	}
	exes, err := buildPackage()
	if err != nil {
		t.Fatal(err)
	}
	return exes
}

// packaged is a host whose nestbox a package brought: that of the release before is
// installed, with the data that it stores, and its services run.
type packaged struct {
	*older
	exes map[string]string
}

func newPackaged(t *testing.T, exes map[string]string, folders ...string) *packaged {
	t.Helper()
	o := olderOf(t, exes[oldVersion], func(o *older) {
		lay := o.p.layout(o.home)
		env := []string{layout.SystemServiceEnvVar + "=s6", packageDataEnv + "=" + filepath.Dir(lay.Data), "CLAUDE_CONFIG_DIR=" + lay.ConfigDir}
		o.cmdEnv = append(o.cmdEnv, env...)
		o.extraEnv = append(append(o.extraEnv, env...), "PATH="+o.sys.dir+":/usr/bin:/bin")
		o.runScript = filepath.Join(o.home, "run")
		// What the package's own does: it starts nothing before install has said what.
		script := fmt.Sprintf("#!/bin/sh\n[ -e '%[1]s' ] || { echo 'nestbox is not installed yet'; exit 1; }\n. '%[1]s'\nexec \"$NESTBOX_KEEPER_EXE\" \"$@\"\n", lay.S6KeeperEnv())
		if err := os.WriteFile(o.runScript, []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
		ofTheRelease(t, lay)
	}, folders...)
	return &packaged{o, exes}
}

// handOver runs the program of version v as the package does at the start of its
// container, and gives its answer.
func (p *packaged) handOver(v string) (answer map[string]any, r result) {
	p.t.Helper()
	c := p.version(v)
	c.p = program{exe: p.exes[v]}
	r = c.command("install", "--json")
	if err := json.Unmarshal([]byte(r.stdout), &answer); err != nil {
		p.t.Fatalf("install --json: %v\n%s", err, r)
	}
	return answer, r
}

// wantAnswer fails unless the answer has these fields and the exit code.
func (p *packaged) wantAnswer(what string, answer map[string]any, r result, code int, want map[string]any) {
	p.t.Helper()
	for k, v := range want {
		if fmt.Sprint(answer[k]) != fmt.Sprint(v) {
			p.t.Errorf("%s: %s is %v, want %v", what, k, answer[k], v)
		}
	}
	if r.code != code {
		p.t.Errorf("%s: want exit %d", what, code)
	}
	if p.t.Failed() {
		p.t.Fatalf("%s: %s\n%s", what, r, p.logLines("switch.", "install."))
	}
}

// toldS6 are the requests that the supervisor got since the last call.
func (p *packaged) toldS6() (out []string) {
	p.sys.mu.Lock()
	defer p.sys.mu.Unlock()
	for _, a := range p.sys.asked {
		if strings.HasPrefix(a, "s6-svc ") {
			out = append(out, a)
		}
	}
	p.sys.asked = nil
	return out
}

func (p *packaged) versionJSON() (doc map[string]any) {
	p.t.Helper()
	r := p.command("version", "--json")
	if err := json.Unmarshal([]byte(r.stdout), &doc); err != nil {
		p.t.Fatalf("version --json: %v\n%s", err, r)
	}
	return doc
}

// containerEnds ends all that runs in the container, as its stop does.
func (p *packaged) containerEnds() {
	p.t.Helper()
	p.sys.down()
	p.toldS6()
}

// The container starts with a new version whose data has another form: install converts
// the data and places the version while nothing runs, tells the supervisor nothing and
// ends; the keeper that starts then ends the switch. Everything restarts once.
func TestAPackageHandsItsVersionOverBeforeTheKeeperStarts(t *testing.T) {
	exes := packagePrograms(t)
	scenario(t)
	p := newPackaged(t, exes, "web", "docs")
	p.containerEnds()
	answer, r := p.handOver(newVersion)
	p.wantAnswer("before the keeper", answer, r, 0, map[string]any{"outcome": "installed", "stage": switchlog.StageKeeper, "from": oldVersion, "version": newVersion})
	if told := p.toldS6(); len(told) != 0 || p.sys.runs() {
		t.Errorf("install started nestbox itself: %q", told)
	}
	p.sys.up()
	p.wantResult(p.journal().ID, switchlog.OutcomeDone, switchlog.StageDone, "")
	p.startedOnceOn(newVersion)
	if s, _ := path(p.versionJSON(), "nestbox", "last_switch").(map[string]any); s["from"] != oldVersion || s["to"] != newVersion || s["outcome"] != "done" {
		t.Errorf("version --json says of the last switch: %v", s)
	}
	// Another version comes with the package alone.
	id := p.journal().ID
	if r := p.command("install", "--version", oldVersion); r.code != 1 || !strings.Contains(unwrapped(r.stdout+r.stderr), "the platform updates nestbox on this host") || p.journal().ID != id {
		t.Errorf("a version asked for: %s", r)
	}
	p.sameServices("after a version was asked for")
	p.sys.down()
}

// The package was updated in a container that goes on, whose keeper runs: that one takes
// the switch, and install says how it ended. Once more it is a rerun, which changes
// nothing.
func TestAPackageHandsItsVersionOverBesideTheRunningKeeper(t *testing.T) {
	exes := packagePrograms(t)
	scenario(t)
	p := newPackaged(t, exes, "web")
	answer, r := p.handOver(newVersion)
	p.wantAnswer("beside the keeper", answer, r, 0, map[string]any{"outcome": "installed", "from": oldVersion, "version": newVersion, "not_online": "[]"})
	p.wantResult(p.journal().ID, switchlog.OutcomeDone, switchlog.StageDone, "")
	p.startedOnceOn(newVersion)

	id := p.journal().ID
	p.toldS6()
	answer, r = p.handOver(newVersion)
	p.wantAnswer("once more", answer, r, 0, map[string]any{"outcome": "already_installed", "version": newVersion})
	if told := p.toldS6(); len(told) != 0 || p.journal().ID != id {
		t.Errorf("the same version again changed something: %q, %+v", told, p.journal())
	}
	p.sameServices("after the same version again")
	p.sys.down()
}

// The disk is full while the data is converted before the keeper starts: the answer says
// so, everything is as it was, and the version before starts on it. The next start of the
// container tries again.
func TestAFullDiskLeavesAPackageOnTheVersionBefore(t *testing.T) {
	exes := packagePrograms(t)
	scenario(t)
	p := newPackaged(t, exes, "web")
	p.containerEnds()
	want := p.stored()
	p.steerSwitch("convert/converting settings full")
	answer, r := p.handOver(newVersion)
	p.wantAnswer("a full disk", answer, r, 1, map[string]any{"outcome": "failed", "stage": switchlog.StageConvert, "code": "no_space", "from": oldVersion, "version": newVersion})
	if said := fmt.Sprint(answer["detail"]); !strings.Contains(said, "no space left on device") {
		t.Errorf("the reason is %q", said)
	}
	p.asBefore("a full disk", want)
	if told := p.toldS6(); len(told) != 0 || p.sys.runs() {
		t.Errorf("install started nestbox itself: %q", told)
	}
	p.sys.up()
	p.startedOnceOn(oldVersion)

	p.containerEnds()
	p.steerSwitch("")
	answer, r = p.handOver(newVersion)
	p.wantAnswer("the next start", answer, r, 0, map[string]any{"outcome": "installed", "stage": switchlog.StageKeeper})
	p.sys.up()
	p.wantResult(p.journal().ID, switchlog.OutcomeDone, switchlog.StageDone, "")
	p.startedOnceOn(newVersion)
	p.sys.down()
}

// The container is killed while install converts the data, and again after it has handed
// the version on and before the keeper starts. Each next start runs install again: the
// data of the first is put back and converted anew, the switch of the second goes on.
func TestAPackageThatIsKilledBetweenTheConversionAndTheStartGoesOn(t *testing.T) {
	exes := packagePrograms(t)
	scenario(t)
	p := newPackaged(t, exes, "web")
	p.containerEnds()
	p.steerSwitch("convert/recording hold")
	first := exec.Command(exes[newVersion], "install", "--json")
	first.Env = append(p.p.env(p.home), p.cmdEnv...)
	if err := first.Start(); err != nil {
		t.Fatal(err)
	}
	step := p.waitHeld()
	killed(first.Process.Pid)
	killed(step)
	_ = first.Wait()
	cut := p.journal()
	if !cut.UnderWay() || cut.Stage != switchlog.StageConvert {
		t.Fatalf("it was not cut off in the conversion: %+v", cut)
	}
	p.steerSwitch("")
	answer, r := p.handOver(newVersion)
	p.wantAnswer("after the first kill", answer, r, 0, map[string]any{"outcome": "installed", "stage": switchlog.StageKeeper, "from": oldVersion})
	if !strings.Contains(r.stderr, "was cut off; the stored data is as it was before it") {
		t.Errorf("nothing is said of the one that was cut off: %s", r)
	}
	id := p.journal().ID

	// The next start finds the version placed, its switch handed on and nobody who took it.
	answer, r = p.handOver(newVersion)
	p.wantAnswer("after the second kill", answer, r, 0, map[string]any{"version": newVersion, "code": nil})
	p.sys.up()
	p.wantResult(id, switchlog.OutcomeDone, switchlog.StageDone, "")
	p.startedOnceOn(newVersion)
	p.sys.down()
}

package extension

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/layout"
)

// withEnv is a manifest whose command runs the program tool, with
// environment as its environment.
func withEnv(environment string) string {
	return `{"interface": 1, "name": "demo", "version": "1.0.0", "brief": "b", "environment": ` + environment + `,
		"commands": [{"name": "go", "kind": "query", "brief": "b", "run": ["tool"]}]}`
}

func TestTheEnvironmentIsRead(t *testing.T) {
	m, err := Parse([]byte(withEnv(`[{"name": "uv", "needs": ["uv"], "setup": ["uv", "sync"], "path": [".venv/bin"]}, {"name": "plain"}]`)), "0.3.0")
	if err != nil || len(m.Environment) != 2 || m.Env("uv").Path[0] != ".venv/bin" || m.Env("plain").Setup != nil {
		t.Fatalf("%+v %v", m, err)
	}
	for _, c := range []struct{ env, want string }{
		{`[]`, "environment must hold at least one entry"},
		{`{}`, "environment must be a list"},
		{`[{"name": "uv", "lock": "x"}]`, `environment entry "uv": the field "lock" is not known`},
		{`[{"name": "uv"}, {"name": "uv"}]`, `environment entry "uv" is there twice`},
		{`[{"needs": ["uv"]}]`, "environment entry 1 needs a name"},
		{`[{"name": "uv", "setup": []}]`, `setup of environment entry "uv" must name a program`},
		{`[{"name": "uv", "path": ["../bin"]}]`, `"../bin" is not a folder inside the extension's`},
		{`[{"name": "uv", "path": ["/usr/bin"]}]`, `"/usr/bin" is not a folder inside the extension's`},
		{`[{"name": "uv", "needs": ["a/b"]}]`, `"a/b" is not a program's name`},
	} {
		if _, err := Parse([]byte(withEnv(c.env)), "0.3.0"); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", c.env, err)
		}
	}
}

// envDir writes an extension with the manifest withEnv(environment) and, in
// bin/, the program tool.
func envDir(t *testing.T, environment string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, File), []byte(withEnv(environment)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "bin"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bin", "tool"), []byte("#!/bin/sh\necho tool \"$@\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

// host has only the programs named in PATH.
func host(programs ...string) Host {
	return Host{Version: "0.3.0", Platform: "linux", LookPath: func(name string) (string, error) {
		if slices.Contains(programs, name) {
			return "/usr/bin/" + name, nil
		}
		return "", errors.New("not found")
	}}
}

func TestTheEntryTriedFirstIsCheckedBeforeAnInstall(t *testing.T) {
	for _, c := range []struct {
		env, programs, want, problem string
	}{
		// Its programs missing, an entry is passed over.
		{`[{"name": "uv", "needs": ["uv"], "setup": ["uv"]}, {"name": "pip", "needs": ["python3"], "setup": ["x"]}]`, "python3", "pip", ""},
		// With a setup, the targets wait for it.
		{`[{"name": "made", "setup": ["sh"]}]`, "", "made", ""},
		// Without one, a target is looked for in its path, then in PATH.
		{`[{"name": "here", "path": ["bin"]}]`, "", "here", ""},
		{`[{"name": "nowhere", "path": ["lib"]}, {"name": "here", "path": ["bin"]}]`, "", "here", ""},
		{`[{"name": "plain"}]`, "tool", "plain", ""},
		{`[{"name": "plain"}]`, "", "", `no environment can be prepared: plain: the program "tool" is not in PATH`},
		{`[{"name": "uv", "needs": ["uv"]}]`, "", "", `no environment can be prepared: uv: needs the program "uv", which is not in PATH`},
	} {
		r := Check(envDir(t, c.env), host(strings.Fields(c.programs)...))
		got := ""
		if r.Environment != nil {
			got = r.Environment.Name
		}
		if got != c.want || strings.Join(r.Problems, "; ") != c.problem {
			t.Errorf("%s: %q %v", c.env, got, r.Problems)
		}
	}
}

func TestAPreparedExtensionRunsWithItsEnvironment(t *testing.T) {
	dir := envDir(t, `[{"name": "here", "path": ["bin"]}]`)
	home := t.TempDir()
	lay := layout.Layout{Home: home, Data: filepath.Join(home, "data")}
	rec := Record{Source: Source{Kind: FromFolder, Address: dir}}
	open := func() *Installed {
		t.Helper()
		if err := Save(lay, "demo", rec); err != nil {
			t.Fatal(err)
		}
		x, err := Open(lay, ThisHost("0.3.0"), "demo")
		if err != nil {
			t.Fatal(err)
		}
		return x
	}
	if x := open(); x.Problem != EnvMissing || x.Fix != "run 'nestbox extensions update demo'" {
		t.Errorf("not prepared: %q %q", x.Problem, x.Fix)
	}
	rec.Environment = "here"
	x := open()
	if x.Problem != "" || x.Env == nil {
		t.Fatalf("prepared: %q", x.Problem)
	}
	if st, why := x.State(ThisHost("0.3.0")); st != "ok" {
		t.Errorf("state: %s %s", st, why)
	}
	c, _ := x.Manifest.Command("go")
	r := Run{Ext: x, Command: c, Caller: ByUser, Environ: []string{"PATH=/usr/bin:/bin"}, Clock: clock.Real()}
	if args := r.Args(); args[0] != filepath.Join(dir, "bin", "tool") {
		t.Errorf("the program: %v", args)
	}
	if env := r.Env(); !slices.Contains(env, "PATH="+filepath.Join(dir, "bin")+":/usr/bin:/bin") {
		t.Errorf("PATH: %v", env)
	}
	if res, err := r.Do(context.Background()); err != nil || string(res.Stdout) != "tool\n" {
		t.Errorf("run: %q %v", res.Stdout, err)
	}
	if err := os.RemoveAll(filepath.Join(dir, "bin")); err != nil {
		t.Fatal(err)
	}
	if x := open(); x.Problem != EnvMissing {
		t.Errorf("its folder gone: %q", x.Problem)
	}
}

func TestEachEntryIsTriedInTurn(t *testing.T) {
	home := t.TempDir()
	lay := layout.Layout{Home: home, Data: filepath.Join(home, "data")}
	dir := envDir(t, `[{"name": "none", "needs": ["no-such-program-here"]},
		{"name": "fails", "setup": ["sh", "-c", "for i in 1 2 3 4 5 6 7; do echo $i; done; exit 4"]},
		{"name": "empty", "setup": ["true"], "path": ["nothing"]},
		{"name": "works", "setup": ["sh", "-c", "test \"$XDG_DATA_HOME\" = \"$0\"", "`+filepath.Join(lay.ExtensionsShared(), "data")+`"], "path": ["bin"]}]`)
	m, err := Load(dir, ThisHost("0.3.0"))
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	env, err := Prepare(context.Background(), lay, m, dir, ThisHost("0.3.0"), os.Environ(), &out)
	if err != nil || env != "works" || !strings.HasPrefix(out.String(), "1\n2\n") {
		t.Fatalf("%q %v %q", env, err, out.String())
	}
	m.Environment = m.Environment[:3]
	_, err = Prepare(context.Background(), lay, m, dir, ThisHost("0.3.0"), os.Environ(), &out)
	var pe *PrepareError
	if !errors.As(err, &pe) || len(pe.Reasons) != 3 || pe.Reasons[1] != "fails: setup failed (exit 4)\n    3\n    4\n    5\n    6\n    7" ||
		pe.Reasons[2] != `empty: the program "tool" is not in PATH` {
		t.Errorf("none works: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Prepare(ctx, lay, m, dir, ThisHost("0.3.0"), os.Environ(), &out); !errors.Is(err, ErrCancelled) {
		t.Errorf("interrupted: %v", err)
	}
}

// Both of a setup's outputs arrive in the order written, and one that
// succeeds has succeeded whatever it leaves running.
func TestASetupsOutputsAreOneAndWhatItLeavesRunningIsNoFailure(t *testing.T) {
	var out strings.Builder
	why := setup(context.Background(), []string{"sh", "-c", "for i in 1 2 3; do echo o$i; echo e$i >&2; done; exit 3"}, t.TempDir(), os.Environ(), &out)
	if out.String() != "o1\ne1\no2\ne2\no3\ne3\n" || why != "setup failed (exit 3)\n    e1\n    o2\n    e2\n    o3\n    e3" {
		t.Errorf("both outputs: %q %q", out.String(), why)
	}
	defer func(d time.Duration) { setupStopWait = d }(setupStopWait)
	setupStopWait = 50 * time.Millisecond
	if why := setup(context.Background(), []string{"sh", "-c", "sleep 1 & echo done"}, t.TempDir(), os.Environ(), &out); why != "" {
		t.Errorf("a program left running: %q", why)
	}
}

// An update that waited for another one finds the version changed and
// places nothing over the folder now in use.
func TestAnUpdateOfAVersionChangedMeanwhilePlacesNothing(t *testing.T) {
	home := t.TempDir()
	lay := layout.Layout{Home: home, Data: filepath.Join(home, "data")}
	if err := Save(lay, "demo", Record{Source: Source{Kind: FromGit, Address: "a"}, Version: "1.1.0", Previous: "1.0.0"}); err != nil {
		t.Fatal(err)
	}
	inUse := filepath.Join(lay.ExtensionVersion("demo", "1.1.0"), "in-use")
	if err := os.MkdirAll(inUse, 0o700); err != nil {
		t.Fatal(err)
	}
	fetched := t.TempDir()
	m, err := Parse([]byte(withEnv(`[{"name": "plain"}]`)), "0.3.0")
	if err != nil {
		t.Fatal(err)
	}
	s := Steps{Lay: lay, Clock: clock.Real(), Host: ThisHost("0.3.0"), Out: &strings.Builder{}}
	err = s.Update("demo", Record{Version: "1.0.0"}, m, "1.0.0", &Fetched{Version: "1.1.0", Dir: fetched})
	if !errors.Is(err, ErrChanged) {
		t.Errorf("update: %v", err)
	}
	if _, err := os.Stat(inUse); err != nil {
		t.Errorf("the folder in use was replaced: %v", err)
	}
}

// A background service that cannot be stopped keeps the version in use and
// its data as they are.
func TestAnUpdateWhoseServiceCannotBeStoppedChangesNothing(t *testing.T) {
	home := t.TempDir()
	lay := layout.Layout{Home: home, Data: filepath.Join(home, "data")}
	if err := Save(lay, "demo", Record{Source: Source{Kind: FromGit, Address: "a"}, Version: "1.1.0", Previous: "1.0.0"}); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(lay.ExtensionData("demo"), 0o700); err != nil {
		t.Fatal(err)
	}
	m, err := Parse([]byte(withEnv(`[{"name": "plain"}]`)), "0.3.0")
	if err != nil {
		t.Fatal(err)
	}
	stopped := ""
	s := Steps{Lay: lay, Clock: clock.Real(), Host: ThisHost("0.3.0"), Out: &strings.Builder{},
		BeforeData: func(name string) error {
			stopped = name
			return errors.New("its background service could not be stopped")
		}}
	err = s.Update("demo", Record{Version: "1.0.0"}, m, "1.1.0", nil)
	if err == nil || stopped != "demo" {
		t.Fatalf("update: %v (stopped %q)", err, stopped)
	}
	if b, _ := os.ReadFile(lay.ExtensionRecord("demo")); recordVersion(b) != "1.1.0" {
		t.Error("the version in use changed")
	}
	if _, err := os.Stat(lay.ExtensionDataPrev("demo")); !os.IsNotExist(err) {
		t.Errorf("the data was swapped: %v", err)
	}
}

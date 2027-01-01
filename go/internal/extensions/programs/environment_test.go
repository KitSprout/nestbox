package programs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"nestbox/internal/clock"
	"nestbox/internal/coretest/extdir"
	"nestbox/internal/extensions/disk"
	"nestbox/internal/extform"
	"nestbox/internal/extrun"
	"nestbox/internal/layout"
	"nestbox/internal/manifest"
)

func TestAPreparedExtensionRunsWithItsEnvironment(t *testing.T) {
	dir := extdir.Dir(t, manifest.File, `[{"name": "here", "path": ["bin"]}]`)
	home := t.TempDir()
	lay := layout.Layout{Home: home, Data: filepath.Join(home, "data")}
	rec := extform.Record{Source: extform.Source{Kind: extform.FromFolder, Address: dir}}
	open := func() *extform.Installed {
		return disk.Look(lay, manifest.ThisHost("0.3.0"), "demo", extform.Row{Record: rec})
	}
	if x := open(); x.Problem != manifest.EnvMissing || x.Fix != "run 'nestbox extensions update demo'" {
		t.Errorf("not prepared: %q %q", x.Problem, x.Fix)
	}
	rec.Environment = "here"
	x := open()
	if x.Problem != "" || x.Env == nil {
		t.Fatalf("prepared: %q", x.Problem)
	}
	c, _ := x.Manifest.Command("go")
	// The shell in the program's place: macOS takes a moment to check a new one.
	tool := filepath.Join(dir, "bin", "tool")
	if err := errors.Join(os.Remove(tool), os.Symlink("/bin/sh", tool)); err != nil {
		t.Fatal(err)
	}
	c.Run = append(c.Run, "-c", "echo tool")
	r := Run{Layout: lay, Ext: x, Command: c, Caller: ByUser, Environ: []string{"PATH=/usr/bin:/bin"}, Clock: clock.Real()}
	if args := r.Args(); args[0] != tool {
		t.Errorf("the program: %v", args)
	}
	if env := r.Env(); !slices.Contains(env, "PATH="+filepath.Join(dir, "bin")+":"+filepath.Dir(lay.Bin())+":/usr/bin:/bin") {
		t.Errorf("PATH: %v", env)
	}
	if res, err := r.Do(context.Background()); err != nil || string(res.Stdout) != "tool\n" {
		t.Errorf("run: %q %v", res.Stdout, err)
	}
	if err := os.RemoveAll(filepath.Join(dir, "bin")); err != nil {
		t.Fatal(err)
	}
	if x := open(); x.Problem != manifest.EnvMissing {
		t.Errorf("its folder gone: %q", x.Problem)
	}
}

// Whoever calls, and whatever nestbox the caller has in PATH: the program finds the one that
// runs it, also where it is that program itself.
func TestTheNestboxThatRunsAnExtensionIsFirstInItsPath(t *testing.T) {
	home := t.TempDir()
	lay := layout.Layout{Home: home, Data: filepath.Join(home, "data")}
	other := filepath.Join(home, "other")
	for dir, says := range map[string]string{filepath.Dir(lay.Bin()): "this one", other: "another"} {
		if err := errors.Join(os.MkdirAll(dir, 0o700), os.WriteFile(filepath.Join(dir, "nestbox"), []byte("#!/bin/sh\necho "+says+"\n"), 0o700)); err != nil {
			t.Fatal(err)
		}
	}
	m, err := manifest.Parse([]byte(extdir.Head("asks", "1.0.0", "b")+`, "commands": [{"name": "within", "kind": "query", "brief": "b", "run": ["sh", "-c", "nestbox"]},
		{"name": "itself", "kind": "query", "brief": "b", "run": ["nestbox"]}]}`), "")
	if err != nil {
		t.Fatal(err)
	}
	x := &extform.Installed{Name: "asks", Dir: home, Manifest: m}
	callers := []string{"PATH=" + other + ":/usr/bin:/bin"}
	for name, who := range map[string]RunCaller{"a command": {OwnTerminal: true}, "a session's command": {Session: true}, "a tool call": {Session: true, Tool: true, Folder: "web", Address: "web/1"}} {
		for _, c := range m.Commands {
			reply, e := Order(lay, x, extrun.RunArgs{Extension: "asks", Command: c.Name, Input: []byte("{}")}, who, manifest.ThisHost("0.5.0"), clock.Real().Now(), nil)
			if e != nil {
				t.Fatalf("%s: %+v", name, e)
			}
			p := reply.Start(callers)
			p.Clock = clock.Real()
			if res, err := p.Do(context.Background()); err != nil || string(res.Stdout) != "this one\n" {
				t.Errorf("%s %s: %q %q %v", name, c.Name, res.Stdout, res.Stderr, err)
			}
		}
	}
}

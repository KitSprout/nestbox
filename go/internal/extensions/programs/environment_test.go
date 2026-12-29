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
	if env := r.Env(); !slices.Contains(env, "PATH="+filepath.Join(dir, "bin")+":/usr/bin:/bin") {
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

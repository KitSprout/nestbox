package sysservice

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"nestbox/internal/layout"
)

// standIn starts nestbox with the host in the place of nestbox's own files.
type standIn struct{ asked []string }

func (*standIn) Name() string { return "Claude Code" }
func (s *standIn) Running(context.Context) (bool, error) {
	s.asked = append(s.asked, "running")
	return true, nil
}
func (s *standIn) Start(context.Context) error   { s.asked = append(s.asked, "start"); return nil }
func (s *standIn) Stop(context.Context) error    { s.asked = append(s.asked, "stop"); return nil }
func (s *standIn) Restart(context.Context) error { s.asked = append(s.asked, "restart"); return nil }

var environments = []layout.Env{layout.MacOS, layout.Linux}

// gone has the fake manager say that nestbox's own system service does not run.
func gone(run *fakeRun) {
	run.reply["systemctl --user is-active"], run.reply["launchctl print"] = &ExitError{Code: 3}, &ExitError{Code: 113}
}

// changes are those of the commands that do more than ask.
func changes(calls []string) []string {
	return slices.DeleteFunc(slices.Clone(calls), func(c string) bool {
		return strings.HasPrefix(c, "systemctl --user is-active") || strings.HasPrefix(c, "systemctl --user show") || strings.HasPrefix(c, "launchctl print")
	})
}

func isThere(path string) bool { _, err := os.Stat(path); return err == nil }

// Whatever is asked of a Manager, the one who starts nestbox with the host has the
// process, and no file is written and no command run beside it.
func TestWhereAnotherStartsNestboxNoFileIsWrittenAndNoCommandRun(t *testing.T) {
	ctx := context.Background()
	for _, env := range environments {
		own, run, tty, _, _ := newMgr(t, env)
		if by, is := own.StartsAtBoot(); by != "the system service" || !is {
			t.Errorf("%v: nestbox's own: %q %v", env, by, is)
		}
		gone(run)
		files := own.Files(spec)
		by := &standIn{}
		cfg := own.cfg
		cfg.Starter, cfg.SystemdDir = by, t.TempDir()
		run.reply["systemctl --user show -p Version"] = &ExitError{Code: 1}
		m, err := New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		// Each method of the Manager, but those that say what the platform is.
		calls := map[string]func() error{
			"Install":      func() error { return m.Install(ctx, spec) },
			"Start":        func() error { return m.Start(ctx) },
			"Stop":         func() error { return m.Stop(ctx) },
			"Restart":      func() error { return m.Restart(ctx) },
			"RestartApart": func() error { return m.RestartApart(ctx) },
			"Reachable":    func() error { return m.Reachable(ctx) }, // its own manager is not asked
			"Running": func() error {
				if on, err := m.Running(ctx); !on || err != nil {
					t.Errorf("%v: running: %v, %v", env, on, err)
				}
				return nil
			},
			"Enabled": func() error {
				if on, err := m.Enabled(ctx); !on || err != nil {
					t.Errorf("%v: enabled: %v, %v", env, on, err)
				}
				return nil
			},
			"Files": func() error {
				if f := m.Files(spec); len(f) != 0 {
					t.Errorf("%v: files %+v", env, f)
				}
				return nil
			},
			"Check": func() error {
				if f, err := m.Check(spec, Recorded{files[0].Path: "x"}); len(f) != 0 || err != nil {
					t.Errorf("%v: found %+v, %v", env, f, err)
				}
				return nil
			},
			"OwnFiles": func() error {
				if f := m.OwnFiles(spec); len(f) != len(files) || f[0].Path != files[0].Path {
					t.Errorf("%v: own files %+v", env, f)
				}
				return nil
			},
			"OtherInstall": func() error {
				if o, err := m.OtherInstall(ctx); o != nil || err != nil {
					t.Errorf("%v: %+v, %v", env, o, err)
				}
				return nil
			},
			"BootTodo": func() error {
				if todo := m.BootTodo(); todo != "" {
					t.Errorf("%v: to do: %q", env, todo)
				}
				return nil
			},
			"StartsAtBoot": func() error {
				if by, is := m.StartsAtBoot(); by != "Claude Code" || is {
					t.Errorf("%v: %q %v", env, by, is)
				}
				return nil
			},
			"Withdraw": func() error { _, _, err := m.Withdraw(ctx, spec, nil); return err },
		}
		// Not among them: what the platform is, the start-at-boot files that need
		// administrator rights, which the user turns on and off by hand, a file that a
		// check found, and what the removal of the host takes away.
		beside := []string{"Names", "Definition", "Supervised", "HasBootService", "InstallBootService", "RemoveBootService", "Restore", "Remove"}
		for i, typ := 0, reflect.TypeOf(m); i < typ.NumMethod(); i++ {
			if name := typ.Method(i).Name; calls[name] == nil && !slices.Contains(beside, name) {
				t.Errorf("Manager.%s is new: say in this test what it does where another starts nestbox with the host", name)
			}
		}
		for name, call := range calls {
			if err := call(); err != nil {
				t.Errorf("%v: %s: %v", env, name, err)
			}
		}
		if len(changes(run.calls))+len(tty.calls) != 0 {
			t.Errorf("%v: commands %q %q", env, run.calls, tty.calls)
		}
		for _, f := range files {
			if isThere(f.Path) {
				t.Errorf("%v: %s was written", env, f.Path)
			}
		}
		slices.Sort(by.asked)
		if want := []string{"restart", "restart", "running", "start", "start", "stop"}; !slices.Equal(by.asked, want) {
			t.Errorf("%v: asked %q, want %q", env, by.asked, want)
		}
	}
}

func TestOnlyFilesOfNestboxsOwnMakingAreWithdrawn(t *testing.T) {
	ctx := context.Background()
	for _, env := range environments {
		own, run, _, _, sysDir := newMgr(t, env)
		cfg := own.cfg
		by := &standIn{}
		cfg.Starter = by
		m, err := New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		files := own.Files(spec)
		write := func(f File, content string) {
			t.Helper()
			if err := errors.Join(os.MkdirAll(sysDir, 0o700), os.MkdirAll(filepath.Dir(f.Path), 0o700), os.WriteFile(f.Path, []byte(content), 0o600)); err != nil {
				t.Fatal(err)
			}
		}
		for _, f := range files {
			write(f, string(f.Content))
		}
		if removed, left, err := own.Withdraw(ctx, spec, nil); len(removed)+len(left) != 0 || err != nil || !isThere(files[0].Path) {
			t.Errorf("%v: nestbox's own withdrew %q, %q, %v", env, removed, left, err)
		}
		removed, left, err := m.Withdraw(ctx, spec, nil)
		var admin []string
		for _, f := range files[1:] {
			admin = append(admin, f.Path)
		}
		if err != nil || !slices.Equal(removed, []string{files[0].Path}) || !slices.Equal(left, admin) || isThere(files[0].Path) {
			t.Errorf("%v: withdrew %q, left %q, %v", env, removed, left, err)
		}
		write(files[0], "an earlier version's")
		if removed, _, _ := m.Withdraw(ctx, spec, Recorded{files[0].Path: Hash([]byte("an earlier version's"))}); !slices.Equal(removed, []string{files[0].Path}) {
			t.Errorf("%v: an earlier version's: withdrew %q", env, removed)
		}
		write(files[0], "the user's")
		if removed, left, _ := m.Withdraw(ctx, spec, Recorded{files[0].Path: "x"}); len(removed) != 0 || !slices.Contains(left, files[0].Path) || !isThere(files[0].Path) {
			t.Errorf("%v: a changed one: withdrew %q, left %q", env, removed, left)
		}
		gone(run)
		if err := m.Remove(ctx); err != nil || !slices.Equal(by.asked, []string{"stop"}) || isThere(files[0].Path) {
			t.Errorf("%v: after the removal the file is there: %v, %v", env, isThere(files[0].Path), err)
		}
	}
}

// Until nestbox's own system service ends, the process is its own.
func TestTheProcessIsNestboxsOwnServicesUntilThatEnds(t *testing.T) {
	ctx := context.Background()
	for _, env := range environments {
		own, run, _, _, _ := newMgr(t, env)
		by := &standIn{}
		cfg := own.cfg
		cfg.Starter = by
		m, err := New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if on, err := m.Running(ctx); !on || err != nil {
			t.Errorf("%v: running: %v, %v", env, on, err)
		}
		if err := errors.Join(m.Start(ctx), m.Stop(ctx), m.Restart(ctx), m.RestartApart(ctx)); err != nil {
			t.Error(err)
		}
		if n := len(changes(run.calls)); n != 3 || len(by.asked) != 0 {
			t.Errorf("%v: commands %q, asked of the other %q", env, changes(run.calls), by.asked)
		}
	}
}

// The unit is where the user's systemd looks for it, its registration ends before it
// goes, and another install's is not touched.
func TestAWithdrawnUnitIsFoundAndUnregisteredFirst(t *testing.T) {
	ctx := context.Background()
	own, run, _, _, _ := newMgr(t, layout.Linux)
	dir := filepath.Join(t.TempDir(), "systemd", "user")
	run.reply["systemctl --user show -p UnitPath"], run.out["systemctl --user show -p UnitPath"] = nil, "UnitPath="+dir+"\n"
	if err := own.Install(ctx, spec); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "nestbox.service")
	if !isThere(file) {
		t.Fatal("the unit is not where systemd looks")
	}
	cfg := own.cfg
	cfg.Starter = &standIn{}
	m, err := New(cfg) // it knows nothing of the folder yet
	if err != nil {
		t.Fatal(err)
	}
	const fragment = "systemctl --user show -p FragmentPath"
	run.reply[fragment], run.out[fragment] = nil, "FragmentPath=/srv/other/nestbox.service\n"
	run.calls = nil
	if removed, left, err := m.Withdraw(ctx, spec, nil); len(removed)+len(left) != 0 || err != nil || !isThere(file) || len(changes(run.calls)) != 0 {
		t.Errorf("another install's: withdrew %q, left %q, %v, commands %q", removed, left, err, changes(run.calls))
	}
	run.out[fragment] = "FragmentPath=" + file + "\n"
	run.reply["systemctl --user disable"] = &ExitError{Code: 1}
	if _, _, err := m.Withdraw(ctx, spec, nil); err == nil || !isThere(file) {
		t.Errorf("its registration stays: %v, the unit is there: %v", err, isThere(file))
	}
	delete(run.reply, "systemctl --user disable")
	run.calls = nil
	removed, _, err := m.Withdraw(ctx, spec, nil)
	if err != nil || !slices.Equal(removed, []string{file}) || isThere(file) || !slices.Equal(changes(run.calls), []string{"systemctl --user disable nestbox.service"}) {
		t.Errorf("withdrew %q, %v, commands %q", removed, err, changes(run.calls))
	}
}

// On these the platform's package starts nestbox, by the file it reads.
func TestThePackageOfAPlatformGoesOnStartingNestbox(t *testing.T) {
	for _, env := range []layout.Env{layout.HAAddon, layout.Unraid} {
		own, _, _, _, _ := newMgr(t, env)
		cfg := own.cfg
		cfg.Starter = &standIn{}
		m, err := New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if _, own := m.StartsAtBoot(); !own || len(m.Files(spec)) == 0 {
			t.Errorf("%v: nestbox's own file is given up", env)
		}
	}
}

package sysservice

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nestbox/internal/layout"
)

func recordAll(m *Manager, onlyRestorable bool) Recorded {
	rec := Recorded{}
	for _, f := range m.Files(spec) {
		if f.Restorable || !onlyRestorable {
			rec[f.Path] = Hash(f.Content)
		}
	}
	return rec
}

func states(t *testing.T, m *Manager, rec Recorded) map[string]State {
	t.Helper()
	fs, err := m.Check(spec, rec)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]State{}
	for _, f := range fs {
		out[filepath.Base(f.File.Path)] = f.State
	}
	return out
}

func TestCheckFindsMatchMissingAndChanged(t *testing.T) {
	m, _, _, _, _ := newMgr(t, layout.MacOS)
	if err := m.Install(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	rec := recordAll(m, true)
	if got := states(t, m, rec); len(got) != 1 || got["nestbox.keeper.plist"] != Match {
		t.Fatalf("after install: %v", got)
	}
	path := m.Files(spec)[0].Path
	if err := os.WriteFile(path, []byte("edited"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := states(t, m, rec); got["nestbox.keeper.plist"] != Changed {
		t.Fatalf("edited: %v", got)
	}
	_ = os.Remove(path)
	if got := states(t, m, rec); got["nestbox.keeper.plist"] != Missing {
		t.Fatalf("deleted: %v", got)
	}
}

func TestCheckSkipsUnrecordedBootService(t *testing.T) {
	m, _, _, _, _ := newMgr(t, layout.MacOS)
	_ = m.Install(context.Background(), spec)
	if got := states(t, m, recordAll(m, true)); len(got) != 1 {
		t.Fatalf("the boot system service was not accepted, so not checked: %v", got)
	}
	got := states(t, m, recordAll(m, false))
	if got["nestbox.boot.plist"] != Missing {
		t.Fatalf("a recorded boot system service that is gone is missing: %v", got)
	}
}

// A definition that an earlier nestbox wrote is as install left it, and yet not
// what this version writes: an update brings no install.
func TestAnEarlierVersionsDefinitionIsOutdatedNotChanged(t *testing.T) {
	m, _, _, _, _ := newMgr(t, layout.Linux)
	if err := m.Install(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	path := m.Files(spec)[0].Path
	earlier := []byte("[Service]\nExecStart=earlier\n")
	if err := os.WriteFile(path, earlier, 0o644); err != nil {
		t.Fatal(err)
	}
	now := m.Files(spec)[0].Content
	for _, c := range []struct {
		file, recorded []byte
		want           State
	}{{earlier, earlier, Outdated}, {earlier, now, Changed}, {now, now, Match}, {now, earlier, Outdated}} {
		if err := os.WriteFile(path, c.file, 0o644); err != nil {
			t.Fatal(err)
		}
		fs, err := m.Check(spec, Recorded{path: Hash(c.recorded)})
		if err != nil || len(fs) != 1 || fs[0].State != c.want {
			t.Errorf("%.12q recorded as %.12q: %+v %v, want %v", c.file, c.recorded, fs, err, c.want)
		}
	}
}

func TestRestorePutsBackAndReloadsWithoutRestart(t *testing.T) {
	m, run, _, _, _ := newMgr(t, layout.Linux)
	ctx := context.Background()
	_ = m.Install(ctx, spec)
	rec := recordAll(m, true)
	_ = os.Remove(m.Files(spec)[0].Path)
	run.calls = nil
	fs, _ := m.Check(spec, rec)
	if err := m.Restore(ctx, fs[0]); err != nil {
		t.Fatal(err)
	}
	if got := states(t, m, rec); got["nestbox.service"] != Match {
		t.Fatalf("not put back: %v", got)
	}
	if run.has("systemctl --user restart") || run.has("systemctl --user enable --now") || !run.has("systemctl --user daemon-reload") || !run.has("systemctl --user enable nestbox.service") {
		t.Errorf("calls %v", run.calls)
	}
}

// Whoever disabled the unit keeps it disabled when an update brings another
// text.
func TestAnOutdatedDefinitionIsWrittenAnewWithoutEnablingIt(t *testing.T) {
	m, run, _, _, _ := newMgr(t, layout.Linux)
	ctx := context.Background()
	_ = m.Install(ctx, spec)
	f := Finding{File: m.Files(spec)[0], State: Outdated}
	if err := os.WriteFile(f.File.Path, []byte("earlier"), 0o644); err != nil {
		t.Fatal(err)
	}
	run.calls = nil
	if err := m.Restore(ctx, f); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(f.File.Path); string(b) != string(f.File.Content) {
		t.Errorf("the file holds %q", b)
	}
	if strings.Join(run.calls, "|") != "systemctl --user daemon-reload" {
		t.Errorf("calls %v", run.calls)
	}
}

func TestRestoreOnMacBootstrapsOnlyAnUnloadedSystemService(t *testing.T) {
	m, run, _, _, _ := newMgr(t, layout.MacOS)
	ctx := context.Background()
	_ = m.Install(ctx, spec)
	_ = os.Remove(m.Files(spec)[0].Path)
	fs, _ := m.Check(spec, recordAll(m, true))
	run.calls = nil
	if err := m.Restore(ctx, fs[0]); err != nil {
		t.Fatal(err)
	}
	if run.has("launchctl bootstrap") || run.has("launchctl bootout") {
		t.Errorf("a loaded service is left alone: %v", run.calls)
	}
	run.reply["launchctl print"] = &ExitError{Code: 113}
	run.calls = nil
	_ = m.Restore(ctx, fs[0])
	if !run.has("launchctl bootstrap user/501 ") {
		t.Errorf("an unloaded service is bootstrapped: %v", run.calls)
	}
}

func TestRestoreRefusesTheBootService(t *testing.T) {
	m, run, tty, _, sysDir := newMgr(t, layout.MacOS)
	fs, _ := m.Check(spec, recordAll(m, false))
	var boot Finding
	for _, f := range fs {
		if filepath.Base(f.File.Path) == "nestbox.boot.plist" {
			boot = f
		}
	}
	if err := m.Restore(context.Background(), boot); err != ErrNotRestorable {
		t.Fatalf("got %v", err)
	}
	if _, err := os.Stat(sysDir); !os.IsNotExist(err) || len(run.calls)+len(tty.calls) != 0 {
		t.Error("nothing may be written or run")
	}
}

func TestHashIsSHA256Hex(t *testing.T) {
	if got := Hash([]byte("abc")); got != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" {
		t.Fatal(got)
	}
}

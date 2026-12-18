package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"nestbox/internal/clock"
	"nestbox/internal/plugin"
)

// Each entry of the plugin's hooks file, run as Claude Code runs it, through
// the shell line with the executable's path (which has a space in it) and
// the event, reaches the real hook program: every event ends with status 0,
// a signal for each is spooled while no warden runs, and the self-test
// entry answers with the hook program's answer.
func TestEveryHookEntryOfThePluginRunsTheRealHookProgramAndTheSelfTestAnswers(t *testing.T) {
	scenario(t)
	m := newHost(t, under)
	exe := filepath.Join(m.home, "with space", "nestbox")
	if err := os.MkdirAll(filepath.Dir(exe), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(under.executable(), exe); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(m.home, "plugin")
	if err := plugin.Write(dir, exe, "0.0.0-dev"); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "hooks", "hooks.json"))
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Hooks map[string][]struct {
			Hooks []struct {
				Command string   `json:"command"`
				Args    []string `json:"args"`
			} `json:"hooks"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	runEntry := func(command string, args []string, stdin string) result {
		ctx, cancel := clock.WithTimeout(context.Background(), realClock, commandTime)
		defer cancel()
		cmd := exec.CommandContext(ctx, command, args...)
		cmd.Env = under.env(m.home)
		cmd.Dir = "/"
		cmd.Stdin = strings.NewReader(stdin)
		var out, errOut bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &errOut
		r := result{}
		if err := cmd.Run(); err != nil {
			var exit *exec.ExitError
			if !errors.As(err, &exit) {
				t.Fatal(err)
			}
			r.code = exit.ExitCode()
		}
		r.stdout, r.stderr = out.String(), errOut.String()
		return r
	}
	var seen []string
	for event, groups := range f.Hooks {
		seen = append(seen, event)
		e := groups[0].Hooks[0]
		r := runEntry(e.Command, e.Args, `{"session_id":"s-1","hook_event_name":"`+event+`"}`)
		if r.code != 0 {
			t.Errorf("the %s entry:\n%s", event, r)
		}
	}
	slices.Sort(seen)
	want := plugin.HookEvents()
	slices.Sort(want)
	if !slices.Equal(seen, want) {
		t.Fatalf("events %v, want %v", seen, want)
	}
	if got := m.spooled(); len(got) != len(want) {
		t.Errorf("%d signals spooled for %d events", len(got), len(want))
	}
	e := f.Hooks["Stop"][0].Hooks[0]
	args := slices.Clone(e.Args)
	args[len(args)-1] = "SelfTest"
	r := runEntry(e.Command, args, "")
	if r.code != 0 || strings.TrimSpace(r.stdout) != `{"ok":true,"pv":1}` {
		t.Fatalf("the self-test entry:\n%s", r)
	}
}

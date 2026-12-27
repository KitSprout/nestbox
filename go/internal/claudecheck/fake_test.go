package claudecheck

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"nestbox/internal/claudecli"
	"nestbox/internal/clock"
	"nestbox/internal/clocktest"
	"nestbox/internal/fakeclaude"
)

// TestMain lets this test binary act as the stand-in Claude Code when a test
// runs it so.
func TestMain(m *testing.M) {
	fakeclaude.RunIfAsked()
	os.Exit(m.Run())
}

type fakeControl = fakeclaude.Control

var loggedIn = map[string]any{"loggedIn": true, "authMethod": "claude.ai"}

// testCLI runs the stand-in steered by a control, on a fake clock.
type testCLI struct {
	*claudecli.CLI
	clk *clocktest.Fake
}

func newTestCLI(t *testing.T, c fakeControl) testCLI {
	t.Helper()
	exe, env := fakeclaude.Setup(t, c)
	clk := clocktest.New(time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC))
	cli, err := claudecli.New(exe, env, clk, nil)
	if err != nil {
		t.Fatal(err)
	}
	return testCLI{cli, clk}
}

func mustVersion(t *testing.T, s string) claudecli.Version {
	t.Helper()
	v, err := claudecli.ParseVersion(s)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// waitFor spins until cond holds, for a condition another process brings
// about (it started, it ended). It reads the real clock only to give up after
// a few seconds; it never sleeps.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := clock.Real().Now().Add(5 * time.Second)
	for !cond() {
		if clock.Real().Now().After(deadline) {
			t.Fatalf("gave up waiting: %s", what)
		}
		runtime.Gosched()
	}
}

// waitForRecords waits until dir holds n records of the stand-in.
func waitForRecords(t *testing.T, dir string, n int) {
	t.Helper()
	waitFor(t, "the stand-in's records", func() bool {
		m, _ := filepath.Glob(filepath.Join(dir, "*.json"))
		return len(m) >= n
	})
}

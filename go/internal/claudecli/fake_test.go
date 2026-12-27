package claudecli

import (
	"fmt"
	"os"
	"syscall"
	"testing"
	"time"

	"nestbox/internal/clocktest"
	"nestbox/internal/fakeclaude"
	"nestbox/internal/logtest"
	"nestbox/internal/logx"
)

// TestMain lets this test binary act as the stand-in Claude Code when a test
// runs it so, or as a program that leaves another one behind.
func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == leaveOutsider {
		os.Exit(startOutsider())
	}
	fakeclaude.RunIfAsked()
	os.Exit(m.Run())
}

// leaveOutsider is the argument with which this test binary starts a program in
// a session of its own that holds its output open, prints its process id and
// ends.
const leaveOutsider = "leave-outsider"

func startOutsider() int {
	p, err := os.StartProcess("/bin/sleep", []string{"sleep", "300"}, &os.ProcAttr{
		Files: []*os.File{nil, os.Stdout, os.Stderr}, Sys: &syscall.SysProcAttr{Setsid: true}})
	if err != nil {
		return 1
	}
	fmt.Print(p.Pid)
	return 0
}

// testCLI is a CLI running the stand-in steered by c, on a fake clock, with
// its log records kept.
type testCLI struct {
	*CLI
	clk  *clocktest.Fake
	logs *logtest.Sink
}

var testStart = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

func newTestCLI(t *testing.T, c fakeclaude.Control) testCLI {
	t.Helper()
	exe, env := fakeclaude.Setup(t, c)
	clk := clocktest.New(testStart)
	logs := &logtest.Sink{}
	cli, err := New(exe, env, clk, logx.New(logs, clk, nil, "test"))
	if err != nil {
		t.Fatal(err)
	}
	return testCLI{cli, clk, logs}
}

// Shorter names for the stand-in's control in the tests.
type (
	fakeControl = fakeclaude.Control
	fakeLogin   = fakeclaude.Login
	fakeUsage   = fakeclaude.Usage
)

func records(t *testing.T, dir string) []fakeclaude.Record { return fakeclaude.Records(t, dir) }

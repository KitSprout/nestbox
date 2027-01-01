package plugin

import (
	"os"
	"path/filepath"
	"testing"

	"nestbox/internal/coretest"
	"nestbox/internal/coretest/progtest"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
)

// realWorld starts a warden whose own version's executable is a
// script with the given body, so the warden's own self-test, before its
// hello, runs the real hook line through the real shell.
func realWorld(t *testing.T, body string) *coretest.Harness {
	t.Helper()
	return coretest.New(t, coretest.Options{Before: func(lay layout.Layout) {
		exe := lay.NestboxExe("1.0.0")
		if err := os.MkdirAll(filepath.Dir(exe), 0o700); err != nil {
			t.Fatal(err)
		}
		progtest.Script(t, exe, body)
	}}, New())
}

func TestTheWardenSaysHelloAfterTheRealSelfTestOfItsOwnPluginPasses(t *testing.T) {
	t.Parallel()
	h := realWorld(t, answer)
	if n := len(h.Keeper.Sent(ipc.TypeHello)); n != 1 {
		t.Fatalf("%d hellos", n)
	}
	lay := h.Layout
	if !InPlace(lay.NestboxPlugin("1.0.0"), lay.NestboxExe("1.0.0"), "1.0.0") {
		t.Fatal("the plugin is not in place")
	}
}

func TestTheWardenSaysHelloAndLogsWhenTheRealHookProgramDoesNotAnswerAndItIsNotOnTrial(t *testing.T) {
	t.Parallel()
	h := realWorld(t, "exit 2")
	if n := len(h.Keeper.Sent(ipc.TypeHello)); n != 1 {
		t.Fatalf("%d hellos", n)
	}
	if n := len(h.Logs.Find("core", "core.hello", "hello_gate_failed", "")); n != 1 {
		t.Fatalf("%d log lines about the failed check", n)
	}
}

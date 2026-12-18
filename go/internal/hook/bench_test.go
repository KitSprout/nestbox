package hook

import (
	"context"
	"io"
	"os"
	"strings"
	"testing"

	"nestbox/internal/clocktest"
	"nestbox/internal/coretest"
)

// One run of the hook program for Stop against a warden of the test harness,
// which acknowledges the signal when it is queued.
func BenchmarkHookRunWithAWarden(b *testing.B) {
	h := coretest.New(b, coretest.Options{Socket: true, Folders: []string{"web"}}, coretest.Launcher("/c/claude"))
	hookChainB(b, h)
	for b.Loop() {
		Run(context.Background(), "Stop", Options{Layout: h.Layout, Clock: h.Clock,
			Stdin: strings.NewReader(stopInput), Stdout: io.Discard, PID: os.Getpid(), Reader: 1})
		h.Settle()
	}
}

// One run of the hook program for Stop with no warden: the signal is spooled.
func BenchmarkHookRunWithNoWarden(b *testing.B) {
	lay := coretest.TempLayout(b)
	clk := clocktest.New(t0)
	for b.Loop() {
		Run(context.Background(), "Stop", Options{Layout: lay, Clock: clk, Stdin: strings.NewReader(stopInput),
			Stdout: io.Discard, PID: os.Getpid(), Reader: 1})
	}
}

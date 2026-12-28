package sysinfo

import (
	"maps"
	"os"
	"path/filepath"
	"testing"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/clocktest"
)

// tool is a stand-in for one of the system's tools: a script that runs body.
func tool(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "tool")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

const pages = `echo "Mach Virtual Memory Statistics: (page size of 16384 bytes)"; echo "Pages free: 10."`

func TestTheMemoryIsNotReadableWhereVMStatFails(t *testing.T) {
	t.Parallel()
	if m, err := memory(clock.Real(), tool(t, pages)); err != nil || m.Available != 10*16384 {
		t.Errorf("%+v, %v", m, err)
	}
	if m, err := memory(clock.Real(), tool(t, pages+"; exit 1")); err == nil || err.Error() != "exit status 1" || m != (Memory{}) {
		t.Errorf("a failed run: %+v, %v", m, err)
	}
	if _, err := memory(clock.Real(), filepath.Join(t.TempDir(), "none")); !os.IsNotExist(err) {
		t.Errorf("no vm_stat: %v", err)
	}
}

// What ps prints counts however it ends, as with 1 for pids that do not exist.
//
//gate:slow it starts four programs just written; macOS checks a new file at its first start
func TestTheEndOfPsSaysNothing(t *testing.T) {
	t.Parallel()
	for body, want := range map[string]map[int]int64{
		"echo '  7  4'; exit 1": {7: 4096},
		"exit 1":                {},
		"kill -9 $$":            {},
	} {
		if got, err := resident(clock.Real(), tool(t, body), []int{7}); err != nil || got == nil || !maps.Equal(got, want) {
			t.Errorf("%s: %v, %v", body, got, err)
		}
	}
	args := `[ "$*" = "-o pid=,rss= -p 7,8" ] && echo 7 1`
	if got, err := resident(clock.Real(), tool(t, args), []int{7, 8}); err != nil || got[7] != 1024 {
		t.Errorf("its arguments: %v, %v", got, err)
	}
	if got, err := resident(clock.Real(), filepath.Join(t.TempDir(), "none"), []int{7}); !os.IsNotExist(err) || got != nil {
		t.Errorf("no ps: %v, %v", got, err)
	}
}

// A tool that hangs is ended, and what it had printed does not count.
func TestAToolThatHangsIsNotWaitedForForever(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		body string
		read func(clk clock.Clock, tool string) (any, error)
	}{
		"vm_stat": {pages, func(clk clock.Clock, tool string) (any, error) { return memory(clk, tool) }},
		"ps":      {"echo 7 4", func(clk clock.Clock, tool string) (any, error) { return resident(clk, tool, []int{7}) }},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			clk := clocktest.New(time.Unix(0, 0))
			hangs := tool(t, c.body+"; exec sleep 60")
			done := make(chan error, 1)
			go func() { _, err := c.read(clk, hangs); done <- err }()
			clk.BlockUntil(1)
			clk.Advance(toolLimit)
			if err := <-done; err == nil || err.Error() != hangs+": no answer within 10s" {
				t.Errorf("%v", err)
			}
		})
	}
}

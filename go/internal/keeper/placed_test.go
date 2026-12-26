package keeper

import (
	"encoding/json"
	"errors"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"nestbox/internal/proc"
)

// This binary started by a link that a test placed never runs the tests: a
// start without a role ends at once and says what it was given.
func TestAPlacedFileNeverRunsTheTests(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{nil, {"keeper"}, {"switch"}, {"-test.run=."}} {
		cmd := exec.Command(selfLink(t), args...)
		cmd.Env = []string{"PATH=/usr/bin:/bin"}
		cmd.SysProcAttr = proc.NewGroup(nil)
		out, err := cmd.CombinedOutput()
		if code := exitCode(err); code != 2 && code != 3 {
			t.Errorf("%q ended with %v", args, err)
		}
		if s := string(out); strings.Count(s, "\n") != 1 || strings.Contains(s, "PASS") {
			t.Errorf("%q said %q", args, s)
		}
	}
}

// A process that a test started ends once that test's process is gone, here a
// keeper whose parent is a shell that ends.
func TestAPlacedFileEndsWithItsParent(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	conf, err := json.Marshal(helperKeeperConf{Data: l.Data, Entry: l.Entry, Home: l.Home, ConfigDir: l.ConfigDir,
		Relay: filepath.Join(l.Home, "nobody"), Version: harnessVersion, Scale: childScale, Starts: keeperStartsFile(l)})
	if err != nil {
		t.Fatal(err)
	}
	gate := filepath.Join(l.Home, "gate")
	sh := exec.Command("/bin/sh", "-c", `"$0" keeper >/dev/null 2>&1 & while [ ! -f "$1" ]; do sleep 0.02; done`, selfLink(t), gate)
	sh.Env = []string{helperKeeperEnv + "=" + string(conf), "PATH=/usr/bin:/bin"}
	sh.SysProcAttr = proc.NewGroup(nil)
	if err := sh.Start(); err != nil {
		t.Fatal(err)
	}
	var keeper proc.Info
	eventually(t, "the keeper's start", func() bool {
		pid, _, _ := strings.Cut(keeperStarts(t, l)[0], " ")
		n, _ := strconv.Atoi(pid)
		keeper, err = sysProcs.Get(n)
		return n > 0 && err == nil
	})
	if err := errors.Join(putFile(gate, ""), sh.Wait()); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the keeper's end", func() bool { return !proc.Alive(sysProcs, keeper.PID, keeper.Start) })
}

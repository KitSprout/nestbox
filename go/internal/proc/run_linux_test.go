package proc

import (
	"context"
	"fmt"
	"os"
	"syscall"
	"testing"
	"time"

	"nestbox/internal/clocktest"
)

// firstThreadEnds in the environment makes the test binary a program whose first
// thread ends while another one goes on.
const firstThreadEnds = "NESTBOX_TEST_FIRST_THREAD_ENDS"

func init() {
	if os.Getenv(firstThreadEnds) == "" {
		return
	}
	go func() {
		for {
			if i, err := System().Get(os.Getpid()); err == nil && i.Ended {
				break
			}
			pause(time.Millisecond)
		}
		fmt.Println("ready")
		for {
			_ = syscall.Pause()
		}
	}()
	// Packages are initialised on the program's first thread; this ends the
	// thread alone.
	_, _, _ = syscall.Syscall(syscall.SYS_EXIT, 0, 0, 0)
}

// The process table shows a program whose first thread has ended as ended. It
// runs on, and is ended at its limit as any other.
func TestRunEndsAProgramWhoseFirstThreadHasEnded(t *testing.T) {
	t.Parallel()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	clk := clocktest.New(time.Unix(0, 0))
	pid := 0
	c := Command{Path: exe, Env: []string{firstThreadEnds + "=1"}, Limit: time.Minute, Clock: clk,
		Started: func(p int) { pid = p }}
	c.Stdout.Line = func(l string) {
		if i, err := System().Get(pid); l != "ready" || err != nil || !i.Ended {
			t.Errorf("said %q; shown as %+v, %v", l, i, err)
		}
		if exitedNow(pid) {
			t.Error("the program is taken for ended")
		}
		clk.Advance(time.Minute)
	}
	if e := mustRun(t, context.Background(), c); e.Why != AtLimit || e.Signal != syscall.SIGKILL {
		t.Errorf("ended %+v", e)
	}
}

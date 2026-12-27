package keeper

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"nestbox/internal/ipc"
)

// Config.TimerScale (test builds) multiplies the waits the keeper times itself
// before it starts or kills a process, and nothing else: here 0.5, so a 2 s
// start delay is 1 s, the stop grace of 30 s is 15 s, the second restart
// delay of a service and of the warden (10 s) is 5 s. Each wait is shown not to
// end 1 ms early (its timer still waits) and to end on time.
//
//gate:slow runs real services through several scaled waits
func TestTimerScale(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	h := startHarnessWith(t, l, func(c *Config) { c.TimerScale = 0.5 })
	h.hello()

	// The start delay. a ignores SIGINT once its trap is set (then it writes
	// the marker).
	trapped := filepath.Join(l.Home, "trapped")
	a := shSpec("a", "trap '' INT; : > "+trapped+"; while kill -0 $PPID 2>/dev/null; do sleep 0.05; done")
	a.StartDelay = ipc.Duration(2 * time.Second)
	a = a.WithID()
	h.setState("1", []ipc.LaunchSpec{a}, nil)
	h.waitState("a", ipc.StateStarting)
	h.clk.Advance(time.Second - time.Millisecond)
	h.stillWaiting(1, "the start delay 1 ms before the scaled 1 s")
	h.clk.Advance(time.Millisecond)
	old := h.waitState("a", ipc.StateRunning)

	// The stop grace: a ignores SIGINT, so a graceful restart kills it only
	// then.
	eventually(t, "a's trap", func() bool { _, err := os.Stat(trapped); return err == nil })
	h.send(ipc.Message{Type: ipc.TypeRestart, ID: "2", Service: ipc.Folder("a"), Mode: ipc.StopGraceful})
	h.clk.BlockUntil(1) // the stop grace timer
	h.clk.Advance(15*time.Second - time.Millisecond)
	h.stillWaiting(1, "the stop grace 1 ms before the scaled 15 s")
	if !alive(old) {
		t.Fatalf("killed before the scaled stop grace (15 s) had passed; log:\n%s", h.logText())
	}
	h.clk.Advance(time.Millisecond)
	h.waitState("a", ipc.StateRunning)
	if alive(old) {
		t.Fatal("still alive after the scaled stop grace")
	}
	if r := h.request(ipc.Message{Type: ipc.TypeStop, ID: "3", Service: ipc.Folder("a"), Mode: ipc.StopNow}); !r.OK {
		t.Fatalf("stop now refused: %s", r.Error)
	}
	h.waitState("a", ipc.StateStopped)

	// A service's restart delays: 0, then 10 s.
	b := shSpec("b", "exit 1")
	h.setState("4", []ipc.LaunchSpec{a, b}, []string{"a"})
	h.waitState("b", ipc.StateRunning)
	h.waitState("b", ipc.StateRunning) // restarted at once (delay 0)
	h.waitState("b", ipc.StateBackoff)
	h.clk.Advance(5*time.Second - time.Millisecond)
	h.stillWaiting(1, "the restart delay 1 ms before the scaled 5 s")
	h.clk.Advance(time.Millisecond)
	h.waitState("b", ipc.StateRunning)
	h.waitState("b", ipc.StateBackoff) // now 30 s, scaled 15 s: still waiting below

	// The warden's restart delays: 0, then 10 s.
	h.endWarden() // the warden exits; the first restart is immediate
	h.hello()
	h.endWarden()
	h.clk.BlockUntil(2) // b's restart delay and the warden's
	h.clk.Advance(5*time.Second - time.Millisecond)
	h.stillWaiting(2, "the warden's restart delay 1 ms before the scaled 5 s")
	h.clk.Advance(time.Millisecond)
	h.hello()
}

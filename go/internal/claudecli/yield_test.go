package claudecli

import (
	"runtime"
	"testing"
	"time"

	"nestbox/internal/clock"
)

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

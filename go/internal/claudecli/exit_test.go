package claudecli

import "testing"

func TestAnExitCountsAsFailedOnlyWhenNonZeroAndNotInterrupted(t *testing.T) {
	for _, c := range []struct {
		code        int
		interrupted bool
		want        bool
	}{{0, false, false}, {1, false, true}, {130, true, false}, {1, true, false}} {
		if got := FailedExit(c.code, c.interrupted); got != c.want {
			t.Errorf("FailedExit(%d, %v) = %v", c.code, c.interrupted, got)
		}
	}
}

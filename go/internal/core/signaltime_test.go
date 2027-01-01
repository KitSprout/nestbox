package core_test

import (
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/coretest"
)

// A hook says when it began. A time that no hook that still runs can have begun at does
// not count.
func TestASignalIsOfTheTimeWhenItsHookBegan(t *testing.T) {
	t.Parallel()
	for ago, want := range map[time.Duration]time.Duration{50 * time.Millisecond: 50 * time.Millisecond, -time.Hour: 0, time.Hour: 0} {
		var got time.Duration
		var c core.Core
		m := &testModule{name: "m", start: func(cc core.Core) error {
			c = cc
			cc.On(core.OnSignal("Stop", core.Observe, func(s core.Signal) { got = c.Now().Sub(s.At) }))
			return nil
		}}
		h := coretest.New(t, coretest.Options{Folders: []string{"web"}}, m)
		h.Call(coretest.HookOf("web", "a", "Stop"), false, coredecl.OpSignal, coredecl.SignalArgs{Event: "Stop", T: c.Now().Add(-ago)})
		if got != want {
			t.Errorf("a hook that began %s ago: the signal is of %s ago", ago, got)
		}
	}
}

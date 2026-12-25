package core_test

import (
	"slices"
	"testing"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/core"
	"nestbox/internal/coretest"
)

// The host of these tests sleeps, or somebody sets its clock.
var laptop = coretest.Options{NoKeeper: true, HostClock: true}

func TestATimerByTheCalendarCountsASleepAndOneByTheTimeAwakeDoesNot(t *testing.T) {
	var ran []string
	h := coretest.New(t, laptop, &testModule{name: "m", start: func(c core.Core) error {
		in := c.Now().Add(time.Hour)
		c.At(in, core.Act, "awake", func() { ran = append(ran, "awake") })
		c.At(clock.Calendar(in), core.Act, "calendar", func() { ran = append(ran, "calendar") })
		return nil
	}})
	h.Clock.Sleep(8 * time.Hour)
	h.Advance(time.Minute)
	if !slices.Equal(ran, []string{"calendar"}) {
		t.Fatalf("a minute after a sleep of eight hours ran %v", ran)
	}
	h.Advance(59 * time.Minute)
	if !slices.Equal(ran, []string{"calendar", "awake"}) {
		t.Fatalf("after an hour awake ran %v", ran)
	}
}

func TestAfterASleepNoTimerHoldsUpAnother(t *testing.T) {
	var often, long, calendar int
	h := coretest.New(t, laptop, &testModule{name: "m", start: func(c core.Core) error {
		c.At(c.Now().Add(6*time.Hour), core.Act, "long", func() { long++ })
		c.At(clock.Calendar(c.Now().Add(7*time.Hour)), core.Act, "calendar", func() { calendar++ })
		var again func()
		again = func() {
			often++
			c.At(c.Now().Add(30*time.Second), core.Act, "often", again)
		}
		again()
		return nil
	}})
	h.Advance(10 * time.Second)
	h.Clock.Sleep(8 * time.Hour)
	often = 0
	h.Advance(10 * time.Minute)
	if often != 20 || calendar != 1 || long != 0 {
		t.Fatalf("in the ten minutes after a sleep: every half minute %d times, by the calendar %d, six hours awake %d", often, calendar, long)
	}
}

func TestAClockSetBackHoldsUpNoTimerByTheTimeAwake(t *testing.T) {
	var often int
	h := coretest.New(t, laptop, &testModule{name: "m", start: func(c core.Core) error {
		var again func()
		again = func() {
			often++
			c.At(c.Now().Add(30*time.Second), core.Act, "often", again)
		}
		again()
		return nil
	}})
	h.Advance(10 * time.Second)
	h.Clock.SetBack(time.Hour)
	often = 0
	h.Advance(10 * time.Minute)
	if often != 20 {
		t.Fatalf("ran %d times in the ten minutes after the clock was set back", often)
	}
}

func TestAClockSetBackHoldsUpATimerByTheCalendarNoLongerThanItHadLeft(t *testing.T) {
	var at []time.Duration
	var h *coretest.Harness
	h = coretest.New(t, laptop, &testModule{name: "m", start: func(c core.Core) error {
		begin := c.Now()
		c.At(clock.Calendar(begin.Add(10*time.Minute)), core.Act, "calendar", func() { at = append(at, c.Now().Sub(begin)) })
		return nil
	}})
	h.Advance(4 * time.Minute)
	h.Clock.SetBack(8 * time.Hour) // a hardware clock in local time, corrected
	h.Advance(20 * time.Minute)
	if len(at) != 1 || at[0] < 10*time.Minute || at[0] > 11*time.Minute {
		t.Fatalf("ran after %v awake, want ten minutes", at)
	}
}

// Both are due in one tick, and the first stops the second.
func TestATimerStoppedByOneThatIsDueWithItDoesNotRun(t *testing.T) {
	var ran []string
	h := coretest.New(t, laptop, &testModule{name: "m", start: func(c core.Core) error {
		in := c.Now().Add(time.Minute)
		var second *core.Timer
		c.At(in, core.Judge, "first", func() {
			ran = append(ran, "first")
			if !second.Stop() {
				t.Error("the second was not armed any more")
			}
		})
		second = c.At(in, core.Act, "second", func() { ran = append(ran, "second") })
		c.At(in, core.Report, "third", func() { ran = append(ran, "third") })
		return nil
	}})
	h.Advance(2 * time.Minute)
	if !slices.Equal(ran, []string{"first", "third"}) {
		t.Fatalf("ran %v", ran)
	}
}

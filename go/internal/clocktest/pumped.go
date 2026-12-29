package clocktest

import (
	"runtime"
	"sync"
	"time"
)

// Pumped is a fake clock that moves a second at a time whenever a command
// waits on it, so a wait costs no real time; stop ends the helper.
func Pumped() (clk *Fake, stop func()) { return PumpedWith(2) }

// PumpedWith is Pumped for a command that waits with as few timers as this at once, and for
// more than a timer: it moves half a second at a time, and lets the program's other work go on
// in between.
func PumpedWith(timers int) (clk *Fake, stop func()) {
	step, turns := time.Second, 0
	if timers < 2 {
		step, turns = step/2, 200
	}
	clk = New(time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC))
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-done:
				return
			default:
			}
			func() {
				defer func() { _ = recover() }()
				clk.BlockUntil(timers) // the command's wait and its sleep
				for range turns {
					runtime.Gosched()
				}
				clk.Advance(step)
			}()
		}
	}()
	return clk, func() {
		close(done)
		clk.NewTimer(time.Hour) // lets a helper blocked on timers go
		clk.NewTimer(time.Hour)
		wg.Wait()
	}
}

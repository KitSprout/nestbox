package clocktest

import (
	"sync"
	"time"
)

// Pumped is a fake clock that moves a second at a time whenever a command
// waits on it, so a wait costs no real time; stop ends the helper.
func Pumped() (clk *Fake, stop func()) { return PumpedOf(2) }

// PumpedOf is Pumped for a command that waits by so many timers at a time.
func PumpedOf(timers int) (clk *Fake, stop func()) {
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
				clk.Advance(time.Second)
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

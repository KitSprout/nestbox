package proc

import (
	"context"
	"errors"
	"syscall"
	"time"

	"nestbox/internal/clock"
)

// On Linux a file that some process still holds open for writing cannot be
// run ("text file busy"). A program that writes an executable and then runs
// it meets this when another of its goroutines started a process in between:
// that child holds a copy of the write descriptor until it replaces itself
// with its own program, which takes a moment.
const (
	busyRetries   = 10
	busyRetryWait = 20 * time.Millisecond
)

// RetryBusy calls start, and calls it again a few times, a short wait apart,
// while it fails only because the executable is still open for writing. Any
// other error, or the end of ctx, returns at once.
func RetryBusy(ctx context.Context, clk clock.Clock, start func() error) error {
	err := start()
	for i := 0; i < busyRetries && errors.Is(err, syscall.ETXTBSY); i++ {
		if serr := clock.Sleep(ctx, clk, busyRetryWait); serr != nil {
			return err
		}
		err = start()
	}
	return err
}

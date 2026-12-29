package proc

import (
	"context"
	"errors"
	"io/fs"
	"syscall"
	"testing"
	"time"

	"nestbox/internal/clocktest"
)

func busyErr() error { return &fs.PathError{Op: "fork/exec", Path: "/x/nestbox", Err: syscall.ETXTBSY} }

func TestRetryBusyStartsAgainWhileTheFileIsStillOpenForWriting(t *testing.T) {
	clk := clocktest.New(time.Unix(0, 0))
	tries := 0
	done := make(chan error, 1)
	go func() {
		done <- RetryBusy(context.Background(), clk, func() error {
			tries++
			if tries < 3 {
				return busyErr()
			}
			return nil
		})
	}()
	for range 2 {
		clk.BlockUntil(1)
		clk.Advance(busyRetryWait)
	}
	if err := clocktest.Receive(t, "the end of the tries", done); err != nil || tries != 3 {
		t.Fatalf("err %v after %d tries", err, tries)
	}
}

func TestRetryBusyReturnsOtherErrorsAtOnce(t *testing.T) {
	clk := clocktest.New(time.Unix(0, 0))
	other := errors.New("no such file")
	tries := 0
	err := RetryBusy(context.Background(), clk, func() error { tries++; return other })
	if !errors.Is(err, other) || tries != 1 {
		t.Fatalf("err %v after %d tries", err, tries)
	}
}

func TestRetryBusyGivesUpAfterItsBound(t *testing.T) {
	clk := clocktest.New(time.Unix(0, 0))
	tries := 0
	done := make(chan error, 1)
	go func() {
		done <- RetryBusy(context.Background(), clk, func() error { tries++; return busyErr() })
	}()
	for range busyRetries {
		clk.BlockUntil(1)
		clk.Advance(busyRetryWait)
	}
	if err := clocktest.Receive(t, "the end of the tries", done); !errors.Is(err, syscall.ETXTBSY) || tries != busyRetries+1 {
		t.Fatalf("err %v after %d tries", err, tries)
	}
}

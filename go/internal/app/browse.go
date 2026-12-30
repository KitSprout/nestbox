package app

import (
	"context"
	"errors"
	"os"
	"runtime"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/proc"
)

// browseWait is how long it is waited for the program that opens the browser to say that it
// could not; some are the browser itself, which goes on.
const browseWait = 3 * time.Second

// browse opens an address in the user's browser. The browser outlives this process.
func browse(address string) error {
	path := "/usr/bin/open"
	if runtime.GOOS != "darwin" {
		if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
			return errors.New("there is no desktop")
		}
		var err error
		if path, err = proc.LookPath("xdg-open"); err != nil {
			return errors.New("xdg-open is not in PATH")
		}
	}
	return opened(path, address, clock.Real())
}

func opened(path, address string, clk clock.Clock) error {
	ended := make(chan error, 1)
	go func() {
		e, err := proc.Run(context.Background(), proc.Command{Path: path, Args: []string{address}, Group: proc.OwnSession, Clock: clk})
		if err == nil {
			err = e.Err()
		}
		ended <- err
	}()
	late := clk.NewTimer(browseWait)
	defer late.Stop()
	select {
	case err := <-ended:
		return err
	case <-late.C():
		return nil
	}
}

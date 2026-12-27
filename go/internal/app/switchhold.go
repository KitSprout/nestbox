package app

import (
	"context"
	"errors"
	"os"
	"sync"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/layout"
	"nestbox/internal/switchlog"
)

// errSwitchOver: the switch a warden was started for ended while it waited.
var errSwitchOver = errors.New("the switch of versions it was started for has ended; the stored data is another version's again")

// holdStoredData takes the lock of the stored data for a warden that is started
// in a switch after the data was converted, before it opens anything of it.
// Until the new version has passed, the data may go back to what it was; when
// this version's keeper is killed meanwhile, the version before starts at once
// and puts the copy back under the same lock, so it waits until this warden,
// which ends with its keeper's connection, is gone. release lets go and may be
// called more than once; outside such a switch it does nothing.
func holdStoredData(ctx context.Context, lay layout.Layout) (release func(), err error) {
	return holdWith(lay, func() (func(), error) { return switchlog.Lock(ctx, clock.Real(), lay) })
}

func holdWith(lay layout.Layout, lock func() (func(), error)) (release func(), err error) {
	started, err := startedByConversion(lay)
	if err != nil {
		return nil, err
	}
	if started == "" {
		return func() {}, nil
	}
	free, err := lock()
	if err != nil {
		return nil, err
	}
	now, err := startedByConversion(lay)
	if err == nil && now != started {
		err = errSwitchOver
	}
	if err != nil {
		free()
		return nil, err
	}
	done := make(chan struct{})
	go endOrphan(clock.Real(), done, os.Getppid, orphanLimit, func() { os.Exit(1) })
	return sync.OnceFunc(func() { close(done); free() }), nil
}

const (
	// orphanLook is the time between two looks whether the keeper that started
	// this warden still runs.
	orphanLook = time.Second
	// orphanLimit is how long a warden whose keeper is gone has to end in order,
	// as it does when the keeper's connection closes. The version before waits
	// for the lock without a limit, so past it the process is ended.
	orphanLimit = 15 * time.Second
)

// endOrphan ends the process with exit once its parent has been gone for limit;
// it returns when done is closed first.
func endOrphan(clk clock.Clock, done <-chan struct{}, parent func() int, limit time.Duration, exit func()) {
	keeper := parent()
	look := clk.NewTicker(orphanLook)
	defer look.Stop()
	var gone time.Time
	for {
		select {
		case <-done:
			return
		case <-look.C():
		}
		switch now := clk.Now(); {
		case parent() == keeper:
		case gone.IsZero():
			gone = now
		case now.Sub(gone) >= limit:
			exit()
			return
		}
	}
}

// startedByConversion is the switch, by its id, that is at its start with the
// stored data converted; "" for none. A damaged journal names none: no copy is
// put back by it. The error is that it cannot be read for now.
func startedByConversion(lay layout.Layout) (string, error) {
	j, err := switchlog.Read(lay.SwitchJournal())
	if switchlog.ForNow(err) {
		return "", err
	}
	if err != nil || !j.UnderWay() || j.Stage != switchlog.StageStart || !j.Converts() {
		return "", nil
	}
	return j.ID, nil
}

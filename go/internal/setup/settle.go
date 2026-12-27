package setup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/logx"
	"nestbox/internal/proc"
	"nestbox/internal/store"
	"nestbox/internal/switching"
	"nestbox/internal/sysservice"
	"nestbox/internal/textfmt"
)

// A switch to another version whose driver ended, or that none took up, is
// settled by the keeper at its start: it puts the data back, or finishes the
// switch. Until then the stored data may be another version's, so install and
// uninstall start the system service for that before they open the database.

const (
	// settleWait is how long a keeper has to take such a switch up; as long
	// as one drives it, it is waited for.
	settleWait = 2 * time.Minute
	settlePoll = 100 * time.Millisecond
)

// ErrNotSettled: no keeper took the switch up.
var ErrNotSettled = errors.New("the switch was not settled")

// unsettled is the switch that has to be settled before the stored data is
// read; nil when there is none, or when a process that still runs drives it.
// A journal that cannot be read says nothing here.
func unsettled(cfg Config) *switching.Journal {
	j, err := switching.Read(cfg.Layout.SwitchJournal())
	if err != nil || !j.PastCheck() || switching.DriverOf(cfg.procs(), j.Driver).Runs() {
		return nil
	}
	return j
}

func (c Config) procs() proc.Proc {
	if c.Procs != nil {
		return c.Procs
	}
	return proc.System()
}

// SettleForInstall settles, before install reads anything of the stored data,
// a switch that nothing drives. settled says that it did; runs is the version
// that runs now where the switch ended at another than this one, and then
// there is nothing left to install.
func SettleForInstall(ctx context.Context, cfg Config) (settled bool, runs string, err error) {
	j := unsettled(cfg)
	if j == nil {
		return false, "", nil
	}
	if err := notAnotherInstalls(ctx, cfg, toInstallApart); err != nil {
		return false, "", err
	}
	runs, err = settle(ctx, cfg, j)
	return err == nil, runs, err
}

// settle has the keeper settle the switch j: it starts the system service and
// waits for the journal's end. runs is the version that runs now where the
// switch was finished and bin/nestbox names another than this one.
func settle(ctx context.Context, cfg Config, j *switching.Journal) (runs string, err error) {
	if cfg.Err != nil {
		fmt.Fprintf(cfg.Err, "Settling the switch to %s that was cut off.\n", j.To)
	}
	lay := cfg.Layout
	notSettled := func(why string) error {
		return logx.Code(fmt.Errorf("%w (to %s, %s): %s; see %s", ErrNotSettled, j.To, j.Stage, why, textfmt.HomePath(lay.KeeperLog(), lay.Home)), "not_settled")
	}
	err = cfg.Platform.Start(ctx)
	if errors.Is(err, sysservice.ErrNotDefined) {
		err = cfg.Platform.Install(ctx, (&state{cfg: cfg}).systemServiceSpec())
	}
	if err != nil {
		return "", notSettled("the system service did not start: " + err.Error())
	}
	limit := cfg.SettleWait
	if limit <= 0 {
		limit = settleWait
	}
	rc := clock.Real() // it waits for another process
	last := rc.Now()   // when a driver was seen last
	for {
		now, err := switching.Read(lay.SwitchJournal())
		switch {
		case err != nil: // damaged, which a keeper sets aside, or not readable now
		case !now.Under():
			if v := binVersion(lay.Bin()); now != nil && now.Ended() && now.Result.Outcome == switching.OutcomeDone && v != "" && v != cfg.Version {
				return v, nil
			}
			return "", nil
		case switching.DriverOf(cfg.procs(), now.Driver).Runs():
			last = rc.Now()
		}
		if rc.Now().Sub(last) >= limit {
			return "", notSettled("no keeper took it up within " + seconds(limit))
		}
		if err := clock.Sleep(ctx, rc, settlePoll); err != nil {
			return "", err
		}
	}
}

// binVersion is the version whose program the link bin names; "" when it
// cannot be read.
func binVersion(bin string) string {
	exe, err := os.Readlink(bin)
	if err != nil {
		return ""
	}
	return filepath.Base(filepath.Dir(exe))
}

// recordsBefore opens, only for reading, the records as they were before the
// switch j: the database where this version still reads it, else the copy that
// the switch made of it. nil when neither can be read. done closes them.
func recordsBefore(cfg Config, j *switching.Journal) (db *store.DB, done func()) {
	lay := cfg.Layout
	if db, err := store.OpenReadOnly(lay.DB(), cfg.Reader); err == nil {
		return db, func() { db.Close() }
	}
	set, err := switching.ReadSet(lay, j.Set)
	if err != nil {
		return nil, func() {}
	}
	for _, f := range set.Files {
		if filepath.Join(lay.Data, filepath.FromSlash(f.Path)) != lay.DB() {
			continue
		}
		// Read beside the set: a reader leaves files of its own.
		dir, err := os.MkdirTemp("", "nestbox-records-")
		if err != nil {
			break
		}
		gone := func() { os.RemoveAll(dir) }
		copied := filepath.Join(dir, "nestbox.db")
		b, err := os.ReadFile(filepath.Join(lay.BackupSet(j.Set), filepath.FromSlash(f.Stored)))
		if err == nil {
			err = os.WriteFile(copied, b, 0o600)
		}
		if err == nil {
			db, err = store.OpenReadOnly(copied, cfg.Reader)
		}
		if err != nil {
			gone()
			break
		}
		return db, func() { db.Close(); gone() }
	}
	return nil, func() {}
}

// keptServices is how many services the keeper's state file lists: what it
// says does not change with the form of the settings. 1, the entry's, where it
// cannot be read.
func keptServices(path string) int {
	var st struct {
		Desired struct {
			Specs []json.RawMessage `json:"specs"`
		} `json:"desired"`
	}
	if b, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(b, &st)
	}
	return max(len(st.Desired.Specs), 1)
}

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
	"nestbox/internal/releases"
	"nestbox/internal/store"
	"nestbox/internal/switching"
	"nestbox/internal/sysservice"
	"nestbox/internal/textfmt"
)

// A switch to another version whose driver ended, or that none took up, is
// settled by the keeper at its start: it puts the data back, or finishes the
// switch. Until then the stored data may be another version's, so install and
// uninstall start the system service for that before they open the database.
// While a process drives a switch both are refused; uninstall --purge is not,
// since it is the way out where a switch never ends.

const (
	// settleWait is how long a keeper has to take such a switch up, and how
	// long uninstall --purge waits for its end.
	settleWait = 2 * time.Minute
	// stageWait is how long a driver may work at one stage of it: longer than
	// a stage's own limit.
	stageWait  = 20 * time.Minute
	settlePoll = 100 * time.Millisecond
)

// ErrNotSettled is every error of a switch that keeps install or uninstall
// from going on.
var ErrNotSettled = errors.New("the switch was not settled")

// drivenError refuses a command while a process drives a switch, in the words
// that every command has for it.
type drivenError struct{ to, stage string }

func (e *drivenError) Error() string {
	return fmt.Sprintf("nestbox is updating to %s (%s)", e.to, e.stage)
}
func (e *drivenError) Is(target error) bool { return target == ErrNotSettled }

// switchUnder is the switch that may have changed the stored data and has not
// ended, nil when there is none, and whether a process that still runs drives
// it. A journal that cannot be read says nothing here.
func switchUnder(cfg Config) (j *switching.Journal, driven bool) {
	j, err := switching.Read(cfg.Layout.SwitchJournal())
	if err != nil || !j.PastCheck() {
		return nil, false
	}
	return j, switching.DriverOf(cfg.procs(), j.Driver).Runs()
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
	if cfg.Err == nil {
		cfg.Err = devNull{}
	}
	j, driven := switchUnder(cfg)
	switch {
	case j == nil:
		return false, "", nil
	case driven:
		return false, "", &drivenError{j.To, j.Stage}
	}
	if err := notAnotherInstalls(ctx, cfg, toInstallApart); err != nil {
		return false, "", err
	}
	runs, err = settle(ctx, cfg, j, false)
	return err == nil, runs, err
}

// runningShare is the part of the wait for a keeper that one which runs
// already has to take a switch up that was just handed to it: 5 seconds.
const runningShare = 24

// settle waits for the end of the switch j. Once nothing drives it, it starts
// the system service, whose keeper settles it. runs is the version that runs
// now where the switch was finished and bin/nestbox names another than this
// one. purge does not wait longer for a driver than for a keeper that is to
// take the switch up.
func settle(ctx context.Context, cfg Config, j *switching.Journal, purge bool) (runs string, err error) {
	lay := cfg.Layout
	take, work := cfg.SettleWait, cfg.StageWait
	if take <= 0 {
		take = settleWait
	}
	if work <= 0 {
		work = stageWait
	}
	started := false
	notSettled := func(why string) error {
		if err := ctx.Err(); err != nil {
			return err // Ctrl+C ended the command that was running, too
		}
		if started {
			why += "; nestbox's system service runs now"
		}
		return logx.Code(fmt.Errorf("%w (to %s, %s): %s; see %s", ErrNotSettled, j.To, j.Stage, why, textfmt.HomePath(lay.KeeperLog(), lay.Home)), "not_settled")
	}
	rc := clock.Real() // it waits for another process
	began := rc.Now()
	last, since := began, began // when a driver was seen last, and since when the stage is the same
	// again is when a system service that ran already is started again: its
	// keeper looks for a switch only when it starts.
	var again time.Time
	for told := false; ; {
		now, err := switching.Read(lay.SwitchJournal())
		at := rc.Now()
		switch {
		case err != nil: // damaged, which a keeper sets aside, or not readable now
		case !now.Under():
			if v := releases.VersionAt(lay.Bin()); now != nil && now.Ended() && now.Result.Outcome == switching.OutcomeDone && v != "" && v != cfg.Version {
				return v, nil
			}
			return "", nil
		default:
			if now.Stage != j.Stage {
				since = at
			}
			j = now
			if switching.DriverOf(cfg.procs(), now.Driver).Runs() {
				last, again = at, time.Time{} // this keeper has taken it up
				if !told && !started {
					fmt.Fprintf(cfg.Err, "Waiting for the switch to %s to end.\n", j.To)
				}
				told = true
				break
			}
			if !started {
				fmt.Fprintf(cfg.Err, "Settling the switch to %s that was cut off.\n", j.To)
				ran, _ := cfg.Platform.Running(ctx)
				if err := startForSwitch(ctx, cfg); err != nil {
					return "", notSettled("the system service did not start: " + err.Error())
				}
				started, last = true, at
				if ran && !cfg.insideService() {
					again = at.Add(take / runningShare)
				}
			}
			if !again.IsZero() && !at.Before(again) {
				again = time.Time{}
				if err := cfg.Platform.Restart(ctx); err != nil {
					started = false // whether it runs is not known
					return "", notSettled("the system service did not start again: " + err.Error())
				}
				last = rc.Now()
			}
		}
		switch {
		case purge && at.Sub(began) >= take:
			return "", notSettled("it did not end within " + seconds(take))
		case at.Sub(last) >= take:
			return "", notSettled("no keeper took it up within " + seconds(take))
		case at.Sub(since) >= work && last.Equal(at):
			return "", notSettled("it did not get on within " + seconds(work))
		}
		if err := clock.Sleep(ctx, rc, settlePoll); err != nil {
			return "", err
		}
	}
}

// startForSwitch starts the system service by its definition, or by a new one
// where there is none.
func startForSwitch(ctx context.Context, cfg Config) error {
	err := cfg.Platform.Start(ctx)
	if errors.Is(err, sysservice.ErrNotDefined) {
		return cfg.Platform.Install(ctx, (&state{cfg: cfg}).systemServiceSpec())
	}
	return err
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

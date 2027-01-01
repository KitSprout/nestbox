package hostswitch

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/setup/outcome"
	"nestbox/internal/setup/program"
	"nestbox/internal/switchlog"
)

// An update that waits for idle folders can do so for days, driven by the keeper. An
// install beside it takes its place: the keeper takes the install's switch as any
// other, and the journal of the one before is replaced. Until the keeper has taken it,
// the one that waits has to stay as it was, and its keeper may go on with it at any
// time. So its journal gives way only while the keeper is asked, or right before a
// restart that brings another keeper (putOver), and comes back whenever that did not
// succeed (giveBack). Where this process sees to the switch itself, it stands until
// that keeper has ended (drive).
//
// While it gives way its file lies beside the journal (aside), so that it can be put
// back on a full disk too, and by the next install where this one was killed.

// waiting is the switch whose place this install takes.
type waiting struct{ j *switchlog.Journal }

// errMoved: the switch that waited is another one by now, or goes on.
var errMoved = errors.New("the switch that waited for idle folders waits no longer")

// movedTries is how often the look at the host begins anew for that, and how often the
// keeper is asked again that had only written its journal meanwhile.
const movedTries = 3

// aside is where the journal of a switch that waits lies while it gives way.
func (st *Change) aside() string { return st.Cfg.Layout.SwitchJournal() + ".waiting" }

// stillWaits reads the switch that waits once more; errMoved where it does not.
func (st *Change) stillWaits() error {
	j, err := switchlog.Read(st.Cfg.Layout.SwitchJournal())
	if err != nil {
		return errors.Join(errMoved, err)
	}
	if j == nil || j.ID != st.over.j.ID || !j.WaitsIdle() || !st.driven(j) {
		return errMoved
	}
	st.over = &waiting{j: j}
	return nil
}

// putOver puts the journal of j in the place of the one that waits, for a keeper to
// read. The program is placed again where a sweep took it, since only a journal names
// it.
func (st *Change) putOver(ctx context.Context, j *switchlog.Journal) error {
	release, err := st.LockTarget(ctx)
	if err != nil {
		return err
	}
	defer release()
	if now, err := switchlog.Read(st.Cfg.Layout.SwitchJournal()); err == nil && now != nil && now.ID == j.ID {
		return nil // nobody has read it yet
	}
	if err := st.stillWaits(); err != nil {
		return err
	}
	if !FileExists(st.Cfg.Layout.NestboxExe(j.To)) {
		if err := st.Program().Place(); err != nil {
			return err
		}
	}
	_ = os.Remove(st.aside())
	if err := program.LinkOrCopy(st.Cfg.Layout.SwitchJournal(), st.aside(), layout.FileMode); err != nil {
		return err
	}
	if err := st.record(j); err != nil {
		_ = os.Remove(st.aside())
		return err
	}
	return nil
}

// giveBack puts the journal of the switch that waits back, if that of j, which nobody
// took, still stands in its place.
func (st *Change) giveBack(j *switchlog.Journal) {
	path := st.Cfg.Layout.SwitchJournal()
	if now, err := switchlog.Read(path); err != nil || now == nil || now.ID != j.ID || now.Driver != nil || now.Result != nil {
		_ = os.Remove(st.aside())
		return // the keeper has put it back, or has taken j
	}
	if err := os.Rename(st.aside(), path); err != nil {
		st.Cfg.Log.WarnErr("switch.journal", logx.Code(err, switchlog.CodeNotRecorded), "the journal of the switch that waits for idle folders could not be put back")
		return
	}
	fsx.SyncDir(filepath.Dir(path))
}

// tookOver waits a moment, after a request without an answer, for the keeper to take
// the switch j. Else the switch that waits has its journal again; errMoved where that
// went on meanwhile.
func (st *Change) tookOver(ctx context.Context, j *switchlog.Journal) (bool, error) {
	mine := func(now *switchlog.Journal) bool { return now != nil && now.ID == j.ID }
	now, _, err := st.untilTaken(ctx, j, takenWait)
	switch {
	case err != nil:
		return false, err
	case mine(now) && (now.Driver != nil || now.Result != nil):
		_ = os.Remove(st.aside())
		return true, nil
	case mine(now):
		st.giveBack(j)
		return false, nil
	}
	_ = os.Remove(st.aside()) // its keeper wrote it again
	return false, st.stillWaits()
}

// settleAside puts the journal of a switch that waits back which an install that was
// killed had put aside for its own, while its keeper runs on. One that is asking now
// has a moment to end that. again: the journal is to be read anew.
func (st *Change) settleAside(ctx context.Context, j *switchlog.Journal) (again bool, err error) {
	w, err := switchlog.Read(st.aside())
	if err != nil || w == nil {
		return false, nil
	}
	if j.UnderWay() && j.Driver == nil && j.ID != w.ID && w.WaitsIdle() && st.driven(w) {
		_, changed, err := st.untilTaken(ctx, j, takenWait)
		if err != nil || changed {
			return changed, err
		}
		path := st.Cfg.Layout.SwitchJournal()
		if err := os.Rename(st.aside(), path); err != nil {
			return false, err
		}
		fsx.SyncDir(filepath.Dir(path))
		st.putBefore(j.To)
		return true, nil
	}
	_ = os.Remove(st.aside())
	return false, nil
}

// stays is a failure of drive before the journal of j was written. That of a switch
// that waits stands as it was: its keeper goes on with it, and so does the one that
// starts where that had ended. Else back does what follows.
func (st *Change) stays(ctx context.Context, j *switchlog.Journal, code string, cause error, back func() error) error {
	if st.over == nil {
		return back()
	}
	if ctx.Err() != nil {
		code, cause = switchlog.CodeCutOff, errors.New("install was interrupted")
	}
	st.putBefore(j.To)
	e := &outcome.SwitchError{From: j.From, To: j.To, Stage: j.Stage, Code: cmp.Or(code, switchlog.CodeCutOff), Reason: cause.Error(),
		Log: st.Cfg.Layout.InstallLog(), Err: cause}
	if st.stopsYet != nil || !st.Runs() {
		if err := st.startWasUp(ctx); err != nil {
			e.Reason = joinReason(e.Reason, fmt.Errorf("the system service could not be started again: %w", err))
		}
	}
	e.Runs = st.Runs()
	return e
}

// madeWay says, once the keeper of the switch that waited has ended, whether that is
// still the last one: errMoved where it had ended before, or where another install was
// faster. Nestbox is stopped then, and the new look starts it again.
func (st *Change) madeWay() error {
	now, err := switchlog.Read(st.Cfg.Layout.SwitchJournal())
	if err != nil || now == nil || now.ID != st.over.j.ID || now.Result != nil || st.driven(now) {
		st.leftDown = true
		return errMoved
	}
	return nil
}

// movedOr is errMoved where err is that, by which the look at the host begins anew, and
// err itself where it is a refusal; else otherwise.
func (st *Change) movedOr(err, otherwise error) error {
	if sw := (*outcome.SwitchError)(nil); errors.Is(err, errMoved) || errors.As(err, &sw) {
		return err
	}
	return otherwise
}

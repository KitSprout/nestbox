package hostswitch

import (
	"context"
	"errors"
	"fmt"
	"reflect"

	"nestbox/internal/logx"
	"nestbox/internal/placing"
	"nestbox/internal/releases"
	"nestbox/internal/setup/config"
	"nestbox/internal/setup/goback"
	"nestbox/internal/setup/outcome"
	"nestbox/internal/switchlog"
)

// An install of an earlier version than the one in place goes back to it (goback): with
// the stored data as it is where that version reads it, else with the newest saved copy
// that it reads in the data's place. What is lost by it, which extensions rest and that
// nestbox's tools go from the sessions opened by hand is asked about once, before
// anything has changed.

// goingBack is the way that this install goes back, once it was found and said yes to.
type goingBack struct {
	inPlace  string
	way      *goback.Way
	resting  []switchlog.Extension
	handsOff bool // nestbox's plugin goes from the sessions opened by hand
}

// same says that nothing of what was asked about differs; how long ago the copy was made
// does by itself.
func (b *goingBack) same(o *goingBack) bool {
	return b != nil && o != nil && b.inPlace == o.inPlace && b.handsOff == o.handsOff && reflect.DeepEqual(b.way, o.way) && reflect.DeepEqual(b.resting, o.resting)
}

// earlier says whether this install goes back from the version inPlace.
func (st *Change) earlier(inPlace string) bool {
	return otherVersion(st.Cfg.Version, inPlace) && releases.Compare(st.Cfg.Version, inPlace) < 0
}

// findEarlier finds the release of a version before the one in place, and refuses it
// before it is fetched where there is no way back to it.
func (st *Change) findEarlier(ctx context.Context, t *published, inPlace string) error {
	list, err := t.host.Src.List(ctx)
	if err != nil && !errors.Is(err, releases.ErrNoRelease) {
		return st.refusal(switchlog.StageFetch, CodeFetchFailed, fmt.Errorf("the releases could not be read: %w", err))
	}
	for _, r := range list {
		if r.Version != st.Cfg.Version || !r.Described() {
			continue
		}
		c, err := t.host.Src.Read(ctx, r)
		if err != nil {
			return st.notFetched(releases.Contents{Release: r}, err)
		}
		t.fetch, t.info = append(t.fetch, c), *c.Info
		_, err = st.wayBack(ctx, *c.Info, inPlace, t.known(ctx, list))
		return err
	}
	return st.noSuchVersion(ctx, t.host.Src)
}

// known reads what the releases of list say of themselves, for a refusal to name those
// that read the data; one that cannot be read now is not named.
func (t *published) known(ctx context.Context, list []releases.Release) func() []releases.Info {
	return func() []releases.Info {
		var out []releases.Info
		for _, r := range list {
			if !r.Described() {
				continue
			}
			if c, err := t.host.Src.Read(ctx, r); err == nil {
				out = append(out, *c.Info)
			}
		}
		return out
	}
}

// wayBack finds the way from inPlace back to the version to; known gives the releases that
// a refusal names, nil for none.
func (st *Change) wayBack(ctx context.Context, to releases.Info, inPlace string, known func() []releases.Info) (*goback.Way, error) {
	var in goback.In
	if st.Cfg.Back != nil {
		var err error
		in, err = st.Cfg.Back(ctx)
		if unread := (*config.ExtensionsUnread)(nil); errors.As(err, &unread) {
			if !st.saidUnread {
				fmt.Fprintf(st.Warn, "Which extensions and which Claude Code are in use now is not known: %v.\n", unread.Err)
			}
			st.saidUnread = true
		} else if err != nil {
			return nil, st.refusal(switchlog.StageCheck, "", fmt.Errorf("the forms of the stored data cannot be read: %w", err))
		}
	}
	in.From, in.To = inPlace, to
	way, err := goback.Find(in)
	no := (*goback.RefusedError)(nil)
	if errors.As(err, &no) && no.Code == goback.CodeDataTooNew {
		// The version in place need not read the data itself.
		if in.From = st.dataOf(ctx, inPlace); known != nil {
			in.Releases = known()
		}
		if way, err = goback.Find(in); in.From != inPlace && errors.As(err, &no) {
			return nil, st.refusal(switchlog.StageCheck, no.Code, fmt.Errorf("%w. %s", no, st.WaysOut(in.From, false)))
		}
	}
	if errors.As(err, &no) {
		return nil, st.refusal(switchlog.StageCheck, no.Code, no)
	}
	return way, err
}

// checkBack is checkHost for a version before inPlace. It asks before anything is lost or
// rests; the user is not asked again for what was said yes to.
func (st *Change) checkBack(ctx context.Context, inPlace string) (kind string, err error) {
	way, err := st.wayBack(ctx, st.GoesTo(), inPlace, nil)
	if err != nil {
		return "", err
	}
	rests, err := st.checkExtensions(ctx, way.Check)
	if err != nil {
		return "", err
	}
	hand := st.HandPlugin()
	if st.HandUnread != nil {
		st.Cfg.Log.WarnErr("install.hand_plugin", logx.Code(st.HandUnread, "settings_unreadable"), "it is not known whether nestbox's tools are in the sessions opened by hand")
	}
	q, asks := way.Question(goback.Asked{Resting: st.Report.Extensions, ByHand: hand.On(), Now: st.Cfg.Clock.Now()})
	back := &goingBack{inPlace: inPlace, way: way, resting: st.Report.Extensions, handsOff: q.HandsOff}
	if asks {
		if way.Copy != nil {
			st.Report.CopyAt = way.Copy.List.At.Time
		}
		if err := st.agrees(ctx, back, q); err != nil {
			return "", err
		}
	} else {
		st.nameResting(rests)
	}
	st.back = back
	if way.Copy != nil {
		return switchlog.KindRestore, nil
	}
	return switchlog.KindRolling, nil
}

// sameWay says, with the versions locked, whether the way back is still the one that was
// looked at, and asked about where something is lost: errAimed where another version came
// into place or anything of it changed meanwhile, so that all is looked at anew.
func (st *Change) sameWay(ctx context.Context) error {
	if st.back == nil {
		return nil
	}
	if st.Standing().Version != st.back.inPlace {
		return errAimed
	}
	way, err := st.wayBack(ctx, st.GoesTo(), st.back.inPlace, nil)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(way, st.back.way) {
		return errAimed
	}
	return nil
}

// GoesTo is what the version that this install brings says of itself.
func (st *Change) GoesTo() releases.Info {
	switch {
	case st.Target != nil:
		return st.Target.info
	case st.Cfg.Declares != nil:
		return st.Cfg.Declares()
	}
	return releases.Info{Version: st.Cfg.Version}
}

// WaysOut are the ways out of a database that the version by wrote and this install's
// version does not read. alone: only the form of the database stands against it, so that
// it can be moved away.
func (st *Change) WaysOut(by string, alone bool) string {
	n := goback.Newer{By: by, Running: st.Cfg.Version, Newest: !st.Cfg.Update, Platform: st.Cfg.Platform.Supervised()}
	if t := st.Target; t != nil && n.Newest { // nor where an update would bring this very release
		list, err := t.host.Src.List(context.Background())
		n.Newest = err != nil || len(list) == 0 || list[0].Version != st.Cfg.Version
	}
	if in, err := st.quietBack(); err == nil {
		in.From, in.To = by, st.GoesTo()
		way, err := goback.Find(in)
		n.Kept = err == nil && way.Copy != nil
	}
	if alone {
		n.Database = st.Tilde(st.Cfg.Layout.DB())
	}
	return n.WaysOut()
}

// quietBack is what a way back goes by on this host, without a word on what cannot be read.
func (st *Change) quietBack() (goback.In, error) {
	if st.Cfg.Back == nil {
		return goback.In{}, nil
	}
	in, err := st.Cfg.Back(context.Background())
	if errors.As(err, new(*config.ExtensionsUnread)) {
		err = nil
	}
	return in, err
}

// agrees asks q. The error is that of an install which goes no further: the user said no,
// or there is nobody to ask.
func (st *Change) agrees(ctx context.Context, back *goingBack, q goback.Question) error {
	if back.same(st.agreed) {
		return nil
	}
	fmt.Fprint(st.Out, q.Says)
	if !st.Cfg.Terminal {
		return &outcome.Unconfirmed{From: back.inPlace, To: st.Cfg.Version, Says: q.Says}
	}
	yes, err := st.Confirm(ctx, "\n"+q.Asks)
	switch {
	case err != nil:
		return err
	case !yes:
		return st.cancelled(switchlog.StageCheck)
	}
	st.agreed = back
	return nil
}

// checkExtensions has the version that this install brings check the installed extensions,
// those of versions at them where that is not nil, and puts those that will rest into the
// report.
func (st *Change) checkExtensions(ctx context.Context, versions map[string]string) ([]placing.Resting, error) {
	if st.Cfg.CheckExtensions == nil {
		return nil, nil
	}
	rests, err := st.Cfg.CheckExtensions(ctx, st.Cfg.Self, versions)
	if unread := (*config.ExtensionsUnread)(nil); errors.As(err, &unread) {
		fmt.Fprintf(st.Warn, "Which installed extensions will rest on nestbox %s is not known: %v.\n", st.Cfg.Version, unread.Err)
	} else if err != nil {
		return nil, st.refusal(switchlog.StageCheck, "", fmt.Errorf("the installed extensions cannot be checked: %w", err))
	}
	st.Report.Extensions = nil
	for _, x := range rests {
		st.Report.Extensions = append(st.Report.Extensions, x.Extension)
	}
	return rests, nil
}

// nameResting says which extensions will rest, and what brings each back.
func (st *Change) nameResting(rests []placing.Resting) {
	for _, x := range rests {
		fmt.Fprintln(st.Warn, x.Line(st.Cfg.Version))
	}
}

// restore puts the saved copy that the switch j names in the place of the stored data.
// Until the first file of it is moved the version before can go on; from then on there is
// no way but on (onwards).
func (st *Change) restore(ctx context.Context, j *switchlog.Journal) error {
	l, err := switchlog.ReadList(st.Cfg.Layout.BackupSet(j.Set))
	if err == nil && l == nil {
		err = errors.New("the saved copy of the data is not there any more")
	}
	if err != nil {
		return st.GoBack(ctx, j, switchlog.CodeConvertFailed, err)
	}
	if err := st.nextStage(ctx, j, switchlog.StageConvert); err != nil {
		return st.GoBack(ctx, j, switchlog.CodeNotRecorded, err)
	}
	ctx = context.WithoutCancel(ctx)
	if err := st.putBack(ctx, j); err != nil {
		return st.onwards(ctx, j, switchlog.CodeConvertFailed, err)
	}
	if err := st.nextStage(ctx, j, switchlog.StageKeeper); err != nil {
		return st.onwards(ctx, j, switchlog.CodeNotRecorded, err)
	}
	return nil
}

// onwards leaves the switch j, whose copy of the data was put back in whole or in part, to
// the keeper that starts and to the next install: the version before reads that data no
// more, so the journal gets no result.
func (st *Change) onwards(ctx context.Context, j *switchlog.Journal, code string, cause error) error {
	st.Cfg.Log.Error("switch.back", logx.Code(cause, code), "going back could not be ended; the keeper goes on with it", "stage", j.Stage)
	left := j.Clone()
	left.Driver = nil
	if err := st.record(left); err != nil {
		// This process ends, so a keeper takes it up all the same.
		st.Cfg.Log.WarnErr("switch.journal", logx.Code(err, switchlog.CodeNotRecorded), "the switch could not be handed on in the journal")
	}
	e := &outcome.SwitchError{From: j.From, To: j.To, Stage: j.Stage, Code: code, Reason: cause.Error(), Onwards: true,
		Log: st.Cfg.Layout.InstallLog(), Err: cause}
	if st.WasUp && readsJournal(st.Standing().Version) {
		e.Reason = joinReason(e.Reason, st.startWasUp(context.WithoutCancel(ctx)))
	}
	e.Runs = st.Runs()
	return e
}

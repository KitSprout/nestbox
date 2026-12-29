package setup

import (
	"context"
	"errors"
	"fmt"
	"reflect"

	"nestbox/internal/logx"
	"nestbox/internal/placing"
	"nestbox/internal/releases"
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
func (st *state) earlier(inPlace string) bool {
	return otherVersion(st.cfg.Version, inPlace) && releases.Compare(st.cfg.Version, inPlace) < 0
}

// findEarlier finds the release of a version before the one in place, and refuses it
// before it is fetched where there is no way back to it.
func (st *state) findEarlier(ctx context.Context, t *published, inPlace string) error {
	list, err := t.host.Src.List(ctx)
	if err != nil && !errors.Is(err, releases.ErrNoRelease) {
		return st.refusal(switchlog.StageFetch, codeFetchFailed, fmt.Errorf("the releases could not be read: %w", err))
	}
	for _, r := range list {
		if r.Version != st.cfg.Version || !r.Described() {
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
func (st *state) wayBack(ctx context.Context, to releases.Info, inPlace string, known func() []releases.Info) (*goback.Way, error) {
	var in goback.In
	if st.cfg.Back != nil {
		var err error
		in, err = st.cfg.Back(ctx)
		if unread := (*ExtensionsUnread)(nil); errors.As(err, &unread) {
			if !st.saidUnread {
				fmt.Fprintf(st.warn, "Which extensions and which Claude Code are in use now is not known: %v.\n", unread.Err)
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
			return nil, st.refusal(switchlog.StageCheck, no.Code, fmt.Errorf("%w. %s", no, st.waysOut(in.From, false)))
		}
	}
	if errors.As(err, &no) {
		return nil, st.refusal(switchlog.StageCheck, no.Code, no)
	}
	return way, err
}

// checkBack is checkHost for a version before inPlace. It asks before anything is lost or
// rests; the user is not asked again for what was said yes to.
func (st *state) checkBack(ctx context.Context, inPlace string) (kind string, err error) {
	way, err := st.wayBack(ctx, st.goesTo(), inPlace, nil)
	if err != nil {
		return "", err
	}
	rests, err := st.checkExtensions(ctx, way.Check)
	if err != nil {
		return "", err
	}
	hand := st.handPlugin()
	if st.handUnread != nil {
		st.cfg.Log.WarnErr("install.hand_plugin", logx.Code(st.handUnread, "settings_unreadable"), "it is not known whether nestbox's tools are in the sessions opened by hand")
	}
	q, asks := way.Question(goback.Asked{Resting: st.report.Extensions, ByHand: hand.On(), Now: st.cfg.Clock.Now()})
	back := &goingBack{inPlace: inPlace, way: way, resting: st.report.Extensions, handsOff: q.HandsOff}
	if asks {
		if way.Copy != nil {
			st.report.CopyAt = way.Copy.List.At.Time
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
func (st *state) sameWay(ctx context.Context) error {
	if st.back == nil {
		return nil
	}
	if st.standing().version != st.back.inPlace {
		return errAimed
	}
	way, err := st.wayBack(ctx, st.goesTo(), st.back.inPlace, nil)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(way, st.back.way) {
		return errAimed
	}
	return nil
}

// goesTo is what the version that this install brings says of itself.
func (st *state) goesTo() releases.Info {
	switch {
	case st.target != nil:
		return st.target.info
	case st.cfg.Declares != nil:
		return st.cfg.Declares()
	}
	return releases.Info{Version: st.cfg.Version}
}

// waysOut are the ways out of a database that the version by wrote and this install's
// version does not read. alone: only the form of the database stands against it, so that
// it can be moved away.
func (st *state) waysOut(by string, alone bool) string {
	n := goback.Newer{By: by, Running: st.cfg.Version, Newest: !st.cfg.Update, Platform: st.cfg.Platform.Supervised()}
	if t := st.target; t != nil && n.Newest { // nor where an update would bring this very release
		list, err := t.host.Src.List(context.Background())
		n.Newest = err != nil || len(list) == 0 || list[0].Version != st.cfg.Version
	}
	if in, err := st.quietBack(); err == nil {
		in.From, in.To = by, st.goesTo()
		way, err := goback.Find(in)
		n.Kept = err == nil && way.Copy != nil
	}
	if alone {
		n.Database = st.tilde(st.cfg.Layout.DB())
	}
	return n.WaysOut()
}

// quietBack is what a way back goes by on this host, without a word on what cannot be read.
func (st *state) quietBack() (goback.In, error) {
	if st.cfg.Back == nil {
		return goback.In{}, nil
	}
	in, err := st.cfg.Back(context.Background())
	if errors.As(err, new(*ExtensionsUnread)) {
		err = nil
	}
	return in, err
}

// agrees asks q. The error is that of an install which goes no further: the user said no,
// or there is nobody to ask.
func (st *state) agrees(ctx context.Context, back *goingBack, q goback.Question) error {
	if back.same(st.agreed) {
		return nil
	}
	fmt.Fprint(st.out, q.Says)
	if !st.cfg.Terminal {
		return &outcome.Unconfirmed{From: back.inPlace, To: st.cfg.Version, Says: q.Says}
	}
	yes, err := st.confirm(ctx, "\n"+q.Asks)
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
func (st *state) checkExtensions(ctx context.Context, versions map[string]string) ([]placing.Resting, error) {
	if st.cfg.CheckExtensions == nil {
		return nil, nil
	}
	rests, err := st.cfg.CheckExtensions(ctx, st.cfg.Self, versions)
	if unread := (*ExtensionsUnread)(nil); errors.As(err, &unread) {
		fmt.Fprintf(st.warn, "Which installed extensions will rest on nestbox %s is not known: %v.\n", st.cfg.Version, unread.Err)
	} else if err != nil {
		return nil, st.refusal(switchlog.StageCheck, "", fmt.Errorf("the installed extensions cannot be checked: %w", err))
	}
	st.report.Extensions = nil
	for _, x := range rests {
		st.report.Extensions = append(st.report.Extensions, x.Extension)
	}
	return rests, nil
}

// nameResting says which extensions will rest, and what brings each back.
func (st *state) nameResting(rests []placing.Resting) {
	for _, x := range rests {
		fmt.Fprintln(st.warn, x.Line(st.cfg.Version))
	}
}

// restore puts the saved copy that the switch j names in the place of the stored data.
// Until the first file of it is moved the version before can go on; from then on there is
// no way but on (onwards).
func (st *state) restore(ctx context.Context, j *switchlog.Journal) error {
	l, err := switchlog.ReadList(st.cfg.Layout.BackupSet(j.Set))
	if err == nil && l == nil {
		err = errors.New("the saved copy of the data is not there any more")
	}
	if err != nil {
		return st.goBack(ctx, j, switchlog.CodeConvertFailed, err)
	}
	if err := st.nextStage(ctx, j, switchlog.StageConvert); err != nil {
		return st.goBack(ctx, j, switchlog.CodeNotRecorded, err)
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
func (st *state) onwards(ctx context.Context, j *switchlog.Journal, code string, cause error) error {
	st.cfg.Log.Error("switch.back", logx.Code(cause, code), "going back could not be ended; the keeper goes on with it", "stage", j.Stage)
	left := j.Clone()
	left.Driver = nil
	if err := st.record(left); err != nil {
		// This process ends, so a keeper takes it up all the same.
		st.cfg.Log.WarnErr("switch.journal", logx.Code(err, switchlog.CodeNotRecorded), "the switch could not be handed on in the journal")
	}
	e := &outcome.SwitchError{From: j.From, To: j.To, Stage: j.Stage, Code: code, Reason: cause.Error(), Onwards: true,
		Log: st.cfg.Layout.InstallLog(), Err: cause}
	if st.wasUp && readsJournal(st.standing().version) {
		e.Reason = joinReason(e.Reason, st.startWasUp(context.WithoutCancel(ctx)))
	}
	e.Runs = st.runs()
	return e
}

package setup

import (
	"context"
	"errors"
	"fmt"

	"nestbox/internal/ccsettings"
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
	way      *goback.Way
	handsOff bool // nestbox's plugin goes from the sessions opened by hand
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
		if in, err = st.cfg.Back(ctx); err != nil {
			return nil, st.refusal(switchlog.StageCheck, "", fmt.Errorf("the forms of the stored data cannot be read: %w", err))
		}
	}
	in.From, in.To = inPlace, to
	way, err := goback.Find(in)
	no := (*goback.RefusedError)(nil)
	if errors.As(err, &no) && no.Code == goback.CodeDataTooNew && known != nil {
		in.Releases = known()
		way, err = goback.Find(in)
	}
	if errors.As(err, &no) {
		return nil, st.refusal(switchlog.StageCheck, no.Code, no)
	}
	return way, err
}

// checkBack is checkHost for a version before inPlace. It asks before anything is lost or
// rests; the user is not asked again for what was said yes to.
func (st *state) checkBack(ctx context.Context, inPlace string) (kind string, err error) {
	to := releases.Info{Version: st.cfg.Version}
	switch {
	case st.target != nil:
		to = st.target.info
	case st.cfg.Declares != nil:
		to = st.cfg.Declares()
	}
	way, err := st.wayBack(ctx, to, inPlace, nil)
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
	if asks {
		if way.Copy != nil {
			st.report.CopyAt = way.Copy.List.At.Time
		}
		if err := st.agrees(ctx, q); err != nil {
			return "", err
		}
	} else {
		st.nameResting(rests)
	}
	st.back = &goingBack{way: way, handsOff: q.HandsOff}
	if way.Copy != nil {
		return switchlog.KindRestore, nil
	}
	return switchlog.KindRolling, nil
}

// agrees asks q. The error is that of an install which goes no further: the user said no,
// or there is nobody to ask.
func (st *state) agrees(ctx context.Context, q goback.Question) error {
	if q.Says == st.agreed {
		return nil
	}
	fmt.Fprint(st.out, q.Says)
	if !st.cfg.Terminal {
		return &outcome.Unconfirmed{From: st.report.From, To: st.cfg.Version}
	}
	yes, err := st.confirm(ctx, "\n"+q.Asks)
	switch {
	case err != nil:
		return err
	case !yes:
		return st.cancelled(switchlog.StageCheck)
	}
	st.agreed = q.Says
	return nil
}

// handsOff takes this install's plugin out of the sessions opened by hand, which the
// version gone back to neither loads nor can take out. It gives what puts it back as it
// was, for a switch that does not come about. A failure is told and holds up nothing.
func (st *state) handsOff(ctx context.Context) (undo func()) {
	undo = func() {}
	if st.back == nil || !st.back.handsOff {
		return undo
	}
	was := st.handPlugin()
	if !was.On() {
		return undo
	}
	ctx = context.WithoutCancel(ctx) // half of it would stay in the user's settings
	if err := st.changeHandPlugin(ctx, st.newestClaude(), was.Turned(false)); err != nil {
		fmt.Fprintf(st.warn, "warning: nestbox's tools stay in sessions opened by hand: %v; run 'claude plugin marketplace remove %s' to remove them\n", err, ccsettings.HandMarket)
	}
	return func() {
		err := st.changeHandPlugin(ctx, st.newestClaude(), was)
		if err == nil {
			err = was.Restore(ctx, st.cfg.Clock, st.cfg.Log, st.cfg.Layout.UserSettings())
		}
		if err != nil {
			fmt.Fprintf(st.warn, "warning: nestbox's tools could not be put back into sessions opened by hand: %v; run 'nestbox settings set plugin.by_hand on' to turn them on\n", err)
		}
	}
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
// no way but on, which the next install and every keeper that starts take.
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
	code := switchlog.CodeConvertFailed
	if err = st.putBack(ctx, j); err == nil {
		code, err = switchlog.CodeNotRecorded, st.nextStage(ctx, j, switchlog.StageKeeper)
	}
	if err != nil {
		st.cfg.Log.Error("switch.back", logx.Code(err, code), "the saved copy could not be put back whole")
		return &outcome.SwitchError{From: j.From, To: j.To, Stage: j.Stage, Code: code, Reason: err.Error(), Half: true,
			Log: st.cfg.Layout.InstallLog(), Err: err}
	}
	return nil
}

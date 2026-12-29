package hostswitch

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"syscall"

	"nestbox/internal/fsx"
	"nestbox/internal/logx"
	"nestbox/internal/placing"
	"nestbox/internal/releases"
	"nestbox/internal/releases/choice"
	"nestbox/internal/setup/config"
	"nestbox/internal/setup/outcome"
	"nestbox/internal/switchlog"
)

// `nestbox install --version` installs a published release and not the program that
// runs. Where a version is in place, this process fetches the release, and the switch to
// it is driven as one to the running program is (switch.go). What is left is done by that
// program's own install, which takes the place of this process: all of it where nothing
// was in place or that very version was, the other steps after a switch.

// AfterSince is the first version whose install takes up what the one before it did.
const AfterSince = "0.5.0"

// errAimed: the version in place is another one than the release was chosen for.
var errAimed = errors.New("another version of nestbox was put in place meanwhile")

// Codes of a release that cannot be installed, beside those by which a release is refused.
const (
	codePlatform    = "platform"
	CodeFetchFailed = "fetch_failed"
)

// published is the release that this install brings, once it is chosen.
type published struct {
	fetch []releases.Contents // those that convert the data on the way, in order, then the release
	byWay []string
	host  placing.Host
	info  releases.Info // of the release itself
	from  string        // the version in place that it was chosen for
}

// PlatformUpdates is the stop where the platform brings nestbox's versions.
func (st *Change) PlatformUpdates() error {
	if st.Cfg.Target == "" || !st.Cfg.Platform.Supervised() {
		return nil
	}
	return &outcome.Stop{Code: codePlatform, Detail: "the platform updates nestbox on this host",
		Text: "The platform updates nestbox on this host, so 'nestbox install --version' does not; nothing was changed."}
}

// Aim makes the release that was asked for the target of this install and fetches it.
// *outcome.Own says that the install of another program goes on from here.
func (st *Change) Aim(ctx context.Context) error {
	if st.Cfg.Update && st.Cfg.Target == "" {
		if err := st.aimNewest(ctx); err != nil {
			return st.orCancelled(ctx, err)
		}
	}
	want := st.Cfg.Target
	if want == "" || want == st.Program0 {
		return nil // the running program is that version
	}
	st.Target = nil
	at := st.Standing()
	st.Report.From, st.Report.Version, st.Cfg.Version = at.Version, want, want
	if st.Cfg.ReadExe == nil {
		st.Cfg.ReadExe = placing.ReadExe
	}
	inPlace := st.dataOf(ctx, at.Version)
	if inPlace != at.Version && releases.ValidVersion(want) && releases.Compare(want, inPlace) <= 0 {
		inPlace = "" // the data is of that version already, or of a later one
	}
	if forms, err := st.forms0From(ctx); err == nil && forms.State == config.DataTooNew && forms.By == "" {
		inPlace = "" // nor is it known whose data it is
	}
	switch {
	case at.Version == want:
		if says, err := st.Cfg.ReadExe(ctx, st.Cfg.Clock, at.link); err == nil && says.Version == want {
			return &outcome.Own{Exe: at.link}
		}
		inPlace = "" // its program is damaged or gone: it is fetched, whatever is in place
	}
	src, err := st.Cfg.Releases()
	if err != nil {
		return st.refusal(switchlog.StageFetch, logx.CodeOf(err), err)
	}
	set := &published{from: at.Version, host: placing.Host{Src: src, Layout: st.Cfg.Layout, Clock: st.Cfg.Clock, ReadExe: st.Cfg.ReadExe}}
	find, back := st.find, st.earlier(at.Version)
	if back {
		find, inPlace = st.findEarlier, at.Version
	}
	if err := find(ctx, set, inPlace); err != nil {
		return st.orCancelled(ctx, err)
	}
	set.info = *set.fetch[len(set.fetch)-1].Info
	st.Cfg.Forms = func(ctx context.Context) (config.DataForms, error) { return st.Cfg.FormsFor(ctx, set.info.Reads) }
	if forms, err := st.Cfg.Forms(ctx); err == nil && !back && at.Version != want && !st.unsettled() && forms.State == config.DataTooNew {
		st.Target = set // of which the ways out tell
		return st.RefuseNewer(forms)
	}
	if err := st.room(ctx, set); err != nil {
		return st.orCancelled(ctx, err)
	}
	if at.Version == want {
		if err := st.mend(ctx, set); err != nil {
			return st.orCancelled(ctx, err)
		}
		return &outcome.Own{Exe: at.link}
	}
	if err := st.fetchAll(ctx, set); err != nil || st.All.Pressed() {
		return st.orCancelled(ctx, err)
	}
	exe := st.Cfg.Layout.NestboxExe(want)
	// Without a system service that program switches the host itself, but it does not know
	// by way of which releases, and an earlier one not how the data goes back.
	if at.link == "" || !st.Registered() && len(set.byWay) == 0 && !back {
		return &outcome.Own{Exe: exe}
	}
	st.Target = set
	// Its own start writes its plugins.
	st.Cfg.Self, st.Cfg.WritePlugin, st.Cfg.WriteMarket = exe, nil, nil
	return nil
}

// aimed says whether the version in place is still the one that the release was chosen
// for; errAimed where it is not.
func (st *Change) aimed() error {
	if st.Target != nil && st.Standing().Version != st.Target.from {
		return errAimed
	}
	return nil
}

// After takes up what the install before this one, of another program, did: the switch
// to this version.
func (st *Change) After() {
	if st.Cfg.After == nil {
		return
	}
	j, err := switchlog.Read(st.Cfg.Layout.SwitchJournal())
	if err != nil || j == nil || j.ID != st.Cfg.After.Switch || j.To != st.Cfg.Version {
		return
	}
	st.Report.From, st.Report.Extensions = j.From, j.Extensions
	st.Ran, st.Switched, st.WereOnline = true, true, st.Cfg.After.Online
}

// dataOf is the version whose data is there: the one in place, whose link moves with the
// data alone, but for a database that a later version wrote and that came under this one.
func (st *Change) dataOf(ctx context.Context, inPlace string) string {
	forms, err := st.forms0From(ctx)
	if err == nil && forms.State == config.DataTooNew && otherVersion(forms.By, inPlace) && releases.Compare(forms.By, inPlace) > 0 {
		return forms.By
	}
	return inPlace
}

// forms0From is the look of the running program at the data that no switch may put back.
func (st *Change) forms0From(ctx context.Context) (config.DataForms, error) {
	if st.Forms0 == nil || st.unsettled() {
		return config.DataForms{}, nil
	}
	return st.Forms0(ctx)
}

// unsettled says whether a switch is under way that has changed something, or it is not
// known: the data can be of a form then that goes when that is settled.
func (st *Change) unsettled() bool {
	j, err := switchlog.Read(st.Cfg.Layout.SwitchJournal())
	return err != nil || j.Begun()
}

// orCancelled is err, or that the user ended the install before anything had changed.
func (st *Change) orCancelled(ctx context.Context, err error) error {
	if st.All.Pressed() {
		return st.cancelled(switchlog.StageFetch)
	}
	return err
}

// find finds the release and those by which the data goes to it.
func (st *Change) find(ctx context.Context, t *published, inPlace string) error {
	want := st.Cfg.Version
	out, err := choice.Find(ctx, choice.In{Src: t.host.Src, Running: inPlace, Want: want, Extensions: func() bool { return false }})
	w := out.Waiting
	switch {
	case err != nil:
		return st.refusal(switchlog.StageFetch, CodeFetchFailed, fmt.Errorf("the releases could not be read: %w", err))
	case out.Gone, out.Refused != nil && out.Refused.Reason == releases.RefusedNoSuchVersion, w == nil && out.Refused == nil:
		return st.noSuchVersion(ctx, t.host.Src)
	case out.Refused != nil:
		return st.refusal(switchlog.StageFetch, out.Refused.Reason, out.Refused)
	case w.Code == choice.DataTooOld:
		return st.refusal(switchlog.StageCheck, CodeDataTooOld, fmt.Errorf("it does not convert the data of nestbox %s; install nestbox %s first: %s",
			inPlace, w.First, t.host.Src.Page(w.First)))
	case w.Code != "":
		return st.refusal(switchlog.StageCheck, w.Code, fmt.Errorf("the data goes to it by way of a release that was refused (%s); "+
			"install nestbox %s first: %s", w.Code, w.First, t.host.Src.Page(w.First)))
	}
	for _, c := range w.ByWay {
		t.byWay = append(t.byWay, c.Version)
	}
	t.fetch = append(slices.Clone(w.ByWay), w.Target)
	return nil
}

// noSuchVersion refuses a version that is not published, or that was before a release
// said what it needs, and names the oldest one that can be installed.
func (st *Change) noSuchVersion(ctx context.Context, src *releases.Source) error {
	oldest := ""
	list, err := src.List(ctx)
	for _, r := range list {
		if r.Described() {
			oldest = r.Version // the highest comes first
		}
	}
	text := "there is no such release"
	if err == nil && oldest != "" {
		text += " that can be installed; the oldest is " + oldest
	}
	return st.refusal(switchlog.StageFetch, releases.RefusedNoSuchVersion, errors.New(text))
}

// room refuses the release before it is fetched where the disk has too little free for
// its executables and what the switch needs besides.
func (st *Change) room(ctx context.Context, t *published) error {
	var need int64
	for _, c := range t.fetch {
		if sum, err := placing.FileSHA(st.Cfg.Layout.NestboxExe(c.Version)); err != nil || sum != c.SHA {
			need += c.Size
		}
	}
	forms, err := st.Cfg.Forms(ctx)
	if err == nil && (forms.State == config.DataOlder || len(t.byWay) > 0) {
		return st.checkSpace(ctx, need)
	}
	return st.freeFor(need)
}

// fetchAll fetches and verifies what of the releases is not placed yet.
func (st *Change) fetchAll(ctx context.Context, t *published) error {
	for _, c := range t.fetch {
		if sum, err := placing.FileSHA(st.Cfg.Layout.NestboxExe(c.Version)); err != nil || sum != c.SHA {
			fmt.Fprintf(st.Warn, "Downloading nestbox %s...\n", c.Version)
		}
		sum, _, err := t.host.Place(ctx, c)
		if err == nil {
			err = st.noteSum(c.Version, sum)
		}
		if err != nil {
			return st.notFetched(c, err)
		}
	}
	return nil
}

// noteSum keeps the SHA-256 of a program that this install brought, by which the
// warden's check knows it from a damaged one of that number. A sweep can have taken it.
func (st *Change) noteSum(version, sum string) error {
	err := os.WriteFile(st.Cfg.Layout.NestboxInstalledSum(version), []byte(sum), 0o644)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// notFetched is the refusal of an install whose release c did not come.
func (st *Change) notFetched(c releases.Contents, err error) error {
	var ref *releases.RefusedError
	switch {
	case errors.As(err, &ref):
		return st.refusal(switchlog.StageFetch, ref.Reason, ref)
	case errors.Is(err, syscall.ENOSPC):
		return st.refusal(switchlog.StageFetch, switchlog.CodeNoSpace, err)
	}
	return st.refusal(switchlog.StageFetch, CodeFetchFailed, fmt.Errorf("nestbox %s could not be fetched: %w", c.Version, err))
}

// mend fetches the program of the version in place anew, whose file is damaged or gone.
// The rest of its folder stays: services run with it.
func (st *Change) mend(ctx context.Context, t *published) error {
	c := t.fetch[len(t.fetch)-1]
	release, err := st.Program().LockVersions(ctx)
	if err != nil {
		return st.refusal(switchlog.StageFetch, "", err)
	}
	defer release()
	fmt.Fprintf(st.Warn, "Downloading nestbox %s...\n", c.Version)
	exe := st.Cfg.Layout.NestboxExe(c.Version)
	tmp := exe + ".mending"
	defer os.Remove(tmp)
	err = fsx.EnsureDir(st.Cfg.Layout.NestboxDir(c.Version))
	sum := ""
	if err == nil {
		sum, err = t.host.Src.Fetch(ctx, c, tmp)
	}
	if err == nil {
		err = errors.Join(st.noteSum(c.Version, sum), os.Rename(tmp, exe))
	}
	if err != nil {
		return st.notFetched(c, err)
	}
	return nil
}

// LockTarget takes the lock of the versions folder, as LockVersions does, with every
// fetched release and the Claude Code that comes along there: nothing names one before the
// journal of its switch does, so a sweep of the running warden may have taken it, and it
// is fetched once more. From then on the sweep of Claude Code stays out until FreeClaude.
func (st *Change) LockTarget(ctx context.Context) (release func(), err error) {
	for range 2 {
		if release, err = st.Program().LockVersions(ctx); err != nil {
			return nil, err
		}
		if err = st.holdClaude(ctx); err == nil && st.allFetched() {
			return release, nil
		}
		release()
		st.FreeClaude()
		if err != nil {
			return nil, err
		}
		if st.Target != nil {
			if err := st.fetchAll(ctx, st.Target); err != nil {
				return nil, err
			}
		}
		if st.Along != nil {
			if err := st.BringClaude(ctx, false); err != nil {
				return nil, err
			}
		}
	}
	return nil, &fs.PathError{Op: "open", Path: st.Cfg.Layout.NestboxExe(st.Cfg.Version), Err: os.ErrNotExist}
}

// allFetched says whether what this install has fetched for the switch is there.
func (st *Change) allFetched() bool {
	if st.Along != nil && !FileExists(st.Cfg.Layout.ClaudeExe(st.Along.To)) {
		return false
	}
	return st.Target == nil || !slices.ContainsFunc(st.Target.fetch, func(c releases.Contents) bool { return !FileExists(st.Cfg.Layout.NestboxExe(c.Version)) })
}

// convertsBy are the versions whose programs convert the data for j, in order.
func convertsBy(j *switchlog.Journal) []string { return append(slices.Clone(j.ByWay), j.To) }

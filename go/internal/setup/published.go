package setup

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
	"nestbox/internal/setup/outcome"
	"nestbox/internal/switchlog"
)

// `nestbox install --version` installs a published release and not the program that
// runs. Where a version is in place, this process fetches the release, and the switch to
// it is driven as one to the running program is (switch.go). What is left is done by that
// program's own install, which takes the place of this process: all of it where nothing
// was in place or that very version was, the other steps after a switch.

// afterSince is the first version whose install takes up what the one before it did.
const afterSince = "0.5.0"

// errAimed: the version in place is another one than the release was chosen for.
var errAimed = errors.New("another version of nestbox was put in place meanwhile")

// Codes of a release that cannot be installed, beside those by which a release is refused.
const (
	codePlatform    = "platform"
	codeFetchFailed = "fetch_failed"
)

// published is the release that this install brings, once it is chosen.
type published struct {
	fetch []releases.Contents // those that convert the data on the way, in order, then the release
	byWay []string
	host  placing.Host
	info  releases.Info // of the release itself
	from  string        // the version in place that it was chosen for
}

// platformUpdates is the stop where the platform brings nestbox's versions.
func (st *state) platformUpdates() error {
	if st.cfg.Target == "" || !st.cfg.Platform.Supervised() {
		return nil
	}
	return &outcome.Stop{Code: codePlatform, Detail: "the platform updates nestbox on this host",
		Text: "The platform updates nestbox on this host, so 'nestbox install --version' does not; nothing was changed."}
}

// aim makes the release that was asked for the target of this install and fetches it.
// *outcome.Own says that the install of another program goes on from here.
func (st *state) aim(ctx context.Context) error {
	if st.cfg.Update && st.cfg.Target == "" {
		if err := st.aimNewest(ctx); err != nil {
			return st.orCancelled(ctx, err)
		}
	}
	want := st.cfg.Target
	if want == "" || want == st.program0 {
		return nil // the running program is that version
	}
	st.target = nil
	at := st.standing()
	st.report.From, st.report.Version, st.cfg.Version = at.version, want, want
	if st.cfg.ReadExe == nil {
		st.cfg.ReadExe = placing.ReadExe
	}
	inPlace := st.dataOf(ctx, at.version)
	if inPlace != at.version && releases.ValidVersion(want) && releases.Compare(want, inPlace) <= 0 {
		inPlace = "" // the data is of that version already, or of a later one
	}
	if forms, err := st.forms0From(ctx); err == nil && forms.State == DataTooNew && forms.By == "" {
		inPlace = "" // nor is it known whose data it is
	}
	switch {
	case at.version == want:
		if says, err := st.cfg.ReadExe(ctx, st.cfg.Clock, at.link); err == nil && says.Version == want {
			return &outcome.Own{Exe: at.link}
		}
		inPlace = "" // its program is damaged or gone: it is fetched, whatever is in place
	}
	src, err := st.cfg.Releases()
	if err != nil {
		return st.refusal(switchlog.StageFetch, logx.CodeOf(err), err)
	}
	set := &published{from: at.version, host: placing.Host{Src: src, Layout: st.cfg.Layout, Clock: st.cfg.Clock, ReadExe: st.cfg.ReadExe}}
	find, back := st.find, st.earlier(at.version)
	if back {
		find, inPlace = st.findEarlier, at.version
	}
	if err := find(ctx, set, inPlace); err != nil {
		return st.orCancelled(ctx, err)
	}
	set.info = *set.fetch[len(set.fetch)-1].Info
	st.cfg.Forms = func(ctx context.Context) (DataForms, error) { return st.cfg.FormsFor(ctx, set.info.Reads) }
	if forms, err := st.cfg.Forms(ctx); err == nil && !back && at.version != want && !st.unsettled() && forms.State == DataTooNew {
		st.target = set // of which the ways out tell
		return st.dataTooNew(forms)
	}
	if err := st.room(ctx, set); err != nil {
		return st.orCancelled(ctx, err)
	}
	if at.version == want {
		if err := st.mend(ctx, set); err != nil {
			return st.orCancelled(ctx, err)
		}
		return &outcome.Own{Exe: at.link}
	}
	if err := st.fetchAll(ctx, set); err != nil || st.all.Pressed() {
		return st.orCancelled(ctx, err)
	}
	exe := st.cfg.Layout.NestboxExe(want)
	// Without a system service that program switches the host itself, but it does not know
	// by way of which releases, and an earlier one not how the data goes back.
	if at.link == "" || !st.registered() && len(set.byWay) == 0 && !back {
		return &outcome.Own{Exe: exe}
	}
	st.target = set
	// Its own start writes its plugins.
	st.cfg.Self, st.cfg.WritePlugin, st.cfg.WriteMarket = exe, nil, nil
	return nil
}

// aimed says whether the version in place is still the one that the release was chosen
// for; errAimed where it is not.
func (st *state) aimed() error {
	if st.target != nil && st.standing().version != st.target.from {
		return errAimed
	}
	return nil
}

// goesOver is the end of this process after its switch: the program that is in place now
// does the other steps of an install.
func (st *state) goesOver(ctx context.Context) error {
	if v := st.cfg.Version; (releases.Compare(v, afterSince) < 0 || st.cfg.Update) && st.pending == "" {
		return st.conclude(ctx, false) // it could not say what this one did, or has nothing to do
	}
	own := &outcome.Own{Exe: st.cfg.Self}
	if j, err := switchlog.Read(st.cfg.Layout.SwitchJournal()); err == nil && j != nil {
		own.After = &outcome.After{Switch: j.ID, Online: st.wereOnline}
	}
	return own
}

// after takes up what the install before this one, of another program, did: the switch
// to this version.
func (st *state) after() {
	if st.cfg.After == nil {
		return
	}
	j, err := switchlog.Read(st.cfg.Layout.SwitchJournal())
	if err != nil || j == nil || j.ID != st.cfg.After.Switch || j.To != st.cfg.Version {
		return
	}
	st.report.From, st.report.Extensions = j.From, j.Extensions
	st.ran, st.switched, st.wereOnline = true, true, st.cfg.After.Online
}

// dataOf is the version whose data is there: the one in place, whose link moves with the
// data alone, but for a database that a later version wrote and that came under this one.
func (st *state) dataOf(ctx context.Context, inPlace string) string {
	forms, err := st.forms0From(ctx)
	if err == nil && forms.State == DataTooNew && otherVersion(forms.By, inPlace) && releases.Compare(forms.By, inPlace) > 0 {
		return forms.By
	}
	return inPlace
}

// forms0From is the look of the running program at the data that no switch may put back.
func (st *state) forms0From(ctx context.Context) (DataForms, error) {
	if st.forms0 == nil || st.unsettled() {
		return DataForms{}, nil
	}
	return st.forms0(ctx)
}

// unsettled says whether a switch is under way that has changed something, or it is not
// known: the data can be of a form then that goes when that is settled.
func (st *state) unsettled() bool {
	j, err := switchlog.Read(st.cfg.Layout.SwitchJournal())
	return err != nil || j.Begun()
}

// orCancelled is err, or that the user ended the install before anything had changed.
func (st *state) orCancelled(ctx context.Context, err error) error {
	if st.all.Pressed() {
		return st.cancelled(switchlog.StageFetch)
	}
	return err
}

// find finds the release and those by which the data goes to it.
func (st *state) find(ctx context.Context, t *published, inPlace string) error {
	want := st.cfg.Version
	out, err := choice.Find(ctx, choice.In{Src: t.host.Src, Running: inPlace, Want: want, Extensions: func() bool { return false }})
	w := out.Waiting
	switch {
	case err != nil:
		return st.refusal(switchlog.StageFetch, codeFetchFailed, fmt.Errorf("the releases could not be read: %w", err))
	case out.Gone, out.Refused != nil && out.Refused.Reason == releases.RefusedNoSuchVersion, w == nil && out.Refused == nil:
		return st.noSuchVersion(ctx, t.host.Src)
	case out.Refused != nil:
		return st.refusal(switchlog.StageFetch, out.Refused.Reason, out.Refused)
	case w.Code == choice.DataTooOld:
		return st.refusal(switchlog.StageCheck, codeDataTooOld, fmt.Errorf("it does not convert the data of nestbox %s; install nestbox %s first: %s",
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
func (st *state) noSuchVersion(ctx context.Context, src *releases.Source) error {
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
func (st *state) room(ctx context.Context, t *published) error {
	var need int64
	for _, c := range t.fetch {
		if sum, err := placing.FileSHA(st.cfg.Layout.NestboxExe(c.Version)); err != nil || sum != c.SHA {
			need += c.Size
		}
	}
	forms, err := st.cfg.Forms(ctx)
	if err == nil && (forms.State == DataOlder || len(t.byWay) > 0) {
		return st.checkSpace(ctx, need)
	}
	return st.freeFor(need)
}

// fetchAll fetches and verifies what of the releases is not placed yet.
func (st *state) fetchAll(ctx context.Context, t *published) error {
	for _, c := range t.fetch {
		if sum, err := placing.FileSHA(st.cfg.Layout.NestboxExe(c.Version)); err != nil || sum != c.SHA {
			fmt.Fprintf(st.warn, "Downloading nestbox %s...\n", c.Version)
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
func (st *state) noteSum(version, sum string) error {
	err := os.WriteFile(st.cfg.Layout.NestboxInstalledSum(version), []byte(sum), 0o644)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// notFetched is the refusal of an install whose release c did not come.
func (st *state) notFetched(c releases.Contents, err error) error {
	var ref *releases.RefusedError
	switch {
	case errors.As(err, &ref):
		return st.refusal(switchlog.StageFetch, ref.Reason, ref)
	case errors.Is(err, syscall.ENOSPC):
		return st.refusal(switchlog.StageFetch, switchlog.CodeNoSpace, err)
	}
	return st.refusal(switchlog.StageFetch, codeFetchFailed, fmt.Errorf("nestbox %s could not be fetched: %w", c.Version, err))
}

// mend fetches the program of the version in place anew, whose file is damaged or gone.
// The rest of its folder stays: services run with it.
func (st *state) mend(ctx context.Context, t *published) error {
	c := t.fetch[len(t.fetch)-1]
	release, err := st.program().LockVersions(ctx)
	if err != nil {
		return st.refusal(switchlog.StageFetch, "", err)
	}
	defer release()
	fmt.Fprintf(st.warn, "Downloading nestbox %s...\n", c.Version)
	exe := st.cfg.Layout.NestboxExe(c.Version)
	tmp := exe + ".mending"
	defer os.Remove(tmp)
	err = fsx.EnsureDir(st.cfg.Layout.NestboxDir(c.Version))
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

// lockTarget takes the lock of the versions folder, as LockVersions does, with every
// fetched release and the Claude Code that comes along there: nothing names one before the
// journal of its switch does, so a sweep of the running warden may have taken it, and it
// is fetched once more. From then on the sweep of Claude Code stays out until freeClaude.
func (st *state) lockTarget(ctx context.Context) (release func(), err error) {
	for range 2 {
		if release, err = st.program().LockVersions(ctx); err != nil {
			return nil, err
		}
		if err = st.holdClaude(ctx); err == nil && st.allFetched() {
			return release, nil
		}
		release()
		st.freeClaude()
		if err != nil {
			return nil, err
		}
		if st.target != nil {
			if err := st.fetchAll(ctx, st.target); err != nil {
				return nil, err
			}
		}
		if st.along != nil {
			if err := st.bringClaude(ctx, false); err != nil {
				return nil, err
			}
		}
	}
	return nil, &fs.PathError{Op: "open", Path: st.cfg.Layout.NestboxExe(st.cfg.Version), Err: os.ErrNotExist}
}

// allFetched says whether what this install has fetched for the switch is there.
func (st *state) allFetched() bool {
	if st.along != nil && !fileExists(st.cfg.Layout.ClaudeExe(st.along.To)) {
		return false
	}
	return st.target == nil || !slices.ContainsFunc(st.target.fetch, func(c releases.Contents) bool { return !fileExists(st.cfg.Layout.NestboxExe(c.Version)) })
}

// convertsBy are the versions whose programs convert the data for j, in order.
func convertsBy(j *switchlog.Journal) []string { return append(slices.Clone(j.ByWay), j.To) }

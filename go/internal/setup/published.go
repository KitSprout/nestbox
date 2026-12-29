package setup

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"syscall"

	"nestbox/internal/logx"
	"nestbox/internal/placing"
	"nestbox/internal/releases"
	"nestbox/internal/releases/choice"
	"nestbox/internal/setup/outcome"
	"nestbox/internal/switchlog"
)

// `nestbox install --version` installs a published release and not the program that
// runs. Where nestbox runs on this host, this process fetches the release, and the
// switch to it is driven as one to the running program is (switch.go). Where it does not,
// or where the release is the one in place, that program's own install does the rest.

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
	want := st.cfg.Target
	if want == "" || want == st.cfg.Version {
		return nil // the running program is that version
	}
	at := st.standing()
	st.report.From, st.report.Version, st.cfg.Version = at.version, want, want
	switch {
	case at.version == want:
		return &outcome.Own{Exe: at.link}
	case otherVersion(want, at.version) && releases.Compare(want, at.version) < 0:
		return st.refusal(switchlog.StageCheck, "", fmt.Errorf("it is older than the version in place, %s", at.version))
	}
	src, err := st.cfg.Releases()
	if err != nil {
		return st.refusal(switchlog.StageFetch, logx.CodeOf(err), err)
	}
	set := &published{host: placing.Host{Src: src, Layout: st.cfg.Layout, Clock: st.cfg.Clock, ReadExe: st.cfg.ReadExe}}
	if set.host.ReadExe == nil {
		set.host.ReadExe = placing.ReadExe
	}
	if err := st.find(ctx, set, at.version); err != nil {
		return st.orCancelled(ctx, err)
	}
	to := set.fetch[len(set.fetch)-1].Info
	st.cfg.Forms = func(ctx context.Context) (DataForms, error) { return st.cfg.FormsFor(ctx, to.Reads) }
	if err := st.room(ctx, set); err != nil {
		return err
	}
	if err := st.fetchAll(ctx, set); err != nil {
		return st.orCancelled(ctx, err)
	}
	exe := st.cfg.Layout.NestboxExe(want)
	if at.link == "" || !st.registered() {
		return &outcome.Own{Exe: exe}
	}
	st.target = set
	// Its own start writes its plugins.
	st.cfg.Self, st.cfg.WritePlugin, st.cfg.WriteMarket = exe, nil, nil
	return nil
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
		return st.refusal(switchlog.StageCheck, codeDataTooOld, fmt.Errorf("it does not convert the data of nestbox %s; install nestbox %s first", inPlace, w.First))
	case w.Code != "":
		return st.refusal(switchlog.StageCheck, w.Code, fmt.Errorf("the data goes to it by a release that was refused (%s)", w.Code))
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
		_, _, err := t.host.Place(ctx, c)
		var ref *releases.RefusedError
		switch {
		case err == nil:
		case errors.As(err, &ref):
			return st.refusal(switchlog.StageFetch, ref.Reason, ref)
		case errors.Is(err, syscall.ENOSPC):
			return st.refusal(switchlog.StageFetch, switchlog.CodeNoSpace, err)
		default:
			return st.refusal(switchlog.StageFetch, codeFetchFailed, fmt.Errorf("nestbox %s could not be fetched: %w", c.Version, err))
		}
	}
	return nil
}

// lockTarget takes the lock of the versions folder, as LockVersions does, with every
// fetched release there: nothing names one before the journal does, so a sweep of the
// running warden may have taken it, and it is fetched once more.
func (st *state) lockTarget(ctx context.Context) (release func(), err error) {
	for range 2 {
		if release, err = st.program().LockVersions(ctx); err != nil || st.target == nil {
			return release, err
		}
		if !slices.ContainsFunc(st.target.fetch, func(c releases.Contents) bool { return !fileExists(st.cfg.Layout.NestboxExe(c.Version)) }) {
			return release, nil
		}
		release()
		if err := st.fetchAll(ctx, st.target); err != nil {
			return nil, err
		}
	}
	return nil, &fs.PathError{Op: "open", Path: st.cfg.Layout.NestboxExe(st.cfg.Version), Err: os.ErrNotExist}
}

// convertsBy are the versions whose programs convert the data for j, in order.
func convertsBy(j *switchlog.Journal) []string { return append(slices.Clone(j.ByWay), j.To) }

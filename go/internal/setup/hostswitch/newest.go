package hostswitch

import (
	"context"
	"errors"
	"fmt"

	"nestbox/internal/logx"
	"nestbox/internal/releases"
	"nestbox/internal/setup/config"
	"nestbox/internal/setup/outcome"
)

// CodeNotSetUp: an update does not set nestbox up.
const CodeNotSetUp = "not_set_up"

// NewerData says whether the stored data was written by a later version, in a form that
// this one does not read, so that its warden can update nothing.
func (st *Change) NewerData(ctx context.Context) bool {
	if st.Cfg.Forms == nil {
		return false
	}
	forms, err := st.Cfg.Forms(ctx)
	return err == nil && forms.State == config.DataTooNew
}

// aimNewest makes the newest release the one that is installed.
func (st *Change) aimNewest(ctx context.Context) error {
	in := st.Standing().Version
	st.Report.From, st.Report.Version = in, in
	src, err := st.Cfg.Releases()
	if err != nil {
		return &outcome.Stop{Code: logx.CodeOf(err), Detail: err.Error(), Text: "nestbox was not updated: " + err.Error()}
	}
	list, err := src.List(ctx)
	if err != nil && !errors.Is(err, releases.ErrNoRelease) {
		return &outcome.Stop{Code: CodeFetchFailed, Detail: err.Error(), Text: fmt.Sprintf("nestbox was not updated: the releases could not be read: %v", err)}
	}
	if len(list) > 0 && (st.Standing().link == "" || !st.Registered()) {
		text := fmt.Sprintf("nestbox is not set up as a service on this host; 'nestbox install --version %s' does that with the newest release.", list[0].Version)
		return &outcome.Stop{Code: CodeNotSetUp, Detail: text, Text: "nestbox was not updated: " + text}
	}
	if len(list) > 0 && (!releases.ValidVersion(in) || releases.Compare(list[0].Version, in) > 0) {
		st.Cfg.Target = list[0].Version
		return nil
	}
	forms, err := st.Cfg.Forms(ctx)
	if err != nil {
		return err
	}
	words := st.tooNewWords(forms)
	return &outcome.Stop{Code: CodeDataTooNew, Detail: words, Text: "There is no newer nestbox, and " + words}
}

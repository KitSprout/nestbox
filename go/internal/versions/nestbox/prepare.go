package nestbox

import (
	"context"
	"errors"
	"slices"
	"syscall"

	"nestbox/internal/layout"
	"nestbox/internal/placing"
	"nestbox/internal/releases/choice"
	"nestbox/internal/sysinfo"
)

// prepareIn is what the worker that prepares a conversion needs.
type prepareIn struct {
	checkIn
	ctx    context.Context // ends when the update is cancelled
	w      *choice.Conversion
	sys    sysinfo.Sysinfo
	set    func(layout.Layout) (int64, error) // how much the backup set will hold; nil: not known
	claude string                             // the Claude Code in use; "" when not known
}

// prepare fetches and verifies the target and the releases the data goes by
// way of, and gives the installed extensions that the target cannot run. The
// free disk is looked at before the first download.
func prepare(_ context.Context, in prepareIn) ([]placing.Resting, error) {
	all := append(slices.Clone(in.w.ByWay), in.w.Target)
	if err := in.disk().Space(all); err != nil {
		return nil, err
	}
	var words []string
	for _, c := range all {
		_, w, err := in.host.Place(in.ctx, c)
		if errors.Is(err, syscall.ENOSPC) { // it got full since: told with both figures
			if full := in.disk().Space(all); full != nil {
				err = full
			}
		}
		if err != nil {
			return nil, err
		}
		words = w
	}
	var installed []placing.Installed
	for _, x := range in.exts.Found() {
		installed = append(installed, placing.Installed(x))
	}
	return in.host.Resting(in.ctx, in.host.Layout.NestboxExe(in.w.Target.Version), installed, words), nil
}

// disk is what the free space is held against.
func (in prepareIn) disk() placing.Disk {
	return placing.Disk{Layout: in.host.Layout, Sys: in.sys, SetSize: in.set, Claude: in.claude, ClaudeMinimum: in.w.Target.Info.ClaudeMinimum}
}

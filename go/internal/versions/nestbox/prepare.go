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

// prepareIn is what the worker that prepares an update needs.
type prepareIn struct {
	checkIn
	ctx    context.Context // ends when the update is cancelled
	w      *choice.Conversion
	sys    sysinfo.Sysinfo
	set    func(layout.Layout) (int64, error) // how much the backup set will hold; nil: not known
	claude string                             // the Claude Code in use; "" when not known
}

// prepared is what came of it: the installed extensions that the target cannot run, and
// the SHA-256 of the target's executable.
type prepared struct {
	rests []placing.Resting
	sha   string
}

// prepare fetches and verifies the target and the releases the data goes by way of. The
// free disk is looked at before the first download.
func prepare(_ context.Context, in prepareIn) (prepared, error) {
	all := append(slices.Clone(in.w.ByWay), in.w.Target)
	if err := in.disk().Space(all); err != nil {
		return prepared{}, err
	}
	var words []string
	var out prepared
	for _, c := range all {
		sha, w, err := in.host.Place(in.ctx, c)
		if errors.Is(err, syscall.ENOSPC) { // it got full since: told with both figures
			if full := in.disk().Space(all); full != nil {
				err = full
			}
		}
		if err != nil {
			return prepared{}, err
		}
		words, out.sha = w, sha
	}
	var installed []placing.Installed
	for _, x := range in.exts.Found() {
		installed = append(installed, placing.Installed(x))
	}
	out.rests = in.host.Resting(in.ctx, in.host.Layout.NestboxExe(in.w.Target.Version), installed, words)
	return out, nil
}

// disk is what the free space is held against.
func (in prepareIn) disk() placing.Disk {
	return placing.Disk{Layout: in.host.Layout, Sys: in.sys, SetSize: in.set, Claude: in.claude, ClaudeMinimum: in.w.Target.Info.ClaudeMinimum}
}

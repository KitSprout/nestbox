package folders

import (
	"nestbox/internal/proc"
)

// serving finds out whether a Remote Control server of Claude Code already has the
// folder as its working folder.
func serving(p proc.Proc) func(string) bool {
	return func(path string) bool {
		servers, err := proc.RemoteControls(p, func(proc.Info) bool { return false })
		if err != nil {
			return false
		}
		for _, i := range servers {
			if cwd, err := proc.Cwd(i.PID); err == nil && sameFolder(cwd, path) {
				return true
			}
		}
		return false
	}
}

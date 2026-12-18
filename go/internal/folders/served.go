package folders

import (
	"nestbox/internal/proc"
)

// serving finds out whether a Claude Code service (a "remote-control" run)
// already has the folder as its working folder.
func serving(p proc.Proc) func(string) bool {
	return func(path string) bool {
		list, err := p.List()
		if err != nil {
			return false
		}
		for _, i := range list {
			full, err := p.Get(i.PID)
			if err != nil || !proc.IsClaude(full) || !hasArg(full.Args, "remote-control") {
				continue
			}
			if cwd, err := proc.Cwd(i.PID); err == nil && resolveLoose(cwd) == path {
				return true
			}
		}
		return false
	}
}

func hasArg(args []string, want string) bool {
	for _, a := range args {
		if a == want {
			return true
		}
	}
	return false
}

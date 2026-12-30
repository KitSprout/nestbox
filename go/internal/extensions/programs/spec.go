package programs

import (
	"cmp"
	"fmt"
	"path/filepath"
	"strings"

	"nestbox/internal/extform"
	"nestbox/internal/extrun"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/manifest"
)

// ServiceSpec fills in the launch spec of the extension's background service: run
// in its data folder with environ, the environment that services inherit, with the
// folder of the nestbox program first in PATH, as nestbox runs a program for an
// item of the inbox. why says why there is none now.
func ServiceSpec(lay layout.Layout, x *extform.Installed, environ []string, spec *ipc.LaunchSpec) (why string) {
	switch {
	case x.Manifest == nil || x.Manifest.Service == nil:
		return cmp.Or(x.Problem, "it has no background service")
	case x.Problem != "":
		return x.Problem
	}
	environ = extrun.FirstInPath(environ, []string{filepath.Dir(lay.Bin())})
	r := Run{Layout: lay, Ext: x, Command: manifest.Command{Run: x.Manifest.Service.Run}, Caller: ByNestbox, Environ: environ}
	env := r.Env()
	args := r.Args()
	exe := args[0]
	if !strings.Contains(exe, "/") {
		p, err := manifest.LookPathIn(env)(exe)
		if err != nil {
			return fmt.Sprintf("its program %s is not found", exe)
		}
		exe = p
	}
	spec.Channel = x.Manifest.Service.Channel
	spec.Exe, spec.Args, spec.Cwd, spec.Env = exe, args[1:], lay.ExtensionData(x.Name), env
	return ""
}

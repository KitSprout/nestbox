package coretest

import (
	"slices"
	"syscall"

	"nestbox/internal/core"
	"nestbox/internal/decl"
	"nestbox/internal/extension"
	"nestbox/internal/extensions"
	"nestbox/internal/extensions/tables"
	"nestbox/internal/ipc"
)

// extensionName is the name of the module that owns the extensions' services.
const extensionName = "extensions"

// extensionModule stands in for that module where a test does not bring it: it
// declares their kind of service and their tables, answers about the extensions as
// that module does, and has the keeper run one (ExtensionLives).
type extensionModule struct {
	c    core.Core
	spec *ipc.LaunchSpec
}

// Extensions is that module itself, for a test of another feature that goes with it.
func Extensions() core.Module { return extensions.New() }

func (x *extensionModule) Name() string { return extensionName }

func (x *extensionModule) Declare(d *decl.Decl) {
	d.ServiceKind(extension.KindOfService)
	tables.Declare(d)
}

func (x *extensionModule) Answer(c core.Core) {
	c.Contribute(core.ExtensionReader(extensions.Reader(c)))
}

func (x *extensionModule) Start(c core.Core) error {
	x.c = c
	c.Contribute(core.ServicesBeside(func() []ipc.Service {
		if x.spec == nil {
			return nil
		}
		return []ipc.Service{x.spec.Service}
	}))
	c.Contribute(core.SpecPartOf(decl.OfKind(ipc.KindExtension), func(_ ipc.Service, d *core.SpecDraft) {
		d.Exe, d.Cwd, d.Env = x.spec.Exe, x.spec.Cwd, x.spec.Env
	}))
	return nil
}

// runs has the keeper run the service with the program exe, in place of the one
// it runs; "" takes it away.
func (x *extensionModule) runs(h *Harness, s ipc.Service, exe string) {
	h.T.Helper()
	x.spec = nil
	if exe != "" {
		x.spec = &ipc.LaunchSpec{Service: s, Exe: exe, Cwd: "/x/" + s.Name, Env: []string{"HOME=/home/you"}}
	}
	x.c.Services().InvalidateSpecs()
	h.Settle()
	if pid := h.Keeper.PIDOf(s); (pid != 0) != (exe != "") {
		h.T.Fatalf("the keeper runs the extension's service as %d", pid)
	}
}

// RunExtension has the keeper run the background service of the extension name.
func (h *Harness) RunExtension(name string) {
	h.T.Helper()
	h.ext.runs(h, ipc.Extension(name), "/x/program")
}

// ExtensionLives takes the background service of an extension through all that
// the keeper tells of a service: it starts, fails again and again, is killed,
// cannot be started, is replaced and stopped. The name may be a folder's. No
// module of the harness has a part in it, so whatever comes of it was done by
// one that took it for a folder's service; that a module was told of it at all
// fails the test.
func (h *Harness) ExtensionLives(name string) {
	h.T.Helper()
	h.told = nil
	s := ipc.Extension(name)
	h.ext.runs(h, s, "/x/program")
	for range 4 {
		h.Keeper.ExitOf(s, 1)
		h.Settle()
	}
	h.Keeper.ExitOf(s, ipc.ExitStartRefused)
	h.Settle()
	for _, p := range []ipc.ServiceProc{{State: ipc.StateExited, Signal: syscall.SIGKILL.String()}, {State: ipc.StateBackoff}, {State: ipc.StateRunning, PID: h.Keeper.PIDOf(s)}} {
		p.Service = s
		h.Keeper.Report(p)
		h.Settle()
	}
	h.ext.runs(h, s, "/x/program2")
	h.ext.runs(h, s, "")
	if len(h.told) > 0 {
		h.T.Errorf("told of the extension's service: %q", h.ToldOfExtensions())
	}
}

// ToldOfExtensions is who was told of an extension's service, and by which fact:
// "extensions: service".
func (h *Harness) ToldOfExtensions() []string {
	return slices.Compact(slices.Sorted(slices.Values(h.told)))
}

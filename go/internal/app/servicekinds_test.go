package app

import (
	"slices"
	"testing"

	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/ipc"
)

// Every kind of service that has a name in the messages is declared, and what
// is Claude Code's alone is said of the folders' kinds alone.
func TestTheProgramDeclaresTheKindsOfItsServices(t *testing.T) {
	kinds := decl.ServiceKindsOf(programDecls())
	if len(kinds) != 3 {
		t.Errorf("%d kinds are declared", len(kinds))
	}
	for name, folder := range map[string]bool{ipc.KindEntry: true, ipc.KindFolder: true, ipc.KindExtension: false} {
		k := kinds[name]
		if k.Name != name || k.Sessions != folder || k.Online != folder || k.Idle != folder || k.ClaudeCode != folder || k.SpecAtOnce == folder {
			t.Errorf("%s is declared as %+v", name, k)
		}
		if field := map[bool]string{false: "extensions"}[folder]; k.StatusField != field {
			t.Errorf("the rows of %s stand in %q", name, k.StatusField)
		}
	}
}

// Of all the program's modules only the one that owns the extensions is told of
// their services, and only of their processes: a service of an extension with a
// folder's name is no folder's to any other.
func TestOnlyTheirModuleIsToldOfTheExtensionsServices(t *testing.T) {
	h := coretest.New(t, coretest.Options{}, programModules()...)
	entry, ok := h.W.Facts().Spec(ipc.Folder("entry"))
	ext := ipc.Extension("entry")
	hello := ipc.Message{V: ipc.ProtocolVersion, Type: ipc.TypeHello, Program: "keeper", Version: "1.0.0", KnownGoodWarden: "1.0.0",
		Specs: []ipc.LaunchSpec{{Service: ext, SpecID: "x", Exe: "/x/program", Env: []string{"HOME=/home/you"}}}}
	if ok {
		hello.Specs = append(hello.Specs, entry)
	}
	h.W.KeeperMessage(hello)
	h.Settle()
	for _, p := range []ipc.ServiceProc{{State: ipc.StateRunning, PID: 71}, {State: ipc.StateExited}, {State: ipc.StateHeld}} {
		p.Service = ext
		h.Keeper.Report(p)
		h.Settle()
	}
	if told := h.ToldOfExtensions(); !slices.Equal(told, []string{"extensions: service"}) {
		t.Errorf("told of the extension's service: %q", told)
	}
}

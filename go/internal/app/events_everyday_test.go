package app

import (
	"encoding/json"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/clitest"
	"nestbox/internal/core"
	"nestbox/internal/coretest"
	"nestbox/internal/resources"
	"nestbox/internal/status"
	"nestbox/internal/sysinfo"
)

// harnessTerminal is a harness's warden as the command line reaches it from
// a person's terminal.
type harnessTerminal struct{ h *coretest.Harness }

func (c harnessTerminal) Call(req api.Request) (api.Response, error) {
	var args any
	if len(req.Args) > 0 {
		args = json.RawMessage(req.Args)
	}
	return c.h.Call(coretest.Terminal(), req.TTY, req.Op, args), nil
}

// The open events print what their expected file holds word for word: the
// host's disk below its limit, raised at 20:57 UTC+08:00.
func TestTheEventsListPrintsItsExpectedText(t *testing.T) {
	sys := &sysinfo.Fixed{}
	sys.SetDisk(sysinfo.Disk{Total: 1000 << 20, Free: 94 << 20})
	sys.SetMemory(sysinfo.Memory{Total: 16 << 30, Available: 8 << 30})
	mods := []core.Module{status.New(), resources.New(resources.WithSysinfo(sys), resources.WithProc(coretest.NewFakeProc()))}
	h := coretest.New(t, coretest.Options{Start: time.Date(2026, 12, 16, 12, 57, 0, 0, time.UTC)}, mods...)
	h.Settle()
	clitest.Expected(t, "events.txt", clitest.AtTerminal(t, core.Decls(mods...), harnessTerminal{h}, "", "events"), nil)
}

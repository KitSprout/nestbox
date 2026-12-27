package selfupdate

import (
	"fmt"
	"path/filepath"
	"slices"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/decl"
	"nestbox/internal/ipc"
	"nestbox/internal/releases"
)

// OpSwitchBegin is the operation by which an install of another version hands
// its switch to the keeper.
const OpSwitchBegin = "switch_begin"

// SwitchBeginArgs name the switch's journal, by its absolute path.
type SwitchBeginArgs struct {
	Journal string `json:"journal"`
}

var opSwitchBegin = decl.Op{Name: OpSwitchBegin, Kind: decl.InstallRequest, Args: SwitchBeginArgs{}, Reply: struct{}{},
	Doc: "Hand the switch of an install to the keeper, which goes by the journal named."}

// keeperSwitches is the first version whose keeper carries out a switch.
const keeperSwitches = "0.4.1"

// What an update waits for before it stops anything, as the journal of a
// switch names them too.
const (
	waitsLogin  = "login_renewal"
	waitsBackup = "backup"
	waitsSwitch = "switch"
)

// blockers are the sources of the restart block that a switch waits for, by
// the module that writes each.
var blockers = []struct{ source, waits string }{{"login", waitsLogin}, {"backup", waitsBackup}}

// standsBefore is what is under way that a switch would cut short: a login
// renewal, a backup, or this version's own trial as the warden or as the
// keeper; "" when nothing is.
func (m *Module) standsBefore() string {
	blocks := m.c.Facts().RestartBlocks()
	for _, b := range blockers {
		if slices.Contains(blocks, b.source) {
			return b.waits
		}
	}
	if m.onTrial(m.c.Facts().Keeper()) {
		return waitsSwitch
	}
	return ""
}

// onTrial says whether this version is on trial, as the warden or as the
// keeper. A keeper counts itself on trial, and takes no switch, until it sees
// that bin/nestbox names it.
func (m *Module) onTrial(k facts.KeeperInfo) bool {
	v := m.c.Version()
	return k.KnownGoodWarden != "" && k.KnownGoodWarden != v ||
		k.Trial != nil && k.Trial.Version == v && k.Version == v || m.keeperAsked
}

// switchBegin hands an install's switch to the keeper and answers what the
// keeper answers. It judges nothing of the switch; while something stands
// before it, it says what, and the caller asks again.
func (m *Module) switchBegin(call *core.Call) {
	var a SwitchBeginArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	if !filepath.IsAbs(a.Journal) {
		call.Fail(&api.Error{Code: api.CodeBadArgs, Exit: api.ExitUsage, Message: "The journal is not named by its absolute path."})
		return
	}
	if w := m.standsBefore(); w != "" {
		call.ReplyWaiting(w)
		return
	}
	if v := m.c.Facts().Keeper().Version; releases.ValidVersion(v) && releases.Compare(v, keeperSwitches) < 0 {
		call.Fail(&api.Error{Code: api.CodeUnknownOp, Exit: api.ExitError,
			Message: fmt.Sprintf("The keeper is of nestbox %s, which knows no such switch.", v)})
		return
	}
	call.Later()
	m.c.Services().Keeper(ipc.Message{Type: ipc.TypeSwitch, Journal: a.Journal, CID: call.CID}, func(r ipc.Message) {
		if r.Error != "" {
			call.Fail(&api.Error{Code: refusalCode(r), Exit: api.ExitError, Message: r.Error})
			return
		}
		call.Reply(nil)
	})
}

// refusalCode is the code of a keeper's refusal; one without a code is a
// failure of the program.
func refusalCode(r ipc.Message) string {
	if r.Code == "" {
		return api.CodeInternal
	}
	return r.Code
}

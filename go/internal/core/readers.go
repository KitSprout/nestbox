package core

import (
	"slices"

	"nestbox/internal/claudecheck"
	"nestbox/internal/core/installed"
	"nestbox/internal/core/records"
	"nestbox/internal/decl"
	"nestbox/internal/fsx"
	"nestbox/internal/ipc"
	"nestbox/internal/store"
)

// The readers of what one module keeps and others need: the owning module contributes
// each, and the package records reads through them.

// SessionReader contributes the reader of every recorded session.
func SessionReader(fn func(tx *store.Tx) ([]records.SessionRecord, error)) Part {
	return Part{func(h *handle) { h.w.readers.Session = fn }}
}

// FolderReader contributes the reader of the folders' records.
func FolderReader(fn func(tx *store.Tx) (records.FolderRecords, error)) Part {
	return Part{func(h *handle) { h.w.readers.Folder = fn }}
}

// DeliveryReader contributes the reader of what comes into a folder's sessions, by
// the settings in force.
func DeliveryReader(fn func(folder string) records.Delivery) Part {
	return Part{func(h *handle) { h.w.readers.Delivery = fn }}
}

// TurnTeller contributes what says that nestbox may show the user something at the end of
// their turns in a folder; opened asks it for a session that nestbox opened. Any goroutine
// calls it.
func TurnTeller(fn func(folder string, opened bool) bool) Part {
	return Part{func(h *handle) { h.w.turnTeller = fn }}
}

// TalkReader contributes the reader of a folder's sessions as conversations,
// the ended ones too.
func TalkReader(fn func(tx *store.Tx, folder string) ([]records.Talk, error)) Part {
	return Part{func(h *handle) { h.w.readers.Talk = fn }}
}

// UsageLimitReader contributes the usage limit that the readings of the account in use
// tell of.
func UsageLimitReader(fn func(tx *store.Tx) records.UsageLimit) Part {
	return Part{func(h *handle) { h.w.readers.UsageLimit = fn }}
}

// FirstChooser contributes which session of a folder is to be open first after its service
// starts, by its id.
func FirstChooser(fn func(folder string) (session string)) Part {
	return Part{func(h *handle) { h.w.readers.First = fn }}
}

// FirstNamer contributes which ones Claude Code was told of, and by when each is open.
func FirstNamer(fn func(folder string) records.Named) Part {
	return Part{func(h *handle) { h.w.readers.Named = fn }}
}

// LineTaker contributes whether a session of a folder in the permission mode
// takes a line from outside, and whether one in any mode does from the next start
// of the folder's service on; own is the number of one that nestbox opened, 0 for a
// session of the service. closed, which can be nil, says that settings keep such a session
// from what comes from outside, in whatever way.
func LineTaker(now func(folder string, own int, mode string) bool, later func(folder string) bool, closed func(folder string, own int) bool) Part {
	return Part{func(h *handle) { h.w.readers.Line, h.w.readers.LineLater, h.w.readers.Closed = now, later, closed }}
}

// ModeReader contributes the permission mode a folder's sessions start in.
func ModeReader(fn func(folder string) string) Part {
	return Part{func(h *handle) { h.w.readers.Mode = fn }}
}

// CapabilityReader contributes what is known of a capability of a Claude Code
// version.
func CapabilityReader(fn func(version, name string) (claudecheck.Finding, bool)) Part {
	return Part{func(h *handle) { h.w.readers.Capability = fn }}
}

// HandReader contributes what is recorded of a session the user opened by hand,
// given the session its tool process names ("pid:<n>" or the id on Claude Code's
// command line): the id it is recorded under, the given one when it is not, and
// whether it is one of a service's, which no longer runs under it.
func HandReader(fn func(session string) (id string, service bool)) Part {
	return Part{func(h *handle) { h.w.readers.Hand = fn }}
}

// AccountReader contributes the reader of every account the login was read
// as.
func AccountReader(fn func(tx *store.Tx) ([]records.AccountRead, error)) Part {
	return Part{func(h *handle) { h.w.readers.Account = fn }}
}

// LoginReader contributes the read of the login before a query (WithLogin).
func LoginReader(fn func(answer func())) Part {
	return Part{func(h *handle) { h.w.readers.Login = fn }}
}

// BootReader contributes the read of whether nestbox starts at boot (WithBoot).
func BootReader(fn func(answer func(starts string))) Part {
	return Part{func(h *handle) { h.w.readers.Boot = fn }}
}

// OnlineReader contributes the folders whose services were online when an
// earlier warden last recorded them.
func OnlineReader(fn func() []string) Part {
	return Part{func(h *handle) { h.w.readers.Online = fn }}
}

// Answering is a module that others ask while they start: Answer contributes what
// it answers before the first of them does.
type Answering interface{ Answer(c Core) }

// PromptReader contributes whether the turn that a session is in began with the user's own
// prompt (UserBegan).
func PromptReader(fn func(session string) bool) Part {
	return Part{func(h *handle) { h.w.readers.UserBegan = fn }}
}

// UserBegan says whether the user began the turn that the session is in; false where nobody
// follows the turns.
func UserBegan(c Core, session string) bool {
	fn := c.Records().UserBegan
	return fn != nil && fn(session)
}

// ExtensionReader contributes the answers about the installed extensions.
func ExtensionReader(x installed.Extensions) Part {
	return Part{func(h *handle) { h.w.extensions = x }}
}

// Extensions answers about the installed extensions.
func Extensions(c Core) installed.Extensions { return c.(*handle).w.extensions }

func (h *handle) Records() *records.Readers { return &h.w.readers }

// FolderAt is the listed folder whose path holds dir (the deepest one),
// disabled ones included; "" when none does. The paths are those of the
// folders' records and of the launch specs the keeper holds: the entry is only
// in the second, a folder without a spec yet only in the first.
func FolderAt(c Core, dir string) string {
	if dir == "" {
		return ""
	}
	dirs := []string{dir}
	if r, err := fsx.RealPath(dir); err == nil {
		dirs = append(dirs, r)
	}
	var places []ipc.LaunchSpec
	listed := c.Facts().Folders()
	for _, f := range listed {
		if sp, ok := c.Facts().Spec(ipc.Folder(f)); ok {
			places = append(places, ipc.LaunchSpec{Service: ipc.Folder(f), Cwd: sp.Cwd})
		}
	}
	// Without the records the specs alone answer.
	_ = c.Tx(func(tx *store.Tx) error {
		recs, err := records.Folders(c, tx)
		for _, k := range recs.Known {
			if slices.Contains(listed, k.Short) {
				places = append(places, ipc.LaunchSpec{Service: ipc.Folder(k.Short), Cwd: k.Path})
			}
		}
		return err
	})
	online := decl.ServiceKindsOf(c.Declarations()).Are(decl.JudgedOnline)
	sp, ok := ipc.SpecAt(places, online, dirs...)
	if !ok {
		sp, _ = ipc.SpecAt(ipc.Respelled(places, fsx.RealPath), online, dirs...)
	}
	return sp.Name
}

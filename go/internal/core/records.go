package core

import (
	"errors"
	"slices"
	"time"

	"nestbox/internal/fsx"
	"nestbox/internal/ipc"
	"nestbox/internal/store"
)

// Reads of data one module keeps in its own tables that other modules need.
// The owning module contributes the reader (SessionReader, FolderReader,
// SubscriptionReader), so its tables' columns and state values stay its own: a
// change there is met by its own tests, and the readers' callers see only
// the types below.

// SessionRecord is one session as the module that keeps the
// sessions records it.
type SessionRecord struct {
	ID, LocalID, Address, Folder, Title, Kind string
	// State is the session's state as shown to people; Active says
	// whether it is still running in its folder's service.
	State      string
	Active     bool
	Transcript string // the transcript file's path; "" when not known
	// Claude is the Claude Code version a session nestbox claude opened
	// runs, as long as its process does, whatever its state; "" for every
	// other one, whose service names its version.
	Claude  string
	Created time.Time
	Updated time.Time
}

// AccountRead is an account the login was read as, by the hashes of its
// e-mail address and of its organisation's id, "" when none was given.
type AccountRead struct{ EmailHash, OrgHash string }

// KnownFolder is a short name the folders module has given, listed or
// retired, with its path.
type KnownFolder struct{ Short, Path string }

// FolderRecords is what the folders module records beyond the settings:
// every short name with its path, and every name the host has had,
// oldest first.
type FolderRecords struct {
	Known     []KnownFolder
	HostNames []string
}

// SessionReader contributes the reader of every recorded session.
func SessionReader(fn func(tx *store.Tx) ([]SessionRecord, error)) Part {
	return Part{func(h *handle) { h.w.sessionReader = fn }}
}

// FolderReader contributes the reader of the folders' records.
func FolderReader(fn func(tx *store.Tx) (FolderRecords, error)) Part {
	return Part{func(h *handle) { h.w.folderReader = fn }}
}

// SubscriptionReader contributes the reader of the items a session
// subscribed to itself, beside its folder's.
func SubscriptionReader(fn func(tx *store.Tx, session string) ([]any, error)) Part {
	return Part{func(h *handle) { h.w.subscriptionReader = fn }}
}

// AccountReader contributes the reader of every account the login was read
// as.
func AccountReader(fn func(tx *store.Tx) ([]AccountRead, error)) Part {
	return Part{func(h *handle) { h.w.accountReader = fn }}
}

// ErrNoReader is the error of Sessions, Folders and Accounts when no module
// contributed the reader.
var ErrNoReader = errors.New("no module keeps these records")

// Sessions reads every recorded session in tx.
func Sessions(c Core, tx *store.Tx) ([]SessionRecord, error) {
	h, ok := c.(*handle)
	if !ok || h.w.sessionReader == nil {
		return nil, ErrNoReader
	}
	return h.w.sessionReader(tx)
}

// Folders reads the folders' records in tx.
func Folders(c Core, tx *store.Tx) (FolderRecords, error) {
	h, ok := c.(*handle)
	if !ok || h.w.folderReader == nil {
		return FolderRecords{}, ErrNoReader
	}
	return h.w.folderReader(tx)
}

// OwnSubscriptions reads the items a session subscribed to itself in tx; none
// when no module keeps them.
func OwnSubscriptions(c Core, tx *store.Tx, session string) ([]any, error) {
	h, ok := c.(*handle)
	if !ok || h.w.subscriptionReader == nil {
		return nil, nil
	}
	return h.w.subscriptionReader(tx, session)
}

// Accounts reads every account the login was read as in tx.
func Accounts(c Core, tx *store.Tx) ([]AccountRead, error) {
	h, ok := c.(*handle)
	if !ok || h.w.accountReader == nil {
		return nil, ErrNoReader
	}
	return h.w.accountReader(tx)
}

// SessionAddresses maps the id and the local id of every recorded session
// that has an address to that address; empty when no module keeps the
// sessions' records.
func SessionAddresses(c Core, tx *store.Tx) map[string]string {
	addresses, _ := SessionNames(c, tx)
	return addresses
}

// SessionNames is SessionAddresses with a second map of the same sessions'
// titles, for those that have one.
func SessionNames(c Core, tx *store.Tx) (addresses, titles map[string]string) {
	addresses, titles = map[string]string{}, map[string]string{}
	recs, _ := Sessions(c, tx)
	for _, r := range recs {
		for _, id := range []string{r.ID, r.LocalID} {
			if id == "" {
				continue
			}
			if r.Address != "" {
				addresses[id] = r.Address
			}
			if r.Title != "" {
				titles[id] = r.Title
			}
		}
	}
	return addresses, titles
}

// SessionName is how a text names a session: its address, or, when none is
// known, "session <id>", with " in <folder>" when the folder is known.
func SessionName(addresses map[string]string, id, folder string) string {
	if a := addresses[id]; a != "" {
		return a
	}
	if folder != "" {
		return "session " + id + " in " + folder
	}
	return "session " + id
}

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
		if sp, ok := c.Facts().Spec(f); ok {
			places = append(places, ipc.LaunchSpec{Folder: f, Cwd: sp.Cwd})
		}
	}
	// Without the records the specs alone answer.
	_ = c.Tx(func(tx *store.Tx) error {
		recs, err := Folders(c, tx)
		for _, k := range recs.Known {
			if slices.Contains(listed, k.Short) {
				places = append(places, ipc.LaunchSpec{Folder: k.Short, Cwd: k.Path})
			}
		}
		return err
	})
	sp, _ := ipc.SpecAt(places, dirs...)
	return sp.Folder
}

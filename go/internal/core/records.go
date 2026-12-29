package core

import (
	"errors"
	"slices"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/claudecheck"
	"nestbox/internal/core/installed"
	"nestbox/internal/core/turns"
	"nestbox/internal/decl"
	"nestbox/internal/fsx"
	"nestbox/internal/ipc"
	"nestbox/internal/store"
)

// Reads of data one module keeps in its own tables that other modules need.
// The owning module contributes the reader (SessionReader, FolderReader,
// DeliveryReader, TalkReader), so its tables' columns and state values stay its own: a
// change there is met by its own tests, and the readers' callers see only
// the types below.

// SessionRecord is one session as the module that keeps the sessions records it.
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
	Mode    string // the permission mode that its hooks told last; "" when none did
	Created time.Time
	Updated time.Time
	// Ended is when it ended, zero while it runs; Gone says that it does not
	// come back: it was archived, or its folder was removed.
	Ended time.Time
	Gone  bool
	// Organization is the account it was begun under, as the hash of its
	// organisation, for Facts.OfAccountInUse; "" while it is not known.
	Organization string
	// Turns are its newest turns, with how each ended.
	Turns turns.List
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

// Delivery is what is set to come into the sessions of a folder or of the entry.
type Delivery struct {
	Items []any // the list in effect, as the settings hold it; empty for none
	// Turns says that nestbox begins turns there by itself, with a line of its own
	// that the sessions have to take.
	Turns bool
}

// DeliveryReader contributes the reader of what comes into a folder's sessions, by
// the settings in force.
func DeliveryReader(fn func(folder string) Delivery) Part {
	return Part{func(h *handle) { h.w.deliveryReader = fn }}
}

// DeliveryOf is what is set to come into the sessions of the folder; nothing when no
// module says.
func DeliveryOf(c Core, folder string) Delivery {
	if h, ok := c.(*handle); ok && h.w.deliveryReader != nil {
		return h.w.deliveryReader(folder)
	}
	return Delivery{Items: []any{}}
}

// Talk is one of a folder's sessions as a conversation with the user.
type Talk struct {
	ID, LocalID string
	// Open: it runs in the folder's service, not one opened by hand. Idle: it
	// is in no turn, waits for no answer and has no background work.
	Open, Idle bool
	// Said is the user's last word there, zero when none is recorded; Prompted
	// is its newest prompt, whoever sent it, and Started its start.
	Said, Prompted, Started time.Time
	// Signalled is its newest hook signal; Ended is when it ended, zero while
	// it runs, and Archived that it cannot be resumed.
	Signalled, Ended time.Time
	Archived         bool
	Tokens           int64  // in use at its last reply; 0 before one
	Mode             string // its permission mode, "" when no hook gave it
}

// TalkReader contributes the reader of a folder's sessions as conversations,
// the ended ones too.
func TalkReader(fn func(tx *store.Tx, folder string) ([]Talk, error)) Part {
	return Part{func(h *handle) { h.w.talkReader = fn }}
}

// UsageLimit is a usage limit of the account that is met: since when that is known, and
// until when it holds, zero where that is not known.
type UsageLimit struct {
	Met          bool
	Since, Reset time.Time
}

// UsageLimitReader contributes the usage limit that the readings of the account in use
// tell of.
func UsageLimitReader(fn func(tx *store.Tx) UsageLimit) Part {
	return Part{func(h *handle) { h.w.usageLimitReader = fn }}
}

// UsageLimitOf is the usage limit of the account in use as the readings have it; not met
// where no module reads the usage.
func UsageLimitOf(c Core, tx *store.Tx) UsageLimit {
	if h, ok := c.(*handle); ok && h.w.usageLimitReader != nil {
		return h.w.usageLimitReader(tx)
	}
	return UsageLimit{}
}

// LineTaker contributes whether a session of a folder in the permission mode
// takes a line from outside.
func LineTaker(fn func(folder, mode string) bool) Part {
	return Part{func(h *handle) { h.w.lineTaker = fn }}
}

// ModeReader contributes the permission mode a folder's sessions start in.
func ModeReader(fn func(folder string) string) Part {
	return Part{func(h *handle) { h.w.modeReader = fn }}
}

// CapabilityReader contributes what is known of a capability of a Claude Code
// version.
func CapabilityReader(fn func(version, name string) (claudecheck.Finding, bool)) Part {
	return Part{func(h *handle) { h.w.capabilityReader = fn }}
}

// HandReader contributes what is recorded of a session the user opened by hand,
// given the session its tool process names ("pid:<n>" or the id on Claude Code's
// command line): the id it is recorded under, the given one when it is not, and
// whether it is one of a service's, which no longer runs under it.
func HandReader(fn func(session string) (id string, service bool)) Part {
	return Part{func(h *handle) { h.w.handReader = fn }}
}

// AccountReader contributes the reader of every account the login was read
// as.
func AccountReader(fn func(tx *store.Tx) ([]AccountRead, error)) Part {
	return Part{func(h *handle) { h.w.accountReader = fn }}
}

// LoginReader contributes the read of the login before a query (WithLogin).
func LoginReader(fn func(answer func())) Part {
	return Part{func(h *handle) { h.w.loginReader = fn }}
}

// WithLogin has answer answer the call once the login was read just now or waited for enough.
func WithLogin(c Core, call *Call, answer func()) {
	call.Later()
	answered := func() {
		defer func() { // nobody else answers a call that is answered later; the loop logs the panic
			if p := recover(); p != nil {
				call.Fail(&api.Error{Code: api.CodeInternal, Message: "The answer could not be made.", Exit: api.ExitError})
				panic(p)
			}
		}()
		answer()
	}
	AfterLogin(c, answered)
}

// AfterLogin has then run once the login was read just now or waited for enough.
func AfterLogin(c Core, then func()) {
	if h, ok := c.(*handle); ok && h.w.loginReader != nil {
		h.w.loginReader(then)
		return
	}
	then()
}

// BootReader contributes the read of whether nestbox starts at boot (WithBoot).
func BootReader(fn func(answer func(starts string))) Part {
	return Part{func(h *handle) { h.w.bootReader = fn }}
}

// WithBoot calls answer, once, with whether nestbox starts with the host as the system
// service manager has it now: "on", "off", or "unknown".
func WithBoot(c Core, answer func(starts string)) {
	if h, ok := c.(*handle); ok && h.w.bootReader != nil {
		h.w.bootReader(answer)
		return
	}
	answer("unknown")
}

// OnlineReader contributes the folders whose services were online when an
// earlier warden last recorded them.
func OnlineReader(fn func() []string) Part {
	return Part{func(h *handle) { h.w.onlineReader = fn }}
}

// WereOnline are the folders whose services were online when an earlier warden
// last recorded them; during a switch of versions that is when it began. None
// when no module keeps the record.
func WereOnline(c Core) []string {
	h, ok := c.(*handle)
	if !ok || h.w.onlineReader == nil {
		return nil
	}
	return h.w.onlineReader()
}

// Answering is a module that others ask while they start: Answer contributes what
// it answers before the first of them does.
type Answering interface{ Answer(c Core) }

// ExtensionReader contributes the answers about the installed extensions.
func ExtensionReader(x installed.Extensions) Part {
	return Part{func(h *handle) { h.w.extensions = x }}
}

// Extensions answers about the installed extensions.
func Extensions(c Core) installed.Extensions { return c.(*handle).w.extensions }

// ErrNoReader is the error of Sessions, Folders and Accounts when no module
// contributed the reader.
var ErrNoReader = errors.New("no module keeps these records")

// recorded reads in tx with the reader that a module contributed.
func recorded[T any](c Core, tx *store.Tx, reader func(*Warden) func(*store.Tx) (T, error)) (none T, err error) {
	if h, ok := c.(*handle); ok && reader(h.w) != nil {
		return reader(h.w)(tx)
	}
	return none, ErrNoReader
}

// Sessions reads every recorded session in tx.
func Sessions(c Core, tx *store.Tx) ([]SessionRecord, error) {
	return recorded(c, tx, func(w *Warden) func(*store.Tx) ([]SessionRecord, error) { return w.sessionReader })
}

// Folders reads the folders' records in tx.
func Folders(c Core, tx *store.Tx) (FolderRecords, error) {
	return recorded(c, tx, func(w *Warden) func(*store.Tx) (FolderRecords, error) { return w.folderReader })
}

// Accounts reads every account the login was read as in tx.
func Accounts(c Core, tx *store.Tx) ([]AccountRead, error) {
	return recorded(c, tx, func(w *Warden) func(*store.Tx) ([]AccountRead, error) { return w.accountReader })
}

// Talks reads a folder's sessions as conversations in tx.
func Talks(c Core, tx *store.Tx, folder string) ([]Talk, error) {
	h, ok := c.(*handle)
	if !ok || h.w.talkReader == nil {
		return nil, ErrNoReader
	}
	return h.w.talkReader(tx, folder)
}

// TakesLine reports whether a session of the folder in the permission mode, ""
// when that is not known, takes a line from outside; it does when
// no module says otherwise.
func TakesLine(c Core, folder, mode string) bool {
	h, ok := c.(*handle)
	return !ok || h.w.lineTaker == nil || h.w.lineTaker(folder, mode)
}

// StartMode is the permission mode the folder's sessions start in; "" when
// it is not known.
func StartMode(c Core, folder string) string {
	h, ok := c.(*handle)
	if !ok || h.w.modeReader == nil {
		return ""
	}
	return h.w.modeReader(folder)
}

// Capability is what was found out of a capability of a Claude Code version, by
// the version that the service in question runs; no other part of the program
// compares version numbers. known is false while it is being found out. What
// nothing could tell is Unknown, and counts as there; so is everything where no
// module keeps it.
func Capability(c Core, version, name string) (f claudecheck.Finding, known bool) {
	h, ok := c.(*handle)
	if !ok || h.w.capabilityReader == nil {
		return claudecheck.Finding{Capability: name, Result: claudecheck.Unknown}, true
	}
	return h.w.capabilityReader(version, name)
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
		if sp, ok := c.Facts().Spec(ipc.Folder(f)); ok {
			places = append(places, ipc.LaunchSpec{Service: ipc.Folder(f), Cwd: sp.Cwd})
		}
	}
	// Without the records the specs alone answer.
	_ = c.Tx(func(tx *store.Tx) error {
		recs, err := Folders(c, tx)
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

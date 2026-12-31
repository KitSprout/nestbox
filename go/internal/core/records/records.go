// Package records reads what one module keeps in its own tables and other modules need.
// The owning module contributes the reader (core.SessionReader, core.FolderReader and the
// others), so its tables' columns and state values stay its own: a change there is met by
// its own tests, and the readers' callers see only the types below.
package records

import (
	"errors"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/claudecheck"
	"nestbox/internal/core/turns"
	"nestbox/internal/store"
)

// Readers are what the modules contributed; one that is nil has no module that keeps it.
type Readers struct {
	Session    func(tx *store.Tx) ([]SessionRecord, error)
	Folder     func(tx *store.Tx) (FolderRecords, error)
	Account    func(tx *store.Tx) ([]AccountRead, error)
	Login      func(answer func())
	Boot       func(answer func(starts string))
	Online     func() []string
	Delivery   func(folder string) Delivery
	Talk       func(tx *store.Tx, folder string) ([]Talk, error)
	UsageLimit func(tx *store.Tx) UsageLimit
	Line       func(folder string, own int, mode string) bool
	LineLater  func(folder string) bool
	Closed     func(folder string, own int) bool
	Mode       func(folder string) string
	UserBegan  func(session string) bool
	Capability func(version, name string) (claudecheck.Finding, bool)
	Hand       func(session string) (id string, service bool)
	First      func(folder string) (session string)
	Named      func(folder string) Named
}

// Core is what a reading needs of the core, and Call a call that is answered later.
type (
	Core interface {
		Records() *Readers
		Host() string // the present name of this host
	}
	Call interface {
		Later()
		Fail(e *api.Error)
	}
)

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
	// come back: it was archived, the backend has it no more, or its folder was removed.
	Ended time.Time
	Gone  bool
	// BackendGone says of one that is Gone that it ended and was not archived: the backend
	// has it no more.
	BackendGone bool
	// NoProcess is since when an active session is known to have no process: the last one
	// ended, or its service did, and nothing has it open again yet. Zero for one that runs.
	NoProcess time.Time
	// Organization is the account it was begun under, as the hash of its
	// organisation, for Facts.OfAccountInUse; "" while it is not known.
	Organization string
	// Turns are its newest turns, with how each ended.
	Turns turns.List
	// OpenAtStop says that it was open until its service last stopped, or runs: the last
	// stop under its own account, where another one was in use since.
	OpenAtStop bool
}

// AccountRead is an account the login was read as, by the hashes of its
// e-mail address and of its organisation's id, "" when none was given.
type AccountRead struct{ EmailHash, OrgHash string }

// KnownFolder is a short name the folders module has given, listed or
// retired, with its path.
type KnownFolder struct {
	Short, Path string
	Retired     bool // the folder was removed; the name is never given again
}

// FolderRecords is what the folders module records beyond the settings:
// every short name with its path, and every name the host has had, each
// oldest first.
type FolderRecords struct {
	Known     []KnownFolder
	HostNames []string
}

// Delivery is what is set to come into the sessions of a folder or of the entry.
type Delivery struct {
	Items []any // the list in effect, as the settings hold it; empty for none
	// Turns says that nestbox begins turns there by itself, with a line of its own
	// that the sessions have to take.
	Turns bool
	// NewOnly says that each such turn is one of a new session, and none one of a
	// session of the folder's service.
	NewOnly bool
	// Below says that nestbox shows the user a notice there below an answer.
	Below bool
	// Brings says that an item brings messages in, which the user is shown above an answer.
	Brings bool
}

// DeliveryOf is what is set to come into the sessions of the folder; nothing when no
// module says.
func DeliveryOf(c Core, folder string) Delivery {
	if r := c.Records(); r.Delivery != nil {
		return r.Delivery(folder)
	}
	return Delivery{Items: []any{}}
}

// Talk is one of a folder's sessions as a conversation with the user.
type Talk struct {
	ID, LocalID string
	// Open: it runs, and was not opened by hand. Idle: it
	// is in no turn, waits for no answer and has no background work. Waits: it waits
	// for the user's answer, by what its hooks told.
	Open, Idle, Waits bool
	// Said is the user's last word there, zero when none is recorded; Prompted
	// is its newest prompt, whoever sent it, and Started its start.
	Said, Prompted, Started time.Time
	// Signalled is its newest hook signal; Ended is when it ended, zero while
	// it runs, and Archived that it cannot be resumed.
	Signalled, Ended time.Time
	Archived         bool
	Tokens           int64      // in use at its last reply; 0 before one
	Mode             string     // its permission mode, "" when no hook gave it
	Turns            turns.List // its newest turns, as in SessionRecord
}

// UsageLimit is a usage limit of the account that is met: since when that is known, and
// until when it holds, zero where that is not known.
type UsageLimit struct {
	Met          bool
	Since, Reset time.Time
}

// UsageLimitOf is the usage limit of the account in use as the readings have it; not met
// where no module reads the usage.
func UsageLimitOf(c Core, tx *store.Tx) UsageLimit {
	if r := c.Records().UsageLimit; r != nil {
		return r(tx)
	}
	return UsageLimit{}
}

// FirstSession is the id of the folder's session that is to be open first after its service
// starts; "" for none.
func FirstSession(c Core, folder string) string {
	if r := c.Records().First; r != nil {
		return r(folder)
	}
	return ""
}

// Named are the sessions that Claude Code was told to take up first at a start of a folder's
// service and that are not open since, by when each is open; zero while the folder is not
// online.
type Named map[string]time.Time

// NamedFirst are those sessions of the folder.
func NamedFirst(c Core, folder string) Named {
	if r := c.Records().Named; r != nil {
		return r(folder)
	}
	return nil
}

// WithLogin has answer answer the call once the login was read just now or waited for enough.
func WithLogin(c Core, call Call, answer func()) {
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
	if r := c.Records(); r.Login != nil {
		r.Login(then)
		return
	}
	then()
}

// WithBoot calls answer, once, with whether nestbox starts with the host as the system
// service manager has it now: "on", "off", or "unknown".
func WithBoot(c Core, answer func(starts string)) {
	if r := c.Records(); r.Boot != nil {
		r.Boot(answer)
		return
	}
	answer("unknown")
}

// WereOnline are the folders whose services were online when an earlier warden
// last recorded them; during a switch of versions that is when it began. None
// when no module keeps the record.
func WereOnline(c Core) []string {
	r := c.Records()
	if r.Online == nil {
		return nil
	}
	return r.Online()
}

// ErrNoReader is the error of Sessions, Folders and Accounts when no module
// contributed the reader.
var ErrNoReader = errors.New("no module keeps these records")

// recorded reads in tx with the reader that a module contributed.
func recorded[T any](tx *store.Tx, read func(*store.Tx) (T, error)) (none T, err error) {
	if read != nil {
		return read(tx)
	}
	return none, ErrNoReader
}

// Sessions reads every recorded session in tx.
func Sessions(c Core, tx *store.Tx) ([]SessionRecord, error) {
	return recorded(tx, c.Records().Session)
}

// Folders reads the folders' records in tx.
func Folders(c Core, tx *store.Tx) (FolderRecords, error) {
	return recorded(tx, c.Records().Folder)
}

// Accounts reads every account the login was read as in tx.
func Accounts(c Core, tx *store.Tx) ([]AccountRead, error) {
	return recorded(tx, c.Records().Account)
}

// Talks reads a folder's sessions as conversations in tx.
func Talks(c Core, tx *store.Tx, folder string) ([]Talk, error) {
	r := c.Records()
	if r.Talk == nil {
		return nil, ErrNoReader
	}
	return r.Talk(tx, folder)
}

// TakesLine reports whether a session of the folder in the permission mode, ""
// when that is not known, takes a line from outside; it does when
// no module says otherwise. own is the number of a session that nestbox opened, which
// has a settings file of its own, and 0 for one of the folder's service.
func TakesLine(c Core, folder string, own int, mode string) bool {
	r := c.Records()
	return r.Line == nil || r.Line(folder, own, mode)
}

// ClosedOutside reports whether Claude Code's settings keep a session of the folder from
// what comes from outside: a hook of nestbox's could wake it all the same, which is not
// done. own is as for TakesLine.
func ClosedOutside(c Core, folder string, own int) bool {
	r := c.Records()
	return r.Closed != nil && r.Closed(folder, own)
}

// TakesLineLater reports whether a session of the folder in any permission mode takes such a
// line from the next start of its service on, once something there has nestbox write one.
func TakesLineLater(c Core, folder string) bool {
	r := c.Records()
	return r.LineLater == nil || r.LineLater(folder)
}

// StartMode is the permission mode the folder's sessions start in; "" when
// it is not known.
func StartMode(c Core, folder string) string {
	r := c.Records()
	if r.Mode == nil {
		return ""
	}
	return r.Mode(folder)
}

// Capability is what was found out of a capability of a Claude Code version, by
// the version that the service in question runs; no other part of the program
// compares version numbers. known is false while it is being found out. What
// nothing could tell is Unknown, and counts as there; so is everything where no
// module keeps it.
func Capability(c Core, version, name string) (f claudecheck.Finding, known bool) {
	r := c.Records()
	if r.Capability == nil {
		return claudecheck.Finding{Capability: name, Result: claudecheck.Unknown}, true
	}
	return r.Capability(version, name)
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

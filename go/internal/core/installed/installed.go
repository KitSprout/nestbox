// Package installed is what the module extensions tells the other modules of the
// installed extensions. That module alone keeps their rows and reads their manifests; the
// others ask it for what they need by the contributor of this interface
// (core.ExtensionReader).
package installed

import (
	"context"
	"time"

	"nestbox/internal/extform"
	"nestbox/internal/manifest"
	"nestbox/internal/manifest/ack"
	"nestbox/internal/manifest/envelope"
	"nestbox/internal/store"
)

// NotifyChanged is sent, with the extension's name, when an extension was added,
// set, updated or removed, once it was read again.
const NotifyChanged = "extension_changed"

// NotifyOpened is sent, with the extension's name, when the channel of its background
// service was opened: what waits for it can be handed over.
const NotifyOpened = "extension_opened"

// NotifyCalled is sent with a Called when a session calls an extension's tool;
// the inbox lets that extension report to the session while it is open.
const NotifyCalled = "extension_called"

// Called is the data of NotifyCalled.
type Called struct {
	Extension string
	Session   string // the calling session's id
}

// Taking is how an extension of the contract takes the items of the inbox.
type Taking struct {
	// Subscribe are its entries: one without a run is taken by the channel of its background
	// service, or its program asks for the items.
	Subscribe []manifest.Take
	// Channel says that its background service has a channel, which takes them all, Room of
	// them at once, 0 while it is not open. Off: the user keeps that service off, so that
	// the entries with a run serve, and the others wait.
	Channel, Off bool
	Room         int
}

// Poll is what a program asks for: at most Limit items, within Wait where there are none.
type Poll struct {
	Extension string
	Limit     int
	Wait      time.Duration
	// Began is when the program began to ask; zero where that is not known. Gone says that
	// it is no longer there; it can be nil.
	Began time.Time
	Gone  func() bool
}

// Extensions answers about the installed extensions.
type Extensions interface {
	Known
	Files

	// Fresh reads the extension name again, or every one when name is "", in a
	// worker, and then calls then in the loop: whoever answers a question from
	// outside asks first, so that an extension changed on the disk is seen.
	Fresh(name string, then func())
	// Changed reads every extension again at once and tells the modules that the
	// one of the name was added, set, updated or removed.
	Changed(name string)
	// Listed gives then, in the loop, the extensions as nestbox extensions lists
	// them, or the one of the name; read in a worker. The error says why they could
	// not be read.
	Listed(name string, then func([]extform.Listed, error))

	// Looked says that somebody looks at how the host stands: the health checks run that
	// run then, and then is called once they have ended, or were waited for long enough.
	Looked(then func())

	// NoteFailure keeps why an item could not be handed to the extension, which
	// its state then shows; "" takes it back. Failing are the extensions that
	// have such a reason.
	NoteFailure(name, reason string) error
	Failing() []string
	// Targets are the targets that the extensions registered, by the extension, in the
	// order it gave them; SetTargets puts those of the scheme that one registers in place
	// of its earlier ones.
	Targets(tx *store.Tx) (map[string][]extform.Target, error)
	SetTargets(tx *store.Tx, name, scheme string, targets []extform.Target) error
	// ServicesTake says what the background service of an extension takes, each -1
	// when it is not known; the module that measures the services does at its start.
	ServicesTake(of func(name string) (memoryMB, logsMB int64))
	// ReportsStand says how far the report of the host is with an extension; the module
	// that gives it does at its start.
	ReportsStand(of func(name string) extform.ReportNote)
	// Carry hands something to the extension over the channel of its background service,
	// where that is what takes it; false where a program is run for it (Hand). form makes it
	// for the number of the extension's interface, limit is how long it may take, and done
	// gets what became of it, once: also where the extension says it by a request.
	Carry(name, id string, form func(number int) (envelope.Envelope, error), limit func(m *manifest.Manifest) time.Duration, done func(extform.Outcome)) bool
	// Taking is how the extension takes the items of the inbox now, by its manifest as it was
	// read last; false while a program is run for each, or it cannot be used.
	Taking(name string) (Taking, bool)
	// PolledBy gives what an extension's program asks for of the inbox; that does at its
	// start.
	PolledBy(give func(name string, asks Poll, done func([]envelope.Envelope, error)))
	// AcknowledgedBy takes what an extension says by a request of what it was handed: each
	// module that hands something over does at its start. known says that the id is of
	// something the module handed to the extension and that waits for its word, or was the
	// last to get one, and err that the word could not be kept.
	AcknowledgedBy(take func(name, id string, said ack.Said) (known bool, err error))
	// ProgressedBy takes how far a message has come that an extension carries to one of
	// its targets; the inbox does at its start. handed is false for a message that was not
	// handed to the extension for one.
	ProgressedBy(take func(tx *store.Tx, name, id, state, note string) (handed bool, err error))
	// MessagesBy has m answer what the extensions ask about messages; the inbox does at its
	// start.
	MessagesBy(m Messages)
}

// Messages are the inbox as an extension's program reaches it by the contract, whatever
// carries its request.
type Messages interface {
	// Answer answers a request of the extension x, whose credential was looked at; is is
	// false for one that is not about messages.
	Answer(x *extform.Installed, e envelope.Envelope) (a envelope.Answer, is bool)
	// Found writes a message that a run of the extension at set times found. One whose own id
	// is known already is answered as a duplicate. At their rate the messages of the
	// extension wait, and none is refused for it: where next is not zero nothing was done, and
	// it can be asked for again then. An error of which retry is true says that nestbox does
	// not take the message now.
	Found(x *extform.Installed, e envelope.Envelope) (a envelope.Answer, next time.Time)
	// Refused records a request that nobody known made, where it is a message.
	Refused(name string, e envelope.Envelope)
	// Ways is how the messages that the extension sends come in, by the lists of the folders
	// and, under "", by that for messages of no folder.
	Ways(name string, folders []string) map[string]extform.DeliveryWay
}

// Known is what was read last. It is asked in the loop and looks at no file.
type Known interface {
	// Sending is what the user chose for the extension's messages; false when
	// none of the name is installed or it was given no credential.
	Sending(name string) (extform.Sending, bool)
	// Silent says why the extension may not send nor say anything of messages
	// now, whatever is kept of it; "" when it may.
	Silent(name string) string
	// Inboxes are the inbox extensions, by their names.
	Inboxes() []extform.InboxExtension
	// Gone says whether no extension of the name is installed, or one that has
	// no messages; one whose record cannot be read is not gone, and none is while
	// their folder could not be listed.
	Gone(name string) bool
	// Schemes are the kinds of target that the manifest of the extension name declares
	// now, also while it rests; known is false while that cannot be said, because the
	// manifest does not read or its inbox is passed over.
	Schemes(name string) (schemes []manifest.Scheme, known bool)
	// Reporters are the extensions whose report is turned on, with what was
	// chosen; unread are those whose record cannot be read.
	Reporters() (on map[string]manifest.ReportChoice, unread []string)
	// Read says whether it is known which extensions are installed: false while their
	// rows could not be read since the warden's start.
	Read() bool
	// Versions are the versions that each installed extension has.
	Versions() []Versions
	// AfterSwitch is what became of the extensions that the version in use did not run,
	// after the last switch that the user asked for.
	AfterSwitch() extform.AfterSwitch
}

// Versions are those of one extension: the one in use and the one that --back goes to.
type Versions struct {
	Name, InUse, Previous string
	// Unread says that its record could not be read, so that neither is known.
	Unread bool
	// Folder holds a folder for each version. Lock keeps an update from placing one
	// there until release; busy while one is under way, which its record may not name
	// yet.
	Folder string
	Lock   func() (release func(), busy bool, err error)
}

// Files reads the files as they are. It is asked in a worker.
type Files interface {
	// Hand hands something to an extension once, its program run with environ.
	Hand(ctx context.Context, h extform.Handing, environ []string) extform.Outcome
	// Ready says whether Hand would come to run something now: false while the extension
	// cannot be run, as where a program is missing or this nestbox is too old for it.
	Ready(h extform.Handing, environ []string) bool
	// Found are the installed extensions, by their names.
	Found() []Found
	// Clashes are the names of the installed extensions that are among words, the
	// first words of a nestbox's own commands.
	Clashes(words []string) []string
}

// Found is an installed extension as a switch of versions looks at it.
type Found struct {
	Name, Version string
	Dir           string // where its manifest and code are; "" when that is not known
	InPlace       string // the folder of the user's it runs in; "" for one that was fetched
	Problem       string // why it cannot be used; "" when it can
}

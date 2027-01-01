// Package change is the core's service for nestbox changes through the
// user: a change kind's module computes what a change does and carries it
// out; the service keeps the pending change, the one text that a yes
// is asked for, in the entry and at a terminal, its record, its expiry, superseding,
// one apply at a time for each file and the retries from the failed step. It runs
// in the warden's loop and reaches the rest of the warden through Warden.
package change

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"nestbox/internal/api"
	"nestbox/internal/clock"
	"nestbox/internal/core/confirm"
	"nestbox/internal/core/socket"
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/logx"
	"nestbox/internal/settings"
	"nestbox/internal/store"
)

// Caller is who asked for a change, as the warden identified it.
type Caller = socket.Caller

// CodeApplyStalled is the event of a confirmed change that failed to apply
// several times; it is closed once the change is applied or refused.
var CodeApplyStalled = events.Define("change_apply_stalled", events.Action, events.Brief("change {change} stalled"),
	events.Says("", "{change} failed to apply {failures} times.", "Run 'nestbox changes show {change}' to see why."),
	events.Doc("A confirmed change failed to apply several times, so it is not in effect yet; nestbox keeps retrying from the failed step, and the error of the last try is in the event's error field. It closes once the change is applied; nestbox changes reject ends the change instead."))

// Warden is what the service needs of the warden. Every method is called in
// the warden's loop.
type Warden interface {
	Now() time.Time
	Log() *logx.Logger
	// At runs f at t in the loop; Post runs f after the current message.
	At(t time.Time, name string, f func()) Timer
	Post(f func())
	// Run calls a kind's function for module, keeping a panic from ending
	// the loop.
	Run(module string, f func())
	// Tx runs fn in the loop's open transaction, or one of its own.
	Tx(fn func(*store.Tx) error) error
	Emit(code *events.Code, o events.Occurrence)
	Resolve(code *events.Code, folder, key string)
	// Kind is the declaration of a kind of change; false for a name that none has.
	Kind(name string) (decl.ChangeKind, bool)
	// Expiry is how long a pending change waits for its confirmation now.
	Expiry() time.Duration
	// ReadOthers says whether the session has others' text in its current turn.
	ReadOthers(session string) bool
	// Address is a session's address, "" when it is not known.
	Address(session string) string
	// Mode is the permission mode of the session that calls, "" when it is not known.
	Mode(c Caller) string
	// HooksRun says whether the hooks of the caller's folder run, as far as nestbox
	// knows: without them the question cannot show the change.
	HooksRun(c Caller) bool
	// Unreadable says why one of nestbox's settings files, by its name, cannot be read
	// as it stands; "" when it can, and for any other name.
	Unreadable(file string) string
	// Home is a path as a person reads it, with ~ for the home folder.
	Home(path string) string
	// Database is where the changes are recorded.
	Database() string
}

// Timer is a timer of the loop.
type Timer interface{ Stop() bool }

// Kind is one kind of nestbox change, registered by the module that
// owns it: adding a folder, start options, a Claude Code setting, a nestbox
// setting and so on. The module computes what a change does and carries it
// out; the core keeps the pending change, its confirmation, its record and
// its retries.
type Kind struct {
	Name string // as its declaration (decl.ChangeKind), which says what its content holds
	// Answers says that the module serves the kind's operation itself, since its
	// answer holds more or it has to look first; else the core proposes what the
	// operation is given.
	Answers bool
	// Plan computes what the content would do. It runs in the loop and
	// reads only the database and the facts. An error made with Refuse is
	// a refusal for the content, recorded as change_refused.
	Plan func(r PlanRequest) (Plan, error)
	// Prepare, when set, finds out before Plan what cannot be read in the
	// loop, and calls done in the loop, at once or later: with what it found, which
	// Plan gets, or with why the change is refused. Only a proposal made with
	// ProposeThen waits for it; Plan must do without it too.
	Prepare func(r PlanRequest, done func(found any, err error))
	// Apply carries out a confirmed change, or one that needs none, from
	// the step after a.Progress(). It calls a.Done, a.Fail or a.Refuse,
	// at once or later from a worker's result, and a.Rest while it only waits.
	Apply func(a *Applying)
	// Revert gives the content of the change that undoes r; nil: the kind
	// cannot be reverted.
	Revert func(r confirm.Record) (json.RawMessage, error)
	// Instead, when set, says of a change that cannot be reverted what to do, in a
	// sentence ("Run 'nestbox remove docs' to take docs off the list."); else it is
	// what the kind's declaration says. Of a kind that can be, it says what comes of
	// rejecting a change that still waits.
	Instead func(r confirm.Record) string
	// Stored, when set, brings a change that waits, as an earlier build stored it, to
	// the form of today.
	Stored func(r *confirm.Record)
	// Ended, when set, learns that a pending change ended without being
	// applied (rejected, expired or superseded): an add releases the short
	// name it reserved, a direct edit restores the file.
	Ended func(r confirm.Record)
	// Outcome, when set, says in one sentence what is true now of an
	// applied change's target ("notes is online."), read when the state is
	// asked for, so a command's result line names it.
	Outcome func(r confirm.Record) string
	// Unshown, when set, is the part of it that names the folders which must restart before
	// the user is shown the messages that the change has come in there; "" for none.
	Unshown func(r confirm.Record) string
	// Waiting, when set, says in one sentence what a change still being
	// applied waits for ("notes will be removed when it is idle."); ""
	// when it says nothing.
	Waiting func(r confirm.Record) string
	// Replaces, when set, gives every file that a change replaces, or was to: its text
	// can name the first ones alone.
	Replaces func(r confirm.Record) []string
	// Stop, when set, ends what an apply under way waits for, a preparation, which the
	// change then fails with; false when there is nothing that can be ended.
	Stop func(r confirm.Record) bool
	// Output, when set, is the path of the file that holds what a program printed that
	// ran for the change; "" when none did.
	Output func(r confirm.Record) string
	// More, when set, is what there is to know of the change beside its text, for who
	// looks at it; "" for nothing.
	More   func(r confirm.Record) string
	module string
}

// ThisChange stands in a plan's rows for the id of the change, which it gets once it
// is planned.
const ThisChange = "\x00id\x00"

// PlanRequest is what Plan gets.
type PlanRequest struct {
	Content  json.RawMessage
	Caller   Caller
	RevertOf string
	Found    any // what Prepare found; nil without it
}

// Plan is what a change does, as its kind computed it.
type Plan struct {
	Target string // what it changes, in words: "folder web", "the user settings"
	What   string // the change in one line, as a list shows it: "model: opus -> sonnet"
	// Sentence is the summary of what the user is asked, in a session and at a
	// terminal alike: one sentence that is true alone and short enough to be read
	// whole on a phone ("Enable docs and start its service now?"). What the change
	// deletes, which folder it trusts and which others it reaches is in it. "" makes
	// one of Target, What and Timing.
	Sentence string
	Timing   string
	// Lines are the rows below it, each in words, mostly "<name>: <what>": the file
	// and what it is, the values, when it takes effect, what else the change reaches.
	Lines []string
	// Short says that Sentence and Lines are short sentences of the same rank
	// (confirm.Parts).
	Short bool
	// Diff is what changes in the files, line by line; it is not in the text, and
	// shown with the change.
	Diff string
	// Targets are what the change writes, every part of it: a newer pending
	// change with one of them supersedes this one, and changes of one file apply
	// one after the other. None is the target in words.
	Targets []confirm.Target
	Folder  string // the folder it is for; "" for the host, or for several
	// Content, when set, replaces the content that was given: the same change
	// asked for in two ways is recorded as one.
	Content any
	// NeedsConfirm says that the kind asks for a yes whoever proposes; what a session
	// asks for needs one all the same.
	NeedsConfirm bool
	Yes          bool   // the content says that the command does not ask (Proposal.Yes)
	NoExpiry     bool   // a pending direct edit never expires
	Old, New     string // for a setting applied at once
	Details      any    // recorded as JSON with the change
	Source       string // replaces the source the core derives from the caller
}

// Proposal is a change submitted to the core.
type Proposal struct {
	Kind    string
	Content json.RawMessage
	Caller  Caller
	TTY     bool // the caller has a real terminal: it asks the yes/no question
	Yes     bool // the command was given --yes: it states the change and does not ask
	Named   bool // it came by the operation that names its kind, as the tool does
	// Made says that a module made the content for the caller, who gave none of it.
	Made     bool
	RevertOf string // the change it undoes
	// PartOf is the change being applied that this one carries out a part of: it
	// does not wait for that one, and is ahead of all that do.
	PartOf string
	found  any // what the kind's Prepare found
}

// Proposed is the core's answer to a proposal: the change as it is recorded, and
// what the command that asked does next.
type Proposed struct {
	RecordReply
	// Ask says that the command asks the yes/no question at its real terminal;
	// Yes that, given --yes, it confirms without asking.
	Ask           bool `json:"ask,omitempty"`
	Yes           bool `json:"yes,omitempty"`
	NeedsConfirm  bool `json:"needs_confirmation"`
	AppliedAtOnce bool `json:"applied_at_once"`
	// AtTerminal says that the session that asked cannot confirm it: its permission
	// mode denies the question.
	AtTerminal bool `json:"at_terminal,omitempty"`
	// HooksBroken says that it cannot, since the hook that shows the change in the
	// question does not run in its folder.
	HooksBroken bool `json:"hooks_broken,omitempty"`
	// Outcome is, for a change applied at once, what is true now of its
	// target (StateReply.Outcome).
	Outcome string `json:"outcome,omitempty"`
	Unshown string `json:"unshown,omitempty"` // the part of it that Kind.Unshown gives
	// Sessions are the changes that sessions had asked for and that waited, whose place
	// this one takes.
	Sessions []string `json:"replaces_of_sessions,omitempty"`
}

// refused is an error a kind returns from Plan for the content.
type refused struct{ reason, msg string }

func (r *refused) Error() string { return r.msg }

// Refuse makes the error a kind's Plan returns when it refuses the content
// (a forbidden bypass, a blacklisted key, a settings file that cannot be
// written): the request is refused, exit 1, and change_refused recorded.
func Refuse(reason, message string) error { return &refused{reason, message} }

// ReasonOf is the reason code of an error that Refuse made; "" for any other.
func ReasonOf(err error) string {
	var r *refused
	if errors.As(err, &r) {
		return r.reason
	}
	return ""
}

// recordedForATerminal are the refusals of a person's own request at a
// terminal that are still recorded: a forbidden bypass, a blacklisted key and
// a Claude Code settings file that cannot be written. A typing mistake, an
// unknown name or a cancel at the terminal is the person's own and is not.
var recordedForATerminal = map[string]bool{"bypass_forbidden": true, "blacklisted": true, "settings_managed": true,
	"settings_file_unwritable": true, "settings_file_invalid": true}

// Applying is one apply of a change, handed to its kind.
type Applying struct {
	s      *Service
	rec    confirm.Record
	ended  bool
	Change confirm.Record
}

// Progress is the kind's marker of the last step done, "" at the start.
func (a *Applying) Progress() string { return a.rec.Progress }

// Step records that a step is done, so a retry starts after it.
func (a *Applying) Step(progress string) {
	if a.ended {
		return
	}
	a.rec.Progress = progress
	a.s.save(a.rec)
}

// Restate replaces the text that the record keeps of the change, for one whose text
// holds what is gone once it is applied.
func (a *Applying) Restate(statement string) {
	a.rec.Statement, a.rec.StatementHash = statement, confirm.Hash(statement)
}

// Wrote records what the change found and wrote where it is applied to a value as it
// is then, not as it was when it was asked for: the values before and after, and the
// kind's details, nil to keep them.
func (a *Applying) Wrote(old, new string, details any) {
	if a.ended {
		return
	}
	a.rec.Old, a.rec.New = old, new
	if details != nil {
		if b, err := json.Marshal(details); err == nil {
			a.rec.Details = string(b)
		}
	}
	a.s.save(a.rec)
}

// Answer has the record keep what is told of the change once it is applied, which is true
// then and may not be later: the kind's own part of its details, under the name answer.
func (a *Applying) Answer(text string) {
	a.Add("answer", text)
}

// Add has the record keep one more thing among the kind's own part of its details.
func (a *Applying) Add(name string, value any) {
	d := map[string]json.RawMessage{}
	if a.ended || json.Unmarshal([]byte(a.rec.Details), &d) != nil {
		return
	}
	d[name], _ = json.Marshal(value)
	b, _ := json.Marshal(d)
	a.rec.Details = string(b)
	a.s.save(a.rec)
}

// Record is the change as it is recorded now.
func (a *Applying) Record() confirm.Record { return a.rec }

// Done says the change is applied.
func (a *Applying) Done() {
	if a.ended {
		return
	}
	a.ended = true
	a.s.applied(a.rec)
}

// Rest says that nothing is being written: the change waits for its folder to be
// idle or for its service, which can take long. Until it ends, changes of the
// same file go on; those of the same target still wait for it.
func (a *Applying) Rest() {
	if a.ended || a.s.running[a.rec.ID] == restsNow {
		return
	}
	a.s.running[a.rec.ID] = restsNow
	a.s.h.Post(a.s.next)
}

// Fail says the apply failed partway; it is retried from the last step after
// the retry wait, and never reverted by itself.
func (a *Applying) Fail(err error) {
	if a.ended {
		return
	}
	a.ended = true
	a.s.failed(a.rec, err)
}

// Later says that nothing was begun, since something else has to end first: the change is
// tried again after a wait, and none of it counts as a failure.
func (a *Applying) Later(why string) {
	if a.ended {
		return
	}
	a.ended = true
	delete(a.s.running, a.rec.ID)
	a.rec.Reason, a.rec.NextTry = why, a.s.h.Now().Add(confirm.RetryAfter(1))
	a.s.save(a.rec)
	a.s.next()
}

// Refuse says the change cannot be applied for its content; it ends failed
// with the reason and is not retried.
func (a *Applying) Refuse(err error) {
	if a.ended {
		return
	}
	a.ended = true
	a.s.refused(a.rec, err)
}

// Argument and reply types of the change operations.
type (
	ProposeArgs struct {
		Kind    string          `json:"kind"`
		Content json.RawMessage `json:"content"`
	}
	ConfirmArgs struct {
		ID string `json:"id"`
		// Summary and Details are what Claude Code's question showed, for a session's
		// call: the hook puts them in (QuestionReply).
		Summary string `json:"change,omitempty"`
		Details string `json:"details,omitempty"`
		// Yes: the command was given --yes and did not ask.
		Yes bool `json:"yes,omitempty"`
	}
	IDArgs struct {
		ID string `json:"id"`
	}
	StatusArgs struct {
		ID string `json:"id"`
		// Offset, when given, asks for what the file of the output holds from there on.
		Offset *int64 `json:"offset,omitempty"`
	}
	// QuestionReply is the text of a change for Claude Code's question. The summary is
	// called "change" there: the app on a phone orders a question's fields by their
	// names, and it is to stand above the details.
	QuestionReply struct {
		Summary string `json:"change"`
		Details string `json:"details"`
	}
	// StateReply is a change once it was answered or looked at: the change as it is
	// recorded, and what is to be told of it.
	StateReply struct {
		RecordReply
		Failures int `json:"failures,omitempty"`
		// Stopped says a stalled change was ended by a rejection; Steps are
		// the steps it had made, which stay.
		Stopped bool   `json:"stopped,omitempty"`
		Steps   string `json:"steps,omitempty"`
		// Outcome is what is true now of an applied change's target, as
		// its kind says it; "" when the kind says nothing.
		Outcome string `json:"outcome,omitempty"`
		Unshown string `json:"unshown,omitempty"` // the part of it that Kind.Unshown gives
		// Said is, for a session that confirmed it, the summary that the user said yes
		// to: Claude is not told what the question showed.
		Said string `json:"said,omitempty"`
		// Stuck says that it waits for a change that only the user can end: nothing
		// happens however long one looks.
		Stuck bool `json:"stuck,omitempty"`
		// Printed is what the file of the output holds from the offset that was asked
		// for, and Offset where that ends.
		Printed string `json:"printed,omitempty"`
		Offset  int64  `json:"offset,omitempty"`
	}
	// RecordReply is a change as every answer gives it.
	RecordReply struct {
		ID     string `json:"id" doc:"the change, as nestbox changes show takes it"`
		Kind   string `json:"kind" doc:"what sort of change it is, such as setting or folder_add"`
		Target string `json:"target" doc:"what it changes: a setting, a folder or a file"`
		State  string `json:"state" doc:"pending, applying, applied, failed, rejected, expired or superseded"`
		Reason string `json:"reason,omitempty" doc:"why it failed or ended, or is not applied yet; fell_back once the start options it set were put back, since a service did not come online with them"`
		// What is the change in one line, so a list says what each change does.
		What string `json:"what" doc:"the change in one line"`
		// Folder is the folder the change is for, "" for the host or for several.
		Folder      string `json:"folder,omitempty" doc:"the folder it is for, entry for the entry; null for the host, or for several"`
		Source      string `json:"source" doc:"-"`
		AskedBy     string `json:"asked_by" doc:"who asked: a session by its address, or its id where none is known, or a word such as terminal"`
		ConfirmedBy string `json:"confirmed_by,omitempty" doc:"who confirmed or rejected it, written as asked_by is; terminal, by --yes where nestbox add was told not to ask"`
		// AskedByAddress and ConfirmedByAddress are the addresses of the
		// session that asked for the change and of the one that confirmed or
		// rejected it, when a session did and its address is known.
		AskedByAddress     string    `json:"asked_by_address,omitempty" doc:"-"`
		ConfirmedByAddress string    `json:"confirmed_by_address,omitempty" doc:"-"`
		Created            time.Time `json:"created_at" doc:"when it was asked for"`
		Decided            time.Time `json:"decided_at,omitzero" doc:"when it was confirmed or rejected"`
		Applied            time.Time `json:"applied_at,omitzero" doc:"when it was applied"`
		// Expires is when a pending change expires; absent for one that
		// never does (a direct edit) and once it is no longer pending.
		Expires   time.Time `json:"expires_at,omitzero" doc:"when it expires unanswered, while it is pending"`
		Statement string    `json:"statement" doc:"the whole text that a yes is asked for"`
		Old       string    `json:"old,omitempty" doc:"the value before"`
		New       string    `json:"new,omitempty" doc:"the value after"`
		RevertOf  string    `json:"revert_of,omitempty" doc:"the change this one undoes"`
		// RevertedBy is the applied change that undid this one; its own
		// state stays as recorded.
		RevertedBy string `json:"reverted_by,omitempty" doc:"the change that undid this one"`
		// WaitsFor is the change of the same file that has to be applied or ended
		// before this one, which was confirmed, is written.
		WaitsFor string `json:"waits_for,omitempty" doc:"the change that has to be applied or ended before this one is"`
		Output   string `json:"output,omitempty" doc:"the file that holds the output of an extension's preparation"`
		Diff     string `json:"diff,omitempty" doc:"the lines that change in Claude Code's files"`
		// More is what there is to know beside the text, for the text of nestbox changes show.
		More string `json:"more,omitempty" doc:"-"`
		// Replaces are paths, whole.
		Replaces []string `json:"replaces,omitempty" doc:"every file that a restore replaces, or was to; null for another change" is:"list of text or null"`
	}
	// Changed is the JSON of a command that makes or answers a change.
	Changed struct {
		Message string `json:"message" doc:"what is true now, in one line"`
		RecordReply
	}
	ListArgs struct {
		All bool `json:"all,omitempty"`
	}
	ListReply struct {
		Changes []RecordReply `json:"changes" as:"rows" doc:"the changes, newest first"`
	}
)

// Service is the core's side of changes through the user.
type Service struct {
	h       Warden
	kinds   map[string]Kind
	active  map[string]*confirm.Record // pending and applying, by id
	expiry  map[string]Timer
	running map[string]running // the changes being applied now, by id
	retry   map[string]Timer   // id -> the timer of its next try
	order   map[string]uint64  // id -> order of entering applying, for changes decided at the same moment
	unknown map[string]bool    // the changes, by id, that were told to have no kind here
	seq     uint64
	owed    map[string]confirm.Record // how changes stand whose rows could not be written so far, by id
	settles Timer                     // the next try of those
	taken   map[string]bool           // the applying changes of a previous warden, by id, until Begin
}

// running is what a change being applied does now.
type running int

const (
	writesNow running = iota + 1 // it may write its files
	restsNow                     // it waits for something else (Applying.Rest)
)

// New returns the service over its warden.
func New(h Warden) *Service {
	return &Service{h: h, kinds: map[string]Kind{}, active: map[string]*confirm.Record{}, expiry: map[string]Timer{},
		running: map[string]running{}, retry: map[string]Timer{}, order: map[string]uint64{}, unknown: map[string]bool{},
		owed: map[string]confirm.Record{}}
}

// Register adds a kind of change, owned by module.
func (s *Service) Register(module string, k Kind) {
	if _, dup := s.kinds[k.Name]; dup {
		panic(fmt.Sprintf("change kind %q registered twice", k.Name))
	}
	k.module = module
	s.kinds[k.Name] = k
	for _, r := range s.active {
		if k.Stored != nil && r.Kind == k.Name {
			k.Stored(r)
		}
	}
}

// Load takes up the pending and applying changes a previous warden left:
// pending ones keep their expiry, applying ones are retried from their last
// step once Begin is called, in the order in which they were decided.
func (s *Service) Load() error {
	var recs []confirm.Record
	if err := s.h.Tx(func(tx *store.Tx) error {
		var err error
		recs, err = confirm.Active(tx.Tx)
		return err
	}); err != nil {
		return fmt.Errorf("pending changes: %w", err)
	}
	s.taken = map[string]bool{}
	slices.SortStableFunc(recs, func(a, b confirm.Record) int { return a.Decided.Compare(b.Decided) })
	for i := range recs {
		r := recs[i]
		s.active[r.ID] = &r
		if r.State == confirm.Applying {
			s.seq++
			s.order[r.ID] = s.seq
		}
		if r.State == confirm.Pending {
			s.armExpiry(r)
		} else {
			r.NextTry = time.Time{}
			s.taken[r.ID] = true
		}
	}
	return nil
}

// Begin lets the changes that Load took up be applied, now that every module has
// registered its kinds. One that a module proposes in its own start is applied at
// once, so that the modules after it find it in force, unless one of those holds it
// back.
func (s *Service) Begin() {
	s.taken = nil
	s.h.Post(s.next)
}

// save records how a change stands now that cannot be refused any more: it was made, or
// failed, or ended by itself. What cannot be written is owed.
func (s *Service) save(r confirm.Record) {
	s.keep(r)
	if err := s.record(r); err != nil {
		s.h.Log().WarnErr("core.change", logx.Code(err, "db_write"), "a change could not be recorded; it is tried again", "id", r.ID)
		s.owed[r.ID] = r
		s.settleLater()
	}
}

// record writes the row of a change, before it those that are owed: a later change is never
// recorded without the end of one before it, which the next warden would make over it.
func (s *Service) record(r confirm.Record) error {
	owed := slices.Collect(maps.Values(s.owed))
	err := s.h.Tx(func(tx *store.Tx) error {
		for _, o := range owed {
			if o.ID != r.ID {
				if err := confirm.Save(tx.Tx, o); err != nil {
					return err
				}
			}
		}
		return confirm.Save(tx.Tx, r)
	})
	if err == nil {
		clear(s.owed)
	}
	return err
}

// settleLater writes what is owed once there may be room again.
func (s *Service) settleLater() {
	if s.settles != nil {
		return
	}
	s.settles = s.h.At(s.h.Now().Add(confirm.RetryAfter(1)), "change_owed", func() {
		s.settles = nil
		for _, r := range s.owed {
			if s.record(r) != nil {
				s.settleLater()
			}
			return // the others went with it
		}
	})
}

// begin records a change, or an answer to one, before anything goes by it. Where it cannot be
// written the error says so, and nothing has changed: a change that is known to this warden
// alone would be gone with it.
func (s *Service) begin(r confirm.Record, what string) error {
	if err := s.record(r); err != nil {
		s.h.Log().WarnErr("core.change", logx.Code(err, "db_write"), "a change is refused, since it could not be recorded", "id", r.ID)
		return s.unrecorded(err, what)
	}
	s.keep(r)
	return nil
}

// CodeNotRecorded is the code of the refusal of a change that could not be recorded, which
// says nothing against the change: asked for again it can be made.
const CodeNotRecorded = "not_recorded"

func (s *Service) unrecorded(err error, what string) error {
	e := &api.Error{Code: CodeNotRecorded, Exit: api.ExitError, Message: "Nothing was changed: " + what + " could not be recorded (" + err.Error() + ")."}
	if store.Full(err) {
		e.Message = "Nothing was changed: the disk that holds " + s.h.Home(s.h.Database()) + " is full, so " + what + " could not be recorded."
		e.Where = "Make room on it, then try again."
	}
	return e
}

// NotRecorded says whether err is that refusal.
func NotRecorded(err error) bool {
	var e *api.Error
	return errors.As(err, &e) && e.Code == CodeNotRecorded
}

// keep notes how a change stands in memory.
func (s *Service) keep(r confirm.Record) {
	if r.State.Ended() {
		delete(s.active, r.ID)
		delete(s.order, r.ID)
	} else {
		if _, ok := s.order[r.ID]; !ok && r.State == confirm.Applying {
			s.seq++
			s.order[r.ID] = s.seq
		}
		rr := r
		s.active[r.ID] = &rr
	}
}

func (s *Service) get(id string) (confirm.Record, error) {
	if r, ok := s.active[id]; ok {
		return *r, nil
	}
	if r, ok := s.owed[id]; ok {
		return r, nil
	}
	var r confirm.Record
	err := s.h.Tx(func(tx *store.Tx) error {
		var err error
		r, err = confirm.Get(tx.Tx, id)
		return err
	})
	return r, err
}

// entryFolder is the entry's name among the folders.
const entryFolder = "entry"

// sourceOf names where a change came from.
func (s *Service) sourceOf(c Caller) string {
	switch c.Class {
	case decl.Terminal:
		return "terminal"
	case decl.ToolProcess, decl.Hook:
		if a := s.h.Address(c.Session); a != "" {
			return a
		}
		if c.Folder == entryFolder {
			return "the entry's session"
		}
		return fmt.Sprintf("a session of %s", c.Folder)
	}
	return c.String()
}

// checkContent refuses a kind that is not there yet, and a content with a field
// that the kind does not have or that the proposer may not write, naming those it
// can have: nothing that was asked for is dropped unsaid.
func (s *Service) checkContent(p Proposal) error {
	k, declared := s.h.Kind(p.Kind)
	if !declared {
		return nil // the kind of a test
	}
	bad := func(message string) error {
		return &api.Error{Code: api.CodeBadArgs, Exit: api.ExitUsage, Message: message}
	}
	if k.Reserved != "" {
		return bad("A change of kind " + k.Name + " " + settings.ReservedReason + ".")
	}
	by := decl.SetByCommand
	switch {
	case p.Caller.Class == 0 || p.RevertOf != "" || p.Made:
		by = decl.SetByNestbox
	case p.Caller.Class == decl.ToolProcess, p.Named:
		by = ""
	}
	if k.Content == nil || k.FieldNames() == "" {
		return nil // a hand edit, which the kind refuses from anybody
	}
	if name, instead := k.Refused(p.Content, by); instead != "" {
		return bad(fmt.Sprintf("A change of kind %s does not take %s: change %s.", k.Name, name, instead))
	} else if name != "" {
		return bad(fmt.Sprintf("A change of kind %s has no field %s; its fields are %s.", k.Name, name, k.FieldNames()))
	}
	if by == decl.SetByNestbox {
		return nil
	}
	err := json.Unmarshal(p.Content, reflect.New(reflect.TypeOf(k.Content)).Interface())
	if why, ok := decl.Misread(err); ok {
		return bad("The content of a change of kind " + k.Name + " does not read: " + why + ".")
	}
	var own *api.Error
	if errors.As(err, &own) { // a field with words of its own
		return own
	}
	return nil
}

// canonical is a content with the kind's fields in their order, so that the same
// change is recorded alike whoever asked for it.
func (s *Service) canonical(p Proposal, plan Plan) string {
	content := p.Content
	if plan.Content != nil {
		if b, err := json.Marshal(plan.Content); err == nil {
			return string(b)
		}
	}
	if len(content) == 0 {
		return "{}"
	}
	k, declared := s.h.Kind(p.Kind)
	if !declared || k.Content == nil {
		return string(content)
	}
	v := reflect.New(reflect.TypeOf(k.Content))
	if json.Unmarshal(content, v.Interface()) != nil {
		return string(content)
	}
	b, err := json.Marshal(v.Interface())
	if err != nil {
		return string(content)
	}
	return string(b)
}

// given is a content, an empty one where none was given.
func given(content json.RawMessage) json.RawMessage {
	if len(content) == 0 {
		return json.RawMessage("{}")
	}
	return content
}

// Propose submits a change: one that needs a confirmation is kept pending,
// any other applied at once and recorded. The revert of a change is the change that
// undoes it.
func (s *Service) Propose(p Proposal) (Proposed, error) {
	p.Content = given(p.Content)
	if err := s.checkContent(p); err != nil {
		return Proposed{}, err
	}
	if p.Kind == KindRevert {
		var err error
		if p, err = s.reverting(p); err != nil {
			return Proposed{}, err
		}
	}
	out, err := s.propose(p)
	out.Yes = (p.Yes || out.Yes) && out.Ask
	return out, err
}

// ProposeThen is Propose after the kind's Prepare; done gets its result, at
// once or later.
func (s *Service) ProposeThen(p Proposal, done func(Proposed, error)) {
	k, ok := s.kinds[p.Kind]
	if !ok || k.Prepare == nil {
		done(s.Propose(p))
		return
	}
	p.Content = given(p.Content)
	if err := s.checkContent(p); err != nil { // before anything is looked for
		done(Proposed{}, err)
		return
	}
	k.Prepare(PlanRequest{Content: p.Content, Caller: p.Caller, RevertOf: p.RevertOf}, func(found any, err error) {
		if err != nil {
			done(Proposed{}, s.refusedAtProposal(p, err))
			return
		}
		p.found = found
		done(s.Propose(p))
	})
}

// refusedAtProposal is the answer to a proposal that its kind refused, which is
// recorded where a refusal for the content is; another error is answered as it is.
func (s *Service) refusedAtProposal(p Proposal, err error) error {
	var rf *refused
	if !errors.As(err, &rf) {
		if store.Full(err) {
			return s.unrecorded(err, "the change")
		}
		return err
	}
	if p.Caller.Class != decl.Terminal || recordedForATerminal[rf.reason] {
		form, fields := RefusedBy(p.Caller, rf.reason)
		fields["subject"], fields["kind"], fields["message"] = "A change of kind "+p.Kind, p.Kind, rf.msg
		s.h.Emit(events.CodeChangeRefused, events.Occurrence{Folder: p.Caller.Folder, Form: form, Fields: fields})
	}
	return &api.Error{Code: rf.reason, Message: rf.msg, Exit: api.ExitError}
}

// askedInSession says that a change needs the user's yes whatever it is, since a
// session asks for it. Only a person at a terminal, and nestbox itself, which carries
// out what was confirmed or set before, go by what the kind says.
func askedInSession(c Caller) bool { return c.Class != 0 && c.Class != decl.Terminal }

// giveBack has the kind give back what the planning of a refused change set aside.
func (s *Service) giveBack(k Kind, p Plan) {
	if k.Ended != nil {
		s.h.Run(k.module, func() { k.Ended(confirm.Record{Kind: k.Name, State: confirm.Rejected, Details: detailsOf(p)}) })
	}
}

func (s *Service) propose(p Proposal) (Proposed, error) {
	k, ok := s.kinds[p.Kind]
	if !ok {
		return Proposed{}, &api.Error{Code: api.CodeBadArgs, Exit: api.ExitUsage,
			Message: fmt.Sprintf("nestbox has no change kind %q.", p.Kind)}
	}
	plan, err := k.Plan(PlanRequest{Content: p.Content, Caller: p.Caller, RevertOf: p.RevertOf, Found: p.found})
	if err == nil && p.Caller.Class != 0 {
		if err = s.unreadable(plan.Targets); err != nil {
			s.giveBack(k, plan)
		}
	}
	if err != nil {
		return Proposed{}, s.refusedAtProposal(p, err)
	}
	plan.NeedsConfirm = plan.NeedsConfirm || askedInSession(p.Caller)
	now := s.h.Now()
	var id string
	s.h.Tx(func(tx *store.Tx) error {
		id = confirm.NewID(func(c string) bool { return confirm.Taken(tx.Tx, c) })
		return nil
	})
	source := cmp.Or(plan.Source, s.sourceOf(p.Caller))
	if p.RevertOf != "" {
		source += ", reverting " + p.RevertOf
	}
	r := confirm.Record{ID: id, Kind: p.Kind, Target: plan.Target, Targets: plan.Targets, Folder: plan.Folder}
	if len(r.Targets) == 0 {
		r.Targets = []confirm.Target{{File: p.Kind + ":" + plan.Target}}
	}
	plan.Lines = slices.Clone(plan.Lines)
	for i, l := range plan.Lines {
		plan.Lines[i] = strings.ReplaceAll(l, ThisChange, id)
	}
	var replaced []confirm.Record
	if plan.NeedsConfirm {
		replaced = confirm.Replaced(s.pending(), r)
	}
	for _, old := range replaced {
		plan.Lines = append(slices.Clip(plan.Lines), confirm.ReplacesText(r, old, s.h.Home))
	}
	statement := confirm.Statement(confirm.Parts{Target: plan.Target, What: plan.What, Timing: plan.Timing, Sentence: plan.Sentence,
		Lines: plan.Lines, Short: plan.Short, ReadOthers: p.Caller.Class == decl.ToolProcess && s.h.ReadOthers(p.Caller.Session), RevertOf: p.RevertOf})
	r.Content, r.What, r.Statement, r.StatementHash = s.canonical(p, plan), plan.What, statement, confirm.Hash(statement)
	r.Source, r.AskedBy, r.NeedsConfirm, r.Created = source, p.Caller.String(), plan.NeedsConfirm, now
	r.Old, r.New, r.Details, r.RevertOf, r.Diff = plan.Old, plan.New, detailsOf(plan), p.RevertOf, plan.Diff
	if p.Caller.Class == decl.ToolProcess && !p.Caller.Hand {
		r.AskedSession = p.Caller.Session
	}
	out := Proposed{NeedsConfirm: plan.NeedsConfirm, Yes: plan.Yes}
	if plan.NeedsConfirm {
		r.State = confirm.Pending
		if !plan.NoExpiry {
			r.Expires = clock.Calendar(now).Add(s.h.Expiry())
		}
		out.Ask = p.TTY && p.Caller.Class == decl.Terminal
		if askedInSession(p.Caller) {
			out.AtTerminal, out.HooksBroken = s.h.Mode(p.Caller) == modeDenies, !s.h.HooksRun(p.Caller)
		}
		if err := s.begin(r, "the change"); err != nil {
			s.giveBack(k, plan)
			return Proposed{}, err
		}
		for _, old := range replaced {
			if sessionIn(old.AskedBy) != "" {
				out.Sessions = append(out.Sessions, old.ID)
			}
			old.State, old.Decided, old.Reason = confirm.Superseded, now, "replaced by "+id
			s.end(old)
		}
		s.armExpiry(r)
		out.RecordReply = s.row(r)
		s.h.Log().Info("core.change", "a change waits for confirmation", "id", id, "kind", p.Kind, "target", plan.Target)
		return out, nil
	}
	r.State, r.Decided = confirm.Applying, now
	if of, ok := s.order[p.PartOf]; ok {
		s.order[id] = of
	}
	if err := s.begin(r, "the change"); err != nil {
		delete(s.order, id)
		s.giveBack(k, plan)
		return Proposed{}, err
	}
	s.h.Log().Info("core.change", "a change is applied at once", "id", id, "kind", p.Kind, "target", plan.Target)
	s.next()
	cur, _ := s.get(id)
	out.RecordReply, out.AppliedAtOnce, out.Outcome = s.row(cur), true, s.outcome(cur)
	out.Unshown = s.unshown(cur)
	return out, nil
}

// detailsOf are a plan's details as the record has them.
func detailsOf(p Plan) string {
	if b, err := json.Marshal(p.Details); err == nil && p.Details != nil {
		return string(b)
	}
	return "{}"
}

// pending are the changes that wait for a yes.
func (s *Service) pending() []confirm.Record {
	var all []confirm.Record
	for _, r := range s.active {
		if r.State == confirm.Pending {
			all = append(all, *r)
		}
	}
	return all
}

func (s *Service) armExpiry(r confirm.Record) {
	if r.Expires.IsZero() {
		return
	}
	s.expiry[r.ID] = s.h.At(r.Expires, "change_expiry", func() {
		delete(s.expiry, r.ID)
		cur, ok := s.active[r.ID]
		if !ok || cur.State != confirm.Pending {
			return
		}
		e := *cur
		e.State, e.Decided = confirm.Expired, s.h.Now()
		s.end(e)
		s.h.Log().Info("core.change", "a change expired unconfirmed", "id", e.ID)
	})
}

// end records a pending change that ended without being applied and tells
// its kind.
func (s *Service) end(r confirm.Record) {
	s.save(r)
	s.ended(r)
}

// ended is end for a change that is recorded so.
func (s *Service) ended(r confirm.Record) {
	if t := s.expiry[r.ID]; t != nil {
		t.Stop()
		delete(s.expiry, r.ID)
	}
	if k, ok := s.kinds[r.Kind]; ok && k.Ended != nil {
		s.h.Run(k.module, func() { k.Ended(r) })
	}
}

// confirmed starts applying a confirmed change; one whose yes cannot be recorded waits on.
func (s *Service) confirmed(r confirm.Record, by string) (confirm.Record, error) {
	r.State, r.Decided, r.ConfirmedBy = confirm.Applying, s.h.Now(), by
	if err := s.begin(r, "the yes to "+r.ID); err != nil {
		return confirm.Record{}, err
	}
	if t := s.expiry[r.ID]; t != nil {
		t.Stop()
		delete(s.expiry, r.ID)
	}
	s.h.Log().Info("core.change", "a change was confirmed", "id", r.ID, "by", by)
	s.next()
	cur, _ := s.get(r.ID)
	return cur, nil
}

// next starts every applying change whose turn it is: one that none before it
// holds back, and whose next try is due.
func (s *Service) next() {
	for {
		r, k, ok := s.due()
		if !ok {
			return
		}
		s.running[r.ID] = writesNow
		a := &Applying{s: s, rec: r, Change: r}
		s.h.Run(k.module, func() { k.Apply(a) })
	}
}

// queued are the applying changes in the order in which they are applied, and by id
// the first change that holds each back: one before it that is about the same thing,
// or that writes the same file.
func (s *Service) queued() (queue []confirm.Record, held map[string]string) {
	for _, r := range s.active {
		if r.State == confirm.Applying {
			queue = append(queue, *r)
		}
	}
	sort.Slice(queue, func(i, j int) bool {
		a, b := queue[i], queue[j]
		if s.order[a.ID] != s.order[b.ID] {
			return s.order[a.ID] < s.order[b.ID]
		}
		return a.ID < b.ID // the parts of one change, in no order
	})
	held = map[string]string{}
	// The changes that wait for a folder or a service, themselves or behind one that
	// does: they keep nobody from their files, which nothing is written into.
	waiting := map[string]bool{}
	for _, r := range queue {
		for _, o := range queue {
			if !s.before(o, r) {
				continue
			}
			target := o.SharesTarget(r)
			if target {
				waiting[r.ID] = waiting[r.ID] || waiting[o.ID]
			}
			if held[r.ID] == "" && (target || !waiting[o.ID] && o.SharesFile(r)) {
				held[r.ID] = o.ID
			}
		}
		if s.running[r.ID] == restsNow {
			waiting[r.ID] = true
		}
	}
	return queue, held
}

// due is the first applying change that can start now. One that failed is set to
// its next try.
func (s *Service) due() (confirm.Record, Kind, bool) {
	queue, held := s.queued()
	now := s.h.Now()
	for _, r := range queue {
		if held[r.ID] != "" || s.taken[r.ID] || s.running[r.ID] != 0 {
			continue
		}
		k, ok := s.kinds[r.Kind]
		if !ok || k.Apply == nil {
			// The kind's module is not running in this build: the change
			// waits, applying, for a warden that has it.
			if !s.unknown[r.ID] {
				s.unknown[r.ID] = true
				s.h.Log().Warn("core.change", "unknown_kind", "a confirmed change has no kind to apply it", "id", r.ID, "kind", r.Kind)
			}
			continue
		}
		if r.NextTry.After(now) {
			s.tryAt(r)
			continue
		}
		return r, k, true
	}
	return confirm.Record{}, Kind{}, false
}

// waitsFor is the change that a confirmed one waits for; false when it waits for none.
func (s *Service) waitsFor(r confirm.Record) (confirm.Record, bool) {
	if r.State != confirm.Applying || s.running[r.ID] != 0 {
		return confirm.Record{}, false
	}
	_, held := s.queued()
	o, ok := s.active[held[r.ID]]
	if !ok {
		return confirm.Record{}, false
	}
	return *o, true
}

// stalled says that a change goes on failing: only its rejection ends it for sure.
func stalled(r confirm.Record) bool {
	return r.State == confirm.Applying && confirm.Stalled(r.Failures)
}

// waitText says of a change that it waits for o, how that one stands and what the
// user can do about it.
func (s *Service) waitText(o confirm.Record) string {
	text := "waits for " + o.ID
	why := fmt.Sprintf("'nestbox changes show %s' says why", o.ID)
	if next, held := s.waitsFor(o); held {
		return text + ", which " + s.waitText(next)
	}
	if k := s.kinds[o.Kind]; k.Waiting != nil && s.running[o.ID] == restsNow {
		if t := k.Waiting(o); t != "" {
			return text + ": " + strings.TrimSuffix(t, ".")
		}
	}
	if o.Failures > 0 && s.running[o.ID] != restsNow {
		text += ", which failed to apply " + timesText(o.Failures)
		if stalled(o) {
			return fmt.Sprintf("%s; %s, and 'nestbox changes reject %s' ends it", text, why, o.ID)
		}
		return text + " and is tried again; " + why
	}
	return text + ", which is being applied"
}

func timesText(n int) string {
	if n == 1 {
		return "once"
	}
	return strconv.Itoa(n) + " times"
}

// before says whether r is to wait for o where they are about the same thing or
// write the same file: o was decided earlier, or writes now. A part of a change and
// the change itself are of one moment and wait for each other in nothing.
func (s *Service) before(o, r confirm.Record) bool {
	return s.order[o.ID] < s.order[r.ID] || s.order[o.ID] > s.order[r.ID] && s.running[o.ID] == writesNow
}

// tryAt sets the timer of a failed change's next try.
func (s *Service) tryAt(r confirm.Record) {
	s.dropRetry(r.ID)
	s.retry[r.ID] = s.h.At(r.NextTry, "change_retry", func() {
		delete(s.retry, r.ID)
		s.next()
	})
}

func (s *Service) dropRetry(id string) {
	if t := s.retry[id]; t != nil {
		t.Stop()
		delete(s.retry, id)
	}
}

func (s *Service) applied(r confirm.Record) {
	delete(s.running, r.ID)
	r.State, r.Reason, r.AppliedAt, r.NextTry = confirm.Applied, "", s.h.Now(), time.Time{}
	s.save(r)
	if confirm.Stalled(r.Failures) {
		s.h.Resolve(CodeApplyStalled, "", r.ID)
	}
	s.h.Log().Info("core.change", "a change was applied", "id", r.ID, "kind", r.Kind)
	s.next()
}

func (s *Service) failed(r confirm.Record, err error) {
	delete(s.running, r.ID)
	r.Failures, r.Reason = r.Failures+1, err.Error()
	r.NextTry = s.h.Now().Add(confirm.RetryAfter(r.Failures))
	s.save(r)
	s.h.Log().WarnErr("core.change", logx.Code(err, "apply_failed"), "a change failed to apply; it is retried",
		"id", r.ID, "failures", r.Failures, "progress", r.Progress)
	if confirm.Stalls(r.Failures) {
		s.h.Emit(CodeApplyStalled, events.Occurrence{Key: r.ID,
			Fields: map[string]string{"change": r.ID, "kind": r.Kind, "error": err.Error(), "target": r.Target,
				"failures": strconv.Itoa(r.Failures)}})
	}
	s.next()
}

func (s *Service) refused(r confirm.Record, err error) {
	delete(s.running, r.ID)
	r.State, r.Reason = confirm.Failed, err.Error()
	s.save(r)
	if confirm.Stalled(r.Failures) {
		s.h.Resolve(CodeApplyStalled, "", r.ID)
	}
	s.h.Log().WarnErr("core.change", logx.Code(err, "apply_refused"), "a change could not be applied", "id", r.ID)
	s.next()
}

// Prune deletes the ended change records decided before cutoff; the last
// confirmed copies of nestbox's files are kept by their own module.
func (s *Service) Prune(cutoff time.Time) (int, error) {
	var n int
	err := s.h.Tx(func(tx *store.Tx) error {
		var err error
		n, err = confirm.Prune(tx.Tx, cutoff)
		return err
	})
	return n, err
}

// Records lists the recorded changes, newest first.
func (s *Service) Records() ([]confirm.Record, error) {
	var out []confirm.Record
	err := s.h.Tx(func(tx *store.Tx) error {
		var err error
		out, err = confirm.List(tx.Tx, 0)
		return err
	})
	for i := range out {
		if r, ok := s.owed[out[i].ID]; ok {
			out[i] = r
		}
	}
	return out, err
}

func refusalError(e *confirm.Refusal) *api.Error {
	return &api.Error{Code: e.Code, Message: e.Message, Exit: api.ExitError}
}

// NotAllowed is the refusal of a change asked for anywhere but the entry's
// sessions and a real terminal: one sentence that says where it can be
// asked for.
func NotAllowed() *api.Error {
	return &api.Error{Code: api.CodeNotAllowed, Exit: api.ExitNotAllowed,
		Message: "N" + decl.NotOwnTerminal[1:] + "; run it in your own terminal on the host, or ask in an entry session."}
}

// NotFromHere is the refusal of a change tool in a session that is not
// the entry's.
func NotFromHere() *api.Error {
	return &api.Error{Code: api.CodeNotAllowed, Exit: api.ExitNotAllowed,
		Message: "A listed folder's session cannot make nestbox changes; ask in a session of the host " +
			"entry, or run nestbox in a terminal on the host."}
}

// NotYours is the refusal of the tools that answer a change in a folder's session, for
// any but what that session asked for: whether there is such a change is not said.
func NotYours() *api.Error {
	return &api.Error{Code: api.CodeNotAllowed, Exit: api.ExitNotAllowed,
		Message: "A listed folder's session can confirm or reject only which messages come into itself, once it asked for that with " +
			"inbox_subscribe or inbox_unsubscribe; for any other change ask in a session of the host entry, or run nestbox in a terminal on the host."}
}

// MayAnswer says whether a session may confirm or reject a change: one of the entry any,
// another the change that it asked for itself.
func (s *Service) MayAnswer(by Caller, id string) bool {
	if by.Folder == entryFolder {
		return true
	}
	r, err := s.get(id)
	return err == nil && !by.Hand && by.Session != "" && r.AskedSession == by.Session
}

// lookup reads a change by its id: an active one from memory, any other from
// the database.
func (s *Service) lookup(id string) (confirm.Record, error) {
	r, err := s.get(id)
	if errors.Is(err, confirm.ErrNotFound) {
		return r, &api.Error{Code: api.CodeNotFound, Exit: api.ExitError, Message: api.NoChange(id)}
	}
	return r, err
}

// Question is the text of a pending change for the question that Claude Code asks
// when a session confirms it. It is given to the sessions that may confirm it alone,
// before anything is said of the change.
func (s *Service) Question(by Caller, id string) (QuestionReply, error) {
	if !s.MayAnswer(by, id) {
		return QuestionReply{}, NotYours()
	}
	r, err := s.lookup(id)
	if err != nil {
		return QuestionReply{}, err
	}
	if e := confirm.CheckTerminal(r, s.h.Now()); e != nil {
		return QuestionReply{}, refusalError(e)
	}
	summary, details := confirm.Question(r)
	return QuestionReply{Summary: summary, Details: details}, nil
}

// Confirm confirms a pending change: with its text, which Claude Code's
// question showed, through the entry's changes_confirm (viaTool), or after the yes
// at a real terminal (tty). Any other caller is refused.
func (s *Service) Confirm(by Caller, viaTool, tty bool, a ConfirmArgs) (StateReply, error) {
	r, err := s.get(a.ID)
	if err != nil {
		return StateReply{}, &api.Error{Code: api.CodeNotFound, Exit: api.ExitError,
			Message: api.NoChange(a.ID)}
	}
	now := s.h.Now()
	switch {
	case viaTool && !s.MayAnswer(by, a.ID):
		return StateReply{}, NotYours()
	case viaTool:
		if e := confirm.CheckStatement(r, a.Summary, a.Details, now); e != nil {
			return StateReply{}, refusalError(e)
		}
	case tty:
		if e := confirm.CheckTerminal(r, now); e != nil {
			return StateReply{}, refusalError(e)
		}
	default:
		return StateReply{}, NotAllowed()
	}
	if err := s.stillReads(r); err != nil {
		return StateReply{}, err
	}
	who := by.String()
	if a.Yes && !viaTool {
		who += ", by --yes"
	}
	cur, err := s.confirmed(r, who)
	if err != nil {
		return StateReply{}, err
	}
	out := s.reply(cur)
	if viaTool {
		out.Said, _ = confirm.Question(r)
	}
	return out, nil
}

// reasonStoppedApply is the reason a stalled change carries once ended by a
// rejection.
const reasonStoppedApply = "stopped_while_applying"

// Reject withdraws or rejects a pending change, and ends a stalled one (it is
// retried no more; the steps it made stay and are not reverted). A change in
// any other state is left as it is and its state answered.
func (s *Service) Reject(by Caller, id string) (StateReply, error) {
	if by.Class == decl.ToolProcess && !s.MayAnswer(by, id) {
		return StateReply{}, NotYours()
	}
	r, err := s.lookup(id)
	if err != nil {
		return StateReply{}, err
	}
	if stalled(r) && s.running[r.ID] == 0 {
		if r, err = s.stop(r, by); err != nil {
			return StateReply{}, err
		}
		return s.stateOf(r), nil
	}
	if k := s.kinds[r.Kind]; r.State == confirm.Applying && k.Stop != nil && k.Stop(r) {
		out := s.stateOf(r)
		out.Outcome = r.ID + " is being ended; 'nestbox changes show " + r.ID + "' tells how."
		s.h.Log().Info("core.change", "the preparation of a change is ended", "id", r.ID)
		return out, nil
	}
	if r.State != confirm.Pending {
		out := s.stateOf(r)
		if o, waits := s.waitsFor(r); waits {
			out.Outcome = r.ID + " was not rejected, since it is confirmed; it " + s.waitText(o) + "."
		}
		return out, nil
	}
	r.State, r.Decided, r.ConfirmedBy = confirm.Rejected, s.h.Now(), by.String()
	if err := s.begin(r, "the no to "+r.ID); err != nil {
		return StateReply{}, err
	}
	s.ended(r)
	s.h.Log().Info("core.change", "a change was rejected", "id", r.ID)
	return s.reply(r), nil
}

// stop ends a stalled change: it is not retried, its event closes and the
// changes waiting behind it proceed.
func (s *Service) stop(r confirm.Record, by Caller) (confirm.Record, error) {
	r.State, r.Decided, r.ConfirmedBy, r.Reason, r.NextTry = confirm.Rejected, s.h.Now(), by.String(), reasonStoppedApply, time.Time{}
	if err := s.begin(r, "the no to "+r.ID); err != nil {
		return confirm.Record{}, err
	}
	s.dropRetry(r.ID)
	s.ended(r)
	delete(s.order, r.ID)
	s.h.Resolve(CodeApplyStalled, "", r.ID)
	s.h.Log().Info("core.change", "a stalled change was ended by a rejection", "id", r.ID, "steps", r.Progress)
	s.next()
	return r, nil
}

// Withdraw ends a pending change its own module found moot (a direct edit
// put back by hand), as superseded with the reason; any other state is left.
func (s *Service) Withdraw(id, reason string) {
	r, err := s.get(id)
	if err != nil || r.State != confirm.Pending {
		return
	}
	r.State, r.Decided, r.Reason = confirm.Superseded, s.h.Now(), reason
	s.end(r)
	s.h.Log().Info("core.change", "a change was withdrawn by its module", "id", r.ID, "reason", reason)
}

// ReasonFellBack is the reason of an applied change whose start options were put
// back, since a service did not come online with them.
const ReasonFellBack = "fell_back"

// FellBack records that the start options which an applied change set went.
func (s *Service) FellBack(id string) {
	if r, err := s.get(id); err == nil && r.State == confirm.Applied {
		r.Reason = ReasonFellBack
		s.save(r)
	}
}

// Display shows a pending change to a terminal that asks the yes/no
// question about it.
func (s *Service) Display(id string) (Proposed, error) {
	r, err := s.lookup(id)
	if err != nil {
		return Proposed{}, err
	}
	if e := confirm.CheckTerminal(r, s.h.Now()); e != nil {
		return Proposed{}, refusalError(e)
	}
	if err := s.stillReads(r); err != nil {
		return Proposed{}, err
	}
	return Proposed{RecordReply: s.row(r), Ask: true, NeedsConfirm: true}, nil
}

// outcome is what the kind of an applied change says is true now, or of
// one still being applied what it waits for, another change before all else; of a
// rejected one, what was left unchanged.
func (s *Service) outcome(r confirm.Record) string {
	k, ok := s.kinds[r.Kind]
	if o, waits := s.waitsFor(r); waits {
		return r.ID + " " + s.waitText(o) + "."
	}
	switch {
	case r.State == confirm.Applied && r.Reason == ReasonFellBack:
		return r.ID + " was applied, but a service did not come online with its start options, so those of before are back."
	case ok && k.Outcome != nil && r.State == confirm.Applied:
		return k.Outcome(r)
	case ok && k.Waiting != nil && r.State == confirm.Applying:
		return k.Waiting(r)
	case r.State == confirm.Rejected && r.Reason != reasonStoppedApply:
		return rejectedOutcome(r)
	}
	return ""
}

// unshown is the part of the outcome of an applied change that Kind.Unshown gives.
func (s *Service) unshown(r confirm.Record) string {
	if k := s.kinds[r.Kind]; k.Unshown != nil && r.State == confirm.Applied {
		return k.Unshown(r)
	}
	return ""
}

// rejectedOutcome says what a rejected change left as it was: the setting
// key or file its line names ("Rejected; blacklist.flags is
// unchanged."), else its folder.
func rejectedOutcome(r confirm.Record) string {
	if subject, _, ok := strings.Cut(r.What, ": "); ok && strings.ContainsAny(subject, "./") {
		return "Rejected; " + subject + " is unchanged."
	}
	if f := folderIn(r); f != "" {
		return "Rejected; " + f + " is unchanged."
	}
	return "Rejected; nothing is changed."
}

// reply is a change's state with its outcome.
func (s *Service) reply(r confirm.Record) StateReply {
	out := s.stateOf(r)
	out.Outcome, out.Unshown = s.outcome(r), s.unshown(r)
	return out
}

func (s *Service) stateOf(r confirm.Record) StateReply {
	out := StateReply{RecordReply: s.row(r), Failures: r.Failures}
	if r.State == confirm.Rejected && r.Reason == reasonStoppedApply {
		out.Stopped, out.Steps = true, r.Progress
	}
	for o, waits := s.waitsFor(r); waits; o, waits = s.waitsFor(o) {
		out.Stuck = stalled(o)
	}
	if r.State == confirm.Applied {
		if recs, err := s.Records(); err == nil {
			out.RevertedBy = revertedBy(recs)[r.ID]
		}
	}
	return out
}

// utc is a time as every JSON form writes it, in UTC; the zero time stays.
func utc(t time.Time) time.Time {
	if t.IsZero() {
		return t
	}
	return t.UTC()
}

// AnswerList and AnswerRecord make of a reply what the JSON of nestbox changes
// and nestbox changes show gives: who asked and who decided in one form, an
// address or a word.
func AnswerList(reply json.RawMessage, _ bool) (any, error) {
	var l ListReply
	err := json.Unmarshal(reply, &l)
	for i, r := range l.Changes {
		l.Changes[i] = r.named()
	}
	return l, err
}

func AnswerRecord(reply json.RawMessage, _ bool) (any, error) {
	var r RecordReply
	err := json.Unmarshal(reply, &r)
	return r.named(), err
}

// AnswerChanged makes of the reply to a command that made or answered a change, with
// the line that the command prints as its message, what its JSON gives: the change as
// nestbox changes show gives it.
func AnswerChanged(reply json.RawMessage, _ bool) (any, error) {
	var c Changed
	err := json.Unmarshal(reply, &c)
	c.RecordReply = c.named()
	return c, err
}

func (r RecordReply) named() RecordReply {
	// The source is the asking session's address as it was then, or words
	// where there was none, and says of a direct edit that it is one.
	source, _, _ := strings.Cut(r.Source, ", reverting ")
	if sessionIn(r.AskedBy) == "" && source != "" {
		r.AskedBy = source
	} else if r.AskedByAddress == "" && !strings.Contains(source, " ") {
		r.AskedByAddress = source
	}
	r.AskedBy = callerWord(r.AskedBy, r.AskedByAddress)
	r.ConfirmedBy = callerWord(r.ConfirmedBy, r.ConfirmedByAddress)
	return r
}

// sessionIn is the id of the session a recorded caller names ("tool of
// session <id> in <folder>"); "" for any other caller.
func sessionIn(by string) string {
	_, rest, _ := strings.Cut(by, " of session ")
	id, _, _ := strings.Cut(rest, " in ")
	return id
}

// callerWord is a recorded caller for a reader: a session by its address, or
// its id where none is known, any other without its process id, which says
// nothing.
func callerWord(by, address string) string {
	if id := sessionIn(by); id != "" {
		return cmp.Or(address, id)
	}
	if before, rest, ok := strings.Cut(by, " (pid "); ok {
		_, after, _ := strings.Cut(rest, ")")
		by = before + after
	}
	return by
}

func recordOf(r confirm.Record) RecordReply {
	var expires time.Time
	if r.State == confirm.Pending {
		expires = utc(r.Expires)
	}
	return RecordReply{ID: r.ID, Kind: r.Kind, Target: r.Target, State: string(r.State), Reason: r.Reason, What: r.What, Folder: r.Folder,
		Source: r.Source, AskedBy: r.AskedBy, ConfirmedBy: r.ConfirmedBy, Created: utc(r.Created), Decided: utc(r.Decided), Applied: utc(r.AppliedAt),
		Expires: expires, Statement: r.Statement, Old: r.Old, New: r.New, RevertOf: r.RevertOf, Diff: r.Diff}
}

// row is a change as it is recorded, with the addresses of the sessions in it and
// the change that it waits for.
func (s *Service) row(r confirm.Record) RecordReply {
	out := recordOf(r)
	out.AskedByAddress, out.ConfirmedByAddress = s.addressOf(r.AskedBy), s.addressOf(r.ConfirmedBy)
	if o, ok := s.waitsFor(r); ok {
		out.WaitsFor, out.Reason = o.ID, s.waitText(o)
	}
	k := s.kinds[r.Kind]
	if k.Replaces != nil {
		out.Replaces = k.Replaces(r)
	}
	if k.Output != nil {
		out.Output = k.Output(r)
	}
	return out
}

// addressOf is the address of the session a recorded caller names; "" for any
// other caller or a session without a known address.
func (s *Service) addressOf(by string) string {
	id := sessionIn(by)
	if id == "" {
		return ""
	}
	return s.h.Address(id)
}

// folderIn is the folder that a change's target names as the whole of what it
// changes; "" for any other target.
func folderIn(r confirm.Record) string {
	switch {
	case strings.HasPrefix(r.Target, "folder "):
		return strings.TrimPrefix(r.Target, "folder ")
	case r.Target == "the entry":
		return entryFolder
	}
	return ""
}

// List lists the pending changes that wait for the user, or with all every
// recorded change, newest first.
func (s *Service) List(all bool) (ListReply, error) {
	recs, err := s.Records()
	if err != nil {
		return ListReply{}, err
	}
	out := ListReply{Changes: []RecordReply{}}
	undone := revertedBy(recs)
	for _, r := range recs {
		if !all && (r.State != confirm.Pending || !r.NeedsConfirm) {
			continue
		}
		rr := s.row(r)
		rr.RevertedBy = undone[r.ID]
		out.Changes = append(out.Changes, rr)
	}
	return out, nil
}

// revertedBy maps each change an applied revert undid to that revert.
func revertedBy(recs []confirm.Record) map[string]string {
	out := map[string]string{}
	for _, r := range recs {
		if r.RevertOf != "" && r.State == confirm.Applied {
			if _, ok := out[r.RevertOf]; !ok {
				out[r.RevertOf] = r.ID
			}
		}
	}
	return out
}

// Show is one recorded change.
func (s *Service) Show(id string) (RecordReply, error) {
	r, err := s.lookup(id)
	if err != nil {
		return RecordReply{}, err
	}
	rr := s.row(r)
	if recs, err := s.Records(); err == nil {
		rr.RevertedBy = revertedBy(recs)[r.ID]
	}
	if k := s.kinds[r.Kind]; k.More != nil {
		rr.More = k.More(r)
	}
	return rr, nil
}

// Status is a change's state as recorded, without asking again, with what the output
// holds from an offset where one is given.
func (s *Service) Status(a StatusArgs) (StateReply, error) {
	r, err := s.lookup(a.ID)
	if err != nil {
		return StateReply{}, err
	}
	out := s.reply(r)
	if a.Offset != nil {
		out.Offset = max(*a.Offset, 0)
		out.Printed = printedFrom(out.Output, out.Offset)
		out.Offset += int64(len(out.Printed))
		out.Printed = strings.ToValidUTF8(out.Printed, "?")
	}
	return out, nil
}

// printedMax is the most of an output that one answer gives.
const printedMax = 64 << 10

// printedFrom reads on in the file of an output, whole characters alone.
func printedFrom(path string, offset int64) string {
	f, err := os.Open(path)
	if path == "" || err != nil {
		return ""
	}
	defer f.Close()
	b := make([]byte, printedMax)
	n, _ := f.ReadAt(b, offset)
	b = b[:n]
	for i := 1; i < utf8.UTFMax && i < len(b); i++ { // a character of which the rest is still to come
		if utf8.RuneStart(b[len(b)-i]) {
			if !utf8.FullRune(b[len(b)-i:]) {
				b = b[:len(b)-i]
			}
			break
		}
	}
	return string(b)
}

// RefusedBy is the wording of a change_refused record for its caller and the
// fields that fill it, beside the subject the caller adds: the session,
// or the process id, which stays a field and is not said in the text.
func RefusedBy(c Caller, reason string) (form string, fields map[string]string) {
	fields = map[string]string{"caller": c.Class.String(), "reason": reason}
	if c.Hand { // a session opened by hand
		fields["session"] = c.Session
		return events.RefusedSession, fields
	}
	switch c.Class {
	case decl.Hook, decl.ToolProcess:
		fields["session"] = c.Session
		if reason == "caller" {
			return events.RefusedSessionCaller, fields
		}
		return events.RefusedSession, fields
	}
	fields["pid"] = strconv.Itoa(c.PID)
	switch {
	case reason == "caller":
		// A terminal refused as a caller is one without a real terminal:
		// piped or run from a script.
		return events.RefusedNotOwnTerminal, fields
	case c.Class == decl.Terminal:
		return events.RefusedTerminal, fields
	}
	return events.RefusedNotOwnTerminalWhy, fields
}

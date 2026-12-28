// Package change is the core's service for nestbox changes through the
// user: a change kind's module computes what a change does and carries it
// out; the service keeps the pending change, its confirmation by the entry's
// description or the terminal's code, its record, its expiry, superseding,
// one apply at a time for each file and the retries from the failed step. It runs
// in the warden's loop and reaches the rest of the warden through Warden.
package change

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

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
	// ReadOthers says whether the session read other sessions'
	// text in its current turn.
	ReadOthers(session string) bool
	// Address is a session's address, "" when it is not known.
	Address(session string) string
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
	// loop, and calls done in the loop, at once or later. Only a proposal
	// made with ProposeThen waits for it; Plan must do without it too.
	Prepare func(r PlanRequest, done func())
	// Apply carries out a confirmed change, or one that needs none, from
	// the step after a.Progress(). It calls a.Done, a.Fail or a.Refuse,
	// at once or later from a worker's result, and a.Rest while it only waits.
	Apply func(a *Applying)
	// Revert gives the content of the change that undoes r; nil: the kind
	// cannot be reverted.
	Revert func(r confirm.Record) (json.RawMessage, error)
	// Ended, when set, learns that a pending change ended without being
	// applied (rejected, expired or superseded): an add releases the short
	// name it reserved, a direct edit restores the file.
	Ended func(r confirm.Record)
	// Outcome, when set, says in one sentence what is true now of an
	// applied change's target ("notes is online."), read when the state is
	// asked for, so a command's result line names it.
	Outcome func(r confirm.Record) string
	// Waiting, when set, says in one sentence what a change still being
	// applied waits for ("notes will be removed when it is idle."); ""
	// when it says nothing.
	Waiting func(r confirm.Record) string
	module  string
}

// PlanRequest is what Plan gets.
type PlanRequest struct {
	Content  json.RawMessage
	Caller   Caller
	RevertOf string
}

// Plan is what a change does, as its kind computed it.
type Plan struct {
	Target   string   // what it changes, in words: "folder web", "the user settings"
	Change   string   // what changes, in words
	Timing   string   // when it takes effect
	Affected []string // what else it affects
	Notes    []string // further lines of the description
	// Sentence is what a terminal is asked about: the target, the change
	// and when, in one sentence ("Enable docs: its service starts again
	// now."); "" makes one of Target, Change and Timing.
	Sentence string
	// Lines are what a terminal also states before the question: how far
	// an add's trust reaches, a Claude Code setting's changed lines.
	Lines []string
	// Targets are what the change writes, every part of it: a newer pending
	// change with one of them supersedes this one, and changes of one file apply
	// one after the other. None is the target in words.
	Targets []confirm.Target
	Folder  string // the folder it is for; "" for the host, or for several
	// Content, when set, replaces the content that was given: the same change
	// asked for in two ways is recorded as one.
	Content      any
	NeedsConfirm bool
	Yes          bool   // the content says that the command does not ask (Proposal.Yes)
	NoExpiry     bool   // a pending direct edit never expires
	Old, New     string // for a setting applied at once
	Details      any    // recorded as JSON with the change
	Source       string // replaces the source the core derives from the caller
}

// When ends a statement's sentence with when a change takes effect: "now"
// for at once, else "; it takes effect <when>".
func When(timing string) string {
	if timing == "" || timing == "now" {
		return " now"
	}
	return "; it takes effect " + timing
}

// Proposal is a change submitted to the core.
type Proposal struct {
	Kind     string
	Content  json.RawMessage
	Caller   Caller
	TTY      bool   // the caller has a real terminal: it asks the yes/no question
	Yes      bool   // the command was given --yes: it states the change and does not ask
	Named    bool   // it came by the operation that names its kind, as the tool does
	RevertOf string // the change it undoes
	// PartOf is the change being applied that this one carries out a part of: it
	// does not wait for that one, and is ahead of all that do.
	PartOf string
}

// Proposed is the core's answer to a proposal.
type Proposed struct {
	ID          string `json:"id"`
	State       string `json:"state"`
	Description string `json:"description"`
	// Statement is the short text a terminal asks about, without the id;
	// Ask says the command asks the yes/no question at its real terminal.
	Statement string `json:"statement,omitempty"`
	Ask       bool   `json:"ask,omitempty"`
	// Yes says that the command, given --yes, confirms without asking.
	Yes           bool      `json:"yes,omitempty"`
	Expires       time.Time `json:"expires_at,omitzero"`
	NeedsConfirm  bool      `json:"needs_confirmation"`
	AppliedAtOnce bool      `json:"applied_at_once"`
	// Outcome is, for a change applied at once, what is true now of its
	// target (StateReply.Outcome).
	Outcome string `json:"outcome,omitempty"`
	// Source and Created say who asked and when, for a pending change shown
	// to be confirmed.
	Source  string    `json:"source,omitempty"`
	Created time.Time `json:"created_at,omitzero"`
}

// refused is an error a kind returns from Plan for the content.
type refused struct{ reason, msg string }

func (r *refused) Error() string { return r.msg }

// Refuse makes the error a kind's Plan returns when it refuses the content
// (a forbidden bypass, a blacklisted key, a settings file that cannot be
// written): the request is refused, exit 1, and change_refused recorded.
func Refuse(reason, message string) error { return &refused{reason, message} }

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
		ID          string `json:"id"`
		Description string `json:"description,omitempty"`
		// Yes: the command was given --yes and did not ask.
		Yes bool `json:"yes,omitempty"`
	}
	IDArgs struct {
		ID string `json:"id"`
	}
	StateReply struct {
		ID       string    `json:"id"`
		State    string    `json:"state"`
		Reason   string    `json:"reason,omitempty"`
		Expires  time.Time `json:"expires_at,omitzero"`
		Failures int       `json:"failures,omitempty"`
		// Stopped says a stalled change was ended by a rejection; Steps are
		// the steps it had made, which stay.
		Stopped bool   `json:"stopped,omitempty"`
		Steps   string `json:"steps,omitempty"`
		// Outcome is what is true now of an applied change's target, as
		// its kind says it; "" when the kind says nothing.
		Outcome string `json:"outcome,omitempty"`
	}
	RecordReply struct {
		ID          string `json:"id" doc:"the change, as nestbox changes show takes it"`
		Kind        string `json:"kind" doc:"what sort of change it is, such as setting or folder_add"`
		Target      string `json:"target" doc:"what it changes: a setting, a folder or a file"`
		State       string `json:"state" doc:"pending, applying, applied, failed, rejected, expired or superseded"`
		Reason      string `json:"reason,omitempty" doc:"why it failed or ended"`
		Description string `json:"description" as:"statement" doc:"the whole text a confirmation shows"`
		// What is the change in one line, the first of the description's
		// Change, so a list says what each change does.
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
		Old                string    `json:"old,omitempty" doc:"the value before"`
		New                string    `json:"new,omitempty" doc:"the value after"`
		RevertOf           string    `json:"revert_of,omitempty" doc:"the change this one undoes"`
		// RevertedBy is the applied change that undid this one; its own
		// state stays as recorded.
		RevertedBy string `json:"reverted_by,omitempty" doc:"the change that undid this one"`
		// Expires is when a pending change expires; absent for one that
		// never does (a direct edit) and once it is no longer pending.
		Expires time.Time `json:"expires_at,omitzero" doc:"when it expires unanswered, while it is pending"`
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
	taken   map[string]bool // the applying changes of a previous warden, by id, until Begin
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
		running: map[string]running{}, retry: map[string]Timer{}, order: map[string]uint64{}, unknown: map[string]bool{}}
}

// Register adds a kind of change, owned by module.
func (s *Service) Register(module string, k Kind) {
	if _, dup := s.kinds[k.Name]; dup {
		panic(fmt.Sprintf("change kind %q registered twice", k.Name))
	}
	k.module = module
	s.kinds[k.Name] = k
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

func (s *Service) save(r confirm.Record) {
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
	if err := s.h.Tx(func(tx *store.Tx) error { return confirm.Save(tx.Tx, r) }); err != nil {
		s.h.Log().WarnErr("core.change", logx.Code(err, "db_write"), "a change could not be recorded", "id", r.ID)
	}
}

func (s *Service) get(id string) (confirm.Record, error) {
	if r, ok := s.active[id]; ok {
		return *r, nil
	}
	var r confirm.Record
	err := s.h.Tx(func(tx *store.Tx) error {
		var err error
		r, err = confirm.Get(tx.Tx, id)
		return err
	})
	return r, err
}

// sourceOf names where a change came from.
// entryFolder is the entry's name among the folders.
const entryFolder = "entry"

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
	case p.Caller.Class == 0 || p.RevertOf != "":
		by = decl.SetByNestbox
	case p.Caller.Class == decl.ToolProcess, p.Named:
		by = ""
	}
	if k.Content == nil || k.FieldNames() == "" {
		return nil // a hand edit, which the kind refuses from anybody
	}
	if name := k.Refused(p.Content, by); name != "" {
		return bad(fmt.Sprintf("A change of kind %s has no field %s; its fields are %s.", k.Name, name, k.FieldNames()))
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

// Propose submits a change: one that needs a confirmation is kept pending,
// any other applied at once and recorded.
func (s *Service) Propose(p Proposal) (Proposed, error) {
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
	k.Prepare(PlanRequest{Content: p.Content, Caller: p.Caller, RevertOf: p.RevertOf}, func() { done(s.Propose(p)) })
}

func (s *Service) propose(p Proposal) (Proposed, error) {
	if err := s.checkContent(p); err != nil {
		return Proposed{}, err
	}
	k, ok := s.kinds[p.Kind]
	if !ok {
		return Proposed{}, &api.Error{Code: api.CodeBadArgs, Exit: api.ExitUsage,
			Message: fmt.Sprintf("nestbox has no change kind %q.", p.Kind)}
	}
	plan, err := k.Plan(PlanRequest{Content: p.Content, Caller: p.Caller, RevertOf: p.RevertOf})
	if err != nil {
		var rf *refused
		if errors.As(err, &rf) {
			if p.Caller.Class != decl.Terminal || recordedForATerminal[rf.reason] {
				form, fields := RefusedBy(p.Caller, rf.reason)
				fields["subject"], fields["kind"], fields["message"] = "A change of kind "+p.Kind, p.Kind, rf.msg
				s.h.Emit(events.CodeChangeRefused, events.Occurrence{Folder: p.Caller.Folder, Form: form, Fields: fields})
			}
			return Proposed{}, &api.Error{Code: rf.reason, Message: rf.msg, Exit: api.ExitError}
		}
		return Proposed{}, err
	}
	now := s.h.Now()
	var id string
	s.h.Tx(func(tx *store.Tx) error {
		id = confirm.NewID(func(c string) bool { return confirm.Taken(tx.Tx, c) })
		return nil
	})
	source := plan.Source
	if source == "" {
		source = s.sourceOf(p.Caller)
	}
	if p.RevertOf != "" {
		source += ", reverting " + p.RevertOf
	}
	r := confirm.Record{ID: id, Kind: p.Kind, Target: plan.Target, Targets: plan.Targets, Folder: plan.Folder}
	if len(r.Targets) == 0 {
		r.Targets = []confirm.Target{{File: p.Kind + ":" + plan.Target}}
	}
	var replaced []confirm.Record
	if plan.NeedsConfirm {
		replaced = confirm.Replaced(s.pending(), r)
	}
	for _, old := range replaced {
		text := confirm.ReplacesText(r, old)
		if len(plan.Lines) == 0 { // the sentence is no longer the question
			plan.Sentence = asStatement(plan.Sentence)
		}
		plan.Notes, plan.Lines = append(slices.Clip(plan.Notes), text), append(slices.Clip(plan.Lines), text)
	}
	fromSession := p.Caller.Class == decl.ToolProcess
	parts := confirm.Parts{Target: plan.Target, Change: plan.Change, Source: source,
		Timing: plan.Timing, Affected: plan.Affected, Notes: plan.Notes, FromSession: fromSession,
		ReadOthers: fromSession && s.h.ReadOthers(p.Caller.Session), Sentence: plan.Sentence, Lines: plan.Lines,
		Terminal: plan.Source == "" && p.Caller.Class == decl.Terminal, RevertOf: p.RevertOf}
	desc := confirm.Describe(id, parts)
	parts.Source = strings.TrimSuffix(parts.Source, ", reverting "+p.RevertOf)
	statement := confirm.Statement(parts)
	details := "{}"
	if plan.Details != nil {
		if b, err := json.Marshal(plan.Details); err == nil {
			details = string(b)
		}
	}
	r.Content, r.Description, r.DescriptionHash, r.Statement = s.canonical(p, plan), desc, confirm.Hash(desc), statement
	r.Source, r.AskedBy, r.NeedsConfirm, r.Created = source, p.Caller.String(), plan.NeedsConfirm, now
	r.Old, r.New, r.Details, r.RevertOf = plan.Old, plan.New, details, p.RevertOf
	out := Proposed{ID: id, Description: desc, Statement: statement, NeedsConfirm: plan.NeedsConfirm, Yes: plan.Yes}
	if plan.NeedsConfirm {
		r.State = confirm.Pending
		if !plan.NoExpiry {
			r.Expires = clock.Calendar(now).Add(s.h.Expiry())
		}
		out.Ask = p.TTY && p.Caller.Class == decl.Terminal
		for _, old := range replaced {
			old.State, old.Decided, old.Reason = confirm.Superseded, now, "replaced by "+id
			s.end(old)
		}
		s.save(r)
		s.armExpiry(r)
		out.State, out.Expires = string(r.State), r.Expires
		s.h.Log().Info("core.change", "a change waits for confirmation", "id", id, "kind", p.Kind, "target", plan.Target)
		return out, nil
	}
	r.State, r.Decided = confirm.Applying, now
	if of, ok := s.order[p.PartOf]; ok {
		s.order[id] = of
	}
	s.save(r)
	s.h.Log().Info("core.change", "a change is applied at once", "id", id, "kind", p.Kind, "target", plan.Target)
	s.next()
	cur, _ := s.get(id)
	out.State, out.AppliedAtOnce, out.Outcome = string(cur.State), true, s.outcome(cur)
	return out, nil
}

// asStatement is a sentence that asked by itself, followed by more lines now.
func asStatement(question string) string {
	if s, asks := strings.CutSuffix(question, "?"); asks {
		return s + "."
	}
	return question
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
	if t := s.expiry[r.ID]; t != nil {
		t.Stop()
		delete(s.expiry, r.ID)
	}
	s.save(r)
	if k, ok := s.kinds[r.Kind]; ok && k.Ended != nil {
		s.h.Run(k.module, func() { k.Ended(r) })
	}
}

// confirmed starts applying a confirmed change.
func (s *Service) confirmed(r confirm.Record, by string) confirm.Record {
	if t := s.expiry[r.ID]; t != nil {
		t.Stop()
		delete(s.expiry, r.ID)
	}
	r.State, r.Decided, r.ConfirmedBy = confirm.Applying, s.h.Now(), by
	s.save(r)
	s.h.Log().Info("core.change", "a change was confirmed", "id", r.ID, "by", by)
	s.next()
	cur, _ := s.get(r.ID)
	return cur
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

// due is the first applying change that can start now. One that failed is set to
// its next try.
func (s *Service) due() (confirm.Record, Kind, bool) {
	var queue []confirm.Record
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
	now := s.h.Now()
	// The changes that wait for a folder or a service, themselves or behind one that
	// does: they keep nobody from their files, which nothing is written into.
	waiting := map[string]bool{}
	for _, r := range queue {
		held := false
		for _, o := range queue {
			if !s.before(o, r) {
				continue
			}
			if o.SharesTarget(r) {
				held, waiting[r.ID] = true, waiting[r.ID] || waiting[o.ID]
			} else if !waiting[o.ID] && o.SharesFile(r) {
				held = true
			}
		}
		if s.running[r.ID] == restsNow {
			waiting[r.ID] = true
		}
		if held || s.taken[r.ID] || s.running[r.ID] != 0 {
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
	stalled := confirm.Stalled(r.Failures)
	r.State, r.AppliedAt, r.NextTry = confirm.Applied, s.h.Now(), time.Time{}
	s.save(r)
	if stalled {
		s.h.Resolve(CodeApplyStalled, "", r.ID)
	}
	s.h.Log().Info("core.change", "a change was applied", "id", r.ID, "kind", r.Kind)
	s.next()
}

func (s *Service) failed(r confirm.Record, err error) {
	delete(s.running, r.ID)
	r.Failures++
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

// lookup reads a change by its id: an active one from memory, any other from
// the database.
func (s *Service) lookup(id string) (confirm.Record, error) {
	r, err := s.get(id)
	if errors.Is(err, confirm.ErrNotFound) {
		return r, &api.Error{Code: api.CodeNotFound, Exit: api.ExitError, Message: api.NoChange(id)}
	}
	return r, err
}

// Confirm confirms a pending change: with its description through the
// entry's changes_confirm (viaTool), or with the code shown to a real
// terminal (tty). Any other caller is refused.
func (s *Service) Confirm(by Caller, viaTool, tty bool, a ConfirmArgs) (StateReply, error) {
	r, err := s.get(a.ID)
	if err != nil {
		return StateReply{}, &api.Error{Code: api.CodeNotFound, Exit: api.ExitError,
			Message: api.NoChange(a.ID)}
	}
	now := s.h.Now()
	switch {
	case viaTool:
		if e := confirm.CheckDescription(r, a.Description, now); e != nil {
			return StateReply{}, refusalError(e)
		}
	case tty:
		if e := confirm.CheckTerminal(r, now); e != nil {
			return StateReply{}, refusalError(e)
		}
	default:
		return StateReply{}, NotAllowed()
	}
	who := by.String()
	if a.Yes && !viaTool {
		who += ", by --yes"
	}
	return s.reply(s.confirmed(r, who)), nil
}

// reasonStoppedApply is the reason a stalled change carries once ended by a
// rejection.
const reasonStoppedApply = "stopped_while_applying"

// Reject withdraws or rejects a pending change, and ends a stalled one (it is
// retried no more; the steps it made stay and are not reverted). A change in
// any other state is left as it is and its state answered.
func (s *Service) Reject(by Caller, id string) (StateReply, error) {
	r, err := s.lookup(id)
	if err != nil {
		return StateReply{}, err
	}
	if r.State == confirm.Applying && confirm.Stalled(r.Failures) && s.running[r.ID] == 0 {
		return stateOf(s.stop(r, by)), nil
	}
	if r.State != confirm.Pending {
		return stateOf(r), nil
	}
	r.State, r.Decided, r.ConfirmedBy = confirm.Rejected, s.h.Now(), by.String()
	s.end(r)
	s.h.Log().Info("core.change", "a change was rejected", "id", r.ID)
	return s.reply(r), nil
}

// stop ends a stalled change: it is not retried, its event closes and the
// changes waiting behind it proceed.
func (s *Service) stop(r confirm.Record, by Caller) confirm.Record {
	s.dropRetry(r.ID)
	r.State, r.Decided, r.ConfirmedBy, r.Reason, r.NextTry = confirm.Rejected, s.h.Now(), by.String(), reasonStoppedApply, time.Time{}
	s.end(r)
	delete(s.order, r.ID)
	s.h.Resolve(CodeApplyStalled, "", r.ID)
	s.h.Log().Info("core.change", "a stalled change was ended by a rejection", "id", r.ID, "steps", r.Progress)
	s.next()
	return r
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

// Display shows a pending change to a terminal that asks the yes/no
// question about it: its statement, and its description.
func (s *Service) Display(id string) (Proposed, error) {
	r, err := s.lookup(id)
	if err != nil {
		return Proposed{}, err
	}
	if e := confirm.CheckTerminal(r, s.h.Now()); e != nil {
		return Proposed{}, refusalError(e)
	}
	return Proposed{ID: r.ID, State: string(r.State), Description: r.Description, Statement: r.Statement,
		Ask: true, Expires: utc(r.Expires), NeedsConfirm: true, Source: r.Source, Created: utc(r.Created)}, nil
}

// Revert proposes the change that undoes an applied one.
func (s *Service) Revert(by Caller, tty bool, id string) (Proposed, error) {
	r, err := s.lookup(id)
	if err != nil {
		return Proposed{}, err
	}
	k, known := s.kinds[r.Kind]
	if r.State != confirm.Applied || !known || k.Revert == nil {
		return Proposed{}, &api.Error{Code: "not_revertible", Exit: api.ExitError,
			Message: fmt.Sprintf("Change %s cannot be reverted; it is %s.", r.ID, r.State)}
	}
	content, err := k.Revert(r)
	if err != nil {
		return Proposed{}, err
	}
	return s.Propose(Proposal{Kind: r.Kind, Content: content, Caller: by, TTY: tty, RevertOf: r.ID})
}

// outcome is what the kind of an applied change says is true now, or of
// one still being applied what it waits for; of a rejected one, what was
// left unchanged.
func (s *Service) outcome(r confirm.Record) string {
	k, ok := s.kinds[r.Kind]
	switch {
	case ok && k.Outcome != nil && r.State == confirm.Applied:
		return k.Outcome(r)
	case ok && k.Waiting != nil && r.State == confirm.Applying:
		return k.Waiting(r)
	case r.State == confirm.Rejected && r.Reason != reasonStoppedApply:
		return rejectedOutcome(r)
	}
	return ""
}

// rejectedOutcome says what a rejected change left as it was: the setting
// key or file its description names ("Rejected; blacklist.flags is
// unchanged."), else its folder.
func rejectedOutcome(r confirm.Record) string {
	if subject, _, ok := strings.Cut(confirm.What(r.Description), ": "); ok && strings.ContainsAny(subject, "./") {
		return "Rejected; " + subject + " is unchanged."
	}
	if f := folderIn(r); f != "" {
		return "Rejected; " + f + " is unchanged."
	}
	return "Rejected; nothing is changed."
}

// reply is a change's state with its outcome.
func (s *Service) reply(r confirm.Record) StateReply {
	out := stateOf(r)
	out.Outcome = s.outcome(r)
	return out
}

func stateOf(r confirm.Record) StateReply {
	out := StateReply{ID: r.ID, State: string(r.State), Reason: r.Reason, Failures: r.Failures}
	if r.State == confirm.Rejected && r.Reason == reasonStoppedApply {
		out.Reason, out.Stopped, out.Steps = "", true, r.Progress
	}
	if r.State == confirm.Pending {
		out.Expires = r.Expires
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
	return RecordReply{Expires: expires, ID: r.ID, Kind: r.Kind, Target: r.Target, State: string(r.State), Reason: r.Reason,
		Description: r.Description, What: confirm.What(r.Description), Folder: r.Folder, Source: r.Source, AskedBy: r.AskedBy, ConfirmedBy: r.ConfirmedBy,
		Created: utc(r.Created), Decided: utc(r.Decided), Applied: utc(r.AppliedAt), Old: r.Old, New: r.New, RevertOf: r.RevertOf}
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
		rr := recordOf(r)
		rr.RevertedBy = undone[r.ID]
		rr.AskedByAddress, rr.ConfirmedByAddress = s.addressOf(r.AskedBy), s.addressOf(r.ConfirmedBy)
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
	rr := recordOf(r)
	rr.AskedByAddress, rr.ConfirmedByAddress = s.addressOf(r.AskedBy), s.addressOf(r.ConfirmedBy)
	if recs, err := s.Records(); err == nil {
		rr.RevertedBy = revertedBy(recs)[r.ID]
	}
	return rr, nil
}

// Status is a change's state as recorded, without asking again.
func (s *Service) Status(id string) (StateReply, error) {
	r, err := s.lookup(id)
	if err != nil {
		return StateReply{}, err
	}
	return s.reply(r), nil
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

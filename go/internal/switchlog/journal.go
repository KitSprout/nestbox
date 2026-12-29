package switchlog

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/proc"
)

// JournalSchema is the form of the journal that this program writes and the
// highest it reads.
const JournalSchema = 1

// Who began a switch.
const (
	CallerAutomatic = "automatic"
	CallerUpdate    = "update"
	CallerInstall   = "install"
)

// Kinds of a switch.
const (
	KindRolling    = "rolling"    // no stored form changes
	KindConversion = "conversion" // the stored data is saved and converted
	KindRestore    = "restore"    // the data goes back to a copy made before a conversion
	KindClaude     = "claude"     // Claude Code alone; the warden's, the keeper has no part in it
)

// Stages of a switch, in their order; a switch has those its kind needs.
const (
	StageFetch    = "fetch"
	StageCheck    = "check"
	StageWarden   = "warden"
	StageServices = "services"
	StageBackup   = "backup"
	StageConvert  = "convert"
	StageKeeper   = "keeper"
	StageStart    = "start"
	StageDone     = "done"
)

var stages = []string{StageFetch, StageCheck, StageWarden, StageServices, StageBackup, StageConvert, StageKeeper,
	StageStart, StageDone}

// What follows a stage that fails.
const (
	OnFailureReturn = "return" // the version before runs again
	OnFailureReport = "report" // the new version stays in place and the error is told
)

// Outcomes of a switch.
const (
	OutcomeDone     = "done"
	OutcomeReturned = "returned" // the version before runs again
	OutcomeFailed   = "failed"   // refused, or the new version stays and does not work
)

// Codes of a refused or failed switch; programs decide by them alone.
const (
	CodeNoSpace       = "no_space"
	CodeRunning       = "switch_running"
	CodeFileRefused   = "file_refused"
	CodeNotRecorded   = "not_recorded"
	CodeConvertFailed = "convert_failed"
	CodeStartFailed   = "start_failed"
	CodeCutOff        = "cut_off"
	CodeCancelled     = "cancelled" // the user ended it before anything had changed
)

// WaitIdle is, in Waiting.What, the wait for idle folders; the others are named
// like the job that is waited for.
const WaitIdle = "idle"

// Who asked for a switch.
const (
	AskedByTerminal = "terminal"
	AskedBySession  = "session"
	AskedByProgram  = "program"
)

// Journal is the record of one switch of versions, written by the process
// that drives it before each stage begins.
type Journal struct {
	Schema     int             `json:"schema"`
	ID         string          `json:"id"`
	Caller     string          `json:"caller"`
	Kind       string          `json:"kind"`
	From       string          `json:"from,omitempty"`
	To         string          `json:"to,omitempty"`
	ByWay      []string        `json:"by_way,omitempty"` // the releases the data is converted by, in order
	Claude     *Claude         `json:"claude,omitempty"`
	Stage      string          `json:"stage"`           // the one begun last
	Since      map[string]Time `json:"since,omitempty"` // when each stage began
	OnFailure  string          `json:"on_failure,omitempty"`
	Trial      *Trial          `json:"trial,omitempty"`
	Canary     *Canary         `json:"canary,omitempty"`
	WaitingFor *Waiting        `json:"waiting_for,omitempty"`
	Set        string          `json:"set,omitempty"` // the copy to be written, or the one to be put back
	Extensions []Extension     `json:"extensions,omitempty"`
	AskedBy    *Asker          `json:"asked_by,omitempty"`
	Driver     *Driver         `json:"driver,omitempty"` // nil: handed on, not yet taken
	Result     *Result         `json:"result,omitempty"` // nil: the switch is under way

	unknown extra
}

// Claude is the Claude Code version that comes along.
type Claude struct {
	From string `json:"from,omitempty"`
	To   string `json:"to,omitempty"`

	unknown extra
}

// Trial is the stability wait of an automatic update and the attempts made.
type Trial struct {
	Seconds  int       `json:"seconds,omitempty"`
	Attempts int       `json:"attempts,omitempty"`
	Failures []Failure `json:"failures,omitempty"`
	EndsAt   *Time     `json:"ends_at,omitempty"`

	unknown extra
}

// Cuts is how many of the attempts were cut off, by the end of the keeper or of the host.
func (j *Journal) Cuts() (n int) {
	if j.Trial != nil {
		for _, f := range j.Trial.Failures {
			if f.Code == CodeCutOff {
				n++
			}
		}
	}
	return n
}

// Failure is one failed attempt.
type Failure struct {
	Stage  string `json:"stage"`
	At     Time   `json:"at"`
	Code   string `json:"code"`
	Detail string `json:"detail,omitempty"`

	unknown extra
}

// Canary is how the first service on the new version did.
type Canary struct {
	Folder   string `json:"folder,omitempty"`
	OK       bool   `json:"ok"`
	ClaudeOK *bool  `json:"claude_ok,omitempty"`
	Reason   string `json:"reason,omitempty"`

	unknown extra
}

// Waiting is what a switch waits for.
type Waiting struct {
	What    string   `json:"what"`
	Folders []string `json:"folders,omitempty"`

	unknown extra
}

// Extension is an installed extension that the new version cannot run.
type Extension struct {
	Name     string   `json:"name"`
	Version  string   `json:"version"`
	Problems []string `json:"problems"`

	unknown extra
}

// Asker is who asked for the switch; the last three name a session.
type Asker struct {
	Type    string `json:"type"`
	Folder  string `json:"folder,omitempty"`
	Session string `json:"session,omitempty"`
	Address string `json:"address,omitempty"`

	unknown extra
}

// Driver is the process that drives a switch, Run naming its start.
type Driver struct {
	PID int    `json:"pid"`
	Run string `json:"run,omitempty"`

	unknown extra
}

// Result is how a switch ended.
type Result struct {
	Outcome string `json:"outcome"`
	Stage   string `json:"stage,omitempty"`
	Code    string `json:"code,omitempty"`
	Detail  string `json:"detail,omitempty"`
	At      Time   `json:"at"`

	unknown extra
}

// AgainstVersion says whether an end with this result speaks against the
// version the switch went to: not where the host was shut down, the disk was
// full or the user ended it.
func (r Result) AgainstVersion() bool {
	switch r.Code {
	case CodeCutOff, CodeNoSpace, CodeNotRecorded, CodeCancelled:
		return false
	}
	return r.Outcome != OutcomeDone
}

// NewID is the name of a switch to version to that is first written at now.
func NewID(now time.Time, to string) string { return "sw-" + stamp(now) + "-" + to }

// NewSet is the name of the copy made by a switch from version from that is
// first written at now.
func NewSet(now time.Time, from string) string { return setPrefix + stamp(now) + "-" + from }

// unread is a journal that is there and that the system did not let be read.
type unread struct{ why error }

func (e unread) Error() string {
	return "the journal of the last switch of versions cannot be read for now: " + e.why.Error()
}

func (e unread) Unwrap() error { return e.why }

// ForNow says whether Read failed with err because the journal is there and
// could not be read, for want of permission say or by an error of the disk: what
// it holds is not known, and it stays where it is. Any other error is one of
// what it holds.
func ForNow(err error) bool {
	var u unread
	return errors.As(err, &u)
}

// Read reads the journal at path; nil without an error when there is none.
func Read(path string) (*Journal, error) {
	b, ok, err := fsx.ReadIfExists(path)
	if err != nil && !errors.Is(err, syscall.EISDIR) { // a folder in its place holds no journal
		return nil, unread{err}
	}
	if err != nil || !ok {
		return nil, err
	}
	var j Journal
	if err := json.Unmarshal(b, &j); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if err := checkSchema(path, j.Schema, JournalSchema); err != nil {
		return nil, err
	}
	return &j, nil
}

// SetAside moves a journal that cannot be read out of the way, over one moved
// there earlier, and returns where it is kept, and the names of the backup sets
// that lie there, unfinished ones too, the newest first. They stay.
func SetAside(lay layout.Layout) (kept string, sets []string, err error) {
	sets, _ = SetNames(lay)
	kept = lay.SwitchJournal() + ".unreadable"
	if err := os.Rename(lay.SwitchJournal(), kept); err != nil {
		return "", sets, err
	}
	fsx.SyncDir(filepath.Dir(kept))
	return kept, sets, nil
}

// Write replaces the journal at path in one step.
func Write(path string, j *Journal) error {
	if j.Schema == 0 {
		j.Schema = JournalSchema
	}
	return write(path, j)
}

// Clone is a copy that shares nothing with j.
func (j *Journal) Clone() *Journal {
	b, err := json.Marshal(j)
	if err != nil {
		panic(err) // every field marshals
	}
	var c Journal
	if err := json.Unmarshal(b, &c); err != nil {
		panic(err)
	}
	return &c
}

// UnderWay says whether j is a switch of nestbox that has not ended.
func (j *Journal) UnderWay() bool { return j != nil && j.Result == nil && j.Kind != KindClaude }

// Changed says whether a switch under way may have changed anything of the
// host: before the first stage after the check it has not.
func (j *Journal) Changed() bool { return j.Stage != StageFetch && j.Stage != StageCheck }

// Begun says whether j is under way and past its check: from there on it may
// have changed something of the host.
func (j *Journal) Begun() bool { return j.UnderWay() && j.Changed() }

// AtRisk says whether the stored data is being saved, converted or put back, or
// may still go back to what it was: what is written into it now is lost.
func (j *Journal) AtRisk() bool { return j.Begun() && (j.Converts() || j.Kind == KindRestore) }

// WaitsIdle says whether j is under way and only waits for idle folders.
func (j *Journal) WaitsIdle() bool {
	return j.UnderWay() && j.WaitingFor != nil && j.WaitingFor.What == WaitIdle
}

// Converts says whether the switch changes the form of the stored data. A kind
// or a stage this program does not know counts as one that does.
func (j *Journal) Converts() bool {
	switch j.Kind {
	case KindRolling, KindRestore, KindClaude:
		return !slices.Contains(stages, j.Stage) && j.Kind != KindClaude
	}
	return true
}

// Begin notes that stage begins at now.
func (j *Journal) Begin(stage string, now time.Time) {
	j.Stage = stage
	since := map[string]Time{} // a new one: a copy of the journal may hold the old
	for s, at := range j.Since {
		if !at.IsZero() {
			since[s] = at
		}
	}
	since[stage] = At(now)
	j.Since = since
	j.WaitingFor = nil
}

// End writes how the switch ended into j; the stage is the one begun last. A
// switch that ended has no driver.
func (j *Journal) End(outcome, code, detail string, now time.Time) {
	j.Result = &Result{Outcome: outcome, Stage: j.Stage, Code: code, Detail: detail, At: At(now)}
	j.Driver, j.WaitingFor = nil, nil
}

// Self is this process as a driver.
func Self(p proc.Proc) Driver {
	d := Driver{PID: os.Getpid()}
	if i, err := p.Get(d.PID); err == nil {
		d.Run = i.Run
	}
	return d
}

// Holder says who drives a switch, as one process sees it.
type Holder int

const (
	HandedOn Holder = iota // nobody: whoever comes takes it
	Own                    // this process, also one that has replaced its program since
	Running                // another process, which still runs
	Gone                   // a process that no longer runs, or no process at all
)

// DrivenBy says who drives j, seen by self. A pid whose start is not the one
// noted belongs to another program by now; where a start cannot be read, a
// process that lives counts as the one named. One that has ended runs no
// longer, although its parent has not taken note of it yet.
func (j *Journal) DrivenBy(p proc.Proc, self Driver) Holder {
	d := j.Driver
	if d == nil {
		return HandedOn
	}
	run := self.Run
	if d.PID != self.PID {
		i, err := p.Get(d.PID)
		if errors.Is(err, proc.ErrNotFound) || i.Ended || d.PID <= 0 {
			return Gone
		}
		run = i.Run
	}
	switch {
	case d.Run != "" && run != "" && d.Run != run:
		return Gone
	case d.PID == self.PID:
		return Own
	}
	return Running
}

// Stands says whether j is under way and in the way of what it excludes: of
// another switch, and of the warden's answers. One that has not come further than
// its check changed nothing, and nobody goes on with it once its driver is gone,
// so it stands only while that runs.
func (j *Journal) Stands() bool { return j.Begun() || j.UnderWay() && j.driven() }

// driven says whether a process that still runs drives j.
func (j *Journal) driven() bool {
	p := proc.System()
	by := j.DrivenBy(p, Self(p))
	return by == Own || by == Running
}

// Current reads the journal at path for a process that finds no warden: the
// switch that stands there, nil where none does and where the journal cannot be
// read.
func Current(path string) *Journal {
	j, err := Read(path)
	if err != nil || !j.Stands() {
		return nil
	}
	return j
}

// Undriven says whether j may have changed something of the host and no process
// drives it any more, or none has taken it: it waits for the next keeper or
// install.
func (j *Journal) Undriven() bool { return j.Begun() && !j.driven() }

// Updating is what a command says that finds no warden, or may not write what
// nestbox stores, because of the switch j; where nothing drives it, also what
// to do.
func (j *Journal) Updating() string { return api.Updating(j.To, j.Stage) + j.ToSettle() }

// ToSettle goes on after the name of the switch j with what to do where nothing
// drives it; "" where a process does.
func (j *Journal) ToSettle() string {
	if !j.Undriven() {
		return ""
	}
	return ", and nothing drives it: run 'nestbox install' to settle it"
}

// Away says why no warden answers, as far as the journal at path tells: the
// host goes to another version, or the journal cannot be read for now, and until
// it can no warden starts. It is "" when the journal tells neither.
func Away(path string) string {
	if j := Current(path); j != nil {
		return j.Updating()
	}
	if _, err := Read(path); ForNow(err) {
		return err.Error()
	}
	return ""
}

// Risk is the switch that may still put the stored data back, by which what is
// written into it now would be lost; nil when there is none. The error says that
// it cannot be told for now (ForNow).
func Risk(path string) (*Journal, error) {
	j, err := Read(path)
	if ForNow(err) {
		return nil, err
	}
	if err != nil || !j.AtRisk() {
		return nil, nil
	}
	return j, nil
}

// Exe is the executable of version in the data location, "" for a version
// that is not one path element.
func Exe(lay layout.Layout, version string) string {
	if version == "" || version == "." || version == ".." || strings.ContainsAny(version, "/\x00") {
		return ""
	}
	return lay.NestboxExe(version)
}

// The objects keep the fields they do not know (decodeOpen, encodeOpen).

func (j *Journal) UnmarshalJSON(b []byte) error {
	type plain Journal
	return decodeOpen(b, (*plain)(j), &j.unknown)
}
func (j Journal) MarshalJSON() ([]byte, error) {
	type plain Journal
	return encodeOpen(plain(j), j.unknown)
}
func (c *Claude) UnmarshalJSON(b []byte) error {
	type plain Claude
	return decodeOpen(b, (*plain)(c), &c.unknown)
}
func (c Claude) MarshalJSON() ([]byte, error) {
	type plain Claude
	return encodeOpen(plain(c), c.unknown)
}
func (t *Trial) UnmarshalJSON(b []byte) error {
	type plain Trial
	return decodeOpen(b, (*plain)(t), &t.unknown)
}
func (t Trial) MarshalJSON() ([]byte, error) {
	type plain Trial
	return encodeOpen(plain(t), t.unknown)
}
func (f *Failure) UnmarshalJSON(b []byte) error {
	type plain Failure
	return decodeOpen(b, (*plain)(f), &f.unknown)
}
func (f Failure) MarshalJSON() ([]byte, error) {
	type plain Failure
	return encodeOpen(plain(f), f.unknown)
}
func (c *Canary) UnmarshalJSON(b []byte) error {
	type plain Canary
	return decodeOpen(b, (*plain)(c), &c.unknown)
}
func (c Canary) MarshalJSON() ([]byte, error) {
	type plain Canary
	return encodeOpen(plain(c), c.unknown)
}
func (w *Waiting) UnmarshalJSON(b []byte) error {
	type plain Waiting
	return decodeOpen(b, (*plain)(w), &w.unknown)
}
func (w Waiting) MarshalJSON() ([]byte, error) {
	type plain Waiting
	return encodeOpen(plain(w), w.unknown)
}
func (e *Extension) UnmarshalJSON(b []byte) error {
	type plain Extension
	return decodeOpen(b, (*plain)(e), &e.unknown)
}
func (e Extension) MarshalJSON() ([]byte, error) {
	type plain Extension
	if e.Problems == nil {
		e.Problems = []string{}
	}
	return encodeOpen(plain(e), e.unknown)
}
func (a *Asker) UnmarshalJSON(b []byte) error {
	type plain Asker
	return decodeOpen(b, (*plain)(a), &a.unknown)
}
func (a Asker) MarshalJSON() ([]byte, error) {
	type plain Asker
	return encodeOpen(plain(a), a.unknown)
}
func (d *Driver) UnmarshalJSON(b []byte) error {
	type plain Driver
	return decodeOpen(b, (*plain)(d), &d.unknown)
}
func (d Driver) MarshalJSON() ([]byte, error) {
	type plain Driver
	return encodeOpen(plain(d), d.unknown)
}
func (r *Result) UnmarshalJSON(b []byte) error {
	type plain Result
	return decodeOpen(b, (*plain)(r), &r.unknown)
}
func (r Result) MarshalJSON() ([]byte, error) {
	type plain Result
	return encodeOpen(plain(r), r.unknown)
}

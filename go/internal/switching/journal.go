// Package switching holds what two versions of nestbox read of each other
// when a host switches from one to the other: the journal of the switch
// (state/switch.json), the list of the copy made of the data before a
// conversion (the backup set), the lock over that data, and how a process that
// drives a switch is named. Their forms only grow: a field this version does
// not know is passed over and kept.
package switching

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"time"

	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/proc"
)

// Schema is the form of the journal and of a set's list.
const Schema = 1

// Who began a switch.
const (
	CallerAutomatic = "automatic"
	CallerUpdate    = "update"
	CallerInstall   = "install"
)

// The kinds of a switch.
const (
	KindRolling    = "rolling"
	KindConversion = "conversion"
	KindRestore    = "restore" // an install that puts a set back
	KindClaude     = "claude"  // of Claude Code alone; the keeper has no part in it
)

// The stages of a switch, in order.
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

// What follows a stage that failed.
const (
	OnFailureReturn = "return" // the version before runs again
	OnFailureReport = "report" // the new version stays, and the failure is told
)

// Who asked for a switch.
const (
	AskedTerminal = "terminal"
	AskedSession  = "session"
	AskedProgram  = "program"
)

// How a switch ended.
const (
	OutcomeDone     = "done"
	OutcomeReturned = "returned" // the version before runs again
	OutcomeFailed   = "failed"   // refused, or the new version stays and does not work
)

// The codes a switch is refused or fails with.
const (
	CodeNoSpace       = "no_space"       // less free disk than the switch needs
	CodeSwitchRunning = "switch_running" // another switch is under way
	CodeFileRefused   = "file_refused"   // the target's executable failed its file check
	CodeNotRecorded   = "not_recorded"   // the journal could not be read or written
	CodeConvertFailed = "convert_failed" // the copy or the conversion failed
	CodeStartFailed   = "start_failed"   // the target did not start
	CodeCutOff        = "cut_off"        // the process that drove the switch ended in the middle
	CodeCancelled     = "cancelled"      // the user ended it before anything had changed
)

// Time is a time as the journal and the list write it: RFC 3339 in UTC with
// whole seconds.
type Time struct{ time.Time }

// At is t as a Time.
func At(t time.Time) Time { return Time{t.UTC().Truncate(time.Second)} }

func (t Time) String() string { return t.UTC().Format(time.RFC3339) }

func (t Time) MarshalJSON() ([]byte, error) { return json.Marshal(t.String()) }

func (t *Time) UnmarshalJSON(b []byte) error {
	if string(b) == "null" {
		return nil
	}
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return fmt.Errorf("time: %w", err)
	}
	v, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return err
	}
	*t = At(v)
	return nil
}

// Extension is one installed extension that the version switched to cannot
// run, and why.
type Extension struct {
	Name     string   `json:"name"`
	Version  string   `json:"version"`
	Problems []string `json:"problems"`
}

// MarshalJSON writes no problems as an empty list, never as null.
func (e Extension) MarshalJSON() ([]byte, error) {
	type form Extension
	if e.Problems == nil {
		e.Problems = []string{}
	}
	return json.Marshal(form(e))
}

// AskedBy is who asked for the switch; the fields but Type are a session's.
type AskedBy struct {
	Type    string `json:"type"`
	Folder  string `json:"folder,omitempty"`
	Session string `json:"session,omitempty"`
	Address string `json:"address,omitempty"`
}

// Driver is the process that drives a switch. Run names its start
// (proc.Info.Run), so another process that has the same pid later is not
// taken for it; it stays the same when the process replaces its program.
type Driver struct {
	PID int    `json:"pid"`
	Run string `json:"run,omitempty"`
}

// Result is how a switch ended.
type Result struct {
	Outcome string `json:"outcome"`
	Stage   string `json:"stage"`
	Code    string `json:"code,omitempty"`
	Detail  string `json:"detail,omitempty"`
	At      Time   `json:"at"`
}

// Journal is state/switch.json, the one record of a switch. Its driver writes
// it before each stage begins.
type Journal struct {
	Schema     int             `json:"schema"`
	ID         string          `json:"id"`
	Caller     string          `json:"caller"`
	Kind       string          `json:"kind"`
	From       string          `json:"from,omitempty"`
	To         string          `json:"to,omitempty"`
	ByWay      []string        `json:"by_way,omitempty"`
	Claude     json.RawMessage `json:"claude,omitempty"`
	Stage      string          `json:"stage"`
	Since      map[string]Time `json:"since,omitempty"`
	OnFailure  string          `json:"on_failure,omitempty"`
	Trial      json.RawMessage `json:"trial,omitempty"`
	Canary     json.RawMessage `json:"canary,omitempty"`
	WaitingFor json.RawMessage `json:"waiting_for,omitempty"`
	Set        string          `json:"set,omitempty"`
	Extensions []Extension     `json:"extensions,omitempty"`
	AskedBy    *AskedBy        `json:"asked_by,omitempty"`
	Driver     *Driver         `json:"driver,omitempty"`
	Result     *Result         `json:"result,omitempty"`

	read []member // the file as it was read, for what this version does not know
}

// member is one member of the journal's object, in the order it was read.
type member struct {
	name string
	raw  json.RawMessage
}

// members reads an object's members in order.
func members(b []byte) ([]member, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	if t, err := dec.Token(); err != nil {
		return nil, err
	} else if t != json.Delim('{') {
		return nil, errors.New("not a JSON object")
	}
	var out []member
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return nil, err
		}
		m := member{name: t.(string)}
		if err := dec.Decode(&m.raw); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, nil
}

// plain is a Journal without its own JSON methods.
type plain Journal

// UnmarshalJSON reads the journal and keeps the members as they were read.
func (j *Journal) UnmarshalJSON(b []byte) error {
	var p plain
	if err := json.Unmarshal(b, &p); err != nil {
		return err
	}
	ms, err := members(b)
	if err != nil {
		return err
	}
	*j = Journal(p)
	j.read = ms
	return nil
}

// MarshalJSON writes the fields in their order and after them those this
// version does not know. A field that still has the value it was read with is
// written as it was read, so what it holds beyond this version's form stays.
func (j Journal) MarshalJSON() ([]byte, error) {
	b, err := json.Marshal(plain(j))
	if err != nil {
		return nil, err
	}
	now, err := members(b)
	if err != nil {
		return nil, err
	}
	was := map[string]json.RawMessage{}
	for _, m := range j.read {
		was[m.name] = m.raw
	}
	var out bytes.Buffer
	add := func(name string, raw json.RawMessage) {
		if out.Len() > 0 {
			out.WriteByte(',')
		}
		k, _ := json.Marshal(name)
		out.Write(k)
		out.WriteByte(':')
		out.Write(raw)
	}
	for _, m := range now {
		if old, ok := was[m.name]; ok && j.sameField(m.name, old) {
			m.raw = old
		}
		add(m.name, m.raw)
	}
	for _, m := range j.read {
		if !knownField(m.name) {
			add(m.name, m.raw)
		}
	}
	return append(append([]byte{'{'}, out.Bytes()...), '}'), nil
}

// fields are the journal's fields by their JSON name.
var fields = func() map[string]int {
	out := map[string]int{}
	t := reflect.TypeOf(Journal{})
	for i := range t.NumField() {
		if name, _, _ := strings.Cut(t.Field(i).Tag.Get("json"), ","); name != "" {
			out[name] = i
		}
	}
	return out
}()

func knownField(name string) bool { _, ok := fields[name]; return ok }

// sameField says whether raw, read earlier, is the field's present value.
func (j Journal) sameField(name string, raw json.RawMessage) bool {
	v := reflect.ValueOf(j).Field(fields[name])
	old := reflect.New(v.Type())
	return json.Unmarshal(raw, old.Interface()) == nil && reflect.DeepEqual(old.Elem().Interface(), v.Interface())
}

// stampForm is how a time stands in the id of a switch and in the name of a
// set.
const stampForm = "20060102T150405Z"

// NewID is the id of a switch to version to first written at t.
func NewID(t time.Time, to string) string { return "sw-" + t.UTC().Format(stampForm) + "-" + to }

// SetName is the name of the backup set of a switch from version from whose
// journal was first written at t.
func SetName(t time.Time, from string) string { return "set-" + t.UTC().Format(stampForm) + "-" + from }

// Begin moves the journal to stage at t.
func (j *Journal) Begin(stage string, t time.Time) {
	since := map[string]Time{stage: At(t)}
	for k, v := range j.Since {
		if k != stage {
			since[k] = v
		}
	}
	j.Stage, j.Since = stage, since
}

// End writes how the switch ended, at t; the stage is the one it was in.
func (j *Journal) End(outcome, code, detail string, t time.Time) {
	j.Result = &Result{Outcome: outcome, Stage: j.Stage, Code: code, Detail: detail, At: At(t)}
}

// Ended says whether the switch has ended.
func (j *Journal) Ended() bool { return j.Result != nil }

// Under says whether nestbox switches to another version now: the journal has
// no result and is not one of Claude Code alone. It is safe on nil.
func (j *Journal) Under() bool { return j != nil && !j.Ended() && j.Kind != KindClaude }

// PastCheck says whether the switch is under way and has come further than its
// check: the stored data may be in the middle of a change, so that nothing but
// the switch writes it. It is safe on nil.
func (j *Journal) PastCheck() bool {
	return j.Under() && j.Stage != StageFetch && j.Stage != StageCheck
}

// Stands says whether the switch is under way and in the way of what it
// excludes: of another switch, and of the warden's answers. One that has not
// come further than its check had changed nothing, so it stands only while its
// driver runs: a driver that was killed there left no result. It is safe on
// nil.
func (j *Journal) Stands(p proc.Proc) bool {
	return j.PastCheck() || j.Under() && DriverOf(p, j.Driver).Runs()
}

// Undriven says whether the switch may have changed the stored data and no
// process drives it. It is safe on nil.
func (j *Journal) Undriven(p proc.Proc) bool {
	return j.PastCheck() && !DriverOf(p, j.Driver).Runs()
}

// UndrivenWords are what is said of such a switch.
const UndrivenWords = "nothing drives it: run 'nestbox install' to settle it"

// ErrDamaged: the journal was read, and what it holds is damaged or of a later
// form. Any other error of Read is one of the reading, which may pass.
var ErrDamaged = errors.New("not a journal this version can use")

// Read reads the journal at path; nil when there is none. An error carries
// the code not_recorded.
func Read(path string) (*Journal, error) {
	b, ok, err := fsx.ReadIfExists(path)
	if err != nil {
		return nil, logx.Code(fmt.Errorf("the switch's journal cannot be read: %w", err), CodeNotRecorded)
	}
	if !ok {
		return nil, nil
	}
	var j Journal
	if err := json.Unmarshal(b, &j); err != nil {
		return nil, logx.Code(fmt.Errorf("the switch's journal %s is %w: %w", path, ErrDamaged, err), CodeNotRecorded)
	}
	if j.Schema != Schema {
		return nil, logx.Code(fmt.Errorf("the switch's journal %s is %w: it has the schema %d, not %d", path, ErrDamaged, j.Schema, Schema), CodeNotRecorded)
	}
	return &j, nil
}

// Write replaces the journal at path in one step. An error carries the code
// not_recorded.
func Write(path string, j *Journal) error {
	if j.Schema == 0 {
		j.Schema = Schema
	}
	b, err := json.Marshal(j)
	if err != nil {
		return logx.Code(err, CodeNotRecorded)
	}
	var out bytes.Buffer
	if err := json.Indent(&out, b, "", "  "); err != nil {
		return logx.Code(err, CodeNotRecorded)
	}
	out.WriteByte('\n')
	if err := fsx.WriteFile(path, out.Bytes(), layout.FileMode); err != nil {
		return logx.Code(fmt.Errorf("the switch's journal cannot be written: %w", err), CodeNotRecorded)
	}
	return nil
}

// Self is this process as the driver of a switch.
func Self(p proc.Proc) (Driver, error) {
	info, err := p.Get(os.Getpid())
	if err != nil {
		return Driver{}, err
	}
	return Driver{PID: info.PID, Run: info.Run}, nil
}

// DriverState is what has become of a switch's driver.
type DriverState int

const (
	DriverNone  DriverState = iota // handed on, not yet taken
	DriverSelf                     // this very process, maybe with another program before
	DriverRuns                     // another process that still runs
	DriverEnded                    // it no longer runs: the switch was cut off
)

// Runs says whether a process that still runs drives the switch.
func (s DriverState) Runs() bool { return s == DriverSelf || s == DriverRuns }

// DriverOf says what has become of d. A driver or a process without a named
// start is taken for the process that has the pid. One that cannot be looked
// up counts as running: only a driver that is known to be gone is replaced.
func DriverOf(p proc.Proc, d *Driver) DriverState {
	if d == nil {
		return DriverNone
	}
	if d.PID <= 0 {
		return DriverEnded // no process has such a pid
	}
	info, err := p.Get(d.PID)
	if err != nil && !errors.Is(err, proc.ErrNotFound) {
		return DriverRuns // not known now: whoever waits for it looks again
	}
	if err != nil || info.Ended || d.Run != "" && info.Run != "" && d.Run != info.Run {
		return DriverEnded
	}
	if d.PID == os.Getpid() {
		return DriverSelf
	}
	return DriverRuns
}

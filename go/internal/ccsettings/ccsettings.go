// Package ccsettings reads and writes Claude Code's own settings files as
// nestbox uses them: which files apply to a folder or the entry, by level;
// reading a key with its file; one change made a pure plan with the exact
// difference to show for confirmation; applying a plan by the shared-file
// rule so that only that value changes and the file stays valid JSON; and
// the plan that reverts a recorded write. Managed settings are read, never
// written.
package ccsettings

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"nestbox/internal/clock"
	"nestbox/internal/fsx"
	"nestbox/internal/logx"
)

// A settings file or folder that a write creates gets the modes a hand edit
// gives under the usual umask; an existing file keeps its own mode.
const (
	newFileMode = 0o644
	newDirMode  = 0o755
)

// diffContext is the number of unchanged lines shown around a change.
const diffContext = 2

// Reason codes of the refusals, for the log and for the caller's event.
const (
	codeManaged   = "settings_managed"
	codeNotTarget = "settings_not_target"
	codeNotJSON   = "settings_not_json"
	codeNotObject = "settings_not_object"
	codeNotList   = "settings_not_list"
	codeNoChange  = "settings_no_change"
	codeStale     = "settings_value_changed"
	codeBadPath   = "settings_bad_path"
	codeBadValue  = "settings_bad_value"
	codeBadOp     = "settings_bad_op"
	codeWrongFile = "settings_wrong_file"
)

var (
	// ErrNotJSON: the settings file does not parse as JSON; it is left as it
	// is. The same error as fsx's, so either name matches.
	ErrNotJSON = fsx.ErrNotJSON
	// ErrNotObject: the file, or a value on the key path, is not a JSON
	// object.
	ErrNotObject = errors.New("not a JSON object")
	// ErrNotList: a list operation on a value that is not a list.
	ErrNotList = errors.New("the value is not a list")
	// ErrNoChange: the change would leave the file as it is.
	ErrNoChange = errors.New("the setting already has that value")
	// ErrStale: the value at the key path changed since the plan was made.
	ErrStale = errors.New("the value changed since the change was shown")
	// ErrBadPath, ErrBadValue, ErrBadOp: a malformed change.
	ErrBadPath  = errors.New("invalid key path")
	ErrBadValue = errors.New("the value is not valid JSON")
	ErrBadOp    = errors.New("unknown operation")
	// ErrWrongFile: a revert read against a file other than the record's.
	ErrWrongFile = errors.New("the record is of another file")
)

// Path is a key path: the keys from the file's top object down.
type Path []string

// ParsePath splits a dotted key path such as permissions.defaultMode. A name
// with a dot in it is in double quotes: enabledPlugins."x@my.market".
func ParsePath(s string) (Path, error) {
	bad := logx.Code(fmt.Errorf("%s: %w", s, ErrBadPath), codeBadPath)
	var p Path
	for rest, more := s, true; more; {
		var name string
		if in, quoted := strings.CutPrefix(rest, `"`); quoted {
			var after string
			var closed bool
			name, after, closed = strings.Cut(in, `"`)
			rest, more = strings.CutPrefix(after, ".")
			if !closed || !more && after != "" {
				return nil, bad
			}
		} else {
			name, rest, more = strings.Cut(rest, ".")
		}
		if name == "" {
			return nil, bad
		}
		p = append(p, name)
	}
	return p, nil
}

// Find is the path p as the file holds it: names p gives with a dot in them and
// no quotes round it, such as enabledPlugins.x@my.market, are taken together
// where a key of that name is there. The part of p that is not there stays as it
// is, and a path that is there as given is p.
func (c Content) Find(p Path) Path {
	d, err := c.doc()
	if err != nil {
		return p
	}
	best, found := p, 0 // found: how many of p's names the file holds
	var look func(done, rest Path)
	look = func(done, rest Path) {
		if n := len(p) - len(rest); n > found {
			best, found = append(slices.Clone(done), rest...), n
		}
		for n := 1; n <= len(rest); n++ {
			if at := append(slices.Clone(done), strings.Join(rest[:n], ".")); d.get(at).Present {
				look(at, rest[n:])
			}
		}
	}
	look(nil, p)
	return best
}

// flat are the keys of Claude Code's that hold members by name, none of them an object.
var flat = []string{"enabledPlugins", "env", "skillOverrides"}

// WantsQuotes says that p, as Find gives it, goes into a member of a key that holds no
// objects, where the file has nothing at p: it was written without quotes round a name
// that has a dot in it. quoted is what was meant.
func (c Content) WantsQuotes(p Path) (quoted Path, wants bool) {
	if len(p) < 3 || !slices.Contains(flat, p[0]) {
		return nil, false
	}
	if v, err := c.Get(p); err != nil || v.Present {
		return nil, false
	}
	return Path{p[0], strings.Join(p[1:], ".")}, true
}

func (p Path) check() error {
	if len(p) == 0 {
		return logx.Code(ErrBadPath, codeBadPath)
	}
	for _, k := range p {
		if k == "" {
			return logx.Code(fmt.Errorf("%q: %w", p.String(), ErrBadPath), codeBadPath)
		}
	}
	return nil
}

// String writes the path as ParsePath reads it, but for a name with both a dot
// and a double quote, which has no written form.
func (p Path) String() string {
	names := slices.Clone(p)
	for i, n := range names {
		if strings.Contains(n, ".") {
			names[i] = `"` + n + `"`
		}
	}
	return strings.Join(names, ".")
}

// Value is the value at a key path, or its absence.
type Value struct {
	Present bool
	Raw     json.RawMessage
}

// Equal compares two values as JSON, ignoring spacing and key order.
func (v Value) Equal(w Value) bool {
	if v.Present != w.Present {
		return false
	}
	return !v.Present || jsonEqual(v.Raw, w.Raw)
}

type valueJSON struct {
	Present bool            `json:"present"`
	Value   json.RawMessage `json:"value,omitempty"`
}

func (v Value) MarshalJSON() ([]byte, error) {
	var buf bytes.Buffer
	if v.Present {
		if err := json.Compact(&buf, v.Raw); err != nil {
			return nil, err
		}
	}
	return json.Marshal(valueJSON{Present: v.Present, Value: buf.Bytes()})
}

func (v *Value) UnmarshalJSON(b []byte) error {
	var j valueJSON
	if err := json.Unmarshal(b, &j); err != nil {
		return err
	}
	*v = Value{Present: j.Present, Raw: j.Value}
	return nil
}

func jsonEqual(a, b []byte) bool {
	decode := func(raw []byte) (any, error) {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		var v any
		err := dec.Decode(&v)
		return v, err
	}
	va, err1 := decode(a)
	vb, err2 := decode(b)
	return err1 == nil && err2 == nil && reflect.DeepEqual(normalNumbers(va), normalNumbers(vb))
}

// normalNumbers makes 1 and 1.0 the same number.
func normalNumbers(v any) any {
	switch t := v.(type) {
	case json.Number:
		if f, err := strconv.ParseFloat(string(t), 64); err == nil {
			return f
		}
		return string(t)
	case []any:
		for i := range t {
			t[i] = normalNumbers(t[i])
		}
	case map[string]any:
		for k := range t {
			t[k] = normalNumbers(t[k])
		}
	}
	return v
}

// Content is one settings file as read.
type Content struct {
	File     File
	Exists   bool
	Data     []byte
	ParseErr error // set when the file exists and does not parse as JSON
	ReadErr  error // set when the file exists and could not be read (ReadAll)
}

// Read reads a settings file. A missing file is no error; one that does not
// parse is returned with ParseErr; an error is a file that cannot be read.
func Read(f File) (Content, error) {
	data, ok, err := fsx.ReadIfExists(f.Path)
	if err != nil {
		return Content{File: f}, err
	}
	c := Content{File: f, Exists: ok, Data: data}
	if ok && !json.Valid(data) {
		c.ParseErr = logx.Code(fmt.Errorf("%s: %w", f.Path, ErrNotJSON), codeNotJSON)
	}
	return c, nil
}

// doc parses the content; a missing file is an empty object.
func (c Content) doc() (*doc, error) {
	if c.ParseErr != nil {
		return nil, c.ParseErr
	}
	if c.Exists && !json.Valid(c.Data) {
		return nil, logx.Code(fmt.Errorf("%s: %w", c.File.Path, ErrNotJSON), codeNotJSON)
	}
	var d *doc
	if c.Exists {
		d = newDoc(c.Data)
	} else {
		d = newDoc(nil)
	}
	if d.root.kind != '{' {
		return nil, logx.Code(fmt.Errorf("%s: the file is %w", c.File.Path, ErrNotObject), codeNotObject)
	}
	return d, nil
}

// Get reads the value at a key path; a path through a value that is not an
// object is absent.
func (c Content) Get(p Path) (Value, error) {
	if err := p.check(); err != nil {
		return Value{}, err
	}
	d, err := c.doc()
	if err != nil {
		return Value{}, err
	}
	return d.get(p), nil
}

func (d *doc) get(p Path) Value {
	_, _, val, _ := d.lookup(p)
	if val == nil {
		return Value{}
	}
	return Value{Present: true, Raw: json.RawMessage(d.b[val.start:val.end])}
}

// Op is the one operation of a change.
type Op int

const (
	OpSet        Op = iota + 1 // set the key to Value
	OpRemove                   // remove the key
	OpAddItem                  // add Items to the list at the key, creating the list
	OpRemoveItem               // remove every item equal to one of Items from the list at the key
)

func (o Op) String() string {
	switch o {
	case OpSet:
		return "set"
	case OpRemove:
		return "remove"
	case OpAddItem:
		return "add"
	case OpRemoveItem:
		return "remove-item"
	}
	return fmt.Sprintf("Op(%d)", int(o))
}

// Change is one Claude Code setting change: a key path and one operation.
type Change struct {
	Path  Path
	Op    Op
	Value json.RawMessage   // the value set
	Items []json.RawMessage // of a list
}

// Write is a planned change of one settings file: what the confirmation
// shows and what Apply carries out.
type Write struct {
	File  File
	Path  Path
	Op    Op
	Value json.RawMessage
	// Items are those of the change that do something, each once; Left are the ones
	// that the list has already, or has not, and that are left out.
	Items, Left []json.RawMessage
	Before      Value // the whole value at the key path before
	After       Value // and after
	Creates     bool  // the file does not exist and is created
	Diff        string
	// NoEffect, when set, says why the value written has no effect in this
	// file (permissions.defaultMode auto or bypassPermissions outside the
	// user settings).
	NoEffect string
}

// Plan makes the write of one change to the file read as c. It touches no
// file. Refused: managed settings and any file but the user, local and
// shared files; a file that does not parse or is not an object; a malformed
// change; a change that would leave the file as it is. Of several items, one that is
// there already, or not there, is left out.
func Plan(c Content, ch Change) (Write, error) {
	switch c.File.Scope {
	case Managed:
		return Write{}, logx.Code(fmt.Errorf("%s: %w", c.File.Path, ErrManaged), codeManaged)
	case User, Local, Shared:
	default:
		return Write{}, logx.Code(fmt.Errorf("%s (%v): %w", c.File.Path, c.File.Scope, ErrNotTarget), codeNotTarget)
	}
	if err := ch.check(); err != nil {
		return Write{}, err
	}
	d, err := c.doc()
	if err != nil {
		return Write{}, err
	}
	w := Write{File: c.File, Path: ch.Path, Op: ch.Op, Value: ch.Value, Before: d.get(ch.Path), Creates: !c.Exists}
	if ch.Op == OpAddItem || ch.Op == OpRemoveItem {
		for _, it := range ch.Items {
			switch {
			case containsItem(w.Before, it) == (ch.Op == OpAddItem):
				w.Left = append(w.Left, it)
			case !hasItem(w.Items, it):
				w.Items = append(w.Items, it)
			}
		}
		switch {
		case w.Before.Present && !isList(w.Before): // the edit says so
		case len(w.Items) == 0:
			return Write{}, noChange(ch)
		default:
			ch.Items = w.Items
		}
	}
	next, err := edit(d, ch)
	if err != nil {
		return Write{}, err
	}
	w.After = newDoc(next).get(ch.Path)
	if w.Before.Equal(w.After) {
		return Write{}, noChange(ch)
	}
	w.Diff = diff(c.Data, next)
	w.NoEffect = noEffect(c.File.Scope, ch.Path, w.After)
	return w, nil
}

func noChange(ch Change) error {
	return logx.Code(fmt.Errorf("%s: %w", ch.Path, ErrNoChange), codeNoChange)
}

func (ch Change) check() error {
	if err := ch.Path.check(); err != nil {
		return err
	}
	switch ch.Op {
	case OpRemove:
		return nil
	case OpSet, OpAddItem, OpRemoveItem:
		given := []json.RawMessage{ch.Value}
		if ch.Op != OpSet {
			given = ch.Items
		}
		if len(given) == 0 || slices.ContainsFunc(given, func(raw json.RawMessage) bool { return !json.Valid(raw) }) {
			return logx.Code(fmt.Errorf("%s: %w", ch.Path, ErrBadValue), codeBadValue)
		}
		return nil
	}
	return logx.Code(fmt.Errorf("%v: %w", ch.Op, ErrBadOp), codeBadOp)
}

func containsItem(list Value, item json.RawMessage) bool {
	if !list.Present {
		return false
	}
	var items []json.RawMessage
	return json.Unmarshal(list.Raw, &items) == nil && hasItem(items, item)
}

func isList(v Value) bool {
	var items []json.RawMessage
	return json.Unmarshal(v.Raw, &items) == nil && items != nil
}

func hasItem(items []json.RawMessage, item json.RawMessage) bool {
	return slices.ContainsFunc(items, func(it json.RawMessage) bool { return jsonEqual(it, item) })
}

// edit applies a change to a parsed text and returns the new text.
func edit(d *doc, ch Change) ([]byte, error) {
	var out []byte
	var err error
	switch ch.Op {
	case OpSet:
		out, err = d.set(ch.Path, ch.Value)
	case OpRemove:
		out = d.remove(ch.Path)
	case OpAddItem:
		out, err = d.each(ch, d.addItem)
	case OpRemoveItem:
		out, err = d.each(ch, d.removeItem)
	}
	switch {
	case errors.Is(err, ErrNotObject):
		return nil, logx.Code(fmt.Errorf("%s: a value on the key path is %w", ch.Path, err), codeNotObject)
	case errors.Is(err, ErrNotList):
		return nil, logx.Code(fmt.Errorf("%s: %w", ch.Path, err), codeNotList)
	}
	return out, err
}

// each does one after the other for every item of a change.
func (d *doc) each(ch Change, do func(Path, []byte) ([]byte, error)) (out []byte, err error) {
	for _, it := range ch.Items {
		if out, err = do(ch.Path, it); err != nil {
			return nil, err
		}
		d.b, d.root = out, parse(out)
	}
	return out, nil
}

// noEffect: auto and bypassPermissions as permissions.defaultMode take
// effect only from the user settings.
func noEffect(scope Scope, p Path, after Value) string {
	if scope == User || p.String() != "permissions.defaultMode" || !after.Present {
		return ""
	}
	var mode string
	if json.Unmarshal(after.Raw, &mode) != nil {
		return ""
	}
	if mode == "auto" || mode == "bypassPermissions" {
		return "Claude Code takes the " + mode + " mode as the default only from the user settings; in this file it has no effect"
	}
	return ""
}

// Apply carries out a write by the shared-file rule: the file is read
// again, the change is made on what it holds now, only that value changes,
// and the file is replaced in one step keeping its permissions. Refused,
// with nothing written: the value at the key path is no longer the one the
// plan showed; the file no longer parses or is not an object; the file kept
// changing.
func Apply(ctx context.Context, clk clock.Clock, log *logx.Logger, w Write) error {
	if _, err := os.Stat(filepath.Dir(w.File.Path)); err != nil {
		if err := os.MkdirAll(filepath.Dir(w.File.Path), newDirMode); err != nil {
			return err
		}
	}
	ch := Change{Path: w.Path, Op: w.Op, Value: w.Value, Items: w.Items}
	// already is decided by the last reading of the file, the one whose
	// result counts.
	already := false
	err := fsx.UpdateShared(ctx, clk, w.File.Path, func(old []byte, exists bool) ([]byte, error) {
		already = false
		d, err := Content{File: w.File, Exists: exists, Data: old}.doc()
		if err != nil {
			return nil, err
		}
		cur := d.get(w.Path)
		if cur.Equal(w.After) {
			// The key holds the value written already: another writer
			// replaced the file after this write and kept it, or set the
			// same value. Nothing is left to write.
			already = true
			return old, nil
		}
		if !cur.Equal(w.Before) {
			return nil, logx.Code(fmt.Errorf("%s in %s: %w", w.Path, w.File.Path, ErrStale), codeStale)
		}
		return edit(d, ch)
	}, fsx.SharedOptions{JSON: true, NewMode: newFileMode})
	if err != nil {
		return err
	}
	msg := "Claude Code setting written"
	if already {
		msg = "Claude Code setting already in the file; nothing written"
	}
	log.Info("settings_write", msg, "file", w.File.Path, "scope", w.File.Scope.String(),
		"key", w.Path.String(), "change", w.Op.String())
	return nil
}

// Record is what is kept of an applied write: the file, the key path, the
// value before and the value written.
type Record struct {
	File    string `json:"file"`
	Path    Path   `json:"key"`
	Before  Value  `json:"before"`
	Written Value  `json:"written"`
}

// Record is the record of the write once applied.
func (w Write) Record() Record {
	return Record{File: w.File.Path, Path: w.Path, Before: w.Before, Written: w.After}
}

// Reversal is the plan that reverts a recorded write. When Changed, the
// value at the key path is no longer the one written: Present is shown
// beside the recorded value before, and Write is carried out only if the
// user chooses the recorded one.
type Reversal struct {
	Write   Write
	Changed bool
	Present Value
}

// Revert plans writing back the recorded value before (removing the key
// where it was absent) to the file read as c.
func Revert(c Content, r Record) (Reversal, error) {
	if filepath.Clean(c.File.Path) != filepath.Clean(r.File) {
		return Reversal{}, logx.Code(fmt.Errorf("%s, not %s: %w", r.File, c.File.Path, ErrWrongFile), codeWrongFile)
	}
	present, err := c.Get(r.Path)
	if err != nil {
		return Reversal{}, err
	}
	ch := Change{Path: r.Path, Op: OpRemove}
	if r.Before.Present {
		ch = Change{Path: r.Path, Op: OpSet, Value: r.Before.Raw}
	}
	w, err := Plan(c, ch)
	if err != nil {
		return Reversal{}, err
	}
	return Reversal{Write: w, Changed: !present.Equal(r.Written), Present: present}, nil
}

// Did are those of the items given to a write that it did add to the list, or take
// out of it: the others were there before it already, or were not.
func (r Record) Did(add bool, given []json.RawMessage) []json.RawMessage {
	with, without := r.Before, r.Written
	if add {
		with, without = without, with
	}
	return slices.DeleteFunc(slices.Clone(given), func(it json.RawMessage) bool { return !containsItem(with, it) || containsItem(without, it) })
}

// RevertItems plans taking back what a recorded write did to a list, and nothing else:
// the items it added are dropped, or add is set and those it dropped come back. Where
// the list is as the write left it, the value before is written back, so that each item
// has its place again and a list that was not there goes.
func RevertItems(c Content, r Record, add bool, items []json.RawMessage) (Write, error) {
	op := map[bool]Op{true: OpAddItem, false: OpRemoveItem}[add]
	rev, err := Revert(c, r)
	if err != nil && !errors.Is(err, ErrNoChange) {
		return Write{}, err
	}
	if err != nil || rev.Changed {
		return Plan(c, Change{Path: r.Path, Op: op, Items: items})
	}
	return rev.Write, nil
}

// Blocked returns the entry of a blacklist of key paths that covers p: the
// entry itself, a key above it, or a key below it (writing a key would
// replace what is below it). Quotes round a name count for nothing here.
func Blocked(p Path, blacklist []string) (string, bool) {
	key := strings.Join(p, ".") + "."
	for _, e := range blacklist {
		covers := strings.ReplaceAll(e, `"`, "") + "."
		if strings.HasPrefix(key, covers) || strings.HasPrefix(covers, key) {
			return e, true
		}
	}
	return "", false
}

// diff is the change from old to next as the lines of one stretch, removed
// lines marked "-", added ones "+", with a little context; every edit splices
// one stretch of the text. It carries no headers: the file is named beside it.
func diff(old, next []byte) string {
	a, b := lines(old), lines(next)
	p := 0
	for p < len(a) && p < len(b) && a[p] == b[p] {
		p++
	}
	s := 0
	for s < len(a)-p && s < len(b)-p && a[len(a)-1-s] == b[len(b)-1-s] {
		s++
	}
	from := max(0, p-diffContext)
	toA := min(len(a), len(a)-s+diffContext)
	var sb strings.Builder
	for i := from; i < p; i++ {
		sb.WriteString(" " + a[i] + "\n")
	}
	for i := p; i < len(a)-s; i++ {
		sb.WriteString("-" + a[i] + "\n")
	}
	for i := p; i < len(b)-s; i++ {
		sb.WriteString("+" + b[i] + "\n")
	}
	for i := len(a) - s; i < toA; i++ {
		sb.WriteString(" " + a[i] + "\n")
	}
	return sb.String()
}

func lines(b []byte) []string {
	if len(b) == 0 {
		return nil
	}
	out := strings.Split(string(b), "\n")
	if out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	return out
}

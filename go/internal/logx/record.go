// Package logx writes nestbox's logs: structured records as JSON lines, one
// file per process, rotated and kept under the caps; the one-line traces of
// the hook program and the tool process; and what the sweep deletes. Levels
// are per component and per folder, reason codes travel in the error chain,
// and secrets and content are kept out by type: a Secret logs as
// "[redacted]", and attributes with sensitive names are dropped.
package logx

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"time"
)

// FormatVersion is the record format's version, written in every record.
const FormatVersion = 1

// timeFormat is RFC 3339 in UTC with milliseconds.
const timeFormat = "2006-01-02T15:04:05.000Z"

// Level is a record's level.
type Level int

const (
	Debug Level = iota + 1
	Info
	Warn
	Error
)

func (l Level) String() string {
	switch l {
	case Debug:
		return "debug"
	case Info:
		return "info"
	case Warn:
		return "warn"
	case Error:
		return "error"
	}
	return "level(" + strconv.Itoa(int(l)) + ")"
}

// ParseLevel reads a level's name.
func ParseLevel(s string) (Level, error) {
	for l := Debug; l <= Error; l++ {
		if l.String() == s {
			return l, nil
		}
	}
	return 0, fmt.Errorf("unknown level %q", s)
}

// KindSpan marks a timing record.
const KindSpan = "span"

// Record is one log record. Attrs are typed attributes, already resolved and
// cleaned of sensitive names when the record comes from a Logger.
type Record struct {
	T       time.Time
	Level   Level
	Comp    string // core, a module name, keeper, hook, mcp, cli, setup
	Op      string // the operation or step
	Msg     string // a short English sentence
	CID     string
	Folder  string
	Session string
	PID     int
	Code    string // the reason code, on warn and error records
	Err     string // the error text with its wrapped causes
	Dur     time.Duration
	Kind    string // KindSpan for timing records
	Attrs   []slog.Attr
}

// Attr returns the value of the attribute named key as a string, or "". A
// folder, session or process id given as an attribute is the record's
// own field, which Attr also answers for its name.
func (r Record) Attr(key string) string {
	for _, a := range r.Attrs {
		if a.Key == key {
			return ValueText(a.Value)
		}
	}
	switch {
	case key == "folder":
		return r.Folder
	case key == "session":
		return r.Session
	case key == "pid" && r.PID != 0:
		return strconv.Itoa(r.PID)
	}
	return ""
}

// ValueText is an attribute's value as text. A whole number is written out: one
// read back from a log is a float64, which would else show a large one with an
// exponent.
func ValueText(v slog.Value) string {
	v = v.Resolve()
	if v.Kind() == slog.KindFloat64 {
		return strconv.FormatFloat(v.Float64(), 'f', -1, 64)
	}
	return v.String()
}

// fieldNames are the record's own fields; an attribute of the same name is
// written with an "attr_" prefix so it cannot replace one.
var fieldNames = map[string]bool{"v": true, "t": true, "lvl": true, "comp": true, "op": true, "msg": true,
	"cid": true, "folder": true, "session": true, "pid": true, "code": true, "err": true, "dur_ms": true,
	"dur_us": true, "kind": true}

// RecordForm is the documented form of a record as a line of JSON: the
// record's own fields. Its attributes follow them and are not documented.
type RecordForm struct {
	V       int       `json:"v" doc:"the version of the record's form"`
	T       time.Time `json:"t" doc:"when it was written"`
	Level   string    `json:"lvl" doc:"debug, info, warn or error"`
	Comp    string    `json:"comp" doc:"the part of nestbox that wrote it"`
	Op      string    `json:"op" doc:"the operation or step"`
	Msg     string    `json:"msg" doc:"what happened, a short sentence"`
	CID     string    `json:"cid,omitempty" doc:"the request it belongs to, as --cid takes it"`
	Folder  string    `json:"folder,omitempty" doc:"the folder's short name"`
	Session string    `json:"session,omitempty" doc:"the session's id"`
	PID     int       `json:"pid,omitempty" doc:"the process it is about"`
	Code    string    `json:"code,omitempty" doc:"the reason as a code, on a warning or an error"`
	Err     string    `json:"err,omitempty" doc:"the error's text"`
	DurMS   int64     `json:"dur_ms,omitempty" doc:"how long it took, in whole milliseconds"`
	DurUS   int64     `json:"dur_us,omitempty" doc:"the same in microseconds"`
	Kind    string    `json:"kind,omitempty" doc:"span for a timing record"`
}

// Encode returns r as one JSON line, its fields in a fixed order.
func Encode(r Record) []byte {
	var b bytes.Buffer
	b.WriteString(`{"v":`)
	b.WriteString(strconv.Itoa(FormatVersion))
	field := func(k string, v any) {
		b.WriteString(`,"`)
		b.WriteString(k)
		b.WriteString(`":`)
		writeJSON(&b, v)
	}
	field("t", r.T.UTC().Format(timeFormat))
	field("lvl", r.Level.String())
	field("comp", r.Comp)
	field("op", r.Op)
	field("msg", r.Msg)
	for _, f := range []struct{ k, v string }{{"cid", r.CID}, {"folder", r.Folder}, {"session", r.Session}} {
		if f.v != "" {
			field(f.k, f.v)
		}
	}
	if r.PID != 0 {
		field("pid", r.PID)
	}
	if r.Code != "" {
		field("code", r.Code)
	}
	if r.Err != "" {
		field("err", r.Err)
	}
	if r.Kind == KindSpan || r.Dur != 0 {
		field("dur_ms", r.Dur.Milliseconds())
		field("dur_us", r.Dur.Microseconds())
	}
	if r.Kind != "" {
		field("kind", r.Kind)
	}
	for _, a := range r.Attrs {
		k := a.Key
		if fieldNames[k] {
			k = "attr_" + k
		}
		b.WriteString(`,`)
		writeJSON(&b, k)
		b.WriteString(`:`)
		writeValue(&b, a.Value)
	}
	b.WriteString("}\n")
	return b.Bytes()
}

func writeJSON(b *bytes.Buffer, v any) {
	out, err := json.Marshal(v)
	if err != nil {
		out, _ = json.Marshal(fmt.Sprint(v))
	}
	b.Write(out)
}

func writeValue(b *bytes.Buffer, v slog.Value) {
	v = v.Resolve()
	switch v.Kind() {
	case slog.KindGroup:
		b.WriteString("{")
		for i, a := range v.Group() {
			if i > 0 {
				b.WriteString(",")
			}
			writeJSON(b, a.Key)
			b.WriteString(":")
			writeValue(b, a.Value)
		}
		b.WriteString("}")
	case slog.KindString:
		writeJSON(b, v.String())
	case slog.KindInt64:
		writeJSON(b, v.Int64())
	case slog.KindUint64:
		writeJSON(b, v.Uint64())
	case slog.KindFloat64:
		writeJSON(b, v.Float64())
	case slog.KindBool:
		writeJSON(b, v.Bool())
	case slog.KindDuration:
		writeJSON(b, v.Duration().String())
	case slog.KindTime:
		writeJSON(b, v.Time().UTC().Format(timeFormat))
	default:
		a := v.Any()
		if e, ok := a.(error); ok {
			a = e.Error()
		}
		writeJSON(b, a)
	}
}

// Decode reads one record written by Encode. Attributes come back as their
// JSON values: strings, float64 numbers, booleans, maps and lists.
func Decode(line []byte) (Record, error) {
	var m map[string]any
	if err := json.Unmarshal(line, &m); err != nil {
		return Record{}, fmt.Errorf("log record: %w", err)
	}
	var r Record
	str := func(k string) string { s, _ := m[k].(string); return s }
	if ts := str("t"); ts != "" {
		t, err := time.Parse(time.RFC3339Nano, ts)
		if err != nil {
			return Record{}, fmt.Errorf("log record time: %w", err)
		}
		r.T = t
	} else if _, ok := m["t"]; ok {
		return Record{}, errors.New("log record time is not text")
	}
	if l, err := ParseLevel(str("lvl")); err == nil {
		r.Level = l
	}
	r.Comp, r.Op, r.Msg, r.CID = str("comp"), str("op"), str("msg"), str("cid")
	r.Folder, r.Session, r.Code, r.Err, r.Kind = str("folder"), str("session"), str("code"), str("err"), str("kind")
	if p, ok := m["pid"].(float64); ok {
		r.PID = int(p)
	}
	if d, ok := m["dur_us"].(float64); ok {
		r.Dur = time.Duration(d) * time.Microsecond
	} else if d, ok := m["dur_ms"].(float64); ok { // an earlier version's record
		r.Dur = time.Duration(d) * time.Millisecond
	}
	var keys []string
	for k := range m {
		if !fieldNames[k] {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		r.Attrs = append(r.Attrs, slog.Any(k, m[k]))
	}
	return r, nil
}

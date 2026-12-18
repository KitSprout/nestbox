package logx

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/ipc"
)

// Sink receives records. The warden and the keeper each own one file sink;
// tests use logtest.Sink.
type Sink interface {
	Write(Record)
}

// CodeUnknown is the reason code of an error record whose error carries none.
const CodeUnknown = "unknown"

// Logger writes records for one component, carrying the correlation id,
// folder, session and process of the work it logs. A nil Logger writes
// nothing.
type Logger struct {
	sink    Sink
	clk     clock.Clock
	levels  *Levels
	comp    string
	cid     string
	folder  string
	session string
	pid     int
	attrs   []slog.Attr
}

// New returns a logger of component comp writing to sink, with record times
// from clk and debug records as levels selects.
func New(sink Sink, clk clock.Clock, levels *Levels, comp string) *Logger {
	if levels == nil {
		levels = NewLevels()
	}
	return &Logger{sink: sink, clk: clk, levels: levels, comp: comp}
}

func (l *Logger) with(f func(*Logger)) *Logger {
	if l == nil {
		return nil
	}
	c := *l
	c.attrs = append([]slog.Attr(nil), l.attrs...)
	f(&c)
	return &c
}

// WithComp, WithCID, WithFolder, WithSession and WithPID return a logger whose
// records carry that field; With one whose records carry the attributes.
func (l *Logger) WithComp(comp string) *Logger { return l.with(func(c *Logger) { c.comp = comp }) }
func (l *Logger) WithCID(cid string) *Logger   { return l.with(func(c *Logger) { c.cid = cid }) }
func (l *Logger) WithFolder(short string) *Logger {
	return l.with(func(c *Logger) { c.folder = short })
}
func (l *Logger) WithSession(session string) *Logger {
	return l.with(func(c *Logger) { c.session = session })
}
func (l *Logger) WithPID(pid int) *Logger { return l.with(func(c *Logger) { c.pid = pid }) }
func (l *Logger) With(args ...any) *Logger {
	return l.with(func(c *Logger) { c.attrs = append(c.attrs, toAttrs(args)...) })
}

// Debug writes a debug record when a selector in effect names the component
// or the folder; the arguments are not looked at otherwise. Arguments are
// slog.Attr values or key and value pairs, as in log/slog.
func (l *Logger) Debug(op, msg string, args ...any) {
	if l == nil || !l.levels.Debug(l.clk.Now(), l.comp, l.folder) {
		return
	}
	l.write(Record{Level: Debug, Op: op, Msg: msg}, args)
}

// Info writes an info record.
func (l *Logger) Info(op, msg string, args ...any) {
	if l == nil {
		return
	}
	l.write(Record{Level: Info, Op: op, Msg: msg}, args)
}

// Warn writes a warn record with its reason code.
func (l *Logger) Warn(op, code, msg string, args ...any) {
	if l == nil {
		return
	}
	l.write(Record{Level: Warn, Op: op, Code: code, Msg: msg}, args)
}

// WarnErr writes a warn record for err, with the first reason code of its
// chain.
func (l *Logger) WarnErr(op string, err error, msg string, args ...any) {
	if l == nil {
		return
	}
	l.write(Record{Level: Warn, Op: op, Code: codeOrUnknown(err), Err: errText(err), Msg: msg}, args)
}

// Error writes an error record for err, with the first reason code of its
// chain and its outermost text.
func (l *Logger) Error(op string, err error, msg string, args ...any) {
	if l == nil {
		return
	}
	l.write(Record{Level: Error, Op: op, Code: codeOrUnknown(err), Err: errText(err), Msg: msg}, args)
}

// Span writes a timing record: op took dur and failed with err, or succeeded
// when err is nil.
func (l *Logger) Span(op string, dur time.Duration, err error, args ...any) {
	if l == nil {
		return
	}
	r := Record{Level: Info, Op: op, Kind: KindSpan, Dur: dur, Msg: "Timing."}
	if err != nil {
		r.Code, r.Err = codeOrUnknown(err), errText(err)
	}
	l.write(r, append([]any{slog.Bool("ok", err == nil)}, args...))
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func codeOrUnknown(err error) string {
	if c := CodeOf(err); c != "" {
		return c
	}
	return CodeUnknown
}

func (l *Logger) write(r Record, args []any) {
	r.T = l.clk.Now()
	r.Comp, r.CID, r.Folder, r.Session, r.PID = l.comp, l.cid, l.folder, l.session, l.pid
	r.Attrs = promote(&r, clean(append(append([]slog.Attr(nil), l.attrs...), toAttrs(args)...)))
	l.sink.Write(r)
}

// promote makes a folder, session or process id given as an attribute
// the record's own field when that field is empty or holds the same value,
// so a reader finds it under one name; another value stays an attribute.
func promote(r *Record, attrs []slog.Attr) []slog.Attr {
	out := attrs[:0]
	for _, a := range attrs {
		v := a.Value.Resolve()
		switch {
		case a.Key == "folder" && v.Kind() == slog.KindString && (r.Folder == "" || r.Folder == v.String()):
			r.Folder = v.String()
		case a.Key == "session" && v.Kind() == slog.KindString && (r.Session == "" || r.Session == v.String()):
			r.Session = v.String()
		case a.Key == "pid" && v.Kind() == slog.KindInt64 && (r.PID == 0 || int64(r.PID) == v.Int64()):
			r.PID = int(v.Int64())
		default:
			out = append(out, a)
		}
	}
	return out
}

// toAttrs reads arguments as log/slog does: an slog.Attr as it is, a string
// key followed by its value as a pair, anything else under "!BADKEY".
func toAttrs(args []any) []slog.Attr {
	var out []slog.Attr
	for len(args) > 0 {
		switch a := args[0].(type) {
		case slog.Attr:
			out = append(out, a)
			args = args[1:]
		case string:
			if len(args) == 1 {
				out = append(out, slog.String("!BADKEY", a))
				args = nil
				continue
			}
			out = append(out, slog.Any(a, args[1]))
			args = args[2:]
		default:
			out = append(out, slog.Any("!BADKEY", a))
			args = args[1:]
		}
	}
	return out
}

// droppedNames are attribute names never written, a backstop behind the
// Secret type; the reason field "code" is a record field and is kept.
var droppedNames = map[string]bool{"token": true, "password": true, "secret": true, "authorization": true, "cookie": true}

// clean resolves each attribute's value and drops those with a sensitive
// name, in groups too.
func clean(attrs []slog.Attr) []slog.Attr {
	out := attrs[:0]
	for _, a := range attrs {
		if droppedNames[strings.ToLower(a.Key)] {
			continue
		}
		a.Value = a.Value.Resolve()
		if a.Value.Kind() == slog.KindGroup {
			g := clean(append([]slog.Attr(nil), a.Value.Group()...))
			a.Value = slog.GroupValue(g...)
		}
		out = append(out, a)
	}
	return out
}

// Secret is text that must never be logged: login codes, tokens,
// credentials. It logs, prints and marshals as "[redacted]"; Reveal gives
// the text to the code that uses it.
type Secret string

const redacted = "[redacted]"

func (s Secret) Reveal() string              { return string(s) }
func (Secret) String() string                { return redacted }
func (Secret) GoString() string              { return redacted }
func (Secret) LogValue() slog.Value          { return slog.StringValue(redacted) }
func (Secret) MarshalJSON() ([]byte, error)  { return []byte(`"` + redacted + `"`), nil }
func (Secret) Format(f fmt.State, verb rune) { _, _ = f.Write([]byte(redacted)) }

// coded attaches a reason code to an error.
type coded struct {
	err  error
	code string
}

func (c *coded) Error() string { return c.err.Error() }
func (c *coded) Unwrap() error { return c.err }

// Code attaches the reason code to err, once, where the cause is known. A nil
// err stays nil.
func Code(err error, code string) error {
	if err == nil {
		return nil
	}
	return &coded{err: err, code: code}
}

// CodeOf returns the first reason code in err's chain, or "".
func CodeOf(err error) string {
	var c *coded
	if errors.As(err, &c) {
		return c.code
	}
	return ""
}

var (
	componentName = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
	shortName     = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)
)

// folderSelectorPrefix starts a selector that names a folder by short name.
const folderSelectorPrefix = "folder:"

// CheckSelector checks the shape of a debug selector: a component name,
// folder:<name> or *.
func CheckSelector(s string) error {
	if s == "*" || componentName.MatchString(s) {
		return nil
	}
	if short, ok := strings.CutPrefix(s, folderSelectorPrefix); ok && shortName.MatchString(short) {
		return nil
	}
	return fmt.Errorf("debug selector %q is not a component, folder:<name> or *", s)
}

// Levels holds the debug selectors in effect: those of the log.debug setting
// and those of the temporary debug switch, each with its end. Info and above
// are always written.
type Levels struct {
	mu        sync.RWMutex
	selectors []string
	switches  []ipc.DebugSelector
}

// NewLevels returns levels with no debug selector.
func NewLevels() *Levels { return &Levels{} }

// Set replaces the selectors of the setting and of the switch.
func (l *Levels) Set(selectors []string, switches []ipc.DebugSelector) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.selectors = append([]string(nil), selectors...)
	l.switches = append([]ipc.DebugSelector(nil), switches...)
}

// Debug reports whether a debug record of component comp about folder (""
// for none) is written at now.
func (l *Levels) Debug(now time.Time, comp, folder string) bool {
	l.mu.RLock()
	defer l.mu.RUnlock()
	for _, s := range l.selectors {
		if matches(s, comp, folder) {
			return true
		}
	}
	for _, s := range l.switches {
		if (s.Until.IsZero() || now.Before(s.Until)) && matches(s.Selector, comp, folder) {
			return true
		}
	}
	return false
}

func matches(sel, comp, folder string) bool {
	if sel == "*" {
		return true
	}
	if short, ok := strings.CutPrefix(sel, folderSelectorPrefix); ok {
		return folder != "" && short == folder
	}
	return sel == comp
}

// switchFile is the debug switch as the warden writes it for the hook program
// and the tool process, which read it once per process.
type switchFile struct {
	V     int                 `json:"v"`
	Debug []ipc.DebugSelector `json:"debug"`
}

// EncodeSwitch returns the content of the debug switch file.
func EncodeSwitch(sel []ipc.DebugSelector) []byte {
	b, _ := json.Marshal(switchFile{V: FormatVersion, Debug: sel})
	return append(b, '\n')
}

// DecodeSwitch reads the debug switch file's content.
func DecodeSwitch(b []byte) ([]ipc.DebugSelector, error) {
	var f switchFile
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, fmt.Errorf("debug switch: %w", err)
	}
	for _, s := range f.Debug {
		if err := CheckSelector(s.Selector); err != nil {
			return nil, err
		}
	}
	return f.Debug, nil
}

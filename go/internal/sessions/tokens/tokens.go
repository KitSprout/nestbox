// Package tokens counts what the model calls in Claude Code's transcripts used,
// by hour, organisation and model. Only numbers are read, never the text.
//
// The form of the transcripts is not documented; this is what real ones show. A
// call stands in one or more lines of the type assistant with one message id.
// A conversation that goes on in a new file carries the earlier lines along,
// each with the id of the session it was made in, and a subagent's file has the
// id of the session that started it: so a line's own session says whose the call
// is, and that session's own file names its organisation. Requests Claude Code
// makes beside the conversation, such as reading a page, stand in no transcript.
package tokens

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"nestbox/internal/claudecli"
)

// Row is what the calls of one hour, organisation and model used, in tokens.
type Row struct {
	Hour time.Time // its start, in UTC
	// Organization is the hash of the organisation's id, as claudecli.Auth has
	// it; "" when no file says whose the session is.
	Organization, Model        string
	Calls, Input, Output       int64
	CacheWrite5m, CacheWrite1h int64
	CacheRead                  int64
	// CostUSD is what the calls would cost at the prices given; nil when one's
	// is not known.
	CostUSD *float64
}

// ErrForm says an answer of the hours asked for stands in a form this program
// does not read, or one without a readable time. A count
// that left it out would look whole, so there is none.
var ErrForm = errors.New("a transcript has a form that is not known")

// synthetic is the model of an answer Claude Code wrote itself.
const synthetic = "<synthetic>"

// Count counts the calls made from the hour from up to to, from the
// transcripts under projects, the folder of that name in a config folder. A
// call counts once, in the hour of its first line, with the figures of its last.
func Count(ctx context.Context, projects string, from, to time.Time) ([]Row, error) {
	rows, _, err := new(Reader).Count(ctx, projects, from, to, nil)
	return rows, err
}

// Reader counts again and again. It remembers how far it read each transcript
// and what it found, so that a later count reads only what was written since.
type Reader struct {
	mu     sync.Mutex
	files  map[string]*file
	owners map[string]owned // of sessions whose own transcript was not written to
	read   int64            // the bytes read so far
}

// owned is whose a session is, read from its transcript as info has it.
type owned struct {
	organization string
	info         os.FileInfo
}

// file is what was read of one transcript.
type file struct {
	info   os.FileInfo
	offset int64  // the end of the last whole line read
	tail   []byte // the bytes before it, by which a transcript written anew is told
	from   time.Time
	calls  map[string]*call
	owners map[string]string // session id: its organisation's hash
	own    []time.Time       // when Claude Code itself answered
	bad    []badLine
}

// badLine is an answer in a form not known; at is zero when it has no time.
type badLine struct {
	at  time.Time
	err error
}

const (
	// tailMax is how much before the offset is compared.
	tailMax = 256
	// lineSpan is how far apart the lines of one call can be: what is older
	// before the period is forgotten.
	lineSpan = time.Hour
)

// call is one call to a model, by its message id.
type call struct {
	first, last    time.Time // of its lines
	session, model string
	// The figures of its last line.
	used     Row
	speed    string // "" when it is said in a form not known
	searches int64  // on the web
}

// Count is Count with the calls' cost at the prices, which are those of this
// count alone, and says whether Claude Code itself answered in the period, for
// which no model was called.
func (r *Reader) Count(ctx context.Context, projects string, from, to time.Time, prices Prices) (counted []Row, own bool, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.files == nil {
		r.files, r.owners = map[string]*file{}, map[string]owned{}
	}
	paths := map[string]string{} // session id: its own transcript
	changed := map[string]*file{}
	err = filepath.WalkDir(projects, func(path string, d fs.DirEntry, err error) error {
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return nil // no transcripts yet, or removed while this looks
		case err != nil:
			return err
		}
		id, ok := strings.CutSuffix(d.Name(), ".jsonl")
		if d.IsDir() || !ok {
			return nil
		}
		paths[id] = path
		if info, err := d.Info(); err == nil && !info.ModTime().Before(from) {
			changed[path] = r.files[path]
		}
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	for path := range changed {
		f, err := r.bring(ctx, path, changed[path], from)
		if err != nil {
			return nil, false, err
		}
		changed[path] = f
	}
	r.files = changed
	in := func(t time.Time) bool { return !t.Before(from) && t.Before(to) }
	calls, owners := map[string]*call{}, map[string]string{}
	for _, f := range changed {
		for _, b := range f.bad {
			if b.at.IsZero() || in(b.at) {
				return nil, false, b.err
			}
		}
		own = own || slices.ContainsFunc(f.own, in)
		maps.Copy(owners, f.owners)
		for id, k := range f.calls {
			have := calls[id]
			if have == nil {
				k := *k
				calls[id] = &k
				continue
			}
			have.add(*k)
		}
	}
	rows := map[Row]*Row{}
	for _, k := range calls {
		if !in(k.first) {
			continue
		}
		org, ok := owners[k.session]
		if !ok {
			if org, err = r.owner(ctx, k.session, paths[k.session]); err != nil {
				return nil, false, err
			}
			owners[k.session] = org
		}
		key := Row{Hour: k.first.UTC().Truncate(time.Hour), Organization: org, Model: k.model}
		row := rows[key]
		if row == nil {
			row = &Row{Hour: key.Hour, Organization: org, Model: k.model, CostUSD: new(float64)}
			rows[key] = row
		}
		row.Calls++
		row.Input += k.used.Input
		row.Output += k.used.Output
		row.CacheWrite5m += k.used.CacheWrite5m
		row.CacheWrite1h += k.used.CacheWrite1h
		row.CacheRead += k.used.CacheRead
		if usd, known := prices.cost(k); !known {
			row.CostUSD = nil
		} else if row.CostUSD != nil {
			*row.CostUSD += usd
		}
	}
	for _, f := range changed {
		f.forget(from.Add(-lineSpan))
	}
	out := make([]Row, 0, len(rows))
	for _, row := range rows {
		out = append(out, *row)
	}
	slices.SortFunc(out, func(a, b Row) int {
		return cmp.Or(a.Hour.Compare(b.Hour), cmp.Compare(a.Organization, b.Organization), cmp.Compare(a.Model, b.Model))
	})
	return out, own, nil
}

// add takes in what another transcript, or a later line, has of the call.
func (k *call) add(o call) {
	if o.first.Before(k.first) || o.first.Equal(k.first) && o.session < k.session {
		k.first, k.session, k.model = o.first, o.session, o.model
	}
	if o.last.After(k.last) || o.last.Equal(k.last) && o.used.Output >= k.used.Output {
		k.last, k.used, k.speed, k.searches = o.last, o.used, o.speed, o.searches
	}
}

// forget drops what is older than a time.
func (f *file) forget(before time.Time) {
	maps.DeleteFunc(f.calls, func(_ string, k *call) bool { return k.last.Before(before) })
	f.own = slices.DeleteFunc(f.own, func(t time.Time) bool { return t.Before(before) })
	f.bad = slices.DeleteFunc(f.bad, func(b badLine) bool { return !b.at.IsZero() && b.at.Before(before) })
}

// line is what is read of a transcript's line. A pointer tells a figure that
// is not there from a zero.
type line struct {
	Type         string `json:"type"`
	SessionID    string `json:"sessionId"`
	Organization string `json:"organizationUuid"`
	Timestamp    string `json:"timestamp"`
	Message      struct {
		ID    string `json:"id"`
		Model string `json:"model"`
		Usage struct {
			Input  *int64 `json:"input_tokens"`
			Output *int64 `json:"output_tokens"`
			Read   *int64 `json:"cache_read_input_tokens"`
			Write  *int64 `json:"cache_creation_input_tokens"`
			// Writes parts Write by how long the cache keeps it.
			Writes struct {
				Hour int64 `json:"ephemeral_1h_input_tokens"`
			} `json:"cache_creation"`
			// Only the cost needs these: in another form they fail no count.
			Speed any             `json:"speed"`
			Tools json.RawMessage `json:"server_tool_use"`
		} `json:"usage"`
	} `json:"message"`
}

const (
	typeAnswer = "assistant"
	typeOwner  = "session-owner"
)

// bring reads what was written to a transcript since f was read, or all of it
// when f is nil, has forgotten what the period from from needs, or the
// transcript was written anew.
func (r *Reader) bring(ctx context.Context, path string, f *file, from time.Time) (*file, error) {
	src, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return &file{}, nil // removed since it was listed
	}
	if err != nil {
		return nil, err
	}
	defer src.Close()
	info, err := src.Stat()
	if err != nil {
		return nil, err
	}
	if f == nil || from.Before(f.from) || !r.goesOn(src, info, f) {
		f = &file{calls: map[string]*call{}, owners: map[string]string{}}
	}
	if _, err := src.Seek(f.offset, io.SeekStart); err != nil {
		return nil, err
	}
	err = r.lines(ctx, src, func(b []byte) {
		f.offset += int64(len(b))
		f.tail = append(f.tail[:0:0], b[max(len(b)-tailMax, 0):]...)
		if l, bad, ok := parse(b); ok {
			f.take(l, bad)
		}
	})
	if err != nil {
		return nil, err
	}
	f.info, f.from = info, from
	return f, nil
}

// goesOn says whether the transcript still begins with what f was read from.
func (r *Reader) goesOn(src *os.File, info os.FileInfo, f *file) bool {
	if f.info == nil || !os.SameFile(f.info, info) || info.Size() < f.offset {
		return false
	}
	b := make([]byte, len(f.tail))
	n, err := src.ReadAt(b, f.offset-int64(len(b)))
	r.read += int64(n)
	return (err == nil || err == io.EOF) && bytes.Equal(b[:n], f.tail)
}

// lines gives take each whole line that is left.
func (r *Reader) lines(ctx context.Context, src io.Reader, take func([]byte)) error {
	in := bufio.NewReaderSize(src, 1<<20)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		b, err := in.ReadBytes('\n')
		r.read += int64(len(b))
		if err == io.EOF {
			return nil // a line without its end is still being written
		}
		if err != nil {
			return err
		}
		take(b)
	}
}

// parse reads a line that may be an answer or say whose a session is; bad
// says a field of it has another type than is known.
func parse(b []byte) (l line, bad error, ok bool) {
	if !bytes.Contains(b, []byte(typeAnswer)) && !bytes.Contains(b, []byte(typeOwner)) {
		return l, nil, false
	}
	err := json.Unmarshal(b, &l)
	var form *json.UnmarshalTypeError
	if err != nil && !errors.As(err, &form) {
		return l, nil, false // not a whole record
	}
	return l, err, true
}

// take keeps one line.
func (f *file) take(l line, bad error) {
	switch l.Type {
	case typeOwner:
		f.owners[l.SessionID] = claudecli.HashID(l.Organization)
		return
	case typeAnswer:
	default:
		return
	}
	u := l.Message.Usage
	at, err := time.Parse(time.RFC3339Nano, l.Timestamp)
	if l.Message.Model == synthetic {
		if err == nil {
			f.own = append(f.own, at)
		}
		return
	}
	switch {
	case bad != nil:
		err = fmt.Errorf("%w: %v", ErrForm, bad)
	case err != nil:
		at, err = time.Time{}, fmt.Errorf("%w: an answer without a time", ErrForm)
	case l.Message.ID == "" || l.SessionID == "" || l.Message.Model == "":
		err = fmt.Errorf("%w: an answer without its id, session or model", ErrForm)
	case u.Input == nil || u.Output == nil || u.Read == nil || u.Write == nil:
		err = fmt.Errorf("%w: an answer without a figure", ErrForm)
	}
	if err != nil {
		f.bad = append(f.bad, badLine{at, err})
		return
	}
	hour := min(u.Writes.Hour, *u.Write)
	now := call{first: at, last: at, session: l.SessionID, model: l.Message.Model,
		used: Row{Input: *u.Input, Output: *u.Output, CacheRead: *u.Read, CacheWrite1h: hour, CacheWrite5m: *u.Write - hour}}
	now.speed, _ = u.Speed.(string)
	if len(u.Tools) > 0 {
		var tools struct {
			Searches int64 `json:"web_search_requests"`
		}
		if json.Unmarshal(u.Tools, &tools) != nil {
			now.speed = ""
		}
		now.searches = tools.Searches
	}
	if k := f.calls[l.Message.ID]; k != nil {
		k.add(now)
		return
	}
	f.calls[l.Message.ID] = &now
}

// owner is the hash of the organisation a session is of, from its own
// transcript, which was not written to in the period; "" when it does not say.
func (r *Reader) owner(ctx context.Context, session, path string) (string, error) {
	if path == "" {
		return "", nil
	}
	info, err := os.Stat(path)
	if o, ok := r.owners[session]; ok && err == nil && os.SameFile(o.info, info) && o.info.Size() == info.Size() && o.info.ModTime().Equal(info.ModTime()) {
		return o.organization, nil
	}
	src, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer src.Close()
	org := ""
	err = r.lines(ctx, src, func(b []byte) {
		if l, _, ok := parse(b); ok && l.Type == typeOwner && l.SessionID == session {
			org = claudecli.HashID(l.Organization)
		}
	})
	if err == nil {
		if len(r.owners) >= 10000 {
			clear(r.owners)
		}
		r.owners[session] = owned{org, info}
	}
	return org, err
}

package logx

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/layout"
)

// FileSink writes records as JSON lines to one file it keeps open. The size
// is checked before each write; past the limit the file is rotated by copy
// and truncate: its content is copied to <name>-<UTC time>.<ext> beside it
// and the open file is emptied in place.
type FileSink struct {
	mu   sync.Mutex
	path string
	clk  clock.Clock
	f    *os.File
	size int64
	max  int64
	err  error
}

// OpenFile opens (or creates, with its folder) the log file at path for
// appending. maxBytes is the size at which the file is rotated; 0 turns
// rotation off.
func OpenFile(path string, clk clock.Clock, maxBytes int64) (*FileSink, error) {
	if err := os.MkdirAll(filepath.Dir(path), layout.DirMode); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, layout.FileMode)
	if err != nil {
		return nil, err
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	return &FileSink{path: path, clk: clk, f: f, size: fi.Size(), max: maxBytes}, nil
}

// SetMaxBytes changes the rotation size; 0 turns rotation off.
func (s *FileSink) SetMaxBytes(n int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.max = n
}

// Write appends r. A failure is kept for Err and never stops the caller.
func (s *FileSink) Write(r Record) {
	line := Encode(r)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.f == nil {
		return
	}
	if s.max > 0 && s.size > 0 && s.size+int64(len(line)) > s.max {
		if err := s.rotate(); err != nil {
			s.err = err
		}
	}
	n, err := s.f.Write(line)
	s.size += int64(n)
	if err != nil {
		s.err = err
	}
}

func (s *FileSink) rotate() error {
	if _, err := copyAside(s.path, s.clk); err != nil {
		return err
	}
	if err := s.f.Truncate(0); err != nil {
		return err
	}
	s.size = 0
	return nil
}

// rotatedName matches the names a rotation gives its copies: the file's name
// without its extension, the UTC time to the millisecond, a number when two
// copies share a time, and the extension.
var rotatedName = regexp.MustCompile(`-\d{8}T\d{6}\.\d{3}Z(-\d+)?(\.[^./]*)?$`)

// IsRotated reports whether the file's name is that of a copy Rotate or a
// file sink made, so the sweep does not rotate a copy again.
func IsRotated(name string) bool { return rotatedName.MatchString(filepath.Base(name)) }

// Rotate rotates a file nobody here keeps a handle on, such as a log Claude
// Code writes: its content is copied to <name>-<UTC time>.<ext> beside it and
// the file is emptied in place, so a writer that keeps it open (with
// O_APPEND) goes on at its start. It returns the copy's path.
func Rotate(path string, clk clock.Clock) (string, error) {
	files.Lock()
	defer files.Unlock()
	return rotate(path, clk)
}

func rotate(path string, clk clock.Clock) (string, error) {
	dest, err := copyAside(path, clk)
	if err != nil {
		return "", err
	}
	if err := os.Truncate(path, 0); err != nil {
		return dest, err
	}
	return dest, nil
}

// files is held while a log file nobody keeps open is added to, rotated, emptied or
// deleted, so that nothing added meanwhile is lost with what was there.
var files sync.Mutex

// Append adds b to the log file at path, which is opened for that alone and made
// with its folder when it is not there. One that would pass maxBytes with b is
// rotated first; 0 turns that off.
func Append(path string, b []byte, maxBytes int64, clk clock.Clock) error {
	files.Lock()
	defer files.Unlock()
	if err := os.MkdirAll(filepath.Dir(path), layout.DirMode); err != nil {
		return err
	}
	var full error
	if fi, err := os.Lstat(path); err == nil && maxBytes > 0 && fi.Size() > 0 && fi.Size()+int64(len(b)) > maxBytes {
		_, full = rotate(path, clk)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, layout.FileMode)
	if err != nil {
		return errors.Join(full, err)
	}
	_, err = f.Write(b)
	return errors.Join(full, err, f.Close())
}

// Remove deletes a listed file, unless it was written to since it was listed or is
// no regular file any more; removed is false then.
func Remove(f File) (removed bool, err error) {
	files.Lock()
	defer files.Unlock()
	fi, err := os.Lstat(f.Path)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() != f.Size || !fi.ModTime().Equal(f.ModTime) {
		if errors.Is(err, fs.ErrNotExist) {
			err = nil
		}
		return false, err
	}
	err = os.Remove(f.Path)
	return err == nil, err
}

// Empty empties a listed file in place, which a process may keep open. That is no
// write of its writer's: its time stays, so its age still says when it was last
// written to.
func Empty(f File) error {
	files.Lock()
	defer files.Unlock()
	fi, err := os.Lstat(f.Path)
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("%s is no regular file any more: not emptied", f.Path)
	}
	if err := os.Truncate(f.Path, 0); err != nil {
		return err
	}
	_ = os.Chtimes(f.Path, f.ModTime, f.ModTime)
	return nil
}

// copyAside copies path's content to its rotated name and gives the copy the
// clock's time, which keeps the sweep's ages on the injected clock.
func copyAside(path string, clk clock.Clock) (string, error) {
	ext := filepath.Ext(path)
	stem := strings.TrimSuffix(path, ext)
	stamp := clk.Now().UTC().Format("20060102T150405.000Z")
	dest := stem + "-" + stamp + ext
	for i := 1; ; i++ {
		if _, err := os.Lstat(dest); errors.Is(err, fs.ErrNotExist) {
			break
		}
		dest = fmt.Sprintf("%s-%s-%d%s", stem, stamp, i, ext)
	}
	src, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer src.Close()
	out, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, layout.FileMode)
	if err != nil {
		return "", err
	}
	if _, err := io.Copy(out, src); err != nil {
		out.Close()
		return "", err
	}
	if err := out.Close(); err != nil {
		return "", err
	}
	now := clk.Now()
	_ = os.Chtimes(dest, now, now)
	return dest, nil
}

// Err returns the last write or rotation failure, or nil.
func (s *FileSink) Err() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

// Close closes the file.
func (s *FileSink) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.f == nil {
		return nil
	}
	err := s.f.Close()
	s.f = nil
	return err
}

// TraceLineMax is the most bytes one trace line may have, newline included.
//
//nestbox:fixed trace_line_max
const TraceLineMax = 4096

// traceFieldMax bounds each text field of a trace line, of which there are at
// most six, so the whole line stays under TraceLineMax as plain text.
const traceFieldMax = TraceLineMax / 8

// Trace outcomes.
const (
	Sent    = "sent"
	Spooled = "spooled"
	Refused = "refused"
	Failed  = "error"
)

// Trace is one line of the hook program's or the tool process's trace:
// never arguments, input or results, only names, ids, sizes and times.
type Trace struct {
	T          time.Time
	Event      string // the hook event, for a hook line
	Tool       string // the tool name, for a tool line
	PID        int
	Session    string // for a hook line, the session id its input claims
	CID        string
	PV         int // the plugin protocol version
	Outcome    string
	Code       string
	Dur        time.Duration
	CPU        time.Duration // hook lines
	InputBytes int           // hook lines
}

type traceLine struct {
	V          int    `json:"v"`
	T          string `json:"t"`
	Event      string `json:"event,omitempty"`
	Tool       string `json:"tool,omitempty"`
	PID        int    `json:"pid,omitempty"`
	Session    string `json:"session,omitempty"`
	CID        string `json:"cid,omitempty"`
	PV         int    `json:"pv,omitempty"`
	Outcome    string `json:"outcome"`
	Code       string `json:"code,omitempty"`
	DurMS      int64  `json:"dur_ms"`
	CPUMS      int64  `json:"cpu_ms,omitempty"`
	InputBytes int    `json:"input_bytes,omitempty"`
}

func cut(s string) string {
	if len(s) > traceFieldMax {
		return s[:traceFieldMax]
	}
	return s
}

// AppendTrace appends one trace line to path in a single write, creating the
// file and its folder when needed, so concurrent processes' lines stay whole.
// The caller goes on when it fails.
func AppendTrace(path string, tr Trace) error {
	b, err := json.Marshal(traceLine{V: FormatVersion, T: tr.T.UTC().Format(timeFormat), Event: cut(tr.Event),
		Tool: cut(tr.Tool), PID: tr.PID, Session: cut(tr.Session), CID: cut(tr.CID), PV: tr.PV, Outcome: cut(tr.Outcome),
		Code: cut(tr.Code), DurMS: tr.Dur.Milliseconds(), CPUMS: tr.CPU.Milliseconds(), InputBytes: tr.InputBytes})
	if err != nil {
		return err
	}
	b = append(b, '\n')
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, layout.FileMode)
	if errors.Is(err, fs.ErrNotExist) {
		if err := os.MkdirAll(filepath.Dir(path), layout.DirMode); err != nil {
			return err
		}
		f, err = os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, layout.FileMode)
	}
	if err != nil {
		return err
	}
	_, werr := f.Write(b)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	return werr
}

// File is a file the sweep may delete. Open marks a file a process keeps
// open for writing, which rotation bounds instead.
type File struct {
	Path    string
	Size    int64
	ModTime time.Time
	Open    bool
}

// ListFiles returns the regular files under dirs, never following a symbolic
// link; a missing directory has none.
func ListFiles(dirs ...string) ([]File, error) {
	var out []File
	for _, dir := range dirs {
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				if errors.Is(err, fs.ErrNotExist) {
					return nil
				}
				return err
			}
			if !d.Type().IsRegular() {
				return nil
			}
			fi, err := d.Info()
			if err != nil {
				return nil // gone meanwhile
			}
			out = append(out, File{Path: path, Size: fi.Size(), ModTime: fi.ModTime()})
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// Limits are the caps of the logs; 0 turns a cap off. TotalBytes and
// PartitionPct of PartitionBytes (the size of the data location's
// partition) are two total caps, the smaller applying.
type Limits struct {
	Retention      time.Duration
	TotalBytes     int64
	PartitionPct   int
	PartitionBytes int64
}

// TotalCap is the total cap in effect: the smaller of the caps that are on,
// or 0 when both are off.
func (l Limits) TotalCap() int64 {
	var caps []int64
	if l.TotalBytes > 0 {
		caps = append(caps, l.TotalBytes)
	}
	if l.PartitionPct > 0 && l.PartitionBytes > 0 {
		caps = append(caps, l.PartitionBytes*int64(l.PartitionPct)/100)
	}
	if len(caps) == 0 {
		return 0
	}
	return min(caps[0], caps[len(caps)-1])
}

// Sweep is what a sweep deletes, oldest first, and whether the total cap was
// reached. Empty lists open files to empty in place: only when the total is
// still over the cap with every other file gone, since deleting a file a
// process keeps open frees nothing.
type Sweep struct {
	Delete     []File
	Empty      []File
	CapReached bool
}

// PlanSweep decides which files go: every file not open that is older than
// the retention, then, while the total is over the total cap, the oldest
// files not open, across all channels, and last the open ones, emptied.
func PlanSweep(files []File, lim Limits, now time.Time) Sweep {
	sorted := append([]File(nil), files...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].ModTime.Before(sorted[j].ModTime) })
	var s Sweep
	var total int64
	var keep []File
	for _, f := range sorted {
		if !f.Open && lim.Retention > 0 && now.Sub(f.ModTime) > lim.Retention {
			s.Delete = append(s.Delete, f)
			continue
		}
		total += f.Size
		keep = append(keep, f)
	}
	limit := lim.TotalCap()
	if limit <= 0 || total <= limit {
		return s
	}
	s.CapReached = true
	for _, f := range keep {
		if total <= limit {
			break
		}
		if f.Open {
			continue
		}
		s.Delete = append(s.Delete, f)
		total -= f.Size
	}
	for _, f := range keep {
		if total <= limit {
			break
		}
		if f.Open && f.Size > 0 {
			s.Empty = append(s.Empty, f)
			total -= f.Size
		}
	}
	return s
}

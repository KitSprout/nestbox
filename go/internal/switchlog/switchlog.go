// Package switchlog is what two versions of nestbox read of each other while
// a host goes from one to the other: the journal of the switch
// (state/switch.json), the lock under which the stored data is saved,
// converted and put back, and the list of the copy made before a conversion,
// by which any version puts that copy back for any other.
//
// The forms only grow. A field this program does not know is passed over when
// it reads a file and kept when it writes the file again, inside the inner
// objects too, since the other side may be a later version.
package switchlog

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
)

// ConvertLimit is how long saving the data, and each conversion of it, may
// take before it has failed.
//
//nestbox:fixed switch_convert_limit
const ConvertLimit = 15 * time.Minute

// Time is a moment as the files hold it: RFC 3339 in UTC with whole seconds.
type Time struct{ time.Time }

// At is t as the files hold it.
func At(t time.Time) Time { return Time{t.UTC().Truncate(time.Second)} }

// MarshalJSON writes the moment.
func (t Time) MarshalJSON() ([]byte, error) {
	return json.Marshal(t.UTC().Format(time.RFC3339))
}

// UnmarshalJSON reads a moment; one with an offset or parts of a second is
// taken too, and null counts as none.
func (t *Time) UnmarshalJSON(b []byte) error {
	if string(b) == "null" {
		*t = Time{}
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

// stamp is the form of a moment inside a name.
func stamp(t time.Time) string { return t.UTC().Format("20060102T150405Z") }

// extra holds the fields of one object that this program does not know.
type extra map[string]json.RawMessage

// decodeOpen reads b into into and what into has no field for into unknown.
func decodeOpen(b []byte, into any, unknown *extra) error {
	if err := json.Unmarshal(b, into); err != nil {
		return err
	}
	all := extra{}
	if err := json.Unmarshal(b, &all); err != nil {
		return err
	}
	t := reflect.TypeOf(into).Elem()
	for i := range t.NumField() {
		name, _, _ := strings.Cut(t.Field(i).Tag.Get("json"), ",")
		delete(all, name)
	}
	*unknown = nil
	if len(all) > 0 {
		*unknown = all
	}
	return nil
}

// encodeOpen writes v, then the fields kept in unknown by their names.
func encodeOpen(v any, unknown extra) ([]byte, error) {
	b, err := json.Marshal(v)
	if err != nil || len(unknown) == 0 {
		return b, err
	}
	var out bytes.Buffer
	out.Write(b[:len(b)-1])
	for _, name := range slices.Sorted(maps.Keys(unknown)) {
		if out.Len() > 1 {
			out.WriteByte(',')
		}
		key, err := json.Marshal(name)
		if err != nil {
			return nil, err
		}
		out.Write(key)
		out.WriteByte(':')
		out.Write(unknown[name])
	}
	out.WriteByte('}')
	return out.Bytes(), nil
}

// write replaces path with v as indented JSON, for its user only.
func write(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return fsx.WriteFile(path, append(b, '\n'), layout.FileMode)
}

// ErrNewer: the file was written in a form that this program does not read.
var ErrNewer = errors.New("written in a newer form than this nestbox reads")

// checkSchema refuses a form above the one this program reads.
func checkSchema(path string, have, reads int) error {
	switch {
	case have < 1:
		return fmt.Errorf("%s names no form", path)
	case have > reads:
		return fmt.Errorf("%s: form %d, this nestbox reads %d: %w", path, have, reads, ErrNewer)
	}
	return nil
}

// lockTry is how long one try for the lock waits before ctx is looked at
// again.
const lockTry = time.Minute

// Lock takes the lock under which the stored data is saved, converted and put
// back, and waits for it until ctx ends. A process that converts lets it go by
// ending, however it ends.
func Lock(ctx context.Context, clk clock.Clock, lay layout.Layout) (release func(), err error) {
	for {
		release, err = fsx.LockWithin(ctx, clk, lay.SwitchLock(), lockTry)
		if !errors.Is(err, fsx.ErrLocked) {
			return release, err
		}
	}
}

// CheckLock says why the lock cannot be taken at all, for want of permission
// say, as opposed to being held. No switch begins then: the way back from one
// needs the lock too, and until it had it no warden would run. The error has the
// code that such a refusal has.
func CheckLock(lay layout.Layout) error {
	release, err := fsx.TryLock(lay.SwitchLock())
	switch {
	case err == nil:
		release()
	case !errors.Is(err, fsx.ErrLocked):
		return lockRefused(err)
	}
	return nil
}

func lockRefused(err error) error {
	code := CodeNotRecorded
	if errors.Is(err, syscall.ENOSPC) {
		code = CodeNoSpace
	}
	return logx.Code(fmt.Errorf("the lock on the stored data cannot be taken: %w", err), code)
}

package envelope

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"time"

	"nestbox/internal/settings"
	"nestbox/internal/textfmt"
)

// The values that have a form of their own. Each says it in words for the
// documents (InWords), and reads nothing else.

// Time is a time: RFC 3339 in UTC, as 2026-12-31T09:30:00Z.
type Time struct{ time.Time }

var timeForm = regexp.MustCompile(`^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(\.\d+)?(Z|[+-]\d\d:\d\d)$`)

func (Time) InWords() string { return "a time in UTC, as `2026-12-31T09:30:00Z`" }

func (t Time) MarshalJSON() ([]byte, error) { return json.Marshal(t.UTC().Format(time.RFC3339Nano)) }

func (t *Time) UnmarshalJSON(b []byte) error {
	s, err := textOf(b)
	if err != nil {
		return err
	}
	at, err := time.Parse(time.RFC3339Nano, s)
	if err != nil || !timeForm.MatchString(s) { // Go takes 9:30 and a comma too
		return fmt.Errorf("%s is not a time in RFC 3339, such as 2026-12-31T09:30:00Z", quoted(s))
	}
	if _, offset := at.Zone(); offset != 0 {
		return fmt.Errorf("%s is not in UTC", quoted(s))
	}
	t.Time = at.UTC()
	return nil
}

// Duration is a span as the settings write one: 30s, 5m, 2h, 7d.
type Duration time.Duration

func (Duration) InWords() string { return "a duration, as `30m`" }

func (d Duration) MarshalJSON() ([]byte, error) { return json.Marshal(textfmt.Span(time.Duration(d))) }

func (d *Duration) UnmarshalJSON(b []byte) error {
	s, err := textOf(b)
	if err != nil {
		return err
	}
	v, err := settings.ParseDuration(s)
	days, _, inDays := strings.Cut(s, "d")
	if n, bad := strconv.Atoi(days); inDays && (bad != nil || n > int(math.MaxInt64/(24*time.Hour))-1) {
		err = errors.New("too long")
	}
	if err != nil || v < 0 || strings.ContainsAny(s, "+-") {
		return fmt.Errorf("%s is not a duration, such as 30m", quoted(s))
	}
	*d = Duration(v)
	return nil
}

// Moment is a time, or a duration from now.
type Moment struct {
	At    Time
	After Duration // with At zero
}

func (Moment) InWords() string {
	return "a time in UTC, or a duration from now, as `2d`"
}

func (m Moment) MarshalJSON() ([]byte, error) {
	if m.At.IsZero() {
		return m.After.MarshalJSON()
	}
	return m.At.MarshalJSON()
}

func (m *Moment) UnmarshalJSON(b []byte) error {
	if m.After.UnmarshalJSON(b) == nil {
		return nil
	}
	if err := m.At.UnmarshalJSON(b); err != nil {
		return errors.New(short(string(b)) + " is neither a time in UTC, such as 2026-12-31T09:30:00Z, nor a duration, such as 2d")
	}
	return nil
}

// Ago is a time, or a duration back from now.
type Ago struct {
	At     Time
	Before Duration // with At zero
}

func (Ago) InWords() string { return "a time in UTC, or how long ago, as `3h`" }

func (a Ago) MarshalJSON() ([]byte, error) { return Moment{a.At, a.Before}.MarshalJSON() }

func (a *Ago) UnmarshalJSON(b []byte) error {
	var m Moment
	err := m.UnmarshalJSON(b)
	a.At, a.Before = m.At, m.After
	return err
}

func textOf(b []byte) (string, error) {
	var s string
	if bytes.Equal(b, []byte("null")) || json.Unmarshal(b, &s) != nil {
		return "", errors.New("must be text")
	}
	return s, nil
}

// OrNull is a field whose null means something else than its absence. With
// omitzero it is left out while it is not given.
type OrNull[T any] struct {
	Given bool
	Value *T // nil: null
}

// Inner is the type of the value beside null.
func (OrNull[T]) Inner() reflect.Type { return reflect.TypeFor[T]() }

func (o OrNull[T]) MarshalJSON() ([]byte, error) { return json.Marshal(o.Value) }

// List is a list that is always there: without members it is [].
type List[T any] []T

func (l List[T]) MarshalJSON() ([]byte, error) {
	if l == nil {
		return []byte("[]"), nil
	}
	return plain([]T(l))
}

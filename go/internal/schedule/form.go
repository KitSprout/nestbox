package schedule

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

// Field is a field of a schedule as it is written.
type Field string

// The fields of a schedule: exactly one of at, every and after, days beside at
// alone, and catch_up beside any.
const (
	At      Field = "at"
	Days    Field = "days"
	Every   Field = "every"
	After   Field = "after"
	CatchUp Field = "catch_up"
)

// fields are all of them, in the order they are told in.
var fields = []Field{At, Days, Every, After, CatchUp}

// weekdays are the days as they are written, in the order of a week.
var weekdays = []string{"mon", "tue", "wed", "thu", "fri", "sat", "sun"}

// place is the day's place in weekdays.
func place(d time.Weekday) int { return int(d+6) % 7 }

// Read reads a schedule as it is written, such as {at = "09:00", days = ["mon"]},
// and checks it. takes are the fields the use at hand has; it refuses the
// others.
func Read(table map[string]any, takes ...Field) (Schedule, error) {
	s := Schedule{CatchUp: true}
	for _, name := range slices.Sorted(maps.Keys(table)) {
		if err := taken(Field(name), takes); err != nil {
			return s, err
		}
	}
	for _, f := range fields {
		v, ok := table[string(f)]
		if !ok {
			continue
		}
		if err := s.read(f, v); err != nil {
			return s, err
		}
	}
	return s, s.Check(takes...)
}

// taken refuses a field that is none of a schedule's, or none the use takes.
func taken(f Field, takes []Field) error {
	switch {
	case slices.Contains(takes, f):
		return nil
	case slices.Contains(fields, f):
		return fmt.Errorf("the field %q is not taken here (the fields are %s)", f, join(takes, ", "))
	}
	return fmt.Errorf("no field %q (the fields are %s)", f, join(takes, ", "))
}

func join(fs []Field, by string) string {
	var out []string
	for _, f := range fs {
		out = append(out, string(f))
	}
	return strings.Join(out, by)
}

// read reads the value of one field.
func (s *Schedule) read(f Field, v any) error {
	switch f {
	case At:
		if one, ok := v.(string); ok {
			v = []string{one}
		}
		list, ok := texts(v)
		if !ok {
			return errors.New("at must be text or a list of texts")
		}
		if len(list) == 0 {
			return errors.New("at names no time of day")
		}
		for _, w := range list {
			minute, err := ReadTime(w)
			if err != nil {
				return fmt.Errorf("at %w", err)
			}
			s.At = append(s.At, minute)
		}
		slices.Sort(s.At)
		s.At = slices.Compact(s.At)
	case Days:
		list, ok := texts(v)
		if !ok {
			return errors.New("days must be a list of texts")
		}
		if len(list) == 0 {
			return errors.New("days names no day")
		}
		for _, w := range list {
			i := slices.Index(weekdays, w)
			if i < 0 {
				return fmt.Errorf("days %q is not mon, tue, wed, thu, fri, sat or sun", w)
			}
			s.Days = append(s.Days, time.Weekday((i+1)%7))
		}
		slices.SortFunc(s.Days, func(a, b time.Weekday) int { return cmp.Compare(place(a), place(b)) })
		s.Days = slices.Compact(s.Days)
	case Every, After:
		w, _ := v.(string)
		d, err := time.ParseDuration(w)
		if err != nil {
			return fmt.Errorf(`%s is a duration, such as "30m"`, f)
		}
		if f == Every {
			if d <= 0 {
				return errors.New("every must be more than 0")
			}
			s.Every = d
		} else {
			s.After = &d
		}
	case CatchUp:
		b, ok := v.(bool)
		if !ok {
			return errors.New("catch_up is true or false")
		}
		s.CatchUp = b
	}
	return nil
}

// Check checks a schedule that a use with the fields takes is given.
func (s Schedule) Check(takes ...Field) error {
	var when []Field
	for _, f := range s.fields() {
		if err := taken(f, takes); err != nil {
			return err
		}
		if f != Days && f != CatchUp {
			when = append(when, f)
		}
	}
	switch {
	case len(when) == 0:
		one := slices.DeleteFunc(slices.Clone(takes), func(f Field) bool { return f == Days || f == CatchUp })
		return fmt.Errorf("exactly one of these fields is needed: %s", join(one, ", "))
	case len(when) > 1:
		return fmt.Errorf("%s do not go together", join(when, " and "))
	case len(s.Days) > 0 && when[0] != At:
		return errors.New("days goes with at")
	case s.Every < 0:
		return errors.New("every must be more than 0")
	case s.After != nil && *s.After < 0:
		return errors.New("after must not be less than 0")
	}
	for _, minute := range s.At {
		if minute < 0 || minute >= 24*60 {
			return fmt.Errorf("at %d minutes after midnight is no time of day", minute)
		}
	}
	return nil
}

// fields are the fields the schedule sets; catch_up only where it is false.
func (s Schedule) fields() []Field {
	set := map[Field]bool{At: len(s.At) > 0, Days: len(s.Days) > 0, Every: s.Every != 0, After: s.After != nil, CatchUp: !s.CatchUp}
	return slices.DeleteFunc(slices.Clone(fields), func(f Field) bool { return !set[f] })
}

// Table writes the schedule in the form Read reads: a single time of day as
// text, several as a list, and catch_up only where it is false.
func (s Schedule) Table() map[string]any {
	t := map[string]any{}
	for _, f := range s.fields() {
		switch f {
		case At:
			var list []any
			for _, minute := range s.At {
				list = append(list, TimeText(minute))
			}
			t[string(f)] = list
			if len(list) == 1 {
				t[string(f)] = list[0]
			}
		case Days:
			var list []any
			for _, d := range s.Days {
				list = append(list, weekdays[place(d)])
			}
			t[string(f)] = list
		case Every:
			t[string(f)] = durationText(s.Every)
		case After:
			t[string(f)] = durationText(*s.After)
		case CatchUp:
			t[string(f)] = false
		}
	}
	return t
}

// ReadTime reads a time of day "HH:MM" as minutes after midnight.
func ReadTime(text string) (int, error) {
	t, err := time.Parse("15:04", text)
	if err != nil {
		return 0, fmt.Errorf(`%q is no time of day; write it as HH:MM, such as "09:00"`, text)
	}
	minute := t.Hour()*60 + t.Minute()
	if w := TimeText(minute); w != text {
		return 0, fmt.Errorf("%q is no time of day; write it as %q", text, w)
	}
	return minute, nil
}

// TimeText writes minutes after midnight as "HH:MM".
func TimeText(minute int) string { return fmt.Sprintf("%02d:%02d", minute/60, minute%60) }

// durationText writes a duration without the zeros Go ends it with: "30m",
// "6h", and "0".
func durationText(d time.Duration) string {
	if d == 0 {
		return "0"
	}
	text := d.String()
	if strings.HasSuffix(text, "m0s") {
		text = strings.TrimSuffix(text, "0s")
	}
	if strings.HasSuffix(text, "h0m") {
		text = strings.TrimSuffix(text, "0m")
	}
	return text
}

// texts reads a value that is a list of texts.
func texts(v any) ([]string, bool) {
	switch x := v.(type) {
	case []string:
		return x, true
	case []any:
		out := make([]string, 0, len(x))
		for _, e := range x {
			s, ok := e.(string)
			if !ok {
				return nil, false
			}
			out = append(out, s)
		}
		return out, true
	}
	return nil, false
}

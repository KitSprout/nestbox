package manifest

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Values are the values of one run of a command, checked against its
// declaration: the options given, and the arguments in order.
type Values struct {
	Flags map[string]string // a switch that is on is On
	Args  []string
}

// Places is what a value typed by a person is read with: the folder a
// relative path starts at, the home folder, the time and its zone, and the
// folders nestbox lists (nil: not known).
type Places struct {
	Dir, Home string
	Now       time.Time
	Zone      *time.Location
	Folders   []string
}

// Bind checks the values given for a command and makes each as the program
// gets it: a path whole, --since and --until a time in UTC, every other value
// as it was given. Its error names the argument or option.
func (c Command) Bind(flags map[string]string, args []string, at Places) (Values, error) {
	v := Values{Flags: map[string]string{}, Args: []string{}}
	for _, name := range slices.Sorted(maps.Keys(flags)) { // the same error each time
		text := flags[name]
		i := slices.IndexFunc(c.Flags, func(f Flag) bool { return f.Name == name })
		if i < 0 {
			return v, fmt.Errorf("unknown option --%s", name)
		}
		out, err := at.value(c.Flags[i].Type, c.Flags[i].Choices, text)
		if err == nil && (name == "since" || name == "until") {
			out, err = at.time(text)
		}
		if err == nil && name == "folder" && at.Folders != nil && !slices.Contains(at.Folders, text) {
			err = fmt.Errorf("no folder named %q", text)
		}
		if err != nil {
			return v, fmt.Errorf("option --%s: %v", name, err)
		}
		v.Flags[name] = out
	}
	left := args
	for _, a := range c.Args {
		if len(left) == 0 {
			if a.Optional {
				break
			}
			return v, fmt.Errorf("missing <%s>", a.Name)
		}
		n := 1
		if a.Many {
			n = len(left)
		}
		for _, text := range left[:n] {
			out, err := at.value(a.Type, a.Choices, text)
			if err != nil {
				return v, fmt.Errorf("<%s>: %v", a.Name, err)
			}
			v.Args = append(v.Args, out)
		}
		left = left[n:]
	}
	if len(left) > 0 {
		return v, fmt.Errorf("unexpected argument %q", left[0])
	}
	return v, nil
}

func (at Places) value(typ string, choices []string, text string) (string, error) {
	if err := checkValue(typ, choices, text); err != nil {
		return "", err
	}
	if typ == TypePath {
		return FullPath(text, at.Home, at.Dir), nil
	}
	return text, nil
}

// time is ReadTime as a program gets it, in UTC.
func (at Places) time(text string) (string, error) {
	t, err := ReadTime(text, at.Now, at.Zone)
	if err != nil {
		return "", err
	}
	return t.UTC().Format(time.RFC3339), nil
}

// ReadTime reads a time as nestbox's own commands take it: a duration back
// from now (3h, 7d, 2w), a date or a time in zone, nil being the host's, or
// RFC 3339.
func ReadTime(text string, now time.Time, zone *time.Location) (time.Time, error) {
	text = strings.TrimSpace(text)
	if d, err := time.ParseDuration(text); err == nil && d >= 0 {
		return now.Add(-d), nil
	}
	for unit, days := range map[string]int{"d": 1, "w": 7} {
		if n, err := strconv.Atoi(strings.TrimSuffix(text, unit)); err == nil && n >= 0 && strings.HasSuffix(text, unit) {
			return now.AddDate(0, 0, -n*days), nil
		}
	}
	if t, err := time.Parse(time.RFC3339, text); err == nil {
		return t, nil
	}
	if zone == nil {
		zone = time.Local
	}
	for _, form := range []string{"2006-01-02 15:04:05", "2006-01-02T15:04:05", "2006-01-02 15:04", "2006-01-02T15:04", "2006-01-02"} {
		if t, err := time.ParseInLocation(form, text, zone); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("%q is not a time (2026-12-31 18:00) or a duration (3h, 7d)", text)
}

// Full is a value of the setting as it is kept: a path made whole.
func (s Setting) Full(value, home, dir string) string {
	if s.Type == TypePath {
		return FullPath(value, home, dir)
	}
	return value
}

// Check says why value, as it is typed, is none of the setting's.
func (s Setting) Check(value string) error { return checkValue(s.Type, s.Choices, value) }

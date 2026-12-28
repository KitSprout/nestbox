package claudecli

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Version is a Claude Code release number: three dot-separated integers.
type Version struct{ Major, Minor, Patch int }

// MinVersion is the lowest version nestbox runs, also when rolling back: the
// first with everything a service at the default settings needs. A release
// states it as the Claude Code it needs, and no other package names it by its
// number.
var MinVersion = Version{2, 1, 339}

// ParseVersion reads a version such as "2.1.327". It accepts exactly three
// unsigned decimal numbers without leading zeros, so String gives back the
// same text and a version can safely name a folder.
func ParseVersion(s string) (Version, error) {
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return Version{}, fmt.Errorf("version %q: want three numbers separated by dots", s)
	}
	var n [3]int
	for i, p := range parts {
		if p == "" || len(p) > 9 || (len(p) > 1 && p[0] == '0') || strings.Trim(p, "0123456789") != "" {
			return Version{}, fmt.Errorf("version %q: %q is not a plain number", s, p)
		}
		x, err := strconv.Atoi(p)
		if err != nil {
			return Version{}, fmt.Errorf("version %q: %w", s, err)
		}
		n[i] = x
	}
	return Version{n[0], n[1], n[2]}, nil
}

// Less reports whether v is an earlier release than o.
func (v Version) Less(o Version) bool {
	if v.Major != o.Major {
		return v.Major < o.Major
	}
	if v.Minor != o.Minor {
		return v.Minor < o.Minor
	}
	return v.Patch < o.Patch
}

func (v Version) String() string { return fmt.Sprintf("%d.%d.%d", v.Major, v.Minor, v.Patch) }

// errNoVersion is returned when an output holds no version.
var errNoVersion = errors.New("no version in the output")

// versionFromOutput reads the version from `claude --version`, whose first
// word is the number ("2.1.327 (Claude Code)").
func versionFromOutput(out string) (Version, error) {
	fields := strings.Fields(out)
	if len(fields) == 0 {
		return Version{}, errNoVersion
	}
	return ParseVersion(fields[0])
}

package folders

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"nestbox/internal/settings"
)

// shortNameMax is the longest short name, in characters.
//
//nestbox:fixed short_name_max
const shortNameMax = 24

// hostNameMax is the longest host name.
const hostNameMax = 32

// fallbackShort is the short name of a folder whose name has no usable
// character.
const fallbackShort = "folder"

// fallbackHost is the host name when the hostname gives none.
const fallbackHost = "host"

var (
	shortPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)
	hostPattern  = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)
)

// slug makes text into lowercase letters, digits and single hyphens, with no
// hyphen at either end.
func slug(s string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(s) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			dash = false
		default:
			if !dash && b.Len() > 0 {
				b.WriteByte('-')
			}
			dash = true
		}
	}
	return strings.Trim(b.String(), "-")
}

// cut shortens a name to n characters without leaving a hyphen at its end.
func cut(s string, n int) string {
	if len(s) > n {
		s = s[:n]
	}
	return strings.TrimRight(s, "-")
}

// shortFrom is the short name for a folder named name: the name in lowercase
// letters, digits and hyphens, at most shortNameMax long; when that is taken
// -2, -3 and so on, cutting the name to fit. taken says which names are used,
// reserved or retired.
func shortFrom(name string, taken func(string) bool) string {
	base := cut(slug(name), shortNameMax)
	if base == "" {
		base = fallbackShort
	}
	if !taken(base) {
		return base
	}
	for n := 2; ; n++ {
		suffix := fmt.Sprintf("-%d", n)
		if s := cut(base, shortNameMax-len(suffix)) + suffix; !taken(s) {
			return s
		}
	}
}

// checkShort says why a short name chosen by hand cannot be used.
func checkShort(s string, taken func(string) bool) error {
	switch {
	case s == "":
		return errors.New("the short name is empty")
	case len(s) > shortNameMax:
		return fmt.Errorf("the short name %q is longer than %d characters", s, shortNameMax)
	case !shortPattern.MatchString(s):
		return fmt.Errorf("the short name %q may hold only lowercase letters, digits and hyphens, and starts with a letter or digit", s)
	case s == allShort:
		return fmt.Errorf("the short name %q stands for every folder in a restart", s)
	case s == entryShort:
		return fmt.Errorf("the short name %q is reserved for the host entry", s)
	case taken(s):
		return fmt.Errorf("the short name %q is already used or was used by a folder that was removed", s)
	}
	return nil
}

// suggestShort is the first usable short name close to s.
func suggestShort(s string, taken func(string) bool) string {
	return shortFrom(s, taken)
}

// validHostName checks a host name.
func validHostName(s string) error {
	switch {
	case s == "":
		return errors.New("the host name is empty")
	case len(s) > hostNameMax:
		return fmt.Errorf("the host name is longer than %d characters", hostNameMax)
	case !hostPattern.MatchString(s):
		return errors.New("the host name may hold only lowercase letters, digits and hyphens, and starts with a letter or digit")
	}
	return nil
}

// HostName is the host's name as the settings give it.
func HostName(set *settings.Set) string { return keyHostName.Get(set) }

// HostNameFrom makes a host name of a hostname: its first label in
// lowercase letters, digits and single hyphens. It is the host_name
// setting's default, and the name install writes.
func HostNameFrom(hostname string) string {
	label, _, _ := strings.Cut(hostname, ".")
	if s := cut(slug(label), hostNameMax); s != "" {
		return s
	}
	return fallbackHost
}

package extform

import (
	"strings"

	"nestbox/internal/pattern"
	"nestbox/internal/switchlog"
)

var schemeForm = pattern.Late(`^[A-Za-z][A-Za-z0-9+.-]*://`)

// HasScheme says whether address begins with a scheme, such as https://.
func HasScheme(address string) bool { return schemeForm().MatchString(address) }

// Shown is the address as logs, listings and records show it: without what it may carry
// to sign in, which is a name and password or a token before the host, or a token after
// "?" or "#". The name alone stays for ssh, which it is part of.
func (s Source) Shown() string {
	if s.Kind != FromGit || !HasScheme(s.Address) {
		return s.Address
	}
	scheme, rest, _ := strings.Cut(s.Address, "://")
	host, path := rest, ""
	if i := strings.Index(rest, "/"); i >= 0 {
		host, path = rest[:i], rest[i:]
	}
	if at := strings.LastIndex(host, "@"); at >= 0 {
		user, _, _ := strings.Cut(host[:at], ":")
		if host = host[at+1:]; strings.Contains(strings.ToLower(scheme), "ssh") && user != "" {
			host = user + "@" + host
		}
	}
	shown, _, _ := strings.Cut(host+path, "?")
	shown, _, _ = strings.Cut(shown, "#")
	return scheme + "://" + shown
}

// UpdatingError refuses a change of what is stored of the extensions while the
// switch of nestbox's version Journal may put the stored data back.
type UpdatingError struct{ Journal *switchlog.Journal }

func (e *UpdatingError) Error() string { return e.Journal.Updating() }

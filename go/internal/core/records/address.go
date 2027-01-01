package records

import (
	"regexp"
	"slices"
	"strings"

	"nestbox/internal/store"
)

// Hosts are the names that this host has and had, the present one first; that one alone
// where the records cannot be read.
func Hosts(c Core, tx *store.Tx) []string {
	out := []string{c.Host()}
	recs, _ := Folders(c, tx)
	for _, name := range recs.HostNames {
		if !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	return out
}

// seqForm is the number of a session in its folder, the last part of its address.
var seqForm = regexp.MustCompile(`^[1-9][0-9]*$`)

// IsSeq says that s is the number of a session in its folder.
func IsSeq(s string) bool { return seqForm.MatchString(s) }

// Addresses are the addresses, as they are recorded, that somebody can mean with name: a
// session of this host is named with the host's name in front or without, web/3, and is
// recorded under the name that the host had when it began. Whatever else name is, an id or
// the address of another host, stands for itself.
func Addresses(hosts []string, name string) []string {
	parts := strings.Split(name, "/")
	if len(parts) == 3 && slices.Contains(hosts, parts[0]) {
		parts = parts[1:]
	}
	if len(parts) != 2 || parts[0] == "" || !seqForm.MatchString(parts[1]) {
		return []string{name}
	}
	var out []string
	for _, host := range hosts {
		out = append(out, host+"/"+parts[0]+"/"+parts[1])
	}
	if !slices.Contains(out, name) {
		out = append(out, name) // other addresses can have this form: a folder whose name is a number, a person's target
	}
	return out
}

// FolderOf is the short name that somebody means with the name of a folder of this host,
// which can have the host's name in front.
func FolderOf(hosts []string, name string) string {
	if host, short, ok := strings.Cut(name, "/"); ok && slices.Contains(hosts, host) && !strings.Contains(short, "/") {
		return short
	}
	return name
}

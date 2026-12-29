package textfmt

import (
	"io"
	"slices"
	"strings"
)

// Address is an address as a text of this host shows it: a session's and a folder's of
// this host without the host's name, web/3 and web. hosts are the names that this host
// has and had. Whatever else address is, that of another host, an extension's, a
// person's or an id, stays as it is.
func Address(hosts []string, address string) string {
	host, rest, ok := strings.Cut(address, "/")
	if !ok || rest == "" || !slices.Contains(hosts, host) {
		return address
	}
	return rest
}

// AddressList is a list of addresses, each of which can have a title in parentheses
// behind it, with every address as Address writes it. A title that only repeats the
// address is left out.
func AddressList(hosts []string, list string) string {
	var parts []string
	depth, begin := 0, 0
	for i, r := range list {
		switch {
		case r == '(':
			depth++
		case r == ')':
			depth--
		case depth <= 0 && strings.HasPrefix(list[i:], ", "): // one in a title is the title's
			parts, begin = append(parts, list[begin:i]), i+len(", ")
		}
	}
	parts = append(parts, list[begin:])
	for i, p := range parts {
		address, title, titled := strings.Cut(p, " (")
		if parts[i] = Address(hosts, address); titled && title != parts[i]+")" {
			parts[i] += " (" + title
		}
	}
	return strings.Join(parts, ", ")
}

// OfHost gives the stream the names that this host has and had, so that Address can take
// them off.
func (o *Out) OfHost(names ...string) { o.hosts = names }

// Plain is a stream of plain text to w for the same host.
func (o *Out) Plain(w io.Writer) *Out {
	out := New(w, Plain, 0)
	out.hosts = o.hosts
	return out
}

// Address is an address as this stream shows it, without the name of this host; what
// follows it after a comma, as in "studio/web/1, reverting chg-8AAA", stays.
func (o *Out) Address(address string) string {
	if o == nil {
		return address
	}
	address, more, _ := strings.Cut(address, ", ")
	if more != "" {
		more = ", " + more
	}
	return Address(o.hosts, address) + more
}

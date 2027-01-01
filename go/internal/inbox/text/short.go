package text

import (
	"fmt"
	"slices"
	"strings"

	"nestbox/internal/textfmt"
)

// Short tells of messages by their number and their senders alone, one of from for each.
func Short(from []string) string {
	what := "unread messages"
	if len(from) == 1 {
		what = "unread message"
	}
	return fmt.Sprintf("nestbox inbox: %d %s for this session, from %s; the content is read with inbox_read only when the user asks for it.",
		len(from), what, Senders(from))
}

// Senders names each sender once, with how many messages are of it.
func Senders(from []string) string {
	var names []string
	count := map[string]int{}
	for _, f := range from {
		if count[f] == 0 {
			names = append(names, f)
		}
		count[f]++
	}
	const most = 20 // the line has room for its own words
	for i, n := range names[:min(len(names), most)] {
		if c := count[n]; c > 1 {
			names[i] = fmt.Sprintf("%s x%d", n, c)
		}
	}
	if n := len(names) - most; n > 0 {
		names = append(names[:most:most], fmt.Sprintf("%d more", n))
	}
	return strings.Join(names, ", ")
}

// Called names each sender once in a sentence, the first few by name.
func Called(from []string, most int) string {
	var names []string
	for _, f := range from {
		if !slices.Contains(names, f) {
			names = append(names, f)
		}
	}
	switch n := len(names) - most; {
	case n == 1:
		names = append(names[:most:most], "1 other")
	case n > 1:
		names = append(names[:most:most], fmt.Sprintf("%d others", n))
	}
	return textfmt.And(names)
}

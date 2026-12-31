package extask

import (
	"nestbox/internal/extform"
	"nestbox/internal/manifest"
	"nestbox/internal/textfmt"
)

var looksFor = manifest.FetchCapability.Row("fetch").Label

// fetchRow is the row of when the extension looks for messages; none for one that does not.
func fetchRow(m *manifest.Manifest, a Answers) [][2]string {
	if m.Fetch == nil || a.Fetch == nil {
		return nil
	}
	return [][2]string{{looksFor, extform.FetchShown(*a.Fetch)}}
}

// fetch chooses whether the extension looks for messages, and how often.
func (n *asked) fetch(name string) {
	now, cur := n.a.Fetch, 0
	if !now.On {
		cur = 2
	}
	i, ok := n.Pick("Does "+name+" look for messages by itself?", "Nestbox runs its program at these times, and what it finds comes into the inbox.",
		[]string{"Every " + textfmt.Span(now.Every), "At another interval", "No"}, cur)
	switch {
	case !ok:
	case i == 0:
		now.On = true
	case i == 2:
		now.On = false
	default:
		if every, ok := n.interval(now.Every); ok {
			now.On, now.Every = true, every
		}
	}
}

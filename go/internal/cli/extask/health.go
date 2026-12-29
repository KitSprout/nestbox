package extask

import (
	"strings"

	"nestbox/internal/cli/menu"
	"nestbox/internal/extension"
	"nestbox/internal/manifest"
	"nestbox/internal/textfmt"
)

var checksIt = manifest.HealthCapability.Row("health.every").Label

// healthRow is the row of when the health check runs; none for an extension without one.
func healthRow(m *manifest.Manifest, a Answers) [][2]string {
	if m.Health == nil {
		return nil
	}
	return [][2]string{{checksIt, extension.HealthEveryShown(a.HealthEvery)}}
}

// health chooses when the health check runs.
func (n *asked) health(name string) {
	const look, at = "When it is looked at", "At an interval"
	cur := 0
	if n.a.HealthEvery > 0 {
		cur = 1
	}
	i, ok := n.Pick("When does "+name+" check that it works?", "When it is looked at: with 'nestbox extensions' and 'nestbox status', at most every "+
		textfmt.Span(extension.HealthRecheck)+". At an interval: also while nobody looks, which then shows the last answer.", []string{look, at}, cur)
	switch {
	case !ok:
	case i == 0:
		n.a.HealthEvery = 0
	default:
		text := "10m"
		if n.a.HealthEvery > 0 {
			text = textfmt.Span(n.a.HealthEvery)
		}
		typed, ok := n.Type(menu.Typing{Title: "How often?", About: "At least every " + textfmt.Span(extension.HealthRecheck) + "; such as 10m or 1h.",
			Text: text, Hint: "type · Enter done · Esc back", Check: func(t string) string {
				if _, err := extension.ParseHealthEvery(t); err != nil {
					return strings.ToUpper(err.Error()[:1]) + err.Error()[1:] + "."
				}
				return ""
			}})
		if ok {
			n.a.HealthEvery, _ = extension.ParseHealthEvery(typed)
		}
	}
}

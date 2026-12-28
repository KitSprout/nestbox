package extask

import (
	"strings"

	"nestbox/internal/cli/menu"
	"nestbox/internal/manifest"
	"nestbox/internal/textfmt"
)

var getsReport = manifest.ReportCapability.Row("report").Label

// ReportText says what an extension that is given the report of the host
// gets, all of it: what the user agrees to.
func ReportText(c manifest.ReportChoice) string {
	often := "every " + textfmt.Span(c.Every)
	if c.Live {
		often = "with each reading of the usage (`usage.interval`), at least every " + textfmt.Span(manifest.LiveAtLeast) + ","
	}
	return strings.ReplaceAll(manifest.ReportCapability.Permission[0], "{every}", often)
}

// reportRow is the row of what was chosen for the report; none when the
// extension asks for none.
func reportRow(m *manifest.Manifest, a Answers) [][2]string {
	if m.Report == nil || a.Report == nil {
		return nil
	}
	v := "no"
	switch {
	case a.Report.On && a.Report.Live:
		v = "live, with each usage reading"
	case a.Report.On:
		v = "every " + textfmt.Span(a.Report.Every)
	}
	return [][2]string{{getsReport, v}}
}

// report chooses whether the extension gets the report, and how often.
func (n *asked) report(name string) {
	now := n.a.Report
	cur := 3
	switch {
	case now.On && now.Live:
		cur = 0
	case now.On:
		cur = 1
	}
	i, ok := n.Pick("Does "+name+" get a report of this host?", "It sends the report where it likes. 'nestbox report' shows what is in it. "+
		"Live: as soon as the usage was read, with the tokens of the hour under way.",
		[]string{"Live, with each usage reading", "Every " + textfmt.Span(now.Every), "At another interval", "No"}, cur)
	switch {
	case !ok:
	case i == 0:
		now.On, now.Live = true, true
	case i == 1:
		now.On, now.Live = true, false
	case i == 3:
		now.On = false
	default:
		typed, ok := n.Type(menu.Typing{Title: "How often?", About: "At least every " + textfmt.Span(manifest.ReportFloor) + "; such as 30m, 6h or 1d.",
			Text: textfmt.Span(now.Every), Hint: "type · Enter done · Esc back", Check: func(t string) string {
				if _, err := manifest.ParseInterval(t); err != nil {
					return strings.ToUpper(err.Error()[:1]) + err.Error()[1:] + "."
				}
				return ""
			}})
		if ok {
			now.Every, _ = manifest.ParseInterval(typed)
			now.On, now.Live = true, false
		}
	}
}

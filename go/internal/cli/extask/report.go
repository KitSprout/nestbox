package extask

import (
	"strings"

	"nestbox/internal/cli/menu"
	"nestbox/internal/extension"
	"nestbox/internal/textfmt"
)

const getsReport = "Gets a report of this host"

// ReportText says what an extension that is given the report of the host
// gets, all of it: what the user agrees to.
func ReportText(c extension.ReportChoice) string {
	often := "every " + textfmt.Span(c.Every)
	if c.Live {
		often = "with each reading of the usage (`usage.interval`), at least every " + textfmt.Span(extension.LiveAtLeast) + ","
	}
	return "Gets a report " + often + " and sends it where it likes: this computer's name, system and time " +
		"zone, an id of this installation, your user name and the versions in use; your accounts with e-mail address, organisation, plan and the end of the sign-in, their usage, " +
		"and the tokens used by hour and model with an estimate of their cost, if counted; each folder's name with its restarts and time offline or asleep. " +
		"Nothing of your conversations. The first covers the last seven days. To see it: nestbox report"
}

// reportRow is the row of what was chosen for the report; none when the
// extension asks for none.
func reportRow(m *extension.Manifest, a Answers) [][2]string {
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
		typed, ok := n.Type(menu.Typing{Title: "How often?", About: "At least every " + textfmt.Span(extension.ReportFloor) + "; such as 30m, 6h or 1d.",
			Text: textfmt.Span(now.Every), Hint: "type · Enter done · Esc back", Check: func(t string) string {
				if _, err := extension.ParseInterval(t); err != nil {
					return strings.ToUpper(err.Error()[:1]) + err.Error()[1:] + "."
				}
				return ""
			}})
		if ok {
			now.Every, _ = extension.ParseInterval(typed)
			now.On, now.Live = true, false
		}
	}
}

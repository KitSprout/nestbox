package reports

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"nestbox/internal/core/reportdoc"
	"nestbox/internal/decl"
	"nestbox/internal/extension"
	"nestbox/internal/textfmt"
)

func when(s string) string {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return textfmt.Time(t, nil)
	}
	return s
}

func or(s *string, none string) string {
	if s == nil {
		return none
	}
	return *s
}

// render shows a report as lines: every part, the hours of the tokens and
// the readings between the first and the last summed up.
func render(reply json.RawMessage, out decl.Out) error {
	var r reportdoc.Report
	if err := json.Unmarshal(reply, &r); err != nil {
		return err
	}
	fields := [][2]string{{"Host", r.Host.Name}, {"Period", when(r.Since) + " to " + when(r.Until)}, {"User", r.Host.User},
		{"System", r.Host.System}, {"Nestbox", r.Host.Nestbox}, {"Claude Code", or(r.Host.ClaudeCode, "")}, {"Installation", r.Host.ID}}
	if l := r.Host.Login; l != nil {
		fields = append(fields, [2]string{"Login", strings.TrimSpace(or(l.ID, "") + " " + l.State)})
	}
	out.Fields(fields)
	part(out, "Logins", r.Logins, []string{"LOGIN", "E-MAIL", "ORGANIZATION", "PLAN"}, func(l reportdoc.Login) []string {
		return []string{l.Login, or(l.Email, ""), or(l.Organization, ""), or(l.Plan, "")}
	})
	ends := r.Usage
	if n := len(ends.Rows); n > 2 {
		ends.Rows = []reportdoc.Usage{ends.Rows[0], ends.Rows[n-1]}
	}
	part(out, fmt.Sprintf("Usage (%s)", counted(len(r.Usage.Rows), "reading")), ends, []string{"READ AT", "LOGIN", "USED"}, func(u reportdoc.Usage) []string {
		used := []string{}
		for _, q := range u.Quotas {
			if q.Percent != nil {
				used = append(used, fmt.Sprintf("%s %g%%", q.Kind, *q.Percent))
			}
		}
		if len(used) == 0 {
			used = []string{or(u.Reason, "")}
		}
		return []string{when(u.ReadAt), or(u.Login, ""), strings.Join(used, ", ")}
	})
	part(out, "Tokens", summed(r.Tokens), []string{"LOGIN", "MODEL", "CALLS", "INPUT", "OUTPUT", "CACHE WRITE", "CACHE READ", "COST USD"}, func(t reportdoc.Tokens) []string {
		n := func(v int64) string { return fmt.Sprint(v) }
		cost := ""
		if t.CostUSD != nil {
			cost = fmt.Sprintf("%.2f", *t.CostUSD)
		}
		return []string{or(t.Login, ""), t.Model, n(t.Calls), n(t.Input), n(t.Output), n(t.CacheWrite5m + t.CacheWrite1h), n(t.CacheRead), cost}
	})
	part(out, "Folders", r.FolderDays, []string{"DAY", "FOLDER", "RESTARTS", "OFFLINE", "UNOBSERVED"}, func(d reportdoc.FolderDay) []string {
		span := func(s int64) string { return textfmt.Measured(time.Duration(s) * time.Second) }
		return []string{d.Day, d.Folder, fmt.Sprint(d.Restarts), span(d.OfflineSeconds), span(d.UnobservedSeconds)}
	})
	return nil
}

// summed is the tokens of the whole period by login and model.
func summed(p reportdoc.Part[reportdoc.Tokens]) reportdoc.Part[reportdoc.Tokens] {
	at := map[[2]string]*reportdoc.Tokens{}
	for _, t := range p.Rows {
		k := [2]string{or(t.Login, ""), t.Model}
		s := at[k]
		if s == nil {
			s = &reportdoc.Tokens{Login: t.Login, Model: t.Model, CostUSD: new(float64)}
			at[k] = s
		}
		s.Calls += t.Calls
		s.Input += t.Input
		s.Output += t.Output
		s.CacheWrite5m += t.CacheWrite5m
		s.CacheWrite1h += t.CacheWrite1h
		s.CacheRead += t.CacheRead
		s.CostUSD = together(s.CostUSD, t.CostUSD)
	}
	p.Rows = nil
	for _, s := range at {
		p.Rows = append(p.Rows, *s)
	}
	slices.SortFunc(p.Rows, func(a, b reportdoc.Tokens) int {
		return cmp.Or(cmp.Compare(or(a.Login, ""), or(b.Login, "")), cmp.Compare(a.Model, b.Model))
	})
	return p
}

func counted(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// part shows one part of the report, or why it is not there.
func part[T any](out decl.Out, title string, p reportdoc.Part[T], head []string, row func(T) []string) {
	out.Blank()
	out.Heading(title)
	switch {
	case p.State == reportdoc.Off:
		out.Line(2, 2, "turned off")
	case p.State != reportdoc.OK:
		out.Line(2, 2, "could not be read: "+or(p.Reason, "unknown"))
	case len(p.Rows) == 0:
		out.Line(2, 2, "none")
	default:
		rows := make([][]string, 0, len(p.Rows))
		for _, r := range p.Rows {
			rows = append(rows, row(r))
		}
		out.GridKeys(head, rows, 0)
	}
}

// renderSent says how a report given again ended.
func renderSent(reply json.RawMessage, out decl.Out) error {
	var r extension.ReportTried
	if err := json.Unmarshal(reply, &r); err != nil {
		return err
	}
	if r.Taken {
		out.Line(0, 2, "The report was taken.")
	} else {
		out.Line(0, 2, "The report was not taken: "+r.Reason+".")
	}
	return nil
}

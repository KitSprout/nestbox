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
	"nestbox/internal/manifest/envelope"
	"nestbox/internal/textfmt"
)

func when(t envelope.Time) string { return textfmt.Time(t.Time, nil) }

func or(s *string, none string) string {
	if s == nil {
		return none
	}
	return *s
}

// render shows a report as lines: every part, the hours of the tokens and
// the readings between the first and the last summed up.
func render(reply json.RawMessage, out decl.Out) error {
	var r Shown
	if err := json.Unmarshal(reply, &r); err != nil {
		return err
	}
	fields := [][2]string{{"Host", r.Host.Name}, {"Period", when(r.Since) + " to " + when(r.Until)}, {"User", r.Host.User},
		{"System", r.Host.System}, {"Nestbox", r.Host.Nestbox}, {"Claude Code", or(r.Host.ClaudeCode, "")}, {"Installation", r.Host.ID}}
	if l := r.Host.Login; l != nil {
		fields = append(fields, [2]string{"Account", or(l.Account, "")}, [2]string{"Login", l.State})
	}
	out.Fields(fields)
	part(out, "Accounts", r.Accounts.Part, r.Accounts.Rows, []string{"ACCOUNT", "E-MAIL", "ORGANIZATION", "PLAN"}, func(a envelope.Account) []string {
		return []string{a.Account, or(a.Email, ""), or(a.Organization, ""), or(a.Plan, "")}
	})
	ends := r.Usage.Rows
	if n := len(ends); n > 2 {
		ends = envelope.List[envelope.Reading]{ends[0], ends[n-1]}
	}
	part(out, fmt.Sprintf("Usage (%s)", counted(len(r.Usage.Rows), "reading")), r.Usage.Part, ends, []string{"READ AT", "ACCOUNT", "USED"}, func(u envelope.Reading) []string {
		used := []string{}
		for _, q := range u.Quotas {
			if q.Percent != nil {
				used = append(used, fmt.Sprintf("%s %g%%", q.Kind, *q.Percent))
			}
		}
		if len(used) == 0 {
			used = []string{or(u.Reason, "")}
		}
		return []string{when(u.ReadAt), u.Account, strings.Join(used, ", ")}
	})
	part(out, "Tokens", r.Tokens.Part, summed(r.Tokens.Rows), []string{"ACCOUNT", "MODEL", "CALLS", "INPUT", "OUTPUT", "CACHE WRITE", "CACHE READ", "COST USD"}, func(t envelope.Hour) []string {
		n := func(v int64) string { return fmt.Sprint(v) }
		cost := ""
		if t.CostUSD != nil {
			cost = fmt.Sprintf("%.2f", *t.CostUSD)
		}
		return []string{or(t.Account, ""), t.Model, n(t.Calls), n(t.Input), n(t.Output), n(t.CacheWrite5m + t.CacheWrite1h), n(t.CacheRead), cost}
	})
	part(out, "Folders", r.Days.Part, r.Days.Rows, []string{"DAY", "FOLDER", "RESTARTS", "OFFLINE", "UNOBSERVED"}, func(d envelope.FolderDay) []string {
		span := func(s int64) string { return textfmt.Measured(time.Duration(s) * time.Second) }
		return []string{d.Day, d.Folder, fmt.Sprint(d.Restarts), span(d.OfflineSeconds), span(d.UnobservedSeconds)}
	})
	return nil
}

// summed is the tokens of the whole period by account and model.
func summed(rows envelope.List[envelope.Hour]) (out envelope.List[envelope.Hour]) {
	at := map[[2]string]*envelope.Hour{}
	for _, t := range rows {
		k := [2]string{or(t.Account, ""), t.Model}
		s := at[k]
		if s == nil {
			s = &envelope.Hour{Account: t.Account, Model: t.Model, CostUSD: new(float64)}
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
	for _, s := range at {
		out = append(out, *s)
	}
	slices.SortFunc(out, func(a, b envelope.Hour) int {
		return cmp.Or(cmp.Compare(or(a.Account, ""), or(b.Account, "")), cmp.Compare(a.Model, b.Model))
	})
	return out
}

func counted(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// part shows one part of the report, or why it is not there.
func part[T any](out decl.Out, title string, p envelope.Part, list envelope.List[T], head []string, row func(T) []string) {
	out.Blank()
	out.Heading(title)
	switch {
	case p.State == reportdoc.Off:
		out.Line(2, 2, "turned off")
	case p.State != reportdoc.OK:
		out.Line(2, 2, "could not be read: "+or(p.Reason, "unknown"))
	case len(list) == 0:
		out.Line(2, 2, "none")
	default:
		rows := make([][]string, 0, len(list))
		for _, r := range list {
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

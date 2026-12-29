package usage

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"nestbox/internal/decl"
	"nestbox/internal/textfmt"
)

// reasonWords says in plain words why a reading has no figures, and
// reasonToDo what the reader does about it ("" when nothing helps).
var reasonWords = map[string]string{
	reasonClaudeUnavailable: "no usable Claude Code is installed",
	reasonLoginInvalid:      "the login cannot be used",
	reasonRenewing:          "a login renewal is under way",
	reasonUnreachable:       "no network",
	"not_available":         "Claude Code gives no usage for this login",
	"rate_limited":          "the usage backend gave no figures this time",
	"timeout":               "Claude Code did not answer in time",
	"start_failed":          "Claude Code did not start",
	"unreadable":            "Claude Code's answer could not be read",
	"spent_usage":           "reading usage spent usage itself, so reading is stopped",
}

// tryAgain is the to-do of a reading that may work when simply run again.
const tryAgain = "run 'nestbox usage' to try again"

var reasonToDo = map[string]string{
	reasonClaudeUnavailable: "run 'nestbox status' to see why",
	reasonLoginInvalid:      "run 'nestbox login renew' to log in again",
	reasonRenewing:          "run 'nestbox usage' again once it has ended",
	"not_available":         "use a claude.ai login on a plan with usage limits",
	"rate_limited":          "run 'nestbox usage' again later",
	"timeout":               tryAgain,
	"start_failed":          tryAgain,
	"unreadable":            tryAgain,
	"spent_usage":           "acknowledge its event (see 'nestbox events') or update Claude Code to read again",
}

// notReadText is the line of a reading without figures: what happened, that
// it is an earlier reading given again, and what to do. A reading given again
// because a session reached its cap on reads has nothing to do.
func notReadText(l LoginOut, loc *time.Location) string {
	reason := orUnknown(deref(l.Reason))
	line := fmt.Sprintf("Usage not read at %s: %s", at(l.ReadAt, loc), orElse(reasonWords[reason], reason))
	todo := reasonToDo[reason]
	if again := againWords(l); again != "" {
		line += "; " + again
		todo = ""
	}
	if todo != "" {
		line += "; " + todo
	}
	return line + "."
}

// againWords say why a reading is given again, when its time alone does
// not: a reading of a moment ago is the one its time names.
func againWords(l LoginOut) string {
	if !l.Reused || l.ReuseReason == nil || *l.ReuseReason == reuseShort {
		return ""
	}
	return orElse(reuseWords[*l.ReuseReason], *l.ReuseReason)
}

var reuseWords = map[string]string{
	reuseCap: "given again because this session reached the cap on usage reads",
}

// quotaWords name the quotas as Claude Code's own /usage does; a weekly
// quota of one model adds the model's name.
var quotaWords = map[string]string{
	"session":    "Current session",
	"five_hour":  "Current session",
	"weekly_all": "Current week (all models)",
}

// quotaName is a quota as Claude Code's /usage names it; a kind it does not
// know is its code, with its scope.
func quotaName(q QuotaOut) string {
	if w, ok := quotaWords[q.Kind]; ok {
		return w
	}
	if q.Kind == "weekly_scoped" && q.Scope != nil {
		return "Current week (" + *q.Scope + ")"
	}
	if q.Scope != nil {
		return q.Kind + " (" + *q.Scope + ")"
	}
	return q.Kind
}

// severityWord is a quota's severity as the texts show it, after the percent: none
// while it is normal, as Claude Code's /usage shows none.
func severityWord(s *string) string {
	if s == nil || *s == "normal" {
		return ""
	}
	return strings.ReplaceAll(*s, "_", " ")
}

// at writes an RFC 3339 time of a reply in the zone, to the minute.
func at(s string, loc *time.Location) string {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return s
	}
	return textfmt.Time(t, loc)
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// usedText is how much of a quota is used, with its severity where that is not normal;
// "unknown" when Claude Code gave no percent.
func usedText(q QuotaOut) string {
	s := stateUnknown
	if q.Percent != nil {
		s = fmt.Sprintf("%.4g%%", *q.Percent)
	}
	if w := severityWord(q.Severity); w != "" {
		s += " " + w
	}
	return s
}

// writeUsage writes the readings: one table of every login's quotas, the
// line of each reading (when and by what it was read, or why not), and a
// warning for a figure older than its quota's reset.
func writeUsage(out decl.Out, logins []LoginOut, loc *time.Location) {
	var rows [][]string
	var notes, warnings []string
	// The login's name tells logins apart beside another; alone it says
	// nothing a reader needs.
	several := len(logins) > 1
	for _, l := range logins {
		who := l.Login
		named := func(s string) string {
			if several && who != "" {
				return who + ": " + s
			}
			return s
		}
		if l.State != stateOK {
			notes = append(notes, named(notReadText(l, loc)))
			continue
		}
		for _, q := range l.Quotas {
			name := quotaName(q)
			reset := "" // there is none
			if slices.Contains(q.NotRead, "resets_at") {
				reset = stateUnknown
			}
			if q.ResetsAt != nil {
				reset = at(*q.ResetsAt, loc)
				if resetPassed(*q.ResetsAt, l.ReadAt) {
					warnings = append(warnings, "the reset time of "+name+" has passed; Claude Code gave figures from before it")
				}
			}
			row := []string{name, usedText(q), reset}
			if several {
				row = append([]string{who}, row...)
			}
			rows = append(rows, row)
		}
		read := "Read " + at(l.ReadAt, loc)
		if l.Source != nil {
			read += " by " + sourceWords(*l.Source)
		}
		if l.Plan != nil {
			read += ", plan " + *l.Plan
		}
		if again := againWords(l); again != "" {
			read += "; " + again
		}
		if len(l.Quotas) == 0 {
			read += "; Claude Code lists no quota"
		}
		notes = append(notes, named(read+"."))
	}
	if len(rows) > 0 {
		head, keys := []string{"QUOTA", "USED", "RESETS"}, []int{0, 2}
		if several {
			head, keys = append([]string{"LOGIN"}, head...), []int{0, 3}
		}
		out.GridKeys(head, rows, keys...)
		out.Blank()
	}
	for _, n := range notes {
		out.Line(0, 2, n)
	}
	for _, w := range warnings {
		out.Notice("warning: " + w)
	}
}

// sourceWords names what read a figure as text names it: the source
// "claude /usage (2.1.350)" is Claude Code 2.1.350's /usage.
func sourceWords(s string) string {
	if v, ok := strings.CutPrefix(s, "claude /usage ("); ok && strings.HasSuffix(v, ")") {
		return "Claude Code " + strings.TrimSuffix(v, ")") + " /usage"
	}
	return s
}

// resetPassed says whether a quota's reset time is before the reading: the
// figure was taken before that reset and is not the current one.
func resetPassed(resets, readAt string) bool {
	r, err1 := time.Parse(time.RFC3339, resets)
	a, err2 := time.Parse(time.RFC3339, readAt)
	return err1 == nil && err2 == nil && r.Before(a)
}

// figuresCell is a recorded reading in one line of its table, from its row in the
// answer: how much of each quota was used, or why there are no figures.
func figuresCell(row map[string]json.RawMessage) string {
	b, err := json.Marshal(row)
	var l LoginOut
	if err != nil || decl.ReadAnswer(b, &l) != nil {
		return stateUnknown
	}
	if l.State != stateOK {
		reason := deref(l.Reason)
		return orElse(reasonWords[reason], reason)
	}
	var parts []string
	for _, q := range l.Quotas {
		parts = append(parts, quotaName(q)+" "+usedText(q))
	}
	return strings.Join(parts, ", ")
}

func orElse(s, other string) string {
	if s == "" {
		return other
	}
	return s
}

func renderUsage(reply json.RawMessage, out decl.Out) error {
	var r UsageReply
	if err := decl.ReadAnswer(reply, &r); err != nil {
		return err
	}
	writeUsage(out, r.Logins, time.Local)
	return nil
}

func renderTime(reply json.RawMessage, out decl.Out) error {
	var r TimeReply
	if err := json.Unmarshal(reply, &r); err != nil {
		return err
	}
	out.Line(0, 2, strings.TrimSuffix(timeText(r), "\n"))
	return nil
}

// timeText is the time reply as plain text.
func timeText(r TimeReply) string {
	t, err := time.Parse(time.RFC3339, r.Now)
	if err != nil {
		return r.Now + "  zone " + r.TimeZone + "\n"
	}
	return fmt.Sprintf("%s  zone %s (%s)\n", t.Format("2006-01-02 15:04:05"), textfmt.Zone(t, t.Location()), r.TimeZone)
}

package usage

import (
	"fmt"
	"strings"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/clock"
	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/statusdoc"
	"nestbox/internal/store"
	"nestbox/internal/textfmt"
)

// usageReply is the answer to a usage query: reading r, reused for why
// ("" when this query started the read or waited for it).
func (m *Module) usageReply(r reading, why string) UsageReply {
	return UsageReply{Schema: schema, Host: m.c.Host(), ObservedAt: utc(m.c.Now()),
		Logins: []LoginOut{loginOut(r, why)}}
}

// answer replies to a usage query with the document; a command prints it as
// text or with --json, a tool call gets text carrying the same fields.
func (m *Module) answer(call *core.Call, r reading, why string) {
	rep := m.usageReply(r, why)
	if asksText(call) {
		call.Reply(usageText(rep, time.Local))
		return
	}
	call.Reply(rep)
}

// asksText says whether a call is to be answered in text: every tool call
// is, and a command prints the structure itself.
func asksText(call *core.Call) bool { return call.Tool != "" }

func badArgs(call *core.Call, format string, a ...any) {
	call.Fail(&api.Error{Code: api.CodeBadArgs, Exit: api.ExitUsage, Message: fmt.Sprintf(format, a...)})
}

// when reads a time of the history filters: RFC 3339, a date, or a duration
// back from now ("24h", "7d").
func when(s string, now time.Time) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	if t, err := time.ParseInLocation("2006-01-02", s, time.Local); err == nil {
		return t, nil
	}
	if days, ok := strings.CutSuffix(s, "d"); ok {
		var n int
		if _, err := fmt.Sscanf(days, "%d", &n); err == nil && n >= 0 && fmt.Sprint(n) == days {
			return now.Add(-time.Duration(n) * 24 * time.Hour), nil
		}
	}
	if d, err := time.ParseDuration(s); err == nil && d >= 0 {
		return now.Add(-d), nil
	}
	return time.Time{}, fmt.Errorf("%q is not a time (RFC 3339 or a date) or a duration such as 24h or 7d", s)
}

// historyOp answers the recorded usage.
func (m *Module) historyOp(call *core.Call) {
	var a HistoryArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	now := m.c.Now()
	q := historyQuery{Kind: a.Kind, Login: strings.ToLower(a.Login), Limit: a.Limit}
	var err error
	if a.Since != "" {
		if q.Since, err = when(a.Since, now); err != nil {
			badArgs(call, "since: %v", err)
			return
		}
	}
	if a.Until != "" {
		if q.Until, err = when(a.Until, now); err != nil {
			badArgs(call, "until: %v", err)
			return
		}
	}
	// A session's tool call is cut at the default. A command's limit is
	// the cut its command line sends (0: every row), so a long record never
	// travels whole. Only a tool's limit is bounded by the largest value.
	switch {
	case q.Limit == 0 && call.Tool != "":
		q.Limit = coredecl.ListRows
	case q.Limit < 0 || call.Tool != "" && q.Limit > coredecl.ListMaxRows:
		badArgs(call, "limit: must be from 1 to %d", coredecl.ListMaxRows)
		return
	}
	var got []storedRead
	var total int
	if err := m.c.Tx(func(tx *store.Tx) (err error) { got, total, err = queryReads(tx, q); return }); err != nil {
		call.FailErr(err)
		return
	}
	rep := HistoryReply{Schema: schema, Host: m.c.Host(), Truncated: total > len(got), Total: total, Records: []Record{},
		Recording: m.recording()}
	for _, s := range got {
		l := loginOut(s.reading, "")
		rep.Records = append(rep.Records, Record{ID: s.ID, Trigger: s.Trigger, Summary: summary(l), LoginOut: l, Answer: s.Answer})
	}
	if asksText(call) {
		call.Reply(historyText(rep, time.Local))
		return
	}
	call.Reply(rep)
}

// recording is the recording's settings as a reply states them.
func (m *Module) recording() Recording {
	s := m.c.Settings()
	r := Recording{On: keyRecord.Get(s), Interval: textfmt.Duration(m.interval()), Retention: "off",
		SessionReadsPerHour: "off"}
	if ret := keyRetention.Get(s); !ret.Off {
		r.Retention = textfmt.Duration(ret.V)
	}
	if l := keyReadsPerHour.Get(s); !l.Off {
		r.SessionReadsPerHour = l.V
	}
	return r
}

// timeOp answers the host's date, time and zone.
func (m *Module) timeOp(call *core.Call) {
	now := m.c.Now().In(time.Local)
	_, off := now.Zone()
	rep := TimeReply{Schema: schema, Host: m.c.Host(), Now: now.Format(time.RFC3339), UTC: utc(now),
		TimeZone: clock.ZoneName(now), UTCOffset: clock.OffsetText(off)}
	if asksText(call) {
		call.Reply(timeText(rep))
		return
	}
	call.Reply(rep)
}

// statusPart gives the host field the module owns.
func (m *Module) statusPart(b *statusdoc.Builder) {
	var last any
	if !m.lastRecordAt.IsZero() {
		last = m.lastRecordAt.UTC()
	}
	b.Host("usage_recording", map[string]any{"on": keyRecord.Get(m.c.Settings()),
		"interval": textfmt.Duration(m.interval()), "last_record_at": last}, "usage settings and recorded readings")
}

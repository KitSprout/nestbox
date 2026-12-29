package usage

import (
	"fmt"
	"strings"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/clock"
	"nestbox/internal/core"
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
	call.Reply(rep)
}

func badArgs(call *core.Call, format string, a ...any) {
	call.Fail(&api.Error{Code: api.CodeBadArgs, Exit: api.ExitUsage, Message: fmt.Sprintf(format, a...)})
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
		if q.Since, err = textfmt.ReadTime(a.Since, now, nil); err != nil {
			badArgs(call, "since: %v", err)
			return
		}
	}
	if a.Until != "" {
		if q.Until, err = textfmt.ReadTime(a.Until, now, nil); err != nil {
			badArgs(call, "until: %v", err)
			return
		}
	}
	// The limit is the cut that is asked for, 0 for every row, so a long record
	// never travels whole.
	if q.Limit < 0 {
		badArgs(call, "limit: must be 0 or more")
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

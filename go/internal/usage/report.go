package usage

import (
	"reflect"
	"slices"
	"time"

	"nestbox/internal/claudecli"
	"nestbox/internal/core/reportdoc"
	"nestbox/internal/logx"
	"nestbox/internal/store"
)

// reportPart gives the readings of a report: the newest one at or before the
// period, so that there is always one to go on from, then each that differs
// from the one before it, and the newest.
func (m *Module) reportPart(p reportdoc.Period, out *reportdoc.Parts) {
	if !keyRecord.Get(m.c.Settings()) {
		out.Usage = reportdoc.NotKept[reportdoc.Usage]()
		return
	}
	var before, in []storedRead
	var plans map[string]string // the accounts', as last said
	end := p.Until.Add(time.Second - time.Millisecond)
	err := m.c.Tx(func(tx *store.Tx) (err error) {
		if before, _, err = queryReads(tx, historyQuery{Until: p.Since, Limit: 1}); err == nil {
			// A period ends on a whole second; the readings of that second
			// are in it, such as the one a live report is made for.
			in, _, err = queryReads(tx, historyQuery{Since: p.Since, Until: end})
		}
		if err == nil {
			plans, err = plansOf(tx, p.Since)
		}
		if err == nil {
			out.Plans, err = plansOf(tx, end)
		}
		return err
	})
	if err != nil {
		m.c.Log().WarnErr("usage.report", logx.Code(err, "db_read"), "the readings could not be read for a report")
		out.Usage = reportdoc.NotRead[reportdoc.Usage]("db_read")
		return
	}
	slices.Reverse(in) // oldest first
	var rows []reportdoc.Usage
	for i, s := range append(before, in...) {
		r := reportRow(s.reading)
		n, account := len(rows), claudecli.ShortName(s.Account)
		same := n > 0 && sameFigures(rows[n-1], r) && (s.Plan == "" || plans[account] == "" || s.Plan == plans[account])
		if s.Plan != "" {
			plans[account] = s.Plan
		}
		if same && (i < len(before)+len(in)-1 || rows[n-1].ReadAt == r.ReadAt) {
			continue
		}
		rows = append(rows, r)
	}
	out.Usage = reportdoc.Given(rows)
}

// reportUnread is the state of a reading without figures in the report, whose form is
// the one that the extensions which take it were made for: it names the account
// in the field login, too.
const reportUnread = "unavailable"

// reportRow is a reading as the report gives it.
func reportRow(r reading) reportdoc.Usage {
	l := loginOut(r, "")
	u := reportdoc.Usage{Login: l.Account, Plan: l.Plan, ReadAt: l.ReadAt, State: l.State, Reason: l.Reason, Quotas: []reportdoc.Quota{}}
	if l.State != stateOK {
		u.State = reportUnread
	}
	for _, q := range l.Quotas {
		u.Quotas = append(u.Quotas, reportdoc.Quota{Kind: q.Kind, Scope: q.Scope, Percent: q.Percent, ResetsAt: q.ResetsAt, Severity: q.Severity})
	}
	return u
}

// sameFigures says whether two readings differ in nothing but their time and
// plan, which not every reading says.
func sameFigures(a, b reportdoc.Usage) bool {
	a.ReadAt, a.Plan = b.ReadAt, b.Plan
	return reflect.DeepEqual(a, b)
}

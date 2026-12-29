package usage

import (
	"slices"
	"strings"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/records"
	"nestbox/internal/logx"
	"nestbox/internal/store"
)

// The usage limit that the readings tell of: whatever would start a turn by itself asks
// for it first. A reading holds until the next one that gives figures, and a limit until
// its reset, so none is read for a question.

// used is how much of a quota is used once its limit is met.
const used = 100

// metBy is the limit that a reading tells of: a quota of the whole account that is used
// up. One of a model alone keeps no session from working with another. Where several are,
// the account can go on once all of them are reset, which is not known where one does not
// say when.
func metBy(r reading) records.UsageLimit {
	var l records.UsageLimit
	open := false
	for _, q := range r.Quotas {
		if q.Scope != "" || q.Percent == nil || *q.Percent < used {
			continue
		}
		l.Met, l.Since = true, r.ReadAt
		if q.ResetsAt == nil {
			open = true
		} else if q.ResetsAt.After(l.Reset) {
			l.Reset = *q.ResetsAt
		}
	}
	if open {
		l.Reset = time.Time{}
	}
	return l
}

// sameReset is how far two readings of one reset lie apart at the most: the backend gives
// the moment to the second, and not always the same one.
const sameReset = time.Minute

// noteLimit takes what a reading says of the account's limit.
func (m *Module) noteLimit(r reading) {
	if !r.OK {
		return
	}
	if m.limits == nil {
		m.limits = map[string]records.UsageLimit{}
	}
	account := strings.ToLower(r.Account)
	was, l := m.limits[account], metBy(r)
	if l.Met && was.Met && !l.Reset.IsZero() && l.Reset.Sub(was.Reset).Abs() < sameReset {
		l.Since = was.Since // still the same one
	}
	m.limits[account] = l
	if l.Met != was.Met || !l.Reset.Equal(was.Reset) {
		m.c.Notify(core.NotifyUsageLimit, nil)
	}
}

// loadLimits takes the newest recorded reading with figures of each account.
func (m *Module) loadLimits(tx *store.Tx) error {
	accounts, err := accountsStored(tx)
	if err != nil {
		return err
	}
	for _, a := range append(accounts, "") {
		others := slices.DeleteFunc(slices.Clone(accounts), func(x string) bool { return x == a })
		got, _, err := queryReads(tx, historyQuery{Others: others, OK: true, Limit: 1})
		if err != nil {
			return err
		}
		if len(got) > 0 && got[0].Account == a {
			m.noteLimit(got[0].reading)
		}
	}
	return nil
}

// limit is the reader of the limit of the account in use.
func (m *Module) limit(tx *store.Tx) records.UsageLimit {
	if len(m.limits) == 0 {
		return records.UsageLimit{}
	}
	shown, err := m.ofAccountInUse(tx)
	if err != nil {
		m.c.Log().WarnErr("usage.account", logx.Code(err, "db_read"), "whose a usage limit is could not be told")
		return records.UsageLimit{}
	}
	var out records.UsageLimit
	for account, l := range m.limits {
		if l.Met && shown(account) && (l.Reset.IsZero() || l.Reset.After(m.c.Now())) && l.Since.After(out.Since) {
			out = l
		}
	}
	return out
}

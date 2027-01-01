package usage

import (
	"errors"
	"slices"
	"strings"
	"time"

	"nestbox/internal/claudecli"
	"nestbox/internal/core/records"
	"nestbox/internal/logx"
	"nestbox/internal/store"
)

// Whose readings are shown: those of the account in use and those without an account. The
// others are kept, and are shown again once their account is in use.

// ofAccountInUse gives the condition of what is shown, by the account of a reading. What
// is in use is known by its organisation, and a reading names an account, so the logins
// that were read lead from the one to the other. A reading under an address alone, from
// before the organisation was part of an account's name, may be of each of its accounts;
// an address that was only ever read without an organisation may be the one in use.
// An account that no login was read as is not the one in use, which was.
func (m *Module) ofAccountInUse(tx *store.Tx) (func(account string) bool, error) {
	f := m.c.Facts()
	read, err := records.Accounts(m.c, tx)
	switch {
	case f.Account() == "" || errors.Is(err, records.ErrNoReader):
		return func(string) bool { return true }, nil
	case err != nil:
		return nil, err
	}
	in := map[string]bool{"": true}
	named := map[string]bool{} // the addresses that were read with an organisation
	for _, r := range read {
		named[r.EmailHash] = named[r.EmailHash] || r.OrgHash != ""
	}
	for _, r := range read {
		if f.OfAccountInUse(r.OrgHash) && (r.OrgHash != "" || !named[r.EmailHash]) {
			in[strings.ToLower(r.EmailHash)] = true
			in[strings.ToLower(claudecli.Auth{EmailHash: r.EmailHash, OrgHash: r.OrgHash}.Account())] = true
		}
	}
	return func(account string) bool { return in[strings.ToLower(account)] }, nil
}

// otherAccounts are the accounts of recorded readings that are not shown.
func (m *Module) otherAccounts(tx *store.Tx) ([]string, error) {
	shown, err := m.ofAccountInUse(tx)
	if err != nil {
		return nil, err
	}
	stored, err := accountsStored(tx)
	return slices.DeleteFunc(stored, shown), err
}

// shown reports whether a reading of the account is shown now; none is while that cannot
// be told.
func (m *Module) shown(account string) (is bool) {
	err := m.c.Tx(func(tx *store.Tx) error {
		of, err := m.ofAccountInUse(tx)
		is = err == nil && of(account)
		return err
	})
	if err != nil {
		m.c.Log().WarnErr("usage.account", logx.Code(err, "db_read"), "whose a usage reading is could not be told")
	}
	return is
}

// accountKnown is the account of the newest read, while it is the one in use; "" when
// another one is, whose name no usage read has given yet.
func (m *Module) accountKnown() string {
	if m.account != "" && !m.shown(m.account) {
		return ""
	}
	return m.account
}

// latestShown is the newest read of this warden's that is shown; nil for none.
func (m *Module) latestShown() (l *reading) {
	for account, r := range m.latest {
		if (l == nil || r.ReadAt.After(l.ReadAt)) && m.shown(account) {
			l = &r
		}
	}
	return l
}

// again answers the queries anew that came while a read was under way which gave the
// figures of an account that is no longer in use: the read began before they asked.
func (m *Module) again(ws []waiter) {
	for _, w := range ws {
		m.answerUsage(w.call, w.asked)
	}
}

// serves reports whether what a read gave that began then answers a query that came at
// asked: it began after it, or it is of the account in use.
func (m *Module) serves(r reading, began, asked time.Time) bool {
	return !began.Before(asked) || m.shown(r.Account)
}

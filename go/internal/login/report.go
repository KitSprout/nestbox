package login

import (
	"time"

	"nestbox/internal/claudecli"
	"nestbox/internal/core/reportdoc"
	"nestbox/internal/logx"
	"nestbox/internal/store"
)

// saveOwner keeps whose the login just read is, for the report of the host
// alone: nothing else reads the table, and no log shows the address.
func (m *Module) saveOwner(tx *store.Tx) error {
	a := m.auth
	if a.Account() == "" {
		return nil
	}
	o := a.Owner
	_, err := tx.Exec(`INSERT OR REPLACE INTO login_accounts (account, email, organization, plan, plan_tier, read_at)
		VALUES (?, ?, ?, ?, ?, ?)`, a.Account(), o.Email.Reveal(), o.Organization, o.Plan, o.PlanTier, m.observedAt.UnixMilli())
	return err
}

// owned is a stretch of time the login was one account's, up to until.
type owned struct {
	until        time.Time
	organization string
	account      string
}

// reportAccounts gives the login in use, whose each account is, and which login
// a call of an organisation was made with.
func (m *Module) reportAccounts() (out reportdoc.Accounts) {
	out.InUse = &reportdoc.HostLogin{ID: orNull(claudecli.ShortName(m.auth.Account())), State: m.state,
		Expires: reportdoc.Window{Earlier: windowText(m.auth.Earlier), Later: windowText(m.auth.Later)}}
	var past []owned
	err := m.c.Tx(func(tx *store.Tx) (err error) {
		if out.Rows, err = owners(tx); err == nil {
			past, err = pastAccounts(tx)
		}
		return err
	})
	if err != nil {
		m.c.Log().WarnErr("login.report", logx.Code(err, "db_read"), "the accounts could not be read for a report")
		out.Reason = "db_read"
	}
	if out.InUse.ID == nil && len(out.Rows) > 0 { // logged out: the account read last
		out.InUse.ID = &out.Rows[0].Login
	}
	out.LoginOf = func(organization string, at time.Time) string {
		found := ""
		for _, p := range past { // oldest first
			if p.organization != organization || organization == "" {
				continue
			}
			if found = claudecli.ShortName(p.account); !p.until.Before(at) {
				break
			}
		}
		return found
	}
	return out
}

// owners are the accounts read, the one read last first.
func owners(tx *store.Tx) ([]reportdoc.Login, error) {
	rows, err := tx.Query(`SELECT account, email, organization, plan, plan_tier FROM login_accounts ORDER BY read_at DESC, rowid DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []reportdoc.Login
	for rows.Next() {
		var account, email, org, plan, tier string
		if err := rows.Scan(&account, &email, &org, &plan, &tier); err != nil {
			return nil, err
		}
		out = append(out, reportdoc.Login{Login: claudecli.ShortName(account), Email: orNull(email), Organization: orNull(org),
			Plan: orNull(plan), PlanTier: orNull(tier)})
	}
	return out, rows.Err()
}

// pastAccounts are the accounts the login was read as, oldest first. A
// read's time moves on while the same is read again.
func pastAccounts(tx *store.Tx) ([]owned, error) {
	rows, err := tx.Query(`SELECT read_at, email_hash, org_hash FROM login_reads WHERE org_hash != '' ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []owned
	for rows.Next() {
		var at int64
		var a claudecli.Auth
		if err := rows.Scan(&at, &a.EmailHash, &a.OrgHash); err != nil {
			return nil, err
		}
		out = append(out, owned{until: time.UnixMilli(at), organization: a.OrgHash, account: a.Account()})
	}
	return out, rows.Err()
}

func orNull(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

package login

import (
	"database/sql"
	"errors"
	"time"

	"nestbox/internal/claudecli"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/reportdoc"
	"nestbox/internal/logx"
	"nestbox/internal/store"
)

// saveOwner keeps whose the login just read is, for the login query and the
// report of the host: nothing else reads the table, and no log shows the
// address.
func (m *Module) saveOwner(tx *store.Tx) error {
	a := m.auth
	if a.Account() == "" {
		return nil
	}
	o := a.Owner
	_, err := tx.Exec(`INSERT OR REPLACE INTO login_accounts (account, email, organization, read_at)
		VALUES (?, ?, ?, ?)`, a.Account(), o.Email.Reveal(), o.Organization, m.observedAt.UnixMilli())
	return err
}

// inUse is the login in use with whose it is: nobody's when logged out or not read
// yet.
func (m *Module) inUse() InUse {
	out := m.shown()
	if out.Account == nil {
		return out
	}
	err := m.c.Tx(func(tx *store.Tx) error {
		var email, org string
		err := tx.QueryRow(`SELECT email, organization FROM login_accounts WHERE account = ?`, m.auth.Account()).Scan(&email, &org)
		out.Email, out.Organization = orNull(email), orNull(org)
		if errors.Is(err, sql.ErrNoRows) { // read before nestbox kept it
			return nil
		}
		return err
	})
	if err != nil {
		m.c.Log().WarnErr("login.account", logx.Code(err, "db_read"), "the account in use could not be read")
		out.Unread = []string{"email", "organization"}
	}
	return out
}

// shown is the login in use with its account's id alone, which needs no reading.
func (m *Module) shown() InUse {
	out := InUse{Entry: m.entry(), Login: coredecl.SharedLogin}
	if m.state == StateInvalid && m.auth.Earlier == nil && m.auth.Later == nil {
		out.Expires = Window{} // it has none, such as one that is logged out
	}
	// After a restart a logout has the account recorded before it.
	if name := claudecli.ShortName(m.auth.Account()); name != "" && m.auth.LoggedIn {
		out.Account = &name
	}
	return out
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
	if !m.observedAt.IsZero() {
		out.InUse = &reportdoc.HostLogin{ID: orNull(claudecli.ShortName(m.auth.Account())), State: m.state,
			Expires: reportdoc.Window{Earlier: windowText(m.auth.Earlier), Later: windowText(m.auth.Later)}}
	}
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
	if out.InUse != nil && out.InUse.ID == nil && len(out.Rows) > 0 { // logged out: the account read last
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
	rows, err := tx.Query(`SELECT account, email, organization FROM login_accounts ORDER BY read_at DESC, rowid DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []reportdoc.Login
	for rows.Next() {
		var account, email, org string
		if err := rows.Scan(&account, &email, &org); err != nil {
			return nil, err
		}
		out = append(out, reportdoc.Login{Login: claudecli.ShortName(account), Email: orNull(email), Organization: orNull(org)})
	}
	return out, rows.Err()
}

// pastAccounts are the accounts the login was read as, oldest first. A
// read's time moves on while the same is read again.
func pastAccounts(tx *store.Tx) ([]owned, error) {
	rows, err := tx.Query(`SELECT read_at, email_hash, org_hash FROM login_reads
		WHERE login = ? AND org_hash != '' ORDER BY id`, coredecl.SharedLogin)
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

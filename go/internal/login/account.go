package login

import (
	"cmp"
	"context"
	"strings"

	"nestbox/internal/claudecli"
	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/events"
	"nestbox/internal/ipc"
)

// account is an account as the module compares it: the hashes of the e-mail address and
// of the organisation, each "" where Claude Code did not give it.
type account struct{ email, org string }

// accountOf is the account that a read of the login named: none for a login that is no
// claude.ai one, as by a key or a token, since no service runs with that.
func accountOf(a claudecli.Auth) account {
	if !a.Valid() {
		return account{}
	}
	return account{email: a.EmailHash, org: a.OrgHash}
}

// differs reports whether b is another account than a. What one of them does not name
// is no difference.
func (a account) differs(b account) bool {
	other := func(x, y string) bool { return x != "" && y != "" && x != y }
	return other(a.email, b.email) || other(a.org, b.org)
}

// use takes the organisation of the account in use; a login that names none leaves it.
func (m *Module) use(org string) {
	if org != "" {
		m.c.Publish(facts.SetAccount(org))
	}
}

// account takes the account that was read. Another one than the recorded opens
// account_changed and holds nothing; once the event is acknowledged the next read
// records the new account.
func (m *Module) account(read claudecli.Auth) {
	a := accountOf(read)
	if a == (account{}) {
		return
	}
	m.last = a
	m.use(a.org)
	switch {
	case !m.recorded.differs(a):
		m.recorded = account{cmp.Or(a.email, m.recorded.email), cmp.Or(a.org, m.recorded.org)}
		if m.changed {
			m.changed = false
			m.c.Log().Info("login.account", "the recorded account is logged in again")
		}
	case m.changed && !m.isOpen(codeAccountChanged):
		m.takeAccount(a)
	default:
		if !m.changed {
			m.c.Log().Info("login.account", "the logged-in account differs from the recorded one")
		}
		m.changed = true
	}
	m.tellAccount()
}

// takeAccount records the account read as the account; the change is taken up, so its
// event lets go, and the next change opens one.
func (m *Module) takeAccount(a account) {
	m.recorded, m.changed, m.told = a, false, false
	m.c.Resolve(codeAccountChanged, "", "")
	m.c.Log().Info("login.account", "the account change was acknowledged; the new account is recorded")
}

// tellAccount brings the event of the account up to date: open while the account is
// another one than recorded, and after that until no service runs under another account
// than the one in use. It says which do.
func (m *Module) tellAccount() {
	f := m.c.Facts()
	var other []string
	for _, folder := range f.Folders() {
		if f.OtherAccount(ipc.Folder(folder)) {
			other = append(other, folder)
		}
	}
	form := ""
	switch {
	case m.changed && len(other) > 0:
		form = "folders"
	case m.changed:
	case !m.told:
		return // the folders' marks say it
	case len(other) == 0 || !m.isOpen(codeAccountChanged):
		// Also one that was acknowledged, so that the next change opens one.
		m.c.Resolve(codeAccountChanged, "", "")
		m.told = false
		return
	default:
		form = "back"
	}
	fields := map[string]string{"host": m.c.Host()}
	if len(other) > 0 {
		fields["folders"], fields["command"] = strings.Join(other, ", "), restartCommand(other)
	}
	m.told = true
	m.c.Emit(codeAccountChanged, events.Occurrence{Form: form, Fields: fields})
}

// restartCommand is the command that has the folders use the account in use.
func restartCommand(folders []string) string {
	if len(folders) == 1 {
		return "nestbox restart " + folders[0]
	}
	return "nestbox restart --all"
}

// onAcknowledged records the account read as the account once its
// account_changed event is marked handled.
func (m *Module) onAcknowledged(data any) {
	a, ok := data.(core.EventAcknowledged)
	if !ok || a.Code != codeAccountChanged.Name() {
		return
	}
	if !m.changed {
		// The recorded account was in use again already: the folders keep their mark,
		// and the next change opens an event.
		m.c.Resolve(codeAccountChanged, "", "")
		m.told = false
		return
	}
	if now := accountOf(m.auth); now != (account{}) {
		m.takeAccount(now)
		m.save()
	}
}

func (m *Module) isOpen(code *events.Code) bool {
	open, err := m.c.Events().Open(context.Background())
	if err != nil {
		return true // unknown: nothing is recorded as acknowledged
	}
	for _, e := range open {
		if e.Code == code.Name() {
			return true
		}
	}
	return false
}

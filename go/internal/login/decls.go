package login

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/settings"
	"nestbox/internal/textfmt"
)

// Name is the module's name; its tables are prefixed with it.
const Name = "login"

// Fixed values.
const (
	// readInterval is the time between two regular reads of the login.
	//
	//nestbox:fixed login_read_interval
	readInterval = time.Hour
	// textInterval is the time between two reads of the text that alone gives the
	// earlier end of the login's window.
	//
	//nestbox:fixed login_text_interval
	textInterval = time.Hour
	// freshFor: a read of the login younger than this is not asked for again by a
	// query that goes by the account in use.
	//
	//nestbox:fixed login_fresh_for
	freshFor = 10 * time.Second
	// queryWait is how long such a query waits at most for the read.
	//
	//nestbox:fixed login_query_wait
	queryWait = 2 * time.Second
	// renewalCodeWait is how long a started renewal waits for its code.
	//
	//nestbox:fixed renewal_code_wait
	renewalCodeWait = 15 * time.Minute
	// urlWait bounds the wait for the login URL of a renewal.
	urlWait = 60 * time.Second
	// readTimeout bounds one read worker: two short Claude Code commands.
	readTimeout = 75 * time.Second
	// codeWorkerTimeout bounds the worker that reads the login where a service was
	// started meanwhile, hands over the code, waits for the login command's end
	// (90 s inside claudecli) and reads the login again.
	codeWorkerTimeout = 4 * time.Minute
	// usageReadWait bounds how long a renewal's start waits for a usage
	// read under way to end.
	usageReadWait = 90 * time.Second
	// maxCodeLen bounds a code.
	maxCodeLen = 2048
	// schema is the version of every structured reply.
	schema = 1
)

// The states of a login.
const (
	StateValid   = "valid"
	StateInvalid = "invalid"
	StateUnknown = "unknown"
)

// reasonLoginInvalid is the hold reason and the folders' reason code while
// the login cannot be used; reasonRenewal the restart reason after a renewal.
const (
	reasonLoginInvalid = "login_invalid"
	reasonRenewal      = "renewal"
)

// keyRemindDays are the days before the earlier end of the login's window at
// which its one reminder opens or is updated.
var keyRemindDays = settings.Ints("login.remind_days", []int{7, 3, 1}, decl.Host,
	settings.Confirm(decl.AtOnce),
	settings.Valid(func(days []int) error {
		for _, d := range days {
			if d < 0 {
				return fmt.Errorf("a number of days cannot be negative: %d", d)
			}
		}
		return nil
	}),
	settings.Doc("How many days before the login's earlier end its one reminder opens or is updated, as a list."),
	settings.Details("On each of these days before the login ends, the event `login_expiring` opens or is updated. With an empty "+
		"list there is no reminder."),
	settings.Example("'[14, 7, 1]'", "Be reminded two weeks, one week and one day before."))

// Event codes of the login.
var (
	codeExpiring = events.Define("login_expiring", events.Action, events.Brief("login ends soon"),
		events.Says("", "The login ends between {earlier:time} and {later:time}.", "Run 'nestbox login renew' to renew it."),
		events.Doc("The login nestbox's services use ends soon; one event, updated at each of login.remind_days, closed once renewed; logins on other hosts are reminded separately."))
	codeInvalid = events.Define("login_invalid", events.Action, events.Brief("login invalid"),
		events.Says("", "The login cannot be used for Remote Control ({why}), so no folder can come online.",
			"Run 'nestbox login renew' to log in again."),
		events.Doc("The login cannot be used for Remote Control; every service is held and comes back online by itself once the login is valid again, which nestbox login renew does."))
	codeAccountChanged = events.Define("account_changed", events.Action, events.Brief("account changed"),
		events.Says("", "Logged in to a different account; the services use it from their next start.",
			"If intended, acknowledge this; otherwise run 'nestbox login renew' to log in again."),
		events.Says("folders", "Logged in to a different account, not yet used in {folders}.",
			"If intended, acknowledge this and run '{command}'; otherwise run 'nestbox login renew' to log in again."),
		events.Says("back", "The earlier account is logged in again, but not yet used in {folders}.", "Run '{command}'."),
		events.Doc("The logged-in account differs from the one recorded; the services use the new account from their next start, and nothing stops now. Acknowledge it if the change is intended, which records the new account; otherwise run nestbox login renew. It closes when acknowledged, or once the recorded account is logged in again and no service runs under another one."))
)

// Operation names; the two renewal tools have the names of their operations.
const (
	OpStatus     = "login_show"
	OpRenewStart = "login_renew"
	OpRenewCode  = "login_renew_code"
	// OpRenewCancel ends the renewal that waits for its code, for a terminal
	// whose person gave none.
	OpRenewCancel = "login_renew_cancel"
)

// NoArgs are the arguments of the operations that take none.
type NoArgs struct{}

// CodeArgs carry the code the login page showed. It is written nowhere but
// to the login command.
type CodeArgs struct {
	Code string `json:"code"`
}

// Window is the span in which a login ends, as Claude Code gives it; each end
// is a time or "unknown".
type Window struct {
	Earlier string `json:"earlier" doc:"the earliest time" is:"time" unread:"unknown"`
	Later   string `json:"later" doc:"the latest time" is:"time" unread:"unknown"`
}

// Entry is one login in use, as status shows it in host.logins.
type Entry struct {
	State          string  `json:"state" doc:"valid, invalid or unknown" unsure:"unknown"`
	Expires        Window  `json:"expires" doc:"the span in which it ends"`
	Source         string  `json:"source" doc:"what told it"`
	ObservedAt     *string `json:"observed_at" as:"read_at" doc:"when it was read" is:"time"`
	AccountChanged bool    `json:"account_changed" doc:"whether the account is another one than before"`
}

// InUse is one login in use, as the login query gives it: with whose it is,
// of which status has the account alone.
type InUse struct {
	Account      *string `json:"account" doc:"the id of its account, the same for the same account; null when logged out or not read yet"`
	Email        *string `json:"email" doc:"the account's e-mail address"`
	Organization *string `json:"organization" doc:"the name of its organisation"`
	Entry
	Login string `json:"login" doc:"its name: default for the one that all services share"`
	// Unread are the names of what could not be read of the account.
	Unread []string `json:"not_read,omitempty" doc:"-"`
}

// StatusReply is the login query's answer.
type StatusReply struct {
	Schema int     `json:"schema" doc:"the version of this answer's form"`
	Host   string  `json:"host" doc:"this host's name"`
	Logins []InUse `json:"logins" as:"rows" doc:"the logins in use"`
}

// StartReply is a started renewal: the URL to log in at and until when its
// code is taken.
type StartReply struct {
	URL   string `json:"url"`
	Until string `json:"until"`
	Note  string `json:"note,omitempty"`
	// CodeOp names the operation the code goes to, so a terminal command
	// can ask for it and send it on.
	CodeOp string `json:"code_op"`
	// CancelOp names the operation that ends the renewal when no code is
	// given.
	CancelOp string `json:"cancel_op"`
}

// CancelReply is the answer to ending a renewal that waited for its code.
type CancelReply struct {
	Cancelled bool `json:"cancelled"`
}

// CodeReply is the end of a renewal.
type CodeReply struct {
	Renewed bool   `json:"renewed"`
	Outcome string `json:"outcome"` // renewed, failed, unknown
	Text    string `json:"text"`
}

var limits = []decl.Limit{
	{Name: "two_installs_consent_shared",
		Text: "Two installs under one login share Claude Code's Remote Control consent: uninstalling the one that " +
			"wrote it takes it back, though the other still relies on it."},
	{Name: "two_installs_locks_separate",
		Text: "Two installs under one login each keep their own lock for login renewal and usage reads, so one " +
			"may renew the login or read usage while the other renews it."},
	{Name: "login_keychain_no_backup", Environments: []string{"macos"},
		Text: "A login kept only in the macOS keychain cannot be copied before a renewal, so a failed renewal may not keep the old login."},
	{Name: "login_keychain_locked", Environments: []string{"macos"},
		Text: "While nobody is logged in to the desktop the keychain login cannot be read; the login then shows as unknown."},
	{Name: "login_first_at_host",
		Text: "The first login needs the host: its terminal, local or over SSH."},
	{Name: "login_renew_at_host",
		Text: "After the login has expired, sessions cannot reach the host; renew at the host."},
	{Name: "login_one_at_a_time",
		Text: "Each login needs its own browser login; several logins are renewed one after another."},
	{Name: "login_hosts_separate",
		Text: "Logins on different hosts are reminded and renewed separately."},
	{Name: "login_commands_read_login",
		Text: "Without a sandbox in effect, commands can read the login data; status marks such services."},
}

var migrations = []decl.Migration{
	{Version: 1, SQL: `
CREATE TABLE login_reads (
	id INTEGER PRIMARY KEY,
	read_at INTEGER NOT NULL,
	state TEXT NOT NULL,
	method TEXT NOT NULL DEFAULT '',
	earlier INTEGER NOT NULL DEFAULT 0,
	later INTEGER NOT NULL DEFAULT 0,
	email_hash TEXT NOT NULL DEFAULT '',
	org_hash TEXT NOT NULL DEFAULT '',
	account_changed INTEGER NOT NULL DEFAULT 0
);`},
	{Version: 2, SQL: `
CREATE TABLE login_accounts (
	account TEXT PRIMARY KEY,
	email TEXT NOT NULL,
	organization TEXT NOT NULL,
	read_at INTEGER NOT NULL
);`},
	// Which login was read, by its config folder: the one that all services share.
	{Version: 3, SQL: `
ALTER TABLE login_reads ADD COLUMN login TEXT NOT NULL DEFAULT 'default';`},
}

var schemaObject = json.RawMessage(`{"type":"object","properties":{}}`)

// Declare lists the module's declarations.
func (*Module) Declare(d *decl.Decl) {
	d.Noun("login", "The login the services use.")
	d.Key(keyRemindDays)
	d.Code(codeExpiring, codeInvalid, codeAccountChanged)
	d.Op(
		decl.Op{Name: OpStatus, Kind: decl.Query, Args: NoArgs{}, Reply: StatusReply{},
			Doc: "Give the state of each login nestbox's services use, with its account and the window in which it ends."},
		decl.Op{Name: OpRenewStart, Kind: decl.Action, Args: NoArgs{}, Reply: StartReply{},
			Doc: "Start renewing the login: Claude Code's login runs on the host and its login URL is returned. A session's tool call gets the answer as text."},
		decl.Op{Name: OpRenewCode, Kind: decl.Action, Args: CodeArgs{}, Reply: CodeReply{},
			Doc: "Hand the code the login page showed to the renewal under way and answer how it ended. A session's tool call gets the answer as text."},
		decl.Op{Name: OpRenewCancel, Kind: decl.Action, Args: NoArgs{}, Reply: CancelReply{},
			Doc: "End the renewal that waits for its code, when whoever started it gives none; the earlier login stays."},
	)
	d.Tool(
		decl.Tool{Name: OpRenewStart, Op: OpRenewStart, Command: "login renew", Confirm: decl.NoConfirm, Group: "login", Schema: schemaObject,
			Description: "Start renewing the host's Claude login and get the URL to log in at in a browser."},
		decl.Tool{Name: OpRenewCode, Op: OpRenewCode, Alone: "nestbox login renew asks for the code itself", Confirm: decl.NoConfirm, Group: "login",
			Description: "Finish renewing the host's Claude login with the code the login page showed.",
			Schema:      json.RawMessage(`{"type":"object","properties":{"code":{"type":"string"}},"required":["code"]}`)},
	)
	d.Command(
		decl.Command{Name: "login", JSON: StatusReply{}, Schema: 3, Verbose: []string{"rows.login", "rows.source"}, Brief: "show the login state",
			Examples: []decl.Example{
				{Line: "nestbox login", Doc: "See whether the login is valid, whose it is and when it ends."},
			},
			Details:  "An event reminds you before the end, on the days `login.remind_days` lists.",
			Synopsis: "nestbox login", Kind: decl.CommandQuery, Op: OpStatus,
			Group: "login", Render: renderStatus,
			Help: "Show the login nestbox's services use: its state, its account and the window in which it ends."},
		decl.Command{Name: "login renew", Brief: "renew the login in this terminal",
			Examples: []decl.Example{
				{Line: "nestbox login renew", Doc: "Log in again from this terminal."},
			},
			Details: "It works over SSH too: open the URL in a browser on any device. The code has to be given within 15 " +
				"minutes; pressing Enter without one leaves the earlier login as it is. After a renewal each running " +
				"service restarts once, when it is idle, to use the new login. A service of another account than the " +
				"new login's is not restarted, and the renewal names its folder.\n\n" +
				"While a new nestbox is on trial or being switched to, the renewal begins once that has ended.\n\n" +
				"If the renewal fails, the earlier login is put back, except where the macOS keychain holds it: there it " +
				"cannot be copied first.",
			Synopsis: "nestbox login renew", Kind: decl.CommandAction,
			Op: OpRenewStart, Group: "login", Render: renderStart,
			Help: "Renew the login in this terminal: open the URL shown, log in, and paste the code at the prompt."},
	)
	d.Table("login_reads", "login_accounts")
	d.Migration(migrations...)
	d.Limit(limits...)
}

// Text is the status as lines for a person.
// Rows are the login state as Label: value lines, one block per login.
func (r StatusReply) Rows() [][2]string {
	var rows [][2]string
	for _, e := range r.Logins {
		rows = append(rows, [2]string{"Login", e.State})
		if a := accountText(e); a != "" {
			rows = append(rows, [2]string{"Account", a})
		}
		rows = append(rows, [2]string{"Expires", expiresText(e.Expires)})
	}
	return rows
}

// expiresText is the span in which a login ends: "unknown" where neither end could be
// read, and none ("") for a login that has no end, such as one that is logged out.
func expiresText(w Window) string {
	if w.Earlier == w.Later && (w.Earlier == "" || w.Earlier == StateUnknown) {
		return w.Earlier
	}
	return "between " + windowTime(w.Earlier) + " and " + windowTime(w.Later)
}

// accountText is whose a login is in a line, and that it changed: the address,
// the organisation unless its name says the address again, as that of a
// person's own account does, and the account's id. "" when there is nothing.
func accountText(e InUse) string {
	s := ""
	if e.Account != nil {
		if s = *e.Account; e.Email != nil {
			who := *e.Email
			if o := e.Organization; o != nil && !strings.Contains(strings.ToLower(*o), strings.ToLower(who)) {
				who += ", " + *o
			}
			s = who + " (" + *e.Account + ")"
		}
	}
	switch {
	case !e.AccountChanged:
		return s
	case s == "":
		return "changed"
	}
	return s + ", changed"
}

// windowTime writes an end of the login's window as every text writes a
// time; a value that is not a time stays as it is.
func windowTime(s string) string {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return textfmt.Time(t, time.Local)
	}
	return s
}

// Text is a started renewal as instructions for a person.
func (r StartReply) Text() string {
	var b strings.Builder
	fmt.Fprintf(&b, "The renewal has begun. Open this URL in a browser and log in with the Claude account nestbox's services use:\n%s\n\n", r.URL)
	fmt.Fprintf(&b, "The page then shows a code: hand it to %s before %s; after that the renewal is cancelled by itself and the earlier login stays. "+
		"Once renewed, each service of the same account restarts once when it is idle; no session is interrupted.", OpRenewCode, r.Until)
	if r.Note != "" {
		b.WriteString("\n\n" + r.Note)
	}
	return b.String()
}

func renderStatus(reply json.RawMessage, out decl.Out) error {
	var r StatusReply
	if err := decl.ReadAnswer(reply, &r); err != nil {
		return err
	}
	out.Fields(r.Rows())
	return nil
}

func renderStart(reply json.RawMessage, out decl.Out) error {
	var r StartReply
	if err := json.Unmarshal(reply, &r); err == nil && r.URL != "" {
		out.Line(0, 2, "Open this URL in a browser and log in with the Claude account nestbox's services use:")
		out.Verbatim(r.URL)
		if r.Note != "" {
			out.Line(0, 2, r.Note)
		}
		return nil
	}
	var c CodeReply
	if err := json.Unmarshal(reply, &c); err != nil {
		return err
	}
	out.Line(0, 2, c.Text)
	return nil
}

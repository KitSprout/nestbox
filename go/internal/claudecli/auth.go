package claudecli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"nestbox/internal/claudetext"
	"nestbox/internal/logx"
)

// MethodClaudeAI is the login method Remote Control needs.
const MethodClaudeAI = claudetext.MethodClaudeAI

// Auth is the login state `claude auth status` reports. The account is known
// by the hashes of its e-mail address and its organisation's id; Owner says
// whose it is in plain words.
type Auth struct {
	LoggedIn bool
	Method   string // authMethod; Remote Control needs MethodClaudeAI
	// Earlier and Later are the two ends of the window in which the login
	// ends, as Claude Code gives it; nil when unknown.
	Earlier, Later *time.Time
	// EmailHash and OrgHash are the hex SHA-256 of the e-mail address
	// (trimmed, lower case) and of the organisation id; "" when not given.
	EmailHash, OrgHash string
	Owner              Owner
	// HasEnds, HasEarly and HasAccount say what this answer had of what nestbox
	// reads of a claude.ai login. HasEarly is of the text, untold until that is read.
	HasEnds, HasEarly, HasAccount claudetext.Has
}

// Owner is whose a login is, as Claude Code gives it, each "" when it does
// not. It is for the login query and the report of the host alone; everything
// else goes by the hashes. The plan is not among it: what this command says of
// it is that of the time of the login, and one word for several plans.
type Owner struct {
	Email        logx.Secret // no log line shows it
	Organization string      // its name
}

// authOf is the login that the status JSON gives.
func authOf(out []byte) (Auth, error) {
	l, err := claudetext.ParseLogin(out)
	if err != nil {
		return Auth{}, err
	}
	a := Auth{LoggedIn: l.LoggedIn, Method: l.Method, Later: l.Ends, OrgHash: HashID(l.OrgID),
		EmailHash: hash(strings.ToLower(strings.TrimSpace(l.Email))), HasEnds: l.HasEnds, HasAccount: l.HasAccount}
	a.Owner = Owner{Email: logx.Secret(strings.TrimSpace(l.Email)), Organization: strings.TrimSpace(l.OrgName)}
	return a, nil
}

// Valid reports whether the login is one Remote Control can use: logged in
// with claude.ai.
func (a Auth) Valid() bool { return a.LoggedIn && a.Method == MethodClaudeAI }

// Account names the login's account and tells nothing of it; "" when no
// address was given. One address can have an account of its own and one in an
// organisation, each with a quota of its own, so the name is made of both.
func (a Auth) Account() string {
	if a.EmailHash == "" || a.OrgHash == "" {
		return a.EmailHash
	}
	return hash(a.EmailHash + a.OrgHash)
}

// Login runs `claude auth status --json` for the login state and the account.
// Exit code 1 with loggedIn false is a logged-out state, not an error; a
// failed, timed-out or unreadable read is an error, which is not an invalid
// login. Of the window in which the login ends it has the later end at most.
func (c *CLI) Login(ctx context.Context) (Auth, error) {
	res, err := c.run(ctx, runSpec{args: []string{"auth", "status", "--json"}, timeout: commandTimeout})
	if err != nil {
		return Auth{}, err
	}
	if res.code != 0 && res.code != 1 {
		return Auth{}, fmt.Errorf("auth status --json exited %d: %s", res.code, claudetext.FirstLine(res.stderr))
	}
	a, err := authOf(res.stdout)
	if err != nil {
		return Auth{}, fmt.Errorf("auth status --json: %w", err)
	}
	return a, nil
}

// AuthStatus is Login, then LoginWindow. A window that cannot be read is
// unknown, not an error.
func (c *CLI) AuthStatus(ctx context.Context) (Auth, error) {
	a, err := c.Login(ctx)
	if err != nil || !a.LoggedIn {
		return a, err
	}
	with, err := c.LoginWindow(ctx, a)
	if err != nil && ctx.Err() != nil {
		return Auth{}, err
	}
	return with, nil
}

// LoginWindow runs `claude auth status --text` for the window in which the login
// a, just read, ends, and gives a with it. Where the text cannot be asked for it
// logs that and gives a as it is, with the error.
func (c *CLI) LoginWindow(ctx context.Context, a Auth) (Auth, error) {
	text, err := c.run(ctx, runSpec{args: []string{"auth", "status", "--text"}, timeout: commandTimeout})
	if err != nil {
		if ctx.Err() == nil {
			c.log.WarnErr("claude.auth", logx.Code(err, "window_unread"), "the login window was not read")
		}
		return a, err
	}
	jsonLater := a.Later
	a.Earlier, a.Later = claudetext.ParseLoginWindow(string(text.stdout), time.Local)
	if jsonLater != nil {
		// The JSON gives the later end with its time; the text line gives
		// only its day.
		a.Later = jsonLater
		if a.Earlier != nil && a.Earlier.After(*a.Later) {
			a.Earlier = nil
		}
	}
	if text.code == 0 && a.Valid() {
		a.HasEarly = claudetext.HasEarlyEnd(text.stdout, jsonLater != nil, time.Local)
	}
	line, there := claudetext.LoginWindowLine(text.stdout)
	switch {
	case a.Earlier != nil:
	case there:
		// A line in a form this version does not read: the login reminders
		// cannot work until it does, so it is not left at debug level.
		c.log.Warn("claude.auth", "login_window_unparsed", "the login window line could not be read",
			"line", claudetext.FirstLine(line))
	default:
		c.log.Debug("claude.auth", "no login window in the text status")
	}
	return a, nil
}

// HashID is the hash nestbox keeps of an id Claude Code gives, as
// Auth.OrgHash is of the organisation's; "" of none.
func HashID(id string) string { return hash(strings.TrimSpace(id)) }

func hash(s string) string {
	if s == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// ShortName is an account as nestbox shows it: the first eight digits of its
// hash; "" when it is none.
func ShortName(account string) string {
	h := strings.ToLower(account)
	if len(h) < 8 {
		return ""
	}
	h = h[:8]
	for _, r := range h {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return ""
		}
	}
	return h
}

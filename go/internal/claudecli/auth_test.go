package claudecli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"nestbox/internal/claudetext"
)

// loggedIn is the shape Claude Code's auth status --json has for a claude.ai
// login (keys captured from a real run; values made up).
var loggedIn = map[string]any{
	"loggedIn": true, "authMethod": "claude.ai", "apiProvider": "firstParty",
	"email": "You@Example.com ", "orgId": "00000000-0000-4000-8000-000000000000",
	"orgName": "Example Org", "subscriptionType": "max", "planTier": "default_max_20x",
}

const windowText = "Logged in with claude.ai\nSign-in ends: between 2026-12-20T08:00:00Z and 2026-12-22T08:00:00Z\n"

func TestAuthStatusReadsTheLoginAndItsWindow(t *testing.T) {
	c := newTestCLI(t, fakeControl{Auth: loggedIn, AuthText: windowText})
	a, err := c.AuthStatus(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !a.Valid() || a.Method != MethodClaudeAI {
		t.Errorf("auth %+v not a valid claude.ai login", a)
	}
	if a.Earlier == nil || a.Later == nil ||
		!a.Earlier.Equal(time.Date(2026, 12, 20, 8, 0, 0, 0, time.UTC)) || !a.Later.Equal(time.Date(2026, 12, 22, 8, 0, 0, 0, time.UTC)) {
		t.Errorf("window %v, %v", a.Earlier, a.Later)
	}
	if a.EmailHash != hash("you@example.com") || a.OrgHash != hash("00000000-0000-4000-8000-000000000000") {
		t.Errorf("hashes %q, %q", a.EmailHash, a.OrgHash)
	}
}

func TestAuthStatusSaysWhoseTheLoginIsAndPrintsTheAddressNowhere(t *testing.T) {
	c := newTestCLI(t, fakeControl{Auth: loggedIn, AuthText: windowText})
	a, err := c.AuthStatus(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if o := a.Owner; o.Email.Reveal() != "You@Example.com" || o.Organization != "Example Org" {
		t.Errorf("whose it is: %s %+v", o.Email.Reveal(), o)
	}
	js, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	if s := strings.ToLower(fmt.Sprintf("%v %+v %#v %s", a, a, a, js)); strings.Contains(s, "example.com") {
		t.Errorf("the address is printed: %s", s)
	}
}

func TestTheLoginAloneIsReadWithoutItsWindow(t *testing.T) {
	c := newTestCLI(t, fakeControl{Auth: loggedIn, AuthText: windowText})
	a, err := c.Login(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !a.Valid() || a.EmailHash != hash("you@example.com") || a.OrgHash != hash("00000000-0000-4000-8000-000000000000") || a.Earlier != nil {
		t.Errorf("the login %+v, want the account and no window, which is read with a start of its own", a)
	}
}

func TestAuthStatusLoggedOutWithExitOne(t *testing.T) {
	c := newTestCLI(t, fakeControl{Auth: map[string]any{"loggedIn": false, "authMethod": "none"}, AuthExit: 1})
	a, err := c.AuthStatus(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if a.LoggedIn || a.Valid() {
		t.Errorf("auth %+v", a)
	}
}

func TestAuthStatusOtherMethodIsNotValid(t *testing.T) {
	c := newTestCLI(t, fakeControl{Auth: map[string]any{"loggedIn": true, "authMethod": "api_key"}})
	a, err := c.AuthStatus(context.Background())
	if err != nil || a.Valid() || !a.LoggedIn {
		t.Fatalf("auth %+v, %v", a, err)
	}
}

func TestAuthStatusUnreadableWindowIsUnknown(t *testing.T) {
	for _, text := range []string{"", "Logged in\n", "Sign-in ends: between soon and later\n"} {
		c := newTestCLI(t, fakeControl{Auth: loggedIn, AuthText: text})
		a, err := c.AuthStatus(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if a.Earlier != nil || a.Later != nil || !a.Valid() {
			t.Errorf("%q: auth %+v", text, a)
		}
	}
}

func TestAWindowLineThatCannotBeReadIsAWarningAndNoLineIsNot(t *testing.T) {
	c := newTestCLI(t, fakeControl{Auth: loggedIn, AuthText: "Logged in\nSign-in ends: between 20.12.2026 and 22.12.2026\n"})
	if _, err := c.AuthStatus(context.Background()); err != nil {
		t.Fatal(err)
	}
	if recs := c.logs.Find("", "claude.auth", "login_window_unparsed", ""); len(recs) != 1 {
		t.Errorf("a window line in an unknown form gave %d warnings, want 1", len(recs))
	}
	c = newTestCLI(t, fakeControl{Auth: loggedIn, AuthText: "Logged in\n"})
	if _, err := c.AuthStatus(context.Background()); err != nil {
		t.Fatal(err)
	}
	if recs := c.logs.Find("", "claude.auth", "login_window_unparsed", ""); len(recs) != 0 {
		t.Errorf("no window line gave a warning: %+v", recs)
	}
}

func TestAuthStatusFailuresAreErrorsNotLogouts(t *testing.T) {
	for name, ctl := range map[string]fakeControl{
		"not JSON":      {AuthRaw: "Logged in as someone@example.com\n"},
		"no loggedIn":   {Auth: map[string]any{"authMethod": "claude.ai"}},
		"exit two":      {Auth: loggedIn, AuthExit: 2},
		"loggedIn text": {Auth: map[string]any{"loggedIn": "yes"}},
	} {
		c := newTestCLI(t, ctl)
		_, err := c.AuthStatus(context.Background())
		if err == nil {
			t.Errorf("%s: no error", name)
			continue
		}
		if strings.Contains(err.Error(), "someone@example.com") {
			t.Errorf("%s: the address is in the error: %v", name, err)
		}
	}
}

func TestAuthStatusPastItsLimit(t *testing.T) {
	c := newTestCLI(t, fakeControl{Hang: []string{"auth"}})
	errc := make(chan error, 1)
	go func() { _, err := c.AuthStatus(context.Background()); errc <- err }()
	c.clk.BlockUntil(1)
	c.clk.Advance(commandTimeout)
	if err := <-errc; !errors.Is(err, ErrNoAnswer) {
		t.Fatalf("err = %v", err)
	}
}

// measuredText is the window line as Claude Code prints it: two dates and the
// exact later end in brackets.
const measuredText = "Logged in with claude.ai\nSign-in ends: between 2027-01-03 and 2027-01-06 (2027-01-06T11:15:16.796Z)\n"

func TestAuthStatusTakesTheLaterEndFromTheJSONAndTheEarlierFromTheTextLine(t *testing.T) {
	doc := map[string]any{}
	for k, v := range loggedIn {
		doc[k] = v
	}
	doc["loginExpiresAt"] = "2027-01-06T11:15:16.796Z"
	c := newTestCLI(t, fakeControl{Auth: doc, AuthText: measuredText})
	a, err := c.AuthStatus(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := time.Date(2027, 1, 6, 11, 15, 16, 796000000, time.UTC)
	if a.Later == nil || !a.Later.Equal(want) {
		t.Errorf("later end %v, want %v", a.Later, want)
	}
	day := time.Date(2027, 1, 3, 0, 0, 0, 0, time.Local).UTC()
	if a.Earlier == nil || !a.Earlier.Equal(day) {
		t.Errorf("earlier end %v, want the start of its day %v", a.Earlier, day)
	}
}

func TestAuthStatusKeepsTheJSONLaterEndWhenTheTextLineIsUnreadable(t *testing.T) {
	doc := map[string]any{}
	for k, v := range loggedIn {
		doc[k] = v
	}
	doc["loginExpiresAt"] = "2027-01-06T11:15:16.796Z"
	c := newTestCLI(t, fakeControl{Auth: doc, AuthText: "Logged in\n"})
	a, err := c.AuthStatus(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if a.Earlier != nil || a.Later == nil {
		t.Errorf("window %v, %v", a.Earlier, a.Later)
	}
}

func TestAnAccountsNameIsMadeOfItsAddressAndItsOrganisation(t *testing.T) {
	own, company := Auth{EmailHash: "a", OrgHash: "b"}, Auth{EmailHash: "a", OrgHash: "c"}
	if own.Account() == company.Account() || own.Account() != own.Account() || len(own.Account()) != 64 {
		t.Fatalf("one address in two organisations: %q and %q", own.Account(), company.Account())
	}
	// Without an organisation the address alone has to do; without an address
	// the account is not known.
	if a := (Auth{EmailHash: "a"}).Account(); a != "a" {
		t.Fatalf("an address without an organisation: %q", a)
	}
	if a := (Auth{OrgHash: "b"}).Account(); a != "" {
		t.Fatalf("no address: %q", a)
	}
}

func TestAShortNameIsTheFirstEightDigitsOfAnAccountsHash(t *testing.T) {
	for in, want := range map[string]string{hash("you@example.com"): hash("you@example.com")[:8], "0123456789ABCDEF": "01234567",
		"": "", "0123": "", "not a hash": ""} {
		if got := ShortName(in); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
}

// What the two answers show of the version: the text only once it was read, and an
// error in its place or a login of another kind nothing.
func TestTheLoginSaysWhatTheVersionGives(t *testing.T) {
	const early = "Login method: Claude Max account\nSign-in ends: between 2026-12-20 and 2026-12-22\n"
	for name, c := range map[string]struct {
		auth        map[string]any
		text        string
		ends, first claudetext.Has
	}{
		"both":               {map[string]any{"loggedIn": true, "authMethod": "claude.ai", "loginExpiresAt": "2026-12-22T10:00:00Z"}, early, claudetext.HasIt, claudetext.HasIt},
		"no early day":       {map[string]any{"loggedIn": true, "authMethod": "claude.ai", "loginExpiresAt": "2026-12-22T10:00:00Z"}, "Login method: Claude Max account\n", claudetext.HasIt, claudetext.HasNot},
		"an error":           {map[string]any{"loggedIn": true, "authMethod": "claude.ai", "loginExpiresAt": "2026-12-22T10:00:00Z"}, "Error: busy\n", claudetext.HasIt, claudetext.HasUntold},
		"no field":           {map[string]any{"loggedIn": true, "authMethod": "claude.ai"}, early, claudetext.HasNot, claudetext.HasIt},
		"a login by a token": {map[string]any{"loggedIn": true, "authMethod": "oauth_token", "loginExpiresAt": "2026-12-22T10:00:00Z"}, "Login method: token\n", claudetext.HasUntold, claudetext.HasUntold},
	} {
		cli := newTestCLI(t, fakeControl{Auth: c.auth, AuthText: c.text})
		a, err := cli.Login(context.Background())
		if err != nil || a.HasEnds != c.ends || a.HasEarly != claudetext.HasUntold {
			t.Errorf("%s: the answer: %+v %v", name, a, err)
		}
		if a, err = cli.LoginWindow(context.Background(), a); err != nil || a.HasEarly != c.first {
			t.Errorf("%s: the text: %+v %v, want %d", name, a, err, c.first)
		}
	}
}

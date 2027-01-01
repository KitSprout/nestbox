package login

import (
	"encoding/json"
	"strings"
	"testing"

	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/textfmt"
)

func TestTheLoginStateIsLabelValueLines(t *testing.T) {
	render := func(r StatusReply) string {
		var b strings.Builder
		data, _ := json.Marshal(r)
		d := decl.New(Name)
		New().Declare(d)
		if err := renderStatus(coretest.AnswerOf(t, d, "login", string(data)), textfmt.New(&b, textfmt.Plain, 0)); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	known := Window{Earlier: "2026-12-20", Later: "2026-12-27"}
	dana, acme, own := "dana@example.com", "Example Org", "dana@example.com's Organization"
	id, none, notRead := "9032acc3", Window{}, Window{Earlier: StateUnknown, Later: StateUnknown}
	in := func(e InUse, state string, expires Window, changed bool) StatusReply {
		e.Entry, e.Login = Entry{State: state, Expires: expires, AccountChanged: changed}, "default"
		return StatusReply{Logins: []InUse{e}}
	}
	const head = "Login:    valid\n"
	const tail = "Expires:  between 2026-12-20 and 2026-12-27\n"
	for _, c := range []struct {
		of   StatusReply
		want string
	}{
		{in(InUse{}, "valid", known, false), head + tail},
		{in(InUse{}, "unknown", notRead, false), "Login:    unknown\nExpires:  unknown\n"},
		{in(InUse{}, "valid", Window{Earlier: StateUnknown, Later: "2026-12-27"}, false), head + "Expires:  between unknown and 2026-12-27\n"},
		// A login that is out has no end: that is not one that could not be read.
		{in(InUse{}, "invalid", none, false), "Login:    invalid\nExpires:  -\n"},
		{in(InUse{Account: &id, Email: &dana, Organization: &acme}, "valid", known, false),
			head + "Account:  dana@example.com, Example Org (9032acc3)\n" + tail},
		// An account of one's own has an organisation that says the address again.
		{in(InUse{Account: &id, Email: &dana, Organization: &own}, "valid", known, false),
			head + "Account:  dana@example.com (9032acc3)\n" + tail},
		{in(InUse{Account: &id}, "valid", known, false), head + "Account:  9032acc3\n" + tail},
		{in(InUse{Account: &id, Email: &dana}, "valid", known, true), head + "Account:  dana@example.com (9032acc3), changed\n" + tail},
		{in(InUse{}, "valid", known, true), head + "Account:  changed\n" + tail},
	} {
		if got := render(c.of); got != c.want {
			t.Errorf("got\n%s\nwant\n%s", got, c.want)
		}
	}
}

// What there is none of is null, what could not be read is null and named.
func TestTheLoginsAnswerTellsNoneFromNotRead(t *testing.T) {
	d := decl.New(Name)
	New().Declare(d)
	for state, c := range map[string]struct {
		of   InUse
		want string
	}{
		"logged out": {InUse{Entry: Entry{State: StateInvalid}, Login: "default"},
			`{"account":null,"email":null,"organization":null,"state":"invalid","expires":{"earlier":null,"later":null,"not_read":[]},"source":null,"read_at":null,"account_changed":false,"not_read":[],"login":"default"}`},
		"never read": {InUse{Entry: Entry{State: StateUnknown, Expires: Window{StateUnknown, StateUnknown}}, Login: "default"},
			`{"account":null,"email":null,"organization":null,"state":"unknown","expires":{"earlier":null,"later":null,"not_read":["earlier","later"]},"source":null,"read_at":null,"account_changed":false,"not_read":["state"],"login":"default"}`},
		"the owner not read": {InUse{Account: new(string), Entry: Entry{State: StateValid}, Unread: []string{"email", "organization"}, Login: "default"},
			`{"account":null,"email":null,"organization":null,"state":"valid","expires":{"earlier":null,"later":null,"not_read":[]},"source":null,"read_at":null,"account_changed":false,"not_read":["email","organization"],"login":"default"}`},
	} {
		b, err := json.Marshal(StatusReply{Logins: []InUse{c.of}})
		if err != nil {
			t.Fatal(err)
		}
		var got struct{ Rows []json.RawMessage }
		if err := json.Unmarshal(coretest.AnswerOf(t, d, "login", string(b)), &got); err != nil || len(got.Rows) != 1 || string(got.Rows[0]) != c.want {
			t.Errorf("%s (%v):\n%s\nwant\n%s", state, err, got.Rows, c.want)
		}
	}
}

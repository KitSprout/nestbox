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
	in := func(e Entry, a *Account) StatusReply {
		return StatusReply{Logins: []InUse{{Entry: e, Account: a}}}
	}
	renewing := in(Entry{State: "valid", Expires: known}, nil)
	renewing.Renewing = true
	const head = "Login:    valid\n"
	const tail = "Expires:  between 2026-12-20 and 2026-12-27\n"
	for _, c := range []struct {
		of   StatusReply
		want string
	}{
		{in(Entry{State: "valid", Expires: Window{Earlier: StateUnknown, Later: StateUnknown}}, nil), head + "Expires:  unknown\n"},
		{renewing, head + tail + "Renewal:  under way\n"},
		{in(Entry{State: "valid", Expires: known}, &Account{Login: "9032acc3", Email: &dana, Organization: &acme}),
			head + "Account:  dana@example.com, Example Org (9032acc3)\n" + tail},
		// An account of one's own has an organisation that says the address again.
		{in(Entry{State: "valid", Expires: known}, &Account{Login: "9032acc3", Email: &dana, Organization: &own}),
			head + "Account:  dana@example.com (9032acc3)\n" + tail},
		{in(Entry{State: "valid", Expires: known}, &Account{Login: "9032acc3"}), head + "Account:  9032acc3\n" + tail},
		{in(Entry{State: "valid", Expires: known, AccountChanged: true}, &Account{Login: "9032acc3", Email: &dana}),
			head + "Account:  dana@example.com (9032acc3), changed\n" + tail},
		{in(Entry{State: "valid", Expires: known, AccountChanged: true}, nil), head + "Account:  changed\n" + tail},
	} {
		if got := render(c.of); got != c.want {
			t.Errorf("got\n%s\nwant\n%s", got, c.want)
		}
	}
}

package login

import (
	"encoding/json"
	"strings"
	"testing"

	"nestbox/internal/textfmt"
)

func TestTheLoginStateIsLabelValueLines(t *testing.T) {
	render := func(r StatusReply) string {
		var b strings.Builder
		data, _ := json.Marshal(r)
		if err := renderStatus(data, textfmt.New(&b, textfmt.Plain, 0)); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	got := render(StatusReply{Logins: []Entry{{State: "valid", Expires: Window{Earlier: StateUnknown, Later: StateUnknown}}}})
	if want := "Login:    valid\nExpires:  unknown\n"; got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	got = render(StatusReply{Renewing: true, Logins: []Entry{{State: "valid", AccountChanged: true,
		Expires: Window{Earlier: "2026-12-20", Later: "2026-12-27"}}}})
	if want := "Login:    valid\nExpires:  between 2026-12-20 and 2026-12-27\nAccount:  changed\nRenewal:  under way\n"; got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

package claudetext

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// measuredText is the window line as Claude Code prints it: two dates and the
// exact later end in brackets.
const measuredText = "Logged in with claude.ai\nSign-in ends: between 2027-01-03 and 2027-01-06 (2027-01-06T11:15:16.796Z)\n"

func TestTheLoginWindowIsReadInEachForm(t *testing.T) {
	loc := time.FixedZone("test", 8*3600)
	at := func(y int, m time.Month, d, h, min int) time.Time { return time.Date(y, m, d, h, min, 0, 0, loc).UTC() }
	cases := []struct {
		text         string
		earlier, end time.Time
	}{
		{"Sign-in ends: between 2026-12-20T08:00:00+08:00 and 2026-12-21T08:00:00+08:00", at(2026, 12, 20, 8, 0), at(2026, 12, 21, 8, 0)},
		{"  sign-in ends: between 2026-12-20 08:00 and 2026-12-21 09:30.", at(2026, 12, 20, 8, 0), at(2026, 12, 21, 9, 30)},
		{"Sign-in ends: between Dec 20, 2026, 8:00 AM and Dec 21, 2026, 9:30 PM", at(2026, 12, 20, 8, 0), at(2026, 12, 21, 21, 30)},
		{"Sign-in ends: between Dec 20, 2026 and Dec 22, 2026", at(2026, 12, 20, 0, 0), at(2026, 12, 23, 0, 0)},
		{"Sign-in ends: between 2026-12-20 and 2026-12-20", at(2026, 12, 20, 0, 0), at(2026, 12, 21, 0, 0)},
	}
	for _, c := range cases {
		e, l := ParseLoginWindow("Logged in\n"+c.text+"\n", loc)
		if e == nil || l == nil || !e.Equal(c.earlier) || !l.Equal(c.end) {
			t.Errorf("%q: %v, %v; want %v, %v", c.text, e, l, c.earlier, c.end)
		}
	}
	for _, text := range []string{"Sign-in ends: 2026-12-20", "Sign-in ends: between 2026-12-22 and 2026-12-20"} {
		if e, l := ParseLoginWindow(text, loc); e != nil || l != nil {
			t.Errorf("%q gave %v, %v", text, e, l)
		}
	}
}

func TestTheExactLaterEndInBracketsIsTaken(t *testing.T) {
	e, l := ParseLoginWindow(measuredText, time.UTC)
	if e == nil || l == nil || !e.Equal(time.Date(2027, 1, 3, 0, 0, 0, 0, time.UTC)) ||
		!l.Equal(time.Date(2027, 1, 6, 11, 15, 16, 796000000, time.UTC)) {
		t.Errorf("window %v, %v", e, l)
	}
}

func TestTheLoginAddressIsTakenOnceItIsWhole(t *testing.T) {
	cases := map[string]string{
		"Visit https://claude.ai/oauth/authorize?x=1 to sign in\n":    "https://claude.ai/oauth/authorize?x=1",
		"\x1b[1mhttps://example.com/authorize?a=b\x1b[0m.\n":          "https://example.com/authorize?a=b",
		"see https://claude.ai/help then https://claude.ai/oauth/x\n": "https://claude.ai/oauth/x",
		"https://claude.ai/oauth/authorize?still-coming":              "",
		"https://claude.ai/docs\n":                                    "",
	}
	for in, want := range cases {
		if got := LoginURL([]byte(in)); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

func TestALoginIsReadAsItIsPrinted(t *testing.T) {
	t.Parallel()
	l, err := ParseLogin([]byte(`{"loggedIn":true,"authMethod":"claude.ai","loginExpiresAt":"2027-01-06T19:15:16+08:00",` +
		`"email":"you@example.com","orgId":"o1","orgName":"An organisation","more":{}}`))
	if err != nil || !l.LoggedIn || l.Method != "claude.ai" || !l.HasMethod || l.Email != "you@example.com" || l.OrgID != "o1" ||
		l.OrgName != "An organisation" || l.Ends == nil || *l.Ends != time.Date(2027, 1, 6, 11, 15, 16, 0, time.UTC) {
		t.Fatalf("%+v %v", l, err)
	}
	l, err = ParseLogin([]byte(`{"loggedIn":false,"authMethod":7,"loginExpiresAt":null}`))
	if err != nil || l != (Login{}) {
		t.Fatalf("logged out: %+v %v", l, err)
	}
	if _, err := ParseLogin([]byte(`{"loggedIn":"yes"}`)); !errors.Is(err, ErrNoLoggedIn) {
		t.Fatalf("loggedIn as a text: %v", err)
	}
}

// An answer that is cut off is told with its beginning, which can hold the
// address of the account.
func TestNoErrorOfAnAnswerHoldsAnAddress(t *testing.T) {
	t.Parallel()
	_, err := ParseLogin([]byte(`{"loggedIn":true,"email":"you@example.com"`))
	if err == nil || strings.Contains(err.Error(), "example.com") || !strings.HasPrefix(err.Error(), "not a JSON object: ") {
		t.Fatalf("%v", err)
	}
}

func TestALoginIsPrintedWithoutWhoseItIs(t *testing.T) {
	t.Parallel()
	l := Login{LoggedIn: true, Method: "claude.ai", Email: "you@example.com", OrgID: "o1", OrgName: "An organisation"}
	for _, verb := range []string{"%v", "%+v", "%#v", "%s"} {
		if got := fmt.Sprintf(verb, l); got != `login (logged in: true, method: "claude.ai")` {
			t.Errorf("%s: %s", verb, got)
		}
	}
}

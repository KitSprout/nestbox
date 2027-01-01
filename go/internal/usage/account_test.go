package usage_test

import (
	"slices"
	"testing"
	"time"

	"nestbox/internal/claudecli"
	"nestbox/internal/core/records"
	"nestbox/internal/usage"
)

// loggedIn is a login of the address in the organisation, both given as the
// hashes nestbox keeps of them.
func loggedIn(address, organisation string) claudecli.Auth {
	return claudecli.Auth{LoggedIn: true, Method: claudecli.MethodClaudeAI, EmailHash: address, OrgHash: organisation}
}

func TestAReadingStandsUnderTheAccountInUse(t *testing.T) {
	w, h := newWorld(t)
	w.record(h, "10m")
	h.Advance(10 * time.Minute)
	other := loggedIn("ffffffff00000000", "")
	w.SetAuth(other)
	w.SetUsage(good(5))
	h.Advance(10 * time.Minute)
	if r := history(t, h, usage.HistoryArgs{Limit: 1}).Records[0]; *r.Account != other.Account()[:8] {
		t.Fatalf("the first reading after a change of account stands under %s", *r.Account)
	}
	// One asked for by hand too, long before the next by the interval.
	w.SetAuth(loggedIn("0123456789abcdef", ""))
	h.Advance(time.Minute)
	query(t, h)
	if r := history(t, h, usage.HistoryArgs{Limit: 1}).Records[0]; r.Trigger != "direct" || *r.Account != "01234567" {
		t.Fatalf("a reading asked for after a change of account: %s under %s", r.Trigger, *r.Account)
	}
}

func TestTwoAccountsOfOneAddressAreToldApart(t *testing.T) {
	w, h := newWorld(t)
	w.SetAuth(loggedIn("0123456789abcdef", "aaaa"))
	w.record(h, "10m")
	w.SetAuth(loggedIn("0123456789abcdef", "bbbb"))
	h.Advance(10 * time.Minute)
	r := history(t, h, usage.HistoryArgs{}).Records
	if len(r) != 2 || *r[0].Account == *r[1].Account {
		t.Fatalf("one address in two organisations: %s and %s", *r[0].Account, *r[1].Account)
	}
}

// Readings from before the organisation was part of an account's name stand
// under the address alone; a login without an organisation still stores them so.
func TestEarlierReadingsTakeTheNameOfTheirAddresssOnlyAccount(t *testing.T) {
	const dana, eve, finn, gus = "aaaaaaaa00000000", "bbbbbbbb00000000", "cccccccc00000000", "dddddddd00000000"
	w, h := newWorld(t)
	for _, address := range []string{dana, eve, finn, gus} {
		w.SetAuth(loggedIn(address, ""))
		w.record(h, "10m")
		h.Advance(10 * time.Minute)
		w.settings(h, "[usage]\nrecord = false\n")
		h.Advance(10 * time.Minute)
	}
	under := func(address, organisation string) int {
		return len(slices.DeleteFunc(history(t, h, usage.HistoryArgs{}).Records, func(r usage.Record) bool {
			return *r.Account != loggedIn(address, organisation).Account()[:8]
		}))
	}
	before := map[string]int{}
	for _, address := range []string{dana, eve, finn, gus} {
		if before[address] = under(address, ""); before[address] == 0 {
			t.Fatalf("no reading under %s", address)
		}
	}
	w.accounts = []records.AccountRead{{EmailHash: dana, OrgHash: "0a"}, {EmailHash: eve, OrgHash: "0b"},
		{EmailHash: finn, OrgHash: "0c"}, {EmailHash: finn, OrgHash: "0d"}, {EmailHash: gus}, {EmailHash: gus, OrgHash: "0e"}}
	h.Restart()
	h.Settle()
	// Dana's and Eve's at once, whoever is logged in now.
	if d, e := under(dana, "0a"), under(eve, "0b"); d != before[dana] || e != before[eve] {
		t.Errorf("under the accounts' names: %d of %d and %d of %d", d, before[dana], e, before[eve])
	}
	// Whose Finn's and Gus's were nobody can tell.
	for _, address := range []string{finn, gus} {
		if n := under(address, ""); n != before[address] {
			t.Errorf("%d of %d readings left under the address of two accounts", n, before[address])
		}
	}
}

func TestAReadingStartsClaudeCodeForTheAccountAndTheFiguresOnly(t *testing.T) {
	w, h := newWorld(t)
	w.record(h, "10m")
	h.Advance(20 * time.Minute)
	if w.count() != 3 || w.windows != 0 {
		t.Fatalf("%d readings, the login's window read %d times, for which Claude Code starts once more", w.count(), w.windows)
	}
}

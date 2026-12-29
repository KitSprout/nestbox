package usage_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/claudecli"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/records"
	"nestbox/internal/coretest"
	"nestbox/internal/store"
	"nestbox/internal/usage"
)

var (
	first  = loggedIn("aaaaaaaa00000000", "0a")
	second = loggedIn("bbbbbbbb00000000", "0b")
)

// use logs in to the account, and has the login module know it.
func (w *world) use(h *coretest.Harness, a claudecli.Auth) {
	w.t.Helper()
	w.SetAuth(a)
	w.accounts = append(w.accounts, records.AccountRead{EmailHash: a.EmailHash, OrgHash: a.OrgHash})
	w.c.Publish(facts.SetAccount(a.OrgHash))
	h.Settle()
}

// percents are those of the first limit of each reading, newest first, - for one that
// failed, and how many readings are left out.
func percents(r usage.HistoryReply) string {
	var out []string
	for _, x := range r.Records {
		if len(x.Quotas) == 0 {
			out = append(out, "-")
			continue
		}
		out = append(out, fmt.Sprint(*x.Quotas[0].Percent))
	}
	return strings.Join(out, " ") + fmt.Sprintf(" of %d, %d left out", r.Total, r.OfOtherAccounts)
}

func (w *world) wantHistory(h *coretest.Harness, when, want string, a usage.HistoryArgs) {
	w.t.Helper()
	if got := percents(history(w.t, h, a)); got != want {
		w.t.Errorf("%s: %s, want %s", when, got, want)
	}
}

func TestTheHistoryShowsTheReadingsOfTheAccountInUseAndCountsTheOthers(t *testing.T) {
	w, h := newWorld(t)
	read := func(pct float64) {
		w.SetUsage(good(pct))
		query(t, h)
		h.Advance(time.Minute)
	}
	w.use(h, first)
	w.SetUsage(good(1))
	w.settings(h, "[usage]\nrecord = true\ninterval = \"24h\"\n") // which reads at once
	h.Advance(time.Minute)
	read(2)
	w.use(h, second)
	read(3)
	w.wantHistory(h, "the second", "3 of 1, 2 left out", usage.HistoryArgs{})
	w.wantHistory(h, "of a kind that no reading has", " of 0, 0 left out", usage.HistoryArgs{Kind: "weekly_scoped"})
	w.wantHistory(h, "the last two minutes", "3 of 1, 1 left out", usage.HistoryArgs{Since: "2m"})
	w.use(h, first)
	w.wantHistory(h, "the first again", "2 1 of 2, 1 left out", usage.HistoryArgs{})
	w.wantHistory(h, "cut", "2 of 2, 1 left out", usage.HistoryArgs{Limit: 1})
	w.use(h, loggedIn("cccccccc00000000", "0c"))
	w.wantHistory(h, "a third", " of 0, 3 left out", usage.HistoryArgs{})
	if text := toolText(t, h, "entry", "s", usage.OpHistory, nil); text != "No usage records.\n3 readings of another account are not shown.\n" {
		t.Errorf("the text: %q", text)
	}
	h.Restart()
	w.wantHistory(h, "no account is known", "3 2 1 of 3, 0 left out", usage.HistoryArgs{})
}

// What is stored under an address alone may be of each of its accounts, and what is
// stored under an account that no login was read as is of another one.
func TestAReadingWhoseAccountCannotBeToldIsShown(t *testing.T) {
	w, h := newWorld(t)
	insert := func(account string, pct float64) {
		must(t, w.c.Tx(func(tx *store.Tx) error {
			_, err := tx.Exec(`INSERT INTO usage_reads (read_at, trigger_kind, ok, account) VALUES (?, 'record', 1, ?)`, int64(pct), account)
			if err == nil {
				_, err = tx.Exec(`INSERT INTO usage_quotas (read_id, pos, percent) SELECT max(id), 0, ? FROM usage_reads`, pct)
			}
			return err
		}))
	}
	insert("", 5)
	insert(first.EmailHash, 4)
	insert(second.EmailHash, 3)
	insert(loggedIn("dddddddd00000000", "0d").Account(), 2)
	insert(loggedIn(first.EmailHash, "0e").Account(), 1)
	w.accounts = []records.AccountRead{{EmailHash: first.EmailHash, OrgHash: "0e"}, {EmailHash: second.EmailHash, OrgHash: "0c"}}
	w.use(h, first)
	w.wantHistory(h, "the first", "5 4 of 2, 3 left out", usage.HistoryArgs{})
	w.use(h, second)
	w.wantHistory(h, "the second", "5 3 of 2, 3 left out", usage.HistoryArgs{})
	w.use(h, loggedIn(first.EmailHash, "0e"))
	w.wantHistory(h, "the first address's other account", "5 4 1 of 3, 2 left out", usage.HistoryArgs{})

	// Read without an organisation too, the address is still that of its accounts.
	w.accounts = append(w.accounts, records.AccountRead{EmailHash: first.EmailHash})
	w.use(h, second)
	w.wantHistory(h, "the second, the first address read alone", "5 3 of 2, 3 left out", usage.HistoryArgs{})
	// One that was only ever read alone may be the one in use.
	w.accounts = []records.AccountRead{{EmailHash: first.EmailHash}, {EmailHash: second.EmailHash, OrgHash: second.OrgHash}}
	w.wantHistory(h, "an address without an organisation", "5 4 3 of 3, 2 left out", usage.HistoryArgs{})
}

func TestAnEarlierReadingIsGivenAgainForItsOwnAccountAlone(t *testing.T) {
	w, h := newWorld(t)
	w.settings(h, "[usage]\nrecord = false\nsession_reads_per_hour = 2\n")
	w.use(h, first)
	w.SetUsage(good(11))
	toolQuery(t, h, "entry", "s")
	h.Advance(10 * time.Second)
	w.use(h, second)
	w.SetUsage(good(22))
	if text := toolQuery(t, h, "entry", "s"); w.count() != 2 || !strings.Contains(text, "22%") {
		t.Errorf("ten seconds after the change, %d reads: %s", w.count(), text)
	}
	w.use(h, first)
	if text := toolQuery(t, h, "entry", "s"); w.count() != 2 || !strings.Contains(text, "11%") {
		t.Errorf("the first again, %d reads: %s", w.count(), text)
	}
	// At its cap a session gets the latest of the account in use, however old.
	h.Advance(5 * time.Minute)
	w.SetUsage(good(99))
	if text := toolQuery(t, h, "entry", "s"); w.count() != 2 || !strings.Contains(text, "11%") || !strings.Contains(text, "reached the cap") {
		t.Errorf("at the cap, %d reads: %s", w.count(), text)
	}
	w.use(h, second)
	if text := toolQuery(t, h, "entry", "s"); w.count() != 2 || !strings.Contains(text, "22%") {
		t.Errorf("at the cap under the second, %d reads: %s", w.count(), text)
	}
	// Of an account without a reading there is none to give.
	w.use(h, loggedIn("cccccccc00000000", "0c"))
	if text := toolQuery(t, h, "entry", "s"); w.count() != 3 || !strings.Contains(text, "99%") {
		t.Errorf("at the cap under a third, %d reads: %s", w.count(), text)
	}
}

// After a restart the recorded readings are those that a session at its cap is given.
func TestAtTheCapTheNewestRecordedReadingIsOfTheAccountInUse(t *testing.T) {
	w, h := newWorld(t)
	w.settings(h, "[usage]\nrecord = true\ninterval = \"24h\"\nsession_reads_per_hour = 1\n")
	for _, x := range []struct {
		of  claudecli.Auth
		pct float64
	}{{first, 11}, {second, 22}} {
		w.use(h, x.of)
		w.SetUsage(good(x.pct))
		query(t, h)
		h.Advance(time.Minute)
	}
	h.Restart()
	h.Advance(time.Minute)
	w.use(h, loggedIn("cccccccc00000000", "0c"))
	w.SetUsage(good(33))
	toolQuery(t, h, "entry", "s") // its one read
	for _, x := range []struct {
		of   claudecli.Auth
		want string
	}{{first, "11%"}, {second, "22%"}} {
		w.use(h, x.of)
		if text := toolQuery(t, h, "entry", "s"); w.count() != 4 || !strings.Contains(text, x.want) {
			t.Errorf("%d reads, not %s: %s", w.count(), x.want, text)
		}
	}
}

func TestAQueryThatJoinedAReadOfTheAccountBeforeHasOneOfItsOwn(t *testing.T) {
	takes := 10 * time.Second
	w, h := newWorldOn(t, "[usage]\nrecord = false\n", coretest.Options{WorkerTakes: func(string) time.Duration { return takes }})
	w.use(h, first)
	w.SetUsage(good(11))
	got := map[string]usage.UsageReply{}
	ask := func(who string) {
		req, err := newRequest(t, usage.OpUsage)
		must(t, err)
		h.W.Request(coretestTerminal(), req, func(r api.Response) {
			var u usage.UsageReply
			must(t, r.DecodeData(&u))
			got[who] = u
		})
		h.Settle()
	}
	ask("sam")
	h.Advance(time.Second)
	// The account of a read is asked for where it begins; the stand-in is asked at its end.
	w.c.Publish(facts.SetAccount(second.OrgHash))
	w.accounts = append(w.accounts, records.AccountRead{EmailHash: second.EmailHash, OrgHash: second.OrgHash})
	ask("dana")
	h.Advance(9 * time.Second)
	if len(got) != 1 || *got["sam"].Logins[0].Quotas[0].Percent != 11 {
		t.Fatalf("after the first read: %+v", got)
	}
	w.SetAuth(second)
	w.SetUsage(good(22))
	h.Advance(10 * time.Second)
	if d := got["dana"]; len(d.Logins) != 1 || *d.Logins[0].Quotas[0].Percent != 22 || *d.Logins[0].Account != second.Account()[:8] || w.count() != 2 {
		t.Fatalf("after the second of %d: %+v", w.count(), got)
	}
}

// A read that does not say whose login it was does not pass for one of the account before.
func TestAReadingWhoseLoginCouldNotBeReadIsNotTheAccountsBefore(t *testing.T) {
	w, h := newWorld(t)
	w.settings(h, "[usage]\nrecord = true\ninterval = \"24h\"\n")
	w.use(h, first)
	query(t, h)
	h.Advance(time.Minute)
	w.SetError(errors.New("no answer"))
	if r := query(t, h); r.Logins[0].Account == nil || *r.Logins[0].Account != first.Account()[:8] {
		t.Errorf("while the account is the same: %+v", r.Logins[0].Account)
	}
	h.Advance(time.Minute)
	w.use(h, second)
	w.SetError(errors.New("no answer"))
	if r := query(t, h); r.Logins[0].Account != nil {
		t.Errorf("of the account before: %s", *r.Logins[0].Account)
	}
	h.Advance(time.Minute)
	w.c.Publish(facts.SetNetwork(false))
	h.Settle()
	if r := query(t, h); r.Logins[0].Account != nil || *r.Logins[0].Reason != "unreachable" {
		t.Errorf("one that did not begin: %+v", r.Logins[0])
	}
}

func TestTheUsageIsAnsweredWhenTheLoginWasRead(t *testing.T) {
	w, h := newWorld(t)
	w.use(h, first)
	w.SetUsage(good(11))
	query(t, h)
	var waiting []func()
	w.asked = func(answer func()) { waiting = append(waiting, answer) }
	answers := map[string]json.RawMessage{}
	for _, op := range []string{usage.OpUsage, usage.OpHistory} {
		req, err := newRequest(t, op)
		must(t, err)
		h.W.Request(coretestTerminal(), req, func(r api.Response) { answers[op] = r.Data })
	}
	h.Settle()
	if len(waiting) != 2 || len(answers) != 0 {
		t.Fatalf("%d wait, answered %v", len(waiting), answers)
	}
	w.use(h, second)
	w.SetUsage(good(22))
	for _, answer := range waiting {
		answer()
	}
	h.Settle()
	if a := string(answers[usage.OpUsage]); !strings.Contains(a, `"percent":22`) || strings.Contains(a, `"reused":true`) || answers[usage.OpHistory] == nil {
		t.Errorf("answered %s", answers)
	}
	// Neither the interval's reading nor the status waits for one.
	waiting = nil
	w.settings(h, "[usage]\nrecord = true\ninterval = \"10m\"\n")
	h.Advance(time.Hour)
	w.c.Status()
	if len(waiting) != 0 {
		t.Errorf("%d reads of the login that nobody asked for", len(waiting))
	}
}

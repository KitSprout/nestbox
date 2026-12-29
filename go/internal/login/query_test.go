package login_test

import (
	"errors"
	"testing"
	"time"

	"nestbox/internal/claudecli"
	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/records"
	"nestbox/internal/coretest"
	"nestbox/internal/login"
)

// asked is a query that goes by the account in use: how often it was answered, how long
// that took and which account was in use then.
type asked struct {
	answers int
	after   time.Duration
	account string
}

func (f *fixture) query() *asked {
	q, began := &asked{}, f.h.Clock.Now()
	records.WithLogin(f.w.c, &core.Call{}, func() {
		q.answers++
		q.after, q.account = f.h.Clock.Now().Sub(began), f.w.c.Facts().Account()
	})
	f.h.Settle()
	return q
}

func (f *fixture) wantAnswer(what string, q *asked, after time.Duration, account string) {
	f.t.Helper()
	if want := (asked{1, after, account}); *q != want {
		f.t.Errorf("%s: %+v, want %+v", what, *q, want)
	}
}

// slowReads is a fixture whose reads of the login take as long as the test says, logged
// in with org1, and a query's freshness away from the last read.
func slowReads(t *testing.T) (f *fixture, take *time.Duration) {
	t.Helper()
	take = new(time.Duration)
	f = newFixtureOn(t, coretest.Options{WorkerTakes: func(name string) time.Duration {
		if name == "login.login.read" {
			return *take
		}
		return 0
	}}, "a")
	f.logIn(claudecli.MethodClaudeAI, "acct1", "org1")
	f.h.Advance(10 * time.Second)
	return f, take
}

func (f *fixture) switchTo(email, org string) {
	f.writeLogin(credFile{LoggedIn: true, Method: claudecli.MethodClaudeAI, Later: rfc(earlier), Email: email, Org: org})
}

func (f *fixture) failReads(err error) {
	f.cl.mu.Lock()
	f.cl.readErr = err
	f.cl.mu.Unlock()
}

func TestAQueryGoesByALoginReadLessThanTenSecondsAgo(t *testing.T) {
	t.Parallel()
	f, _ := slowReads(t)
	f.switchTo("acct2", "org2")
	var q *asked
	if reads, _ := f.counted(func() { q = f.query() }); reads != 1 {
		t.Errorf("%d reads", reads)
	}
	f.wantAnswer("the first query after a change", q, 0, "org2")
	f.switchTo("acct1", "org1")
	f.h.Advance(9 * time.Second)
	if reads, _ := f.counted(func() { q = f.query() }); reads != 0 {
		t.Errorf("%d reads nine seconds later", reads)
	}
	f.wantAnswer("nine seconds later", q, 0, "org2")
	f.h.Advance(time.Second)
	f.wantAnswer("ten seconds later", f.query(), 0, "org1")
}

func TestQueriesThatComeDuringAReadShareIt(t *testing.T) {
	t.Parallel()
	f, take := slowReads(t)
	*take = 1500 * time.Millisecond
	f.switchTo("acct2", "org2")
	var first *asked
	reads, _ := f.counted(func() {
		first = f.query()
		f.h.Advance(time.Second)
		second := f.query()
		if first.answers+second.answers != 0 {
			t.Error("answered before the read ended")
		}
		f.h.Advance(time.Minute)
		f.wantAnswer("the first", first, 1500*time.Millisecond, "org2")
		f.wantAnswer("the second", second, 500*time.Millisecond, "org2")
	})
	if reads != 1 {
		t.Errorf("%d reads", reads)
	}
	again := f.query()
	f.h.Advance(time.Minute)
	f.wantAnswer("a later one", again, 1500*time.Millisecond, "org2")
	f.wantAnswer("the first, after that", first, 1500*time.Millisecond, "org2")
}

func TestAQueryWaitsTwoSecondsForAReadThatHangs(t *testing.T) {
	t.Parallel()
	f, take := slowReads(t)
	*take = 13 * time.Second
	f.switchTo("acct2", "org2")
	q := f.query()
	f.h.Advance(2 * time.Second)
	f.wantAnswer("the first", q, 2*time.Second, "org1")
	// The read under way will end too old for this one, so that another one follows it.
	f.h.Advance(9500 * time.Millisecond)
	late := f.query()
	reads, _ := f.counted(func() { f.h.Advance(20 * time.Second) })
	f.wantAnswer("one eleven seconds into the read", late, 2*time.Second, "org2")
	f.wantAnswer("the first, once the read has ended", q, 2*time.Second, "org1")
	if reads != 2 {
		t.Errorf("%d reads ended, want that under way and another one", reads)
	}
}

func TestAReadThatFailsAnswersAtOnceWithTheAccountOfBefore(t *testing.T) {
	t.Parallel()
	f, _ := slowReads(t)
	f.failReads(errors.New("timed out"))
	var q *asked
	if reads, _ := f.counted(func() { q = f.query() }); reads != 1 {
		t.Errorf("%d reads", reads)
	}
	f.wantAnswer("a read that failed", q, 0, "org1")
	if reads, _ := f.counted(func() { q = f.query() }); reads != 0 {
		t.Errorf("%d reads right after one that failed", reads)
	}
	f.wantAnswer("right after it", q, 0, "org1")
	if s := f.status().Logins[0].State; s != login.StateValid {
		t.Errorf("the login is %s", s)
	}
}

func TestAQueryIsAnsweredAtOnceWhereNoReadCanBeMade(t *testing.T) {
	t.Parallel()
	t.Run("a renewal waits for its code", func(t *testing.T) {
		t.Parallel()
		f, _ := slowReads(t)
		if r := f.h.Call(coretest.Terminal(), true, login.OpRenewStart, nil); !r.OK {
			t.Fatal(r.Error)
		}
		f.switchTo("acct2", "org2")
		var q *asked
		if reads, _ := f.counted(func() { q = f.query() }); reads != 0 {
			t.Errorf("%d reads", reads)
		}
		f.wantAnswer("during the renewal", q, 0, "org1")
	})
	t.Run("no Claude Code is known yet", func(t *testing.T) {
		t.Parallel()
		f, _ := slowReads(t)
		f.w.noExe = true
		f.h.Keeper.Forgets()
		f.h.Restart()
		f.h.Advance(time.Minute)
		var q *asked
		if reads, _ := f.counted(func() { q = f.query() }); reads != 0 {
			t.Fatalf("%d reads", reads)
		}
		f.wantAnswer("just started", q, 0, "org1")
	})
	t.Run("logged out", func(t *testing.T) {
		t.Parallel()
		f, _ := slowReads(t)
		f.writeLogin(credFile{Method: "none"})
		f.wantAnswer("logged out", f.query(), 0, "org1")
	})
}

// What the other modules make of another account is there when the query is answered.
func TestAQueryIsAnsweredAfterTheOthersHeardOfTheAccount(t *testing.T) {
	t.Parallel()
	f, _ := slowReads(t)
	heard, before := "", ""
	told, toldBefore := false, false
	f.after.heard = func() { told = true }
	f.w.c.On(core.OnFact(facts.FactAccount, core.Report, func(c facts.Change) { heard, _ = c.New.(string) }))
	f.switchTo("acct2", "org2")
	records.WithLogin(f.w.c, &core.Call{}, func() { before, toldBefore = heard, told })
	f.h.Settle()
	if before != "org2" || !toldBefore {
		t.Errorf("answered when the others knew of %q, and of the read: %v", before, toldBefore)
	}
}

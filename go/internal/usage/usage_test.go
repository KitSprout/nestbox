package usage_test

import (
	"strings"
	"testing"
	"time"

	"nestbox/internal/claudecli"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/jobs"
	"nestbox/internal/coretest"
	"nestbox/internal/usage"
)

func TestAUsageQueryWithRecordingOffGivesEachQuotaAndReadsOnce(t *testing.T) {
	w, h := newWorld(t)
	r := query(t, h)
	if r.Schema != 1 || r.Host != "box" || len(r.Logins) != 1 {
		t.Fatalf("reply %+v", r)
	}
	l := r.Logins[0]
	if l.State != "ok" || l.Reused || l.Reason != nil {
		t.Fatalf("login %+v", l)
	}
	if l.Login != "default" || l.Account == nil || *l.Account != "01234567" {
		t.Fatalf("login %q, account %v: the first eight digits of the account's hash are wanted", l.Login, l.Account)
	}
	if l.Source == nil || *l.Source != "claude /usage (2.1.350)" || l.ReadAt != h.Clock.Now().UTC().Format(time.RFC3339) {
		t.Fatalf("source %v, read at %s", l.Source, l.ReadAt)
	}
	if len(l.Quotas) != 1 {
		t.Fatalf("quotas %+v", l.Quotas)
	}
	q := l.Quotas[0]
	if q.Kind != "five_hour" || *q.Percent != 42 || *q.ResetsAt != "2026-12-01T14:00:00Z" || *q.Severity != "ok" ||
		q.Scope != nil || !strings.Contains(string(q.Raw), `"extra":1`) {
		t.Fatalf("quota %+v", q)
	}
	if w.count() != 1 {
		t.Fatalf("reads %d", w.count())
	}
	if got := history(t, h, usage.HistoryArgs{}); len(got.Records) != 0 {
		t.Fatalf("nothing is recorded while recording is off: %+v", got.Records)
	}
}

func TestAReadRunsInTheUsageFolderWithAServicesEnvironment(t *testing.T) {
	w, h := newWorld(t)
	query(t, h)
	if w.dirs[0] != h.Layout.UsageDir() {
		t.Fatalf("working folder %s, want %s", w.dirs[0], h.Layout.UsageDir())
	}
	if w.exes[0] != testExe {
		t.Fatalf("executable %s", w.exes[0])
	}
	found := false
	for _, kv := range w.env[0] {
		found = found || kv == "SERVICE=1"
	}
	if !found {
		t.Fatalf("the read gets the service's environment: %v", w.env[0])
	}
}

func TestAQueryWithinThirtySecondsReusesTheLastReadAndMarksIt(t *testing.T) {
	w, h := newWorld(t)
	query(t, h)
	h.Advance(20 * time.Second)
	l := query(t, h).Logins[0]
	if !l.Reused || *l.ReuseReason != "short" || w.count() != 1 {
		t.Fatalf("reused %v reads %d", l.Reused, w.count())
	}
	if l.ReadAt != at(h, -20*time.Second) {
		t.Fatalf("a reused result keeps its read time: %s", l.ReadAt)
	}
	h.Advance(11 * time.Second)
	if l := query(t, h).Logins[0]; l.Reused || w.count() != 2 {
		t.Fatalf("after thirty seconds a query reads again: %+v reads %d", l, w.count())
	}
}

func TestARateLimitedReadIsReusedButOtherFailuresAreNot(t *testing.T) {
	w, h := newWorld(t)
	w.SetUsage(claudecli.UsageResult{Reason: claudecli.ReasonRateLimited})
	l := query(t, h).Logins[0]
	if l.State != "unknown" || *l.Reason != "rate_limited" {
		t.Fatalf("%+v", l)
	}
	h.Advance(5 * time.Second)
	if l := query(t, h).Logins[0]; !l.Reused || w.count() != 1 {
		t.Fatalf("a rate-limited read is reused: %+v", l)
	}
	w.SetUsage(claudecli.UsageResult{Reason: claudecli.ReasonTimeout})
	h.Advance(time.Minute)
	if l := query(t, h).Logins[0]; *l.Reason != "timeout" || w.count() != 2 {
		t.Fatalf("%+v", l)
	}
	h.Advance(time.Second)
	query(t, h)
	if w.count() != 3 {
		t.Fatalf("a timed-out read is not reused: %d", w.count())
	}
}

func TestAQueryWhileAReadRunsGetsThatReadsResult(t *testing.T) {
	w, h := newWorld(t)
	var got []string
	for i := 0; i < 2; i++ {
		req, _ := newRequest(t, usage.OpUsage)
		h.W.Request(coretest.Terminal(), req, func(r apiResponse) {
			var rep usage.UsageReply
			if err := r.DecodeData(&rep); err != nil {
				t.Error(err)
				return
			}
			got = append(got, rep.Logins[0].ReadAt)
		})
	}
	h.Settle()
	if w.count() != 1 || len(got) != 2 || got[0] != got[1] {
		t.Fatalf("one read answers both: reads %d, answers %v", w.count(), got)
	}
}

func TestASessionsCapIsOffByDefaultSoEveryQueryPastTheReuseReads(t *testing.T) {
	w, h := newWorld(t)
	for i := 0; i < 15; i++ {
		toolQuery(t, h, "entry", "session-a")
		h.Advance(31 * time.Second)
	}
	if w.count() != 15 {
		t.Fatalf("reads %d, want 15", w.count())
	}
}

func TestASessionAtItsCapGetsTheLatestReadingAndAnotherStillReads(t *testing.T) {
	w, h := newWorld(t)
	w.settings(h, "[usage]\nrecord = false\nsession_reads_per_hour = 12\n")
	for i := 0; i < 12; i++ {
		toolQuery(t, h, "entry", "session-a")
		h.Advance(31 * time.Second)
	}
	if w.count() != 12 {
		t.Fatalf("reads %d", w.count())
	}
	w.SetUsage(good(77))
	l := toolQuery(t, h, "entry", "session-a")
	if w.count() != 12 || !strings.Contains(l, "; given again because this session reached the cap") || strings.Contains(l, "This is an earlier reading") || !strings.Contains(l, "42%") {
		t.Fatalf("a session at its cap gets the latest reading marked reused and starts no read (reads %d): %s", w.count(), l)
	}
	if l := toolQuery(t, h, "entry", "session-b"); w.count() != 13 || strings.Contains(l, "given again") || !strings.Contains(l, "77%") {
		t.Fatalf("another session reads (reads %d): %s", w.count(), l)
	}
	// A command is not a session's tool: it is not counted and not capped.
	h.Advance(31 * time.Second)
	query(t, h)
	if w.count() != 14 {
		t.Fatalf("reads %d", w.count())
	}
	// The cap counts the past hour only.
	h.Advance(time.Hour)
	toolQuery(t, h, "entry", "session-a")
	if w.count() != 15 {
		t.Fatalf("an hour later the session reads again: %d", w.count())
	}
}

func TestAUsageIsNotReadForAMissingClaudeAnInvalidLoginOrARenewal(t *testing.T) {
	t.Run("no Claude Code", func(t *testing.T) {
		w := &world{t: t, noExe: true}
		w.claude.FakeClaude = coretest.NewFakeClaude("2.1.350")
		h := coretest.New(t, coretest.Options{Folders: []string{}}, w, usage.New(usage.WithClaude(
			func(core2 coreCore, exe string, env []string) (claudecli.Claude, error) { return &w.claude, nil })))
		l := query(t, h).Logins[0]
		if l.State != "unknown" || *l.Reason != "claude_unavailable" || w.count() != 0 {
			t.Fatalf("%+v reads %d", l, w.count())
		}
	})
	t.Run("invalid login", func(t *testing.T) {
		w, h := newWorld(t)
		w.c.Publish(facts.SetLogin(false))
		h.Settle()
		l := query(t, h).Logins[0]
		if *l.Reason != "login_invalid" || w.count() != 0 {
			t.Fatalf("%+v reads %d", l, w.count())
		}
		w.c.Publish(facts.SetLogin(true))
		h.Settle()
		if l := query(t, h).Logins[0]; l.State != "ok" || w.count() != 1 {
			t.Fatalf("%+v", l)
		}
	})
	t.Run("login that Claude Code reports logged out", func(t *testing.T) {
		w, h := newWorld(t)
		w.SetAuth(claudecli.Auth{LoggedIn: false})
		l := query(t, h).Logins[0]
		if *l.Reason != "login_invalid" || w.count() != 0 {
			t.Fatalf("%+v reads %d", l, w.count())
		}
	})
	t.Run("renewal under way", func(t *testing.T) {
		w, h := newWorld(t)
		release := holdRenewLock(t, h)
		l := query(t, h).Logins[0]
		if *l.Reason != "renewing" || w.count() != 0 {
			t.Fatalf("%+v reads %d", l, w.count())
		}
		release()
		if l := query(t, h).Logins[0]; l.State != "ok" {
			t.Fatalf("%+v", l)
		}
	})
}

func TestAFailureThatClaudeCodeGivesIsNamedByItsReason(t *testing.T) {
	for _, reason := range []string{claudecli.ReasonNotAvailable, claudecli.ReasonStartFailed, claudecli.ReasonUnreadable} {
		w, h := newWorld(t)
		w.SetUsage(claudecli.UsageResult{Reason: reason})
		l := query(t, h).Logins[0]
		if l.State != "unknown" || *l.Reason != reason || len(l.Quotas) != 0 {
			t.Fatalf("%s: %+v", reason, l)
		}
	}
}

func TestAReadWorkerThatEndsInAnErrorIsAFailedRead(t *testing.T) {
	// The claude stand-in cannot be made at all: the read does not start.
	w := &world{t: t}
	w.claude.FakeClaude = coretest.NewFakeClaude("2.1.350")
	h := coretest.New(t, coretest.Options{Folders: []string{}}, w, usage.New(usage.WithClaude(
		func(coreCore, string, []string) (claudecli.Claude, error) { return nil, errCannotStart })))
	l := query(t, h).Logins[0]
	if *l.Reason != "claude_unavailable" {
		t.Fatalf("%+v", l)
	}
}

func TestAQueryThatJoinsARunningReadAtItsCapGetsItMarkedReused(t *testing.T) {
	w, h := newWorld(t)
	w.settings(h, "[usage]\nrecord = false\nsession_reads_per_hour = 1\n")
	toolQuery(t, h, "entry", "session-a") // session-a's one read
	h.Advance(time.Minute)
	got := map[string]string{}
	for _, session := range []string{"session-b", "session-a"} {
		req, _ := newRequest(t, usage.OpUsage)
		h.W.Request(coretest.ToolOf("entry", session), toolRequest(t, req), func(r apiResponse) {
			var text string
			if err := r.DecodeData(&text); err != nil {
				t.Error(err)
				return
			}
			got[session] = text
		})
	}
	h.Settle()
	if w.count() != 2 || strings.Contains(got["session-b"], "earlier reading") || !strings.Contains(got["session-a"], "reached the cap") {
		t.Fatalf("reads %d, answers %+v", w.count(), got)
	}
}

func TestAReadSaysWhenItStartsAndEndsSoALoginRenewalCanWaitForIt(t *testing.T) {
	w, h := newWorld(t)
	query(t, h)
	if len(w.reads) != 2 || !w.reads[0] || w.reads[1] {
		t.Fatalf("notifications %v, want a start then an end", w.reads)
	}
}

// A read and a login renewal do not run together, whichever process the renewal is in.
func TestNoReadBeginsDuringALoginRenewal(t *testing.T) {
	w, h := newWorld(t)
	w.jobs.Set(jobs.LoginRenewal, true)
	h.Settle()
	if l := query(t, h).Logins[0]; w.count() != 0 || l.Reason == nil || *l.Reason != "renewing" {
		t.Errorf("%d reads, %+v", w.count(), l)
	}
	w.jobs.Set(jobs.LoginRenewal, false)
	w.jobs.Set(jobs.Backup, true)
	h.Settle()
	if query(t, h); w.count() != 1 {
		t.Errorf("%d reads beside a backup", w.count())
	}
}

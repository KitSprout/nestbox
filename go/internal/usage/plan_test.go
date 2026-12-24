package usage_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"nestbox/internal/claudecli"
	"nestbox/internal/core"
	"nestbox/internal/core/reportdoc"
	"nestbox/internal/coretest"
	"nestbox/internal/usage"
)

// onPlan is a good reading at the percent, on the plan; "" is a reading that
// does not say it.
func onPlan(pct float64, plan string) claudecli.UsageResult {
	r := good(pct)
	r.Plan = plan
	return r
}

func planOf(p *string) string {
	if p == nil {
		return "null"
	}
	return *p
}

func TestEachReadingKeepsThePlanItWasMadeOn(t *testing.T) {
	w, h := newWorld(t)
	w.SetUsage(onPlan(10, "Claude Max"))
	w.record(h, "10m")
	w.SetUsage(onPlan(3, "Claude Ultra"))
	h.Advance(10 * time.Minute)
	w.SetUsage(onPlan(4, ""))
	h.Advance(10 * time.Minute)
	if p := planOf(query(t, h).Logins[0].Plan); p != "null" {
		t.Fatalf("a reading that does not say it: %s", p)
	}
	h.Restart()
	var got []string
	for _, r := range history(t, h, usage.HistoryArgs{}).Records {
		got = append(got, planOf(r.Plan))
	}
	if strings.Join(got, ",") != "null,Claude Ultra,Claude Max" {
		t.Fatalf("the plans, newest first: %v", got)
	}
}

func TestOneWholeAnswerADayIsKeptForEachAccount(t *testing.T) {
	noon := time.Date(2026, 12, 1, 12, 0, 0, 0, time.Local)
	w, h := newWorldOn(t, "[usage]\nrecord = false\n", coretest.Options{Start: noon})
	answer := func(n string) claudecli.UsageResult {
		r := good(42)
		r.Answer = json.RawMessage(`{"n":` + n + `}`)
		return r
	}
	w.SetUsage(claudecli.UsageResult{Reason: claudecli.ReasonTimeout}) // no answer: the next one is the day's
	w.record(h, "1h")
	w.SetUsage(answer("1"))
	h.Advance(time.Hour)
	w.SetUsage(answer("2"))
	h.Advance(time.Hour)
	w.SetAuth(claudecli.Auth{LoggedIn: true, Method: claudecli.MethodClaudeAI, EmailHash: "ffffffff00000000"})
	w.SetUsage(answer("3"))
	h.Advance(time.Hour)
	h.Restart()
	w.SetUsage(answer("4"))
	h.Advance(time.Hour) // four in the afternoon
	w.SetUsage(answer("5"))
	h.Advance(8 * time.Hour) // midnight: another day
	h.Advance(2 * time.Hour)
	var got []string
	for _, r := range history(t, h, usage.HistoryArgs{}).Records {
		if string(r.Answer) != "null" {
			got = append(got, string(r.Answer))
		}
	}
	if strings.Join(got, " ") != `{"n":5} {"n":3} {"n":1}` {
		t.Fatalf("the answers, newest first: %v", got)
	}
	// The text a session gets does not carry it, nor does the usage query.
	if text := toolText(t, h, "entry", "session-a", usage.OpHistory, nil); strings.Contains(text, `"n"`) {
		t.Fatalf("a session's text has it:\n%s", text)
	}
}

func TestAReportHasThePlanOfEachReadingAndEachLoginsNewest(t *testing.T) {
	w, h := newWorld(t)
	begin := h.Clock.Now()
	w.SetUsage(onPlan(42, "Claude Max"))
	w.record(h, "10m")
	for _, plan := range []string{"", "Claude Max", "Claude Ultra", "Claude Ultra", ""} {
		w.SetUsage(onPlan(42, plan))
		h.Advance(10 * time.Minute)
	}
	p := core.ReportParts(w.c, reportdoc.Period{Since: begin, Until: h.Clock.Now()})
	var got []string
	for _, r := range p.Usage.Rows {
		got = append(got, r.ReadAt[11:16]+" "+planOf(r.Plan))
	}
	// A plan that one reading does not say is no difference; another is.
	if strings.Join(got, ", ") != "09:00 Claude Max, 09:30 Claude Ultra, 09:50 null" {
		t.Fatalf("the readings: %v", got)
	}
	if p.Plans["01234567"] != "Claude Ultra" || len(p.Plans) != 1 {
		t.Fatalf("the logins' plans: %v", p.Plans)
	}
}

func TestAPlanSaidAfterOneThatWasNotIsWhatTheNextIsComparedWith(t *testing.T) {
	w, h := newWorld(t)
	begin := h.Clock.Now()
	w.SetUsage(onPlan(42, ""))
	w.record(h, "10m")
	for _, plan := range []string{"Claude Max", "Claude Ultra", "Claude Ultra"} {
		w.SetUsage(onPlan(42, plan))
		h.Advance(10 * time.Minute)
	}
	rows := core.ReportParts(w.c, reportdoc.Period{Since: begin, Until: h.Clock.Now()}).Usage.Rows
	if len(rows) != 3 || planOf(rows[1].Plan) != "Claude Ultra" || rows[1].ReadAt[11:16] != "09:20" {
		t.Fatalf("the change is lost: %+v", rows)
	}
}

func TestAPlanChangedRightAfterAReadingThatDoesNotSayItIsInTheReport(t *testing.T) {
	w, h := newWorld(t)
	begin := h.Clock.Now()
	w.SetUsage(onPlan(42, "Claude Max"))
	w.record(h, "10m")
	for _, plan := range []string{"", "Claude Ultra", "Claude Ultra", "Claude Ultra"} {
		w.SetUsage(onPlan(42, plan))
		h.Advance(10 * time.Minute)
	}
	var got []string
	for _, r := range core.ReportParts(w.c, reportdoc.Period{Since: begin.Add(11 * time.Minute), Until: h.Clock.Now()}).Usage.Rows {
		got = append(got, r.ReadAt[11:16]+" "+planOf(r.Plan))
	}
	if strings.Join(got, ", ") != "09:10 null, 09:20 Claude Ultra, 09:40 Claude Ultra" {
		t.Fatalf("the readings: %v", got)
	}
}

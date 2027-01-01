package usage

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"nestbox/internal/claudecli"
	"nestbox/internal/claudetext"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/textfmt"
)

// quotaIn is a quota as Claude Code's row gives it.
func quotaIn(raw string) claudetext.Quota {
	var r struct {
		Kind     string
		Percent  *float64
		Severity string
		ResetsAt *time.Time `json:"resets_at"`
	}
	if err := json.Unmarshal([]byte(raw), &r); err != nil {
		panic(err)
	}
	return claudetext.Quota{Kind: r.Kind, Percent: r.Percent, Severity: r.Severity, ResetsAt: r.ResetsAt, Raw: json.RawMessage(raw)}
}

// A value that Claude Code stops giving stays in the form, null and named; one that it
// says there is none of is null alone; no text shows a zero for either.
func TestAValueThatClaudeCodeDoesNotGiveIsUnknownAndOneThereIsNoneOfIsNone(t *testing.T) {
	d := decl.New(Name)
	New().Declare(d)
	for _, c := range []struct{ raw, notRead, row, figures string }{
		{`{"kind":"session","percent":0,"resets_at":"2026-12-01T14:00:00Z","severity":"normal","scope":null}`, `[]`,
			"Current session  0%  2026-12-01 14:00", "Current session 0%"},
		{`{"kind":"session","percent":92.5,"resets_at":null,"severity":"warning","scope":null}`, `[]`,
			"Current session  92.5% warning  -", "Current session 92.5% warning"},
		{`{"kind":"session","percent":null,"resets_at":null,"severity":null,"scope":null}`, `["percent"]`,
			"Current session  unknown  -", "Current session unknown"},
		{`{"kind":"session","scope":null}`, `["percent","resets_at","severity"]`,
			"Current session  unknown  unknown", "Current session unknown"},
		{`{"kind":"weekly_all","percent":4,"resets_at":null,"severity":"over_limit"}`, `["scope"]`,
			"Current week (all models)  4% over limit  -", "Current week (all models) 4% over limit"},
	} {
		r := reading{UsageResult: claudecli.UsageResult{OK: true, ReadAt: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC),
			Quotas: []claudetext.Quota{quotaIn(c.raw)}}, Login: "default"}
		l := loginOut(r, "")
		reply, err := json.Marshal(HistoryReply{Total: 1, Records: []Record{{ID: 1, LoginOut: l}}})
		if err != nil {
			t.Fatal(err)
		}
		var got struct{ Rows []map[string]json.RawMessage }
		if err := json.Unmarshal(coretest.AnswerOf(t, d, "usage history", string(reply)), &got); err != nil {
			t.Fatal(err)
		}
		var quotas []map[string]json.RawMessage
		if err := json.Unmarshal(got.Rows[0]["quotas"], &quotas); err != nil {
			t.Fatal(err)
		}
		if n := string(quotas[0]["not_read"]); n != c.notRead {
			t.Errorf("%s: not_read is %s, want %s", c.raw, n, c.notRead)
		}
		if f := figuresCell(got.Rows[0]); f != c.figures {
			t.Errorf("%s: the history says %q, want %q", c.raw, f, c.figures)
		}
		var b strings.Builder
		writeUsage(textfmt.New(&b, textfmt.Plain, 0), []LoginOut{l}, time.UTC)
		if lines := strings.Split(b.String(), "\n"); lines[1] != c.row {
			t.Errorf("%s: the usage says %q, want %q", c.raw, lines[1], c.row)
		}
	}
}

// What a text shows is made of the public answer: read back from it, a reading is the
// one that was answered.
func TestAReadingComesBackWholeFromItsAnswer(t *testing.T) {
	d := decl.New(Name)
	New().Declare(d)
	l := loginOut(reading{UsageResult: claudecli.UsageResult{Reason: "timeout", ReadAt: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)},
		Login: "default", Account: "0123456789abcdef"}, reuseCap)
	reply, err := json.Marshal(UsageReply{Logins: []LoginOut{l}})
	if err != nil {
		t.Fatal(err)
	}
	answer := coretest.AnswerOf(t, d, "usage", string(reply))
	if s := string(answer); !strings.Contains(s, `"state":"unknown","reason":"timeout"`) || !strings.Contains(s, `"account":"01234567"`) || !strings.Contains(s, `"not_read":["state"]`) {
		t.Errorf("%s", s)
	}
	var back UsageReply
	if err := decl.ReadAnswer(answer, &back); err != nil || !reflect.DeepEqual(back.Logins, []LoginOut{l}) {
		t.Errorf("%v: %+v, want %+v", err, back.Logins, l)
	}
}

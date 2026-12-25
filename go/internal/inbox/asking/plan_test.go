package asking

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/claudecli"
	"nestbox/internal/core"
)

var t0 = time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)

// talkOf is an open, idle session whose user last spoke hours ago.
func talkOf(id string, hours int, tokens int64) core.Talk {
	return core.Talk{ID: id, LocalID: "l-" + id, Open: true, Idle: true, Said: t0.Add(-time.Duration(hours) * time.Hour),
		Started: t0.Add(-100 * time.Hour), Signalled: t0.Add(-time.Duration(hours) * time.Hour), Tokens: tokens}
}

// host is a plan's world with every given session idle in Claude Code's own
// records, the setting at 12 hours.
func host(sessions ...string) world {
	w := world{now: t0, after: 12 * time.Hour, retry: retry, open: map[string]claudecli.OpenSession{}, takes: func(string, string) bool { return true }}
	for _, s := range sessions {
		w.open["l-"+s] = claudecli.OpenSession{ID: "l-" + s, Status: claudecli.SessionIdle, Socket: "/s/" + s}
	}
	return w
}

func to(id string, sessions ...string) Message {
	m := Message{ID: id}
	for _, s := range sessions {
		m.Takers = append(m.Takers, Taker{Session: s})
	}
	return m
}

func TestAQuestionIsDueOnceTheUserHasBeenSilentForTheSetTime(t *testing.T) {
	for _, c := range []struct {
		name  string
		f     folderPlan
		asked bool
		look  time.Time
	}{
		{"silent long enough", folderPlan{messages: []Message{to("m", "a")}, talks: []core.Talk{talkOf("a", 13, 0)}}, true, time.Time{}},
		{"silent for exactly the time", folderPlan{messages: []Message{to("m", "a")}, talks: []core.Talk{talkOf("a", 12, 0)}}, true, time.Time{}},
		{"not yet", folderPlan{messages: []Message{to("m", "a")}, talks: []core.Talk{talkOf("a", 10, 0)}}, false, t0.Add(2 * time.Hour)},
		{"the user spoke in another session of the folder", folderPlan{messages: []Message{to("m", "a")},
			talks: []core.Talk{talkOf("a", 13, 0), talkOf("b", 1, 0)}}, false, t0.Add(11 * time.Hour)},
		{"for one session only its own words count", folderPlan{messages: []Message{{ID: "m", Session: "a", Takers: []Taker{{Session: "a"}}}},
			talks: []core.Talk{talkOf("a", 13, 0), talkOf("b", 1, 0)}}, true, time.Time{}},
		{"held back until a time of day", folderPlan{messages: []Message{{ID: "m", Takers: []Taker{{Session: "a", From: t0.Add(time.Hour)}}}},
			talks: []core.Talk{talkOf("a", 13, 0)}}, false, t0.Add(time.Hour)},
		{"no session takes it", folderPlan{messages: []Message{to("m")}, talks: []core.Talk{talkOf("a", 13, 0)}}, false, time.Time{}},
		{"no session open", folderPlan{messages: []Message{to("m", "a")}, talks: []core.Talk{{ID: "a", LocalID: "l-a", Said: t0.Add(-13 * time.Hour)}}}, false, time.Time{}},
	} {
		q, look, needs := host("a", "b").plan(c.f)
		if (q != nil) != c.asked || !look.Equal(c.look) || needs {
			t.Errorf("%s: %+v, look %v, needs %v; want asked %v, look %v", c.name, q, look, needs, c.asked, c.look)
		}
	}
}

func TestWithoutAWordOfTheUsersTheNewestPromptCountsElseTheFirstStart(t *testing.T) {
	bare := func(id string, prompted, started time.Duration) core.Talk {
		tk := core.Talk{ID: id, LocalID: "l-" + id, Open: true, Idle: true, Started: t0.Add(-started)}
		if prompted > 0 {
			tk.Prompted = t0.Add(-prompted)
		}
		return tk
	}
	for _, c := range []struct {
		name  string
		talks []core.Talk
		want  time.Duration
	}{
		{"a prompt", []core.Talk{bare("a", 3*time.Hour, 50*time.Hour), bare("b", 5*time.Hour, 60*time.Hour)}, 3 * time.Hour},
		{"starts alone", []core.Talk{bare("a", 0, time.Hour), bare("b", 0, 30*time.Hour)}, 30 * time.Hour},
		{"one word is recorded", []core.Talk{bare("a", time.Hour, time.Hour), talkOf("b", 20, 0)}, 20 * time.Hour},
	} {
		if got := t0.Sub(folderPlan{talks: c.talks}.said("")); got != c.want {
			t.Errorf("%s: silent for %v, want %v", c.name, got, c.want)
		}
	}
}

func TestTheSessionAskedIsAnIdleOneTheMessageComesInto(t *testing.T) {
	a, b, c := talkOf("a", 13, 50_000), talkOf("b", 14, 20_000), talkOf("c", 15, 0)
	own := Message{ID: "m", Takers: []Taker{{Session: "a", Own: true}, {Session: "b"}, {Session: "c"}}}
	change := func(tk core.Talk, f func(*core.Talk)) core.Talk { f(&tk); return tk }
	for _, x := range []struct {
		name  string
		w     world
		m     Message
		talks []core.Talk
		want  string // "" asked nowhere
		look  time.Time
	}{
		{"the smallest context", host("a", "b", "c"), to("m", "a", "b"), []core.Talk{a, b}, "b", time.Time{}},
		{"a never-used one first", host("a", "b", "c"), to("m", "a", "b", "c"), []core.Talk{a, b, c}, "c", time.Time{}},
		{"one that subscribes itself before it", host("a", "b", "c"), own, []core.Talk{a, b, c}, "a", time.Time{}},
		{"that one busy", host("b", "c"), own, []core.Talk{a, b, c}, "c", time.Time{}},
		{"only one takes it, and that is busy", host("b"), to("m", "a"), []core.Talk{a, b}, "", t0.Add(time.Minute)},
		{"idle for Claude Code but not for nestbox", host("a"), to("m", "a"), []core.Talk{change(a, func(t *core.Talk) { t.Idle = false })}, "", t0.Add(time.Minute)},
		{"the line not let in", world{now: t0, after: 12 * time.Hour, retry: retry, open: host("a").open, takes: func(_, mode string) bool { return mode != "bypassPermissions" }},
			to("m", "a"), []core.Talk{change(a, func(t *core.Talk) { t.Mode = "bypassPermissions" })}, "", time.Time{}},
		{"held back there, due in the other", host("a", "b"), Message{ID: "m", Takers: []Taker{{Session: "b", From: t0.Add(time.Hour)}, {Session: "a"}}},
			[]core.Talk{a, b}, "a", time.Time{}},
	} {
		q, look, _ := x.w.plan(folderPlan{messages: []Message{x.m}, talks: x.talks})
		got := ""
		if q != nil {
			got = q.session
		}
		if got != x.want || !look.Equal(x.look) {
			t.Errorf("%s: asked %q, look %v; want %q, %v", x.name, got, look, x.want, x.look)
		}
	}
}

func TestTheRecordsOfTheSessionsAreReadOnlyWhenSomethingIsDue(t *testing.T) {
	w := host()
	w.open = nil
	if _, _, needs := w.plan(folderPlan{messages: []Message{to("m", "a")}, talks: []core.Talk{talkOf("a", 10, 0)}}); needs {
		t.Error("read before the time")
	}
	if _, _, needs := w.plan(folderPlan{messages: []Message{to("m", "a")}, talks: []core.Talk{talkOf("a", 13, 0)}}); !needs {
		t.Error("not read when due")
	}
}

func TestOneQuestionStandsForAFolderUntilItIsAnsweredOrLost(t *testing.T) {
	ago := func(h int) time.Time { return t0.Add(-time.Duration(h) * time.Hour) }
	gone := func(end time.Time, archived bool) core.Talk {
		return core.Talk{ID: "b", LocalID: "l-b", Said: ago(30), Signalled: end, Ended: end, Archived: archived}
	}
	asleep := talkOf("b", 30, 0)
	asleep.Idle = false // the sessions module takes a resumed session for waiting
	resumed := talkOf("b", 30, 0)
	resumed.Signalled = t0.Add(-10 * time.Second)
	standing := host("a")
	standing.open["l-b"] = claudecli.OpenSession{ID: "l-b", Status: "waiting", Socket: "/s/b"}
	for _, c := range []struct {
		name  string
		w     world
		rows  []row
		b     core.Talk
		asked bool
		look  time.Time
	}{
		{"its line just sent", host("a", "b"), []row{{"m1", "b", ago(1), stageSent}}, talkOf("b", 30, 0), false, t0.Add(11 * time.Hour)},
		{"no box, the time not over", host("a", "b"), []row{{"m1", "b", ago(11), stageSent}}, talkOf("b", 30, 0), false, t0.Add(time.Hour)},
		{"no box, the time over", host("a", "b"), []row{{"m1", "b", ago(12), stageSent}}, talkOf("b", 30, 0), true, time.Time{}},
		{"its box stands", standing, []row{{"m1", "b", ago(20), stageShown}}, talkOf("b", 30, 0), false, t0.Add(time.Hour)},
		{"its box is shown no more", host("a", "b"), []row{{"m1", "b", ago(20), stageShown}}, asleep, true, time.Time{}},
		{"its session resumed a moment ago", host("a", "b"), []row{{"m1", "b", ago(20), stageShown}}, resumed, false, t0.Add(time.Minute)},
		{"its service stopped a while ago", host("a"), []row{{"m1", "b", ago(20), stageShown}}, gone(ago(1), false), false, t0.Add(3 * time.Hour)},
		{"its session can no longer be resumed", host("a"), []row{{"m1", "b", ago(20), stageShown}}, gone(ago(4), false), true, time.Time{}},
		{"its session archived", host("a"), []row{{"m1", "b", ago(20), stageShown}}, gone(ago(1), true), true, time.Time{}},
		{"answered", host("a", "b"), []row{{"m1", "b", ago(1), stageAnswered}}, talkOf("b", 30, 0), true, time.Time{}},
		{"every message answered", host("a", "b"), []row{{"m1", "b", ago(1), stageAnswered}, {"m2", "a", ago(20), stageAnswered}}, talkOf("b", 30, 0), false, time.Time{}},
	} {
		f := folderPlan{messages: []Message{to("m1", "a", "b"), to("m2", "a", "b")}, talks: []core.Talk{talkOf("a", 30, 0), c.b}, rows: c.rows}
		q, look, _ := c.w.plan(f)
		if (q != nil) != c.asked || !look.Equal(c.look) {
			t.Errorf("%s: %+v, look %v; want asked %v, look %v", c.name, q, look, c.asked, c.look)
		}
		if q != nil && !slices.Equal(q.messages, []string{"m1", "m2"}) {
			t.Errorf("%s: it names %v, want every message an answer brings in", c.name, q.messages)
		}
	}
}

func TestOnlyTheChosenAnswerBringsTheMessagesIn(t *testing.T) {
	answer := func(tool, a string) json.RawMessage {
		b, _ := json.Marshal(map[string]any{"tool_name": tool, "tool_response": map[string]any{
			"questions": []any{map[string]any{"question": "q", "options": []any{map[string]string{"label": "Bring it in"}, map[string]string{"label": "Later"}}}},
			"answers":   map[string]string{"q": a}}})
		return b
	}
	for a, want := range map[string]bool{"Bring it in": true, "Later": false, "[No preference]": false, "Bring it in tomorrow": false} {
		if got := Brings(answer("AskUserQuestion", a)); got != want {
			t.Errorf("%q: %v", a, got)
		}
	}
	if Brings(answer("Bash", "Bring it in")) || Brings(json.RawMessage(`[]`)) {
		t.Error("another tool's response counts")
	}
}

func TestTheTextNamesWhatWaitsAndHowLongTheUserWasSilent(t *testing.T) {
	got := askText("web", 1, "docs", 47*time.Hour)
	if !strings.Contains(got, `"web: 1 message waiting, from docs. No conversation here for 47 hours. Bring it in now?"`) {
		t.Error(got)
	}
	if got := askText("web", 2, "docs", 47*time.Hour); !strings.Contains(got, `2 messages waiting, from docs. No conversation here for 47 hours. Bring them in now?"`) {
		t.Error(got)
	}
	for d, want := range map[time.Duration]string{time.Hour: "1 hour", 13*time.Hour + 59*time.Minute: "13 hours", 48 * time.Hour: "2 days", 80 * time.Hour: "3 days"} {
		if s := Span(d); s != want {
			t.Errorf("%v: %q", d, s)
		}
	}
}

func TestTheSessionOfALostBoxIsAskedAgainItself(t *testing.T) {
	b := talkOf("b", 30, 0)
	b.Idle = false
	f := folderPlan{messages: []Message{to("m", "b")}, talks: []core.Talk{b}, rows: []row{{"m", "b", t0.Add(-20 * time.Hour), stageShown}}}
	if q, _, _ := host("b").plan(f); q == nil || q.session != "b" {
		t.Fatalf("%+v", q)
	}
}

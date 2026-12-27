package asking

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/claudetext"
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
	w := world{now: t0, on: true, after: 12 * time.Hour, wait: 5 * time.Minute, retry: retry, open: map[string]claudetext.OpenSession{}, takes: func(string, string) bool { return true }}
	for _, s := range sessions {
		w.open["l-"+s] = claudetext.OpenSession{ID: "l-" + s, Status: claudetext.SessionIdle, Socket: "/s/" + s}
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
		{"the line not let in", world{now: t0, on: true, after: 12 * time.Hour, retry: retry, open: host("a").open, takes: func(_, mode string) bool { return mode != "bypassPermissions" }},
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
	standing.open["l-b"] = claudetext.OpenSession{ID: "l-b", Status: "waiting", Socket: "/s/b"}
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

// auto is a message an item with when auto lets in at from.
func auto(id string, from time.Time, sessions ...string) Message {
	m := Message{ID: id}
	for _, s := range sessions {
		m.Takers = append(m.Takers, Taker{Session: s, Auto: from})
	}
	return m
}

func TestAnAutomaticTurnStartsInAnIdleSessionOnceTheUserHasBeenSilentForTheWait(t *testing.T) {
	minutes := func(id string, n int) core.Talk {
		tk := talkOf(id, 0, 0)
		tk.Said = t0.Add(-time.Duration(n) * time.Minute)
		return tk
	}
	busy := minutes("a", 10)
	busy.Idle = false
	closed := minutes("a", 10)
	closed.Open = false
	for _, c := range []struct {
		name    string
		f       folderPlan
		session string
		look    time.Time
	}{
		{"silent for 10 minutes", folderPlan{messages: []Message{auto("m", t0, "a")}, talks: []core.Talk{minutes("a", 10)}}, "a", time.Time{}},
		{"spoke 2 minutes ago", folderPlan{messages: []Message{auto("m", t0, "a")}, talks: []core.Talk{minutes("a", 2)}}, "", t0.Add(3 * time.Minute)},
		{"spoke in another session of the folder", folderPlan{messages: []Message{auto("m", t0, "a")},
			talks: []core.Talk{minutes("a", 10), minutes("b", 1)}}, "", t0.Add(4 * time.Minute)},
		{"busy: after its turn", folderPlan{messages: []Message{auto("m", t0, "a")}, talks: []core.Talk{busy}}, "", t0.Add(retry)},
		{"no session open: the next turn", folderPlan{messages: []Message{auto("m", t0, "a")}, talks: []core.Talk{closed}}, "", time.Time{}},
		{"gathered until the half hour", folderPlan{messages: []Message{auto("m", t0.Add(25*time.Minute), "a")},
			talks: []core.Talk{minutes("a", 10)}}, "", t0.Add(25 * time.Minute)},
		{"a reply starts nothing", folderPlan{messages: []Message{{ID: "m", Quiet: true, Takers: []Taker{{Session: "a", Auto: t0}}}},
			talks: []core.Talk{minutes("a", 10)}}, "", time.Time{}},
		{"an item at the next turn only starts nothing", folderPlan{messages: []Message{to("m", "a")},
			talks: []core.Talk{minutes("a", 10)}}, "", time.Time{}},
	} {
		d, look, needs := host("a", "b").automatic(c.f, runs{})
		got := ""
		if d != nil {
			got = d.session
		}
		if got != c.session || !look.Equal(c.look) || needs {
			t.Errorf("%s: %q, look %v, needs %v; want %q, look %v", c.name, got, look, needs, c.session, c.look)
		}
	}
}

func TestAnAutomaticTurnBringsInAllThatWaitsButRepliesAndRunsOneAtATimeTwentyAnHour(t *testing.T) {
	f := folderPlan{messages: []Message{auto("m1", t0, "a"), to("m2", "a"), {ID: "m3", Quiet: true, Takers: []Taker{{Session: "a"}}}},
		talks: []core.Talk{talkOf("a", 1, 0)}}
	d, _, _ := host("a").automatic(f, runs{})
	if d == nil || !slices.Equal(d.messages, []string{"m1", "m2"}) || d.socket != "/s/a" {
		t.Fatalf("%+v", d)
	}
	if d, look, _ := host("a").automatic(f, runs{busy: true, until: t0.Add(time.Hour)}); d != nil || !look.Equal(t0.Add(time.Hour)) {
		t.Errorf("while one runs: %+v, look %v", d, look)
	}
	var started []time.Time
	for i := range TurnsPerHour {
		started = append(started, t0.Add(-59*time.Minute+time.Duration(i)*time.Minute))
	}
	if d, look, _ := host("a").automatic(f, runs{started: started}); d != nil || !look.Equal(t0.Add(time.Minute)) {
		t.Errorf("twenty in the hour: %+v, look %v", d, look)
	}
	if until := Limited(started, t0); !until.Equal(t0.Add(time.Minute)) {
		t.Errorf("limited until %v", until)
	}
	if d, _, _ := host("a").automatic(f, runs{started: started[1:]}); d == nil {
		t.Error("nineteen in the hour: none started")
	}
	if d, _, _ := host("a").automatic(f, runs{started: started}); d != nil {
		t.Error("past the limit one started")
	}
}

func TestAskFirstAsksAtOnceWhateverTheSettingButNotAboutAReply(t *testing.T) {
	w := host("a")
	w.on = false
	spoke := talkOf("a", 0, 0)
	spoke.Said = t0.Add(-time.Minute)
	ask := Message{ID: "m", Takers: []Taker{{Session: "a", Ask: t0}}}
	if q, _, _ := w.plan(folderPlan{messages: []Message{ask}, talks: []core.Talk{spoke}}); q == nil || q.session != "a" {
		t.Errorf("not asked: %+v", q)
	}
	later := Message{ID: "m", Takers: []Taker{{Session: "a", Ask: t0.Add(30 * time.Minute)}}}
	if q, look, _ := w.plan(folderPlan{messages: []Message{later}, talks: []core.Talk{spoke}}); q != nil || !look.Equal(t0.Add(30*time.Minute)) {
		t.Errorf("gathered: %+v, look %v", q, look)
	}
	quiet := Message{ID: "m", Quiet: true, Takers: []Taker{{Session: "a", Ask: t0}}}
	if q, look, _ := w.plan(folderPlan{messages: []Message{quiet}, talks: []core.Talk{spoke}}); q != nil || !look.IsZero() {
		t.Errorf("a reply asked about: %+v, look %v", q, look)
	}
	if q, _, _ := w.plan(folderPlan{messages: []Message{to("m", "a")}, talks: []core.Talk{talkOf("a", 13, 0)}}); q != nil {
		t.Error("asked by the silence with the setting off")
	}
	if _, ok := w.due(folderPlan{messages: []Message{ask}, talks: []core.Talk{spoke}}, "a"); !ok {
		t.Error("the turn of the question finds nothing due")
	}
	if got := Span(12 * time.Minute); got != "12 minutes" {
		t.Errorf("span %q", got)
	}
}

func TestAnAutomaticTurnWaitsForWorkAnywhereInTheFolder(t *testing.T) {
	quiet := talkOf("a", 1, 0)
	// A message to a alone, the user typing in b a minute ago.
	typing := talkOf("b", 0, 0)
	typing.Said = t0.Add(-time.Minute)
	toA := Message{ID: "m", Session: "a", Takers: []Taker{{Session: "a", Auto: t0}}}
	if d, look, _ := host("a", "b").automatic(folderPlan{messages: []Message{toA}, talks: []core.Talk{quiet, typing}}, runs{}); d != nil ||
		!look.Equal(t0.Add(4*time.Minute)) {
		t.Errorf("the user works in another session: %+v, look %v", d, look)
	}
	// A session opened a minute ago, after an hour's silence, before a word.
	opened := core.Talk{ID: "b", LocalID: "l-b", Open: true, Idle: true, Started: t0.Add(-time.Minute)}
	if d, look, _ := host("a", "b").automatic(folderPlan{messages: []Message{auto("m", t0, "a", "b")}, talks: []core.Talk{quiet, opened}}, runs{}); d != nil ||
		!look.Equal(t0.Add(4*time.Minute)) {
		t.Errorf("a session just opened: %+v, look %v", d, look)
	}
}

func TestTheWaitingNoticeDoesNotAskAboutAMessageThatComesInByItself(t *testing.T) {
	w := host("a")
	// Silent for 13 hours with the setting at 12: a message at the next turn is
	// asked about, one set to come in by itself is not, whether it still gathers
	// or is due.
	silent := []core.Talk{talkOf("a", 13, 0)}
	for _, c := range []struct {
		name string
		m    Message
	}{
		{"still gathering", auto("m", t0.Add(time.Hour), "a")},
		{"due", auto("m", t0, "a")},
	} {
		if q, look, _ := w.plan(folderPlan{messages: []Message{c.m}, talks: silent}); q != nil || !look.IsZero() {
			t.Errorf("%s: asked %+v, look %v", c.name, q, look)
		}
		if _, ok := w.due(folderPlan{messages: []Message{c.m}, talks: silent}, "a"); ok {
			t.Errorf("%s: the turn of the question finds it due", c.name)
		}
	}
	if q, _, _ := w.plan(folderPlan{messages: []Message{to("m", "a")}, talks: silent}); q == nil {
		t.Error("a message at the next turn is not asked about")
	}
	both := Message{ID: "m", Takers: []Taker{{Session: "a", Auto: t0.Add(time.Hour), Ask: t0}}}
	if q, _, _ := w.plan(folderPlan{messages: []Message{both}, talks: silent}); q == nil {
		t.Error("an item that asks first no longer asks")
	}
	// A reply starts no turn of its own, so it is asked about as in any folder.
	reply := auto("m", t0, "a")
	reply.Quiet = true
	if q, _, _ := w.plan(folderPlan{messages: []Message{reply}, talks: silent}); q == nil {
		t.Error("a reply that no turn of its own brings in is not asked about")
	}
}

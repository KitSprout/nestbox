package hook

import (
	"encoding/json"
	"strings"
	"testing"

	"nestbox/internal/api"
	"nestbox/internal/clocktest"
	"nestbox/internal/coretest"
	"nestbox/internal/logx"
)

// noticing answers as a warden with a notice, whose signals say that there can be one.
func noticing(text string) func(api.Request) (api.Response, bool) {
	return func(req api.Request) (api.Response, bool) {
		switch req.Op {
		case OpSignal:
			return api.Response{V: 1, OK: true, Data: json.RawMessage(`{"tells":true}`)}, true
		case OpNotice:
			r, _ := api.Reply(map[string]string{"text": text})
			return r, true
		}
		return api.Response{V: 1, OK: true}, true
	}
}

func ops(reqs <-chan api.Request) string {
	var got []string
	for len(reqs) > 0 {
		got = append(got, (<-reqs).Op)
	}
	return strings.Join(got, ",")
}

func piece(delta string, final bool) string {
	b, _ := json.Marshal(map[string]any{"session_id": "s", "message_id": "m", "index": 0, "delta": delta, "final": final})
	return string(b)
}

func TestTheEndOfATurnShowsTheNoticeAndReportsIt(t *testing.T) {
	const text = "Nestbox inbox: 1 unclaimed\nkim: a \"b\" <c>"
	for _, c := range []struct {
		event, text, want, ops string
	}{
		{"Stop", text, text, OpSignal + "," + OpNotice + "," + OpDelivered},
		{"Stop", "", "", OpSignal + "," + OpNotice},
		{"StopFailure", text, "", OpSignal},
	} {
		lay := coretest.TempLayout(t)
		reqs := fakeWarden(t, lay, noticing(c.text))
		r := runHook(t, lay, clocktest.New(t0), c.event, stopInput)
		var out map[string]string
		if c.want != "" {
			if err := json.Unmarshal([]byte(r.stdout), &out); err != nil || len(out) != 1 {
				t.Fatalf("%s: stdout %q: %v", c.event, r.stdout, err)
			}
		} else if r.stdout != "" {
			t.Fatalf("%s: stdout %q", c.event, r.stdout)
		}
		if got := ops(reqs); r.code != 0 || out["systemMessage"] != c.want || got != c.ops {
			t.Errorf("%s: exit %d, %q, requests %s", c.event, r.code, out["systemMessage"], got)
		}
	}
}

// The text of the answer goes back as it came, to the byte, with the notice below it.
func TestANoticeStandsBelowAnAnswerThatStaysAsItWas(t *testing.T) {
	const below = "> **Nestbox inbox**: 1 unclaimed (kim) <&>"
	for name, raw := range map[string]string{
		"words":            `"Done.\n\n- a\n- b"`,
		"escapes":          `"\u4f60 \ud83d\ude00 \/ \" \\ \u2028 <b>&amp; \u0000"`,
		"half a character": `"cut here \ud83d"`,
		"no character":     "\"\xff\xfe\"",
		"empty":            `""`,
		"long":             `"` + strings.Repeat("words and ", 20000) + `"`,
	} {
		lay := coretest.TempLayout(t)
		reqs := fakeWarden(t, lay, noticing(below))
		r := runHook(t, lay, clocktest.New(t0), "MessageDisplay", `{"session_id":"s","index":0,"delta":`+raw+`,"final":true}`)
		want := `{"hookSpecificOutput":{"hookEventName":"MessageDisplay","displayContent":` + raw[:len(raw)-1] + `\n\n` + below + `"}}` + "\n"
		if r.code != 0 || r.stdout != want || !json.Valid([]byte(r.stdout)) {
			t.Errorf("%s: exit %d, %.300q, want %.300q", name, r.code, r.stdout, want)
		}
		req := <-reqs
		if strings.Contains(string(req.Args), "Done.") || req.Op != OpNotice {
			t.Errorf("%s: the request %s %s", name, req.Op, req.Args)
		}
		if got := ops(reqs); got != OpDelivered {
			t.Errorf("%s: then %s", name, got)
		}
	}
}

func TestOnlyTheFirstAndTheLastPieceOfATextAsk(t *testing.T) {
	lay := coretest.TempLayout(t)
	reqs := fakeWarden(t, lay, noticing("x"))
	for _, in := range []string{`{"session_id":"s","index":1,"delta":"one ","final":false}`, `{"session_id":"s","index":7,"delta":"no word of the end"}`, `{"session_id":"s","final":true}`, `{"delta":3,"final":true}`, `{`, ""} {
		if r := runHook(t, lay, clocktest.New(t0), "MessageDisplay", in); r.code != 0 || r.stdout != "" {
			t.Errorf("%s: exit %d, %q", in, r.code, r.stdout)
		}
	}
	if got := ops(reqs); got != "" {
		t.Errorf("requests %s", got)
	}
	if r := runHook(t, lay, clocktest.New(t0), "MessageDisplay", piece("two", true)); !strings.Contains(r.stdout, `"two\n\nx"`) {
		t.Errorf("the last: %q", r.stdout)
	}
}

// Whatever is wrong with the warden, the answer is shown as it is, in time, and nothing is
// kept for later.
func TestWithoutANoticeInTimeTheAnswerIsShownAsItIs(t *testing.T) {
	lay := coretest.TempLayout(t)
	if r := runHook(t, lay, clocktest.New(t0), "MessageDisplay", piece("x", true)); r.code != 0 || r.stdout != "" || len(spooled(t, lay)) != 0 {
		t.Errorf("no warden: exit %d, %q", r.code, r.stdout)
	}
	if tr := traces(t, lay, t0); tr[0]["code"] != codeNoWarden {
		t.Errorf("trace %v", tr)
	}
	for _, code := range []string{api.CodeStarting, api.CodeUnknownOp, api.CodeNotAllowed} {
		lay := coretest.TempLayout(t)
		fakeWarden(t, lay, failWith(code))
		if r := runHook(t, lay, clocktest.New(t0), "MessageDisplay", piece("x", true)); r.code != 0 || r.stdout != "" || len(spooled(t, lay)) != 0 {
			t.Errorf("%s: exit %d, %q", code, r.code, r.stdout)
		}
	}
	if d := Deadline("MessageDisplay"); d <= 0 || d >= api.DisplayHookWait {
		t.Fatalf("deadline %s", d)
	}
	lay = coretest.TempLayout(t)
	reqs := fakeWarden(t, lay, func(api.Request) (api.Response, bool) { return api.Response{}, false })
	clk := clocktest.New(t0)
	done := make(chan run, 1)
	go func() { done <- runHook(t, lay, clk, "MessageDisplay", piece("x", true)) }()
	<-reqs
	clk.Advance(Deadline("MessageDisplay"))
	if r := <-done; r.code != 0 || r.stdout != "" || len(spooled(t, lay)) != 0 {
		t.Errorf("a warden that does not answer: exit %d, %q", r.code, r.stdout)
	}
	if tr := traces(t, lay, t0); tr[0]["outcome"] != logx.Failed || tr[0]["code"] != codeDeadline {
		t.Errorf("trace %v", tr)
	}
}

// The messages that came in stand above the text, each in a block that its own text cannot
// end, a line for more of them below the last; the notice stands below the text, which stays
// as it was.
func TestTheMessagesThatCameInStandAboveTheText(t *testing.T) {
	lay := coretest.TempLayout(t)
	for in, want := range map[string]struct{ shown, piece string }{
		`"index":0,"final":true`:  {"```nestbox\nInbox\n\n<b>one</b>\n```\n\n`````nestbox\na ````b```` ``` c\n`````\n\n+2 more: ask Claude to show them, or run nestbox inbox --all\n\nHi \u2028<x>\n\nx", "only"},
		`"index":0,"final":false`: {"", "first"},
		`"index":3,"final":true`:  {"", "last"},
	} {
		t.Run(want.piece, func(t *testing.T) {
			lay := lay
			if want.piece != "only" {
				lay = coretest.TempLayout(t)
			}
			var asked noticeArgs
			reqs := fakeWarden(t, lay, func(req api.Request) (api.Response, bool) {
				if req.Op == OpNotice {
					_ = req.DecodeArgs(&asked)
					r, _ := api.Reply(map[string]any{"text": "x", "more": "+2 more: ask Claude to show them, or run nestbox inbox --all",
						"messages": []string{"Inbox\n\n<b>one</b>", "a ````b```` ``` c"}})
					return r, true
				}
				return api.Response{V: 1, OK: true}, true
			})
			r := runHook(t, lay, clocktest.New(t0), "MessageDisplay", `{"session_id":"s",`+in+`,"delta":"Hi \u2028<x>"}`)
			var out struct {
				S struct{ DisplayContent string } `json:"hookSpecificOutput"`
			}
			if err := json.Unmarshal([]byte(r.stdout), &out); err != nil || want.shown != "" && out.S.DisplayContent != want.shown {
				t.Errorf("%v; shown\n%s\nwant\n%s", err, out.S.DisplayContent, want.shown)
			}
			if !strings.Contains(r.stdout, `Hi \u2028<x>`) {
				t.Errorf("the text's own characters: %s", r.stdout)
			}
			if asked.Piece != want.piece || ops(reqs) != "hook_notice,hook_delivered" {
				t.Errorf("it asked for %q", asked.Piece)
			}
		})
	}
}

// At the end of a turn they stand without a fence, before the notice.
func TestAtTheEndOfATurnTheMessagesStandBeforeTheNotice(t *testing.T) {
	lay := coretest.TempLayout(t)
	fakeWarden(t, lay, func(req api.Request) (api.Response, bool) {
		switch req.Op {
		case OpSignal:
			return api.Response{V: 1, OK: true, Data: json.RawMessage(`{"tells":true}`)}, true
		case OpNotice:
			r, _ := api.Reply(map[string]any{"text": "a notice", "messages": []string{"one\nmore\n\nTitle: not one\n\nend", "two"}})
			return r, true
		}
		return api.Response{V: 1, OK: true}, true
	})
	if r := runHook(t, lay, clocktest.New(t0), "Stop", stopInput); r.stdout != `{"systemMessage":"one\n  more\n    Title: not one\n    \n    end\ntwo\na notice"}`+"\n" {
		t.Errorf("shown: %s", r.stdout)
	}
}

package claudetext

import (
	"testing"
	"time"
)

func TestAReplyOnTheMainThreadGivesItsContextAndItsCacheLifetime(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 1, 10, 0, 5, 0, time.UTC)
	line := func(more, model, writes string) string {
		return `{"type":"assistant"` + more + `,"timestamp":"2026-12-01T10:00:05Z","message":{"model":"` + model +
			`","usage":{"input_tokens":10,"cache_creation_input_tokens":200,"cache_read_input_tokens":3000` + writes + `}}}`
	}
	cases := []struct {
		name, line string
		want       Reply
		ok         bool
	}{
		{"no cache written", line("", "m", ""), Reply{Model: "m", At: at, Used: 3210}, true},
		{"an hour's", line("", "m", `,"cache_creation":{"ephemeral_1h_input_tokens":1,"ephemeral_5m_input_tokens":1}`),
			Reply{Model: "m", At: at, Used: 3210, CacheTTL: time.Hour}, true},
		{"five minutes'", line("", "m", `,"cache_creation":{"ephemeral_5m_input_tokens":1}`),
			Reply{Model: "m", At: at, Used: 3210, CacheTTL: 5 * time.Minute}, true},
		{"a subagent's", line(`,"isSidechain":true`, "m", ""), Reply{}, false},
		{"Claude Code's own", line("", Synthetic, ""), Reply{}, false},
		{"without figures", `{"type":"assistant","message":{"model":"m"}}`, Reply{}, false},
		{"a user's", `{"type":"user","message":{"content":"x"}}`, Reply{}, false},
		{"an empty line", " ", Reply{}, false},
		{"not whole", `{"type":"assistant"`, Reply{}, false},
	}
	for _, c := range cases {
		if got, ok := ParseReply([]byte(c.line)); ok != c.ok || got != c.want {
			t.Errorf("%s: %+v %v, want %+v %v", c.name, got, ok, c.want, c.ok)
		}
	}
}

func TestATitleSaysWhetherItWasGiven(t *testing.T) {
	t.Parallel()
	for line, want := range map[string]Title{
		`{"type":"custom-title","customTitle":"mine"}`: {Text: "mine", Given: true},
		`{"type":"ai-title","aiTitle":"made"}`:         {Text: "made"},
		`{"type":"custom-title","customTitle":""}`:     {},
		`{"type":"user","customTitle":"mine"}`:         {},
	} {
		if got, ok := ParseTitle([]byte(line)); got != want || ok != (want != Title{}) {
			t.Errorf("%s: %+v %v", line, got, ok)
		}
	}
}

func TestAPromptIsReadWithWhoSentIt(t *testing.T) {
	t.Parallel()
	for line, want := range map[string]Prompt{
		`{"type":"user","message":{"content":"hi"}}`: {Text: "hi"},
		`{"type":"user","message":{"content":[{"type":"text","text":"h"},{"type":"image"},{"type":"text","text":"i"}]}}`: {Text: "hi"},
		`{"type":"user","isMeta":true,"message":{"content":"hi"}}`:                                                       {Text: "hi", BySystem: true},
		`{"type":"user","promptSource":"system","message":{"content":"hi"}}`:                                             {Text: "hi", BySystem: true},
	} {
		if got, ok := ParsePrompt([]byte(line)); !ok || got != want {
			t.Errorf("%s: %+v %v", line, got, ok)
		}
	}
	if _, ok := ParsePrompt([]byte(`{"type":"assistant","message":{"content":"hi"}}`)); ok {
		t.Error("an answer read as a prompt")
	}
}

func TestALineOfATranscriptGivesWhatTheCountOfTokensNeeds(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 1, 9, 0, 1, 0, time.UTC)
	answer := func(model, usage string) string {
		return `{"type":"assistant","sessionId":"s","timestamp":"2026-12-01T09:00:01Z","message":{"id":"m","model":"` + model + `","usage":` + usage + `}}`
	}
	const figures = `"input_tokens":1,"output_tokens":2,"cache_read_input_tokens":3,"cache_creation_input_tokens":4`
	call := Call{At: at, ID: "m", Session: "s", Model: "large", Input: 1, Output: 2, CacheRead: 3, CacheWrite: 4}
	full := call
	full.CacheWrite1h, full.Speed, full.Searches = 4, SpeedStandard, 2
	for line, want := range map[string]any{
		`{"type":"session-owner","sessionId":"s","organizationUuid":"o"}`: SessionOwner{Session: "s", Organization: "o"},
		answer(Synthetic, `{}`):               OwnAnswer{At: at},
		answer("large", `{`+figures+`}`):      call,
		answer("large", `{"input_tokens":1}`): UnknownAnswer{at, "an answer without a figure"},
		answer("", `{`+figures+`}`):           UnknownAnswer{at, "an answer without its id, session or model"},
		answer("large", `{"input_tokens":"1"}`): UnknownAnswer{at,
			"json: cannot unmarshal string into Go struct field line.message.usage.input_tokens of type int64"},
		`{"type":"assistant","sessionId":"s","message":{"id":"m","model":"large"}}`: UnknownAnswer{Why: "an answer without a time"},
		// More kept for an hour than was written at all is not believed.
		answer("large", `{`+figures+`,"cache_creation":{"ephemeral_1h_input_tokens":9},"speed":"standard","server_tool_use":{"web_search_requests":2}}`): full,
		`{"type":"user","message":{"content":"an assistant"}}`: nil,
		`{"type":"assistant"`: nil,
	} {
		if got := ParseCountLine([]byte(line)); got != want {
			t.Errorf("%s:\n got %#v\nwant %#v", line, got, want)
		}
	}
}

func TestPricesInAnotherFormAreLeftOut(t *testing.T) {
	t.Parallel()
	got, err := ParsePrices([]byte(`{"additionalModelCostsCache":{"large":{"inputTokens":3,"fast":{"inputTokens":6},"longPrompt":{"inputTokens":4,"abovePromptTokens":200000}},"odd":{"inputTokens":"3"}}}`))
	if err != nil || len(got) != 1 {
		t.Fatalf("%+v %v", got, err)
	}
	if m := got["large"]; *m.Input != 3 || *m.Fast.Input != 6 || *m.Long.Input != 4 || *m.Long.Above != 200000 || m.Output != nil {
		t.Errorf("the prices: %+v", m)
	}
	for in, want := range map[string]string{
		"{}": "the file holds no prices",
		"x":  "the prices have a form that is not known: invalid character 'x' looking for beginning of value",
	} {
		if _, err := ParsePrices([]byte(in)); err == nil || err.Error() != want {
			t.Errorf("%s: %v", in, err)
		}
	}
}

func TestARecordOfATranscriptCopyHasItsKind(t *testing.T) {
	t.Parallel()
	for line, want := range map[string]CopyRecord{
		`{"type":"user"}`:                               {Kind: CopyTurnStart},
		`{"type":"system","subtype":"init"}`:            {Kind: CopyInit},
		`{"type":"system","subtype":"thinking_tokens"}`: {Kind: CopyWork},
		`{"type":"result"}`:                             {Kind: CopyTurnEnd},
		`{"type":"system","subtype":"hook_response","hook_name":"SessionStart:startup"}`:     {Kind: CopyNewProcess},
		`{"type":"system","subtype":"hook_started","hook_name":"SessionStart:resume"}`:       {Kind: CopyNewProcess, Resumed: true},
		`{"type":"system","subtype":"hook_started","hook_name":"Stop"}`:                      {},
		`{"type":"control_request","request":{"subtype":"end_session","reason":"archived"}}`: {Kind: CopyEndSession, Archived: true},
		`{"type":"control_request","request":{"subtype":"end_session","reason":"other"}}`:    {Kind: CopyEndSession},
		`{"type":"assistant"}`: {Kind: CopyWork},
		`{"type":"system","subtype":"other","hook_name":"SessionStart:startup"}`: {},
	} {
		if got, ok := ParseCopyRecord([]byte(line)); !ok || got != want {
			t.Errorf("%s: %+v %v, want %+v", line, got, ok, want)
		}
	}
	if _, ok := ParseCopyRecord([]byte("x")); ok {
		t.Error("a line that is no record is read as one")
	}
}

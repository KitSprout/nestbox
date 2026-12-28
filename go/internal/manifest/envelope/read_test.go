package envelope

import (
	"errors"
	"fmt"
	"io"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestALineThatIsNoEnvelopeIsRefusedAndSaysWhy(t *testing.T) {
	send := func(rest string) string { return `{"protocol":2,"type":"send","id":"r-1"` + rest + `}` }
	for _, c := range []struct{ name, line, code, want string }{
		{"a print", "starting up", BadArguments, "not one JSON object"},
		{"a list", `[{"protocol":2}]`, BadArguments, "not one JSON object"},
		{"a text", `"send"`, BadArguments, "not one JSON object"},
		{"half a line", `{"protocol":2,"type":"send","id":"r-1","te`, BadArguments, "it ends in the middle"},
		{"an end that is missing", `{"protocol":2,"type":"config","id":"r-1"`, BadArguments, "it ends in the middle"},
		{"two objects", send(`,"text":"a"`) + send(`,"text":"b"`), BadArguments, "something stands after its end"},
		{"a word after it", send(`,"text":"a"`) + " ok", BadArguments, "not one JSON object"},
		{"a comma too many", send(`,"text":"a",`), BadArguments, "not one JSON object"},
		{"a name twice", send(`,"text":"a","text":"b"`), BadArguments, "text stands twice"},
		{"a name twice further in", send(`,"text":"a","sender":{"title":"a","title":"b"}`), BadArguments, "sender.title stands twice"},
		{"a name twice in a list", send(`,"text":"a","new":[1,{"a":1,"a":2}]`), BadArguments, "new[1].a stands twice"},
		{"the type twice, once escaped", send(`,"text":"a","\u0074ype":"poll"`), BadArguments, "type stands twice"},
		{"bytes that are no text", send(`,"text":"` + "\xff\xfe" + `"`), BadArguments, "not text in UTF-8"},
		{"half a character", send(`,"text":"\ud83d"`), BadArguments, `\ud83d is half of a character`},
		{"the other half", send(`,"text":"a\ude00b"`), BadArguments, `\ude00 is half of a character`},
		{"a line break in a text", send(`,"text":"a` + "\n" + `b"`), BadArguments, "not one JSON object"},
		{"no protocol", `{"type":"config","id":"r-1"}`, BadArguments, "protocol is missing"},
		{"another protocol", `{"protocol":3,"type":"config","id":"r-1"}`, BadArguments, "protocol is 3, and this extension's is 2"},
		{"a protocol as text", `{"protocol":"2","type":"config","id":"r-1"}`, BadArguments, "protocol must be a whole number"},
		{"no type", `{"protocol":2,"id":"r-1"}`, BadArguments, "type is missing"},
		{"another type", `{"protocol":2,"type":"sing","id":"r-1"}`, UnknownOperation, `no envelope of the type "sing"`},
		{"no id", `{"protocol":2,"type":"config"}`, BadArguments, "id is missing"},
		{"an empty id", `{"protocol":2,"type":"config","id":""}`, BadArguments, "id is missing"},
		{"a number as id", `{"protocol":2,"type":"config","id":7}`, BadArguments, "id must be text"},
		{"a long id", `{"protocol":2,"type":"config","id":"` + strings.Repeat("é", 65) + `"}`, BadArguments, "id has 65 characters, more than 64"},
		{"no text", send(``), BadArguments, "text is missing"},
		{"null as text", send(`,"text":null`), BadArguments, "text is missing"},
		{"an empty text", send(`,"text":""`), BadArguments, "text is empty"},
		{"a number as text", send(`,"text":5`), BadArguments, "text must be text"},
		{"a label that is none", send(`,"text":"a","labels":["a",null]`), BadArguments, "labels[1] must not be null"},
		{"labels as a text", send(`,"text":"a","labels":"a"`), BadArguments, "labels must be a list"},
		{"both to and reply_to", send(`,"text":"a","to":"docs","reply_to":"msg-1"`), BadArguments, "to does not go with reply_to"},
		{"another handling", send(`,"text":"a","handling":"request"`), BadArguments, `handling is "request", which is none of data`},
		{"a title of two lines", send(`,"text":"a","sender":{"title":"a\nb"}`), BadArguments, "sender.title must be one line"},
		{"a sender that is none", send(`,"text":"a","sender":"amy"`), BadArguments, "sender must be an object"},
		{"a time of another zone", send(`,"text":"a","sender":{"sent_at":"2026-12-31T09:30:00+01:00"}`), BadArguments, "sender.sent_at: "},
		{"a day", send(`,"text":"a","expires_at":"2026-12-31"`), BadArguments, "expires_at: "},
		{"a number of seconds", send(`,"text":"a","expires_at":3600`), BadArguments, "expires_at: "},
		{"a limit of none", `{"protocol":2,"type":"poll","id":"r-1","limit":0}`, BadArguments, "limit is 0, less than 1"},
		{"a wide limit", `{"protocol":2,"type":"poll","id":"r-1","limit":33}`, BadArguments, "limit is 33, more than 32"},
		{"a number out of range", `{"protocol":2,"type":"poll","id":"r-1","limit":99999999999999999999}`, BadArguments, "limit must be a whole number"},
		{"half a number", `{"protocol":2,"type":"poll","id":"r-1","limit":1.5}`, BadArguments, "limit must be a whole number"},
		{"a long wait", `{"protocol":2,"type":"poll","id":"r-1","wait":"121s"}`, BadArguments, "wait is longer than 2m"},
		{"a wait back in time", `{"protocol":2,"type":"poll","id":"r-1","wait":"-1s"}`, BadArguments, "wait: "},
		{"an outcome", `{"protocol":2,"type":"ack","id":"msg-1","outcome":"ok"}`, BadArguments, `outcome is "ok", which is none of done, later, failed`},
		{"targets without the list", `{"protocol":2,"type":"targets","id":"r-1","scheme":"person"}`, BadArguments, "targets is missing"},
		{"a target without a name", `{"protocol":2,"type":"targets","id":"r-1","scheme":"person","targets":[{"name":"amy"},{"title":"Bob"}]}`, BadArguments, "targets[1].name is missing"},
		{"status of none", `{"protocol":2,"type":"status_of","id":"r-1"}`, BadArguments, "one of message_id and source_msg_id is needed"},
		{"status of two", `{"protocol":2,"type":"status_of","id":"r-1","message_id":"a","source_msg_id":"b"}`, BadArguments, "one of message_id and source_msg_id is needed"},
		{"an item without its message", `{"protocol":2,"type":"item","id":"m","kind":"reply","created_at":"2026-12-31T09:30:00Z","text":"a","to":"extension:a"}`, BadArguments, "reply_to is missing in an item of the kind reply"},
		{"an empty to", send(`,"text":"a","to":""`), BadArguments, "to is empty"},
		{"a title of a target in two lines", `{"protocol":2,"type":"targets","id":"r-1","scheme":"person","targets":[{"name":"amy","title":"a\nb"}]}`, BadArguments, "targets[0].title must be one line"},
		{"more days than there are", send(`,"text":"a","expires_at":"220000d"`), BadArguments, "expires_at: "},
		{"days and less", send(`,"text":"a","expires_at":"1d-12h"`), BadArguments, "expires_at: "},
		{"a time without its zero", send(`,"text":"a","sender":{"sent_at":"2026-12-31T9:30:00Z"}`), BadArguments, "is not a time in RFC 3339"},
		{"a time with a comma", send(`,"text":"a","sender":{"sent_at":"2026-12-31T09:30:00,5Z"}`), BadArguments, "is not a time in RFC 3339"},
		{"an answer without error", `{"protocol":2,"type":"answer","id":"r-1"}`, BadArguments, "error is missing"},
		{"deeper than anything is", send(`,"text":"a","new":` + strings.Repeat("[", 100) + strings.Repeat("]", 100)), BadArguments, "more than 64 objects and lists"},
		{"a message by the tool's name", `{"protocol":2,"type":"inbox_read","id":"msg-1"}`, BadArguments, "message_id is missing"},
		{"another mark", `{"protocol":2,"type":"inbox_mark","id":"r-1","message_id":"m","state":"done"}`, BadArguments, `state is "done", which is none of read, unread`},
		{"an empty answer", `{"protocol":2,"type":"inbox_reply","id":"r-1","message_id":"m","text":""}`, BadArguments, "text is empty"},
		{"a receiver of nobody", `{"protocol":2,"type":"inbox_reassign","id":"r-1","message_id":"m","to":""}`, BadArguments, "to is empty"},
		{"a time that is none", `{"protocol":2,"type":"inbox_list","id":"r-1","since":"monday"}`, BadArguments, "since: "},
		{"health of two lines", `{"protocol":2,"type":"health","id":"s","state":"ok","message":"a\nb"}`, BadArguments, "message must be one line"},
	} {
		_, refused := Decode([]byte(c.line))
		if refused == nil || refused.Code != c.code || !strings.Contains(refused.Message, c.want) || refused.Retry {
			t.Errorf("%s: %+v, want %s: %s", c.name, refused, c.code, c.want)
		}
	}
}

func TestWhatALineMayHave(t *testing.T) {
	head := `{"protocol":2,"id":"r-1",`
	for _, c := range []struct {
		name, rest string
		right      func(e Envelope) bool
	}{
		{"fields that are not known, at every depth", `"type":"send","text":"a","mood":{"a":[1,null,1e999]},"sender":{"title":"Amy","age":7}}`,
			func(e Envelope) bool { return e.Body.(*Send).Sender.Title == "Amy" }},
		{"null as left out", `"type":"send","text":"a","to":null,"labels":null,"sender":null,"expires_at":null}`,
			func(e Envelope) bool { s := e.Body.(*Send); return s.To == "" && s.Sender == nil && s.ExpiresAt == nil }},
		{"spaces around it", ` "type" : "config" } ` + "\r", func(e Envelope) bool { return e.Type == "config" }},
		{"a time with a fraction, and UTC written as +00:00", `"type":"send","text":"a","expires_at":"2026-12-31T09:30:00.25+00:00"}`,
			func(e Envelope) bool {
				return e.Body.(*Send).ExpiresAt.At.Equal(time.Date(2026, 12, 31, 9, 30, 0, 250e6, time.UTC))
			}},
		{"a validity in days", `"type":"send","text":"a","expires_at":"2d"}`,
			func(e Envelope) bool { return e.Body.(*Send).ExpiresAt.After == Duration(48*time.Hour) }},
		{"a character of two halves", `"type":"send","text":"\ud83d\ude00 \\ud83d \u00e9"}`,
			func(e Envelope) bool { return e.Body.(*Send).Text == "😀 \\ud83d é" }},
		{"a zero byte", `"type":"send","text":"a\u0000b"}`, func(e Envelope) bool { return e.Body.(*Send).Text == "a\x00b" }},
		{"a hello of the program", `"type":"hello"}`, func(e Envelope) bool { return *e.Body.(*Hello) == Hello{} }},
		{"no targets", `"type":"targets","scheme":"person","targets":[]}`, func(e Envelope) bool { return len(e.Body.(*Targets).Targets) == 0 }},
		{"an item of a kind to come", `"type":"item","kind":"result","created_at":"2026-12-31T09:30:00Z"}`,
			func(e Envelope) bool { return e.Body.(*Item).Kind == "result" }},
		{"a service nobody was asked about", `"type":"hello","config":{"name":"a","version":"1.0.0","choices":{"service":null}}}`,
			func(e Envelope) bool { s := e.Body.(*Hello).Config.Choices.Service; return s.Given && s.Value == nil }},
		{"a switch that is on, and a field of another name", `"type":"hello","config":{"name":"a","version":"1.0.0","choices":{"service":{"on":true,"ON":false}}}}`,
			func(e Envelope) bool { return e.Body.(*Hello).Config.Choices.Service.Value.On }},
		{"a manifest without a service", `"type":"hello","config":{"name":"a","version":"1.0.0","choices":{}}}`,
			func(e Envelope) bool { return !e.Body.(*Hello).Config.Choices.Service.Given }},
	} {
		e, refused := Decode([]byte(head + c.rest))
		if refused != nil || !c.right(e) {
			t.Errorf("%s: %+v, %v", c.name, e.Body, refused)
		}
	}
}

// A refusal has the id of the line where that could be read, for the answer.
func TestARefusalNamesTheRequestWhereItCan(t *testing.T) {
	for line, id := range map[string]string{
		`{"protocol":2,"type":"sing","id":"r-1"}`:                               "r-1",
		`{"protocol":2,"type":"send","id":"r-2"}`:                               "r-2",
		`{"protocol":2,"type":"send","id":"r-3","id":"r-4"}`:                    "",
		`{"protocol":2,"type":"send","id":"r-7","text":"a","text":"b"}`:         "r-7",
		`{"protocol":2,"type":"send","id":"r-8","text":"\ud83d"}`:               "r-8",
		`{"protocol":2,"type":"config","id":"r-9"} {}`:                          "r-9",
		`{"protocol":2,"type":"send","id":7,"text":"a"}`:                        "",
		`{"protocol":1,"type":"send","id":"r-5","text":"a"}`:                    "r-5",
		`{"id":"r-6","type":"config"}`:                                          "r-6",
		`{"id":"` + strings.Repeat("a", 65) + `","type":"config","protocol":2}`: "",
	} {
		if e, refused := Decode([]byte(line)); refused == nil || e.ID != id {
			t.Errorf("%s: the id %q, %v", line, e.ID, refused)
		}
	}
}

func TestALineOfTheMostBytesIsReadAndOneMoreIsNot(t *testing.T) {
	const before, after = `{"protocol":2,"type":"send","id":"r-1","text":"`, `"}`
	line := func(n int) string { return before + strings.Repeat("a", n-len(before)-len(after)) + after }
	for _, end := range []string{"\n", "\r\n"} {
		r := NewReader(strings.NewReader(line(ChannelLineMax) + end + line(ChannelLineMax+1) + end + line(3*ChannelLineMax) + end + `{"protocol":2,"type":"config","id":"r-2"}` + end))
		if e, refused, err := r.Next(); err != nil || refused != nil || len(e.Body.(*Send).Text) != ChannelLineMax-len(before)-len(after) {
			t.Errorf("the longest: %v %v", refused, err)
		}
		for range 2 {
			if _, refused, err := r.Next(); err != nil || refused == nil || refused.Message != "the line is longer than 1048576 bytes" {
				t.Errorf("a longer one: %v %v", refused, err)
			}
		}
		if e, refused, err := r.Next(); err != nil || refused != nil || e.Type != "config" {
			t.Errorf("the one after it: %+v %v %v", e, refused, err)
		}
		if _, _, err := r.Next(); !errors.Is(err, io.EOF) {
			t.Errorf("the end: %v", err)
		}
	}
	// What nestbox writes is not limited: an answer to poll can be longer.
	if _, err := Encode(Envelope{"item", "m-1", &Item{Kind: "message", To: "extension:a", CreatedAt: at(9, 0), Text: strings.Repeat("a", ChannelLineMax)}}); err != nil {
		t.Errorf("a long item: %v", err)
	}
}

// A stray print and a line cut off are refused, and the stream goes on.
func TestAStreamGoesOnAfterALineThatIsNoEnvelope(t *testing.T) {
	r := NewReader(strings.NewReader("loading...\n\n  \n" + `{"protocol":2,"type":"config","id":"r-1"}` + "\n" + `{"protocol":2,"type":"config","id":"r-2"}`))
	var got []string
	for {
		e, refused, err := r.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if refused != nil {
			got = append(got, refused.Message)
			continue
		}
		got = append(got, e.ID)
	}
	if want := "the line is not one JSON object | r-1 | the last line has no end"; strings.Join(got, " | ") != want {
		t.Errorf("%q", got)
	}
	broken := fmt.Errorf("the pipe broke")
	if _, _, err := NewReader(io.MultiReader(strings.NewReader("{"), failing{broken})).Next(); !errors.Is(err, broken) {
		t.Errorf("a stream that fails: %v", err)
	}
}

type failing struct{ err error }

func (f failing) Read([]byte) (int, error) { return 0, f.err }

func TestAnEnvelopeIsWrittenAsOneLine(t *testing.T) {
	var b strings.Builder
	if err := Write(&b, Envelope{"send", "r-1", &Send{Text: "a <b> & c\nd"}}); err != nil {
		t.Fatal(err)
	}
	if want := `{"protocol":2,"type":"send","id":"r-1","text":"a <b> & c\nd"}` + "\n"; b.String() != want {
		t.Errorf("%s", b.String())
	}
	if err := Write(&b, Envelope{"sing", "r-1", &None{}}); err == nil {
		t.Error("an envelope of no type was written")
	}
}

// What an extension writes costs memory in proportion to its size, and a refusal repeats
// little of it.
func TestAHostileLineCostsLittleAndIsNotRepeated(t *testing.T) {
	long := strings.Repeat("k", ChannelLineMax/2)
	fill := func(open, one, end string) string {
		return `{"protocol":2,"type":"config","id":"r-1","` + long + `":` + open + strings.Repeat(one, (ChannelLineMax/2-200)/len(one)) + end + "}"
	}
	for name, line := range map[string]string{
		"a list under a long name":    fill("[1", ",1", "]"),
		"objects under a long name":   fill("[1", ",{}", "]"),
		"levels under a long name":    fill("", "[", ""),
		"a type that is a book":       `{"protocol":2,"type":"` + strings.Repeat("\x7f", ChannelLineMax/2) + `","id":"r-1"}`,
		"a long name twice":           `{"` + long[:ChannelLineMax/3] + `":1,"` + long[:ChannelLineMax/3] + `":2}`,
		"a long value that is none":   `{"protocol":2,"type":"ack","id":"r-1","outcome":"` + long + `"}`,
		"a long time":                 `{"protocol":2,"type":"send","id":"r-1","text":"a","expires_at":"` + long + `"}`,
		"a long name in the wrong":    `{"protocol":2,"type":"hello","id":"r-1","config":{"name":"a","version":"1","choices":{"messages":{"deliver":{"` + long + `":{}}}}}}`,
		"a long number":               `{"protocol":` + strings.Repeat("1", ChannelLineMax/2) + `,"type":"config","id":"r-1"}`,
		"a wrong word in a long list": `{"protocol":2,"type":"send","id":"r-1","text":"a","labels":[""` + strings.Repeat(`,""`, ChannelLineMax/8) + `,7]}`,
	} {
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		_, refused := Decode([]byte(line))
		runtime.ReadMemStats(&after)
		if used := after.TotalAlloc - before.TotalAlloc; used > 512<<20 {
			t.Errorf("%s: it took %d MB to read", name, used>>20)
		}
		if refused != nil && len(refused.Message) > 400 {
			t.Errorf("%s: the refusal has %d bytes", name, len(refused.Message))
		}
	}
}

// The writer holds what it writes to the rules of the reader.
func TestWhatNoReaderTakesIsNotWritten(t *testing.T) {
	for name, e := range map[string]Envelope{
		"no id":                    {"ack", "", &Ack{Outcome: "done"}},
		"a long id":                {"ack", strings.Repeat("a", 65), &Ack{Outcome: "done"}},
		"another outcome":          {"ack", "m", &Ack{Outcome: "zz"}},
		"the fields of another":    {"send", "m", &Ack{Outcome: "done"}},
		"no fields":                {"send", "m", nil},
		"an item without its text": {"item", "m", &Item{Kind: "message", To: "extension:a", CreatedAt: at(9, 0)}},
	} {
		if line, err := Encode(e); err == nil {
			t.Errorf("%s was written: %s", name, line)
		}
	}
	line, err := Encode(Envelope{"targets", "r-1", &Targets{Scheme: "person"}})
	if err != nil || !strings.HasSuffix(string(line), `"targets":[]}`) {
		t.Errorf("a list without members: %s, %v", line, err)
	}
}

// An answer that was read is written again as it came, whatever it answers.
func TestAnAnswerThatWasReadIsWrittenAgain(t *testing.T) {
	const line = `{"protocol":2,"type":"answer","id":"r-1","error":null,"duplicate":false,"new":{"a":[1,"<"]}}`
	e, refused := Decode([]byte(line))
	if refused != nil {
		t.Fatal(refused)
	}
	if again, err := Encode(e); err != nil || string(again) != line {
		t.Errorf("%s, %v", again, err)
	}
}

func TestAnExtensionCannotWriteWhatIsNestboxsToWrite(t *testing.T) {
	r := NewReader(strings.NewReader(`{"protocol":2,"type":"notice","id":"n-1","what":"stopping"}` + "\n"))
	if e, refused, _ := r.Next(); refused == nil || e.ID != "n-1" || refused.Message != "an envelope of the type notice is nestbox's to write" {
		t.Errorf("%v", refused)
	}
}

func TestTheExitCodesFollowTheErrorAndTheOutcomeTheExitCode(t *testing.T) {
	want := map[string]int{BadArguments: 2, UnknownOperation: 2, TooMany: 7, Full: 7, Internal: 7, NotAllowed: 3, NotFound: 3,
		TargetUnknown: 3, TargetAmbiguous: 3, TooLarge: 3}
	for _, c := range Errors {
		if got := Refuse(c.Name, "x").Exit(); got != want[c.Name] {
			t.Errorf("%s: %d", c.Name, got)
		}
	}
	if (*Error)(nil).Exit() != 0 {
		t.Error("a request that was done")
	}
	for code, outcome := range map[int]string{0: "done", 6: "later", 7: "later", 1: "failed", 2: "failed", 3: "failed", -1: "failed", 143: "failed"} {
		if got := OutcomeOf(code); got != outcome {
			t.Errorf("exit code %d: %s", code, got)
		}
	}
	for _, x := range ProgramExits {
		if !strings.HasPrefix(x.Means, "`"+OutcomeOf(x.Code)+"`") {
			t.Errorf("exit code %d is told as %s", x.Code, x.Means)
		}
	}
}

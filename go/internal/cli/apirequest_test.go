package cli

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/cli/apicmd"
	"nestbox/internal/cli/console"
	"nestbox/internal/clocktest"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/extform"
	"nestbox/internal/manifest/envelope"
)

// requestWarden answers the requests of the extensions' programs.
type requestWarden struct {
	asked  []extform.RequestArgs
	away   int // the first calls that find no warden, or one that starts; -1: every one
	starts bool
	answer func(e envelope.Envelope) *envelope.Answer
}

func (w *requestWarden) Call(req api.Request) (api.Response, error) {
	var a extform.RequestArgs
	if req.Op != extform.OpRequest || req.DecodeArgs(&a) != nil {
		return api.Response{}, errors.New("another operation: " + req.Op)
	}
	w.asked = append(w.asked, a)
	if w.away != 0 {
		w.away--
		if w.starts {
			return api.Fail(&api.Error{Code: api.CodeStarting, Exit: api.ExitError, Message: "nestbox is starting."}), nil
		}
		return api.Response{}, &api.Error{Code: console.CodeWardenDown, Exit: api.ExitWardenDown, Message: "nestbox's background process is not running."}
	}
	e, refused := envelope.Decode(a.Request)
	if refused != nil {
		return api.Response{}, refused
	}
	line, err := envelope.Encode(envelope.Envelope{Type: "answer", ID: e.ID, Body: w.answer(e)})
	if err != nil {
		return api.Response{}, err
	}
	return api.Reply(extform.RequestReply{Answer: line})
}

func requestEnv(t *testing.T) (console.Env, *requestWarden) {
	t.Helper()
	env := demo(t, nil)
	flags := func(typ decl.ProtocolType) []decl.Flag {
		return append(envelope.Options(typ), decl.Flag{Name: "extension", Value: "name"})
	}
	env.Decls[0].Command(decl.Command{Name: "api config", Synopsis: "nestbox api config [--extension <name>]", Kind: decl.CommandQuery, NoFields: true, Flags: flags(envelope.TypeConfig)})
	env.Decls[0].Command(decl.Command{Name: "api ack", Synopsis: "nestbox api ack --id <id> --outcome <outcome>", Kind: decl.CommandQuery, NoFields: true, Flags: flags(envelope.TypeAck)})
	env.Decls[0].Command(decl.Command{Name: "api targets", Synopsis: "nestbox api targets", Kind: decl.CommandQuery, NoFields: true, Flags: flags(envelope.TypeTargets)})
	env.Decls[0].Command(decl.Command{Name: "api poll", Synopsis: "nestbox api poll", Kind: decl.CommandQuery, NoFields: true, Flags: flags(envelope.TypePoll)})
	env.Decls[0].Command(decl.Command{Name: "api progress", Synopsis: "nestbox api progress", Kind: decl.CommandQuery, JSON: extform.ProgressReply{},
		Flags: append(flags(envelope.TypeProgress), decl.Flag{Name: "id", Value: "id"}, decl.Flag{Name: "from", Value: "extension"})})
	for _, name := range []string{"notes", "mail"} {
		if _, err := coretest.IssueCredential(env.Layout, name); err != nil {
			t.Fatal(err)
		}
	}
	w := &requestWarden{answer: func(envelope.Envelope) *envelope.Answer { return &envelope.Answer{} }}
	env.Client, env.Environ, env.Stdin = w, func() []string { return nil }, strings.NewReader("")
	return env, w
}

func TestARequestIsTheSameByOptionsAndAsOneObject(t *testing.T) {
	env, w := requestEnv(t)
	want := envelope.Ack{Outcome: "later", Reason: "no route"}
	for name, c := range map[string]struct {
		stdin string
		args  []string
	}{
		"options":            {`{"id":"another"}`, []string{"--id", "rep-1", "--outcome=later", "--reason", "no route"}},
		"an object":          {`{"id":"rep-1","outcome":"later","reason":"no route","colour":"red"}` + "\n", nil},
		"an object, as JSON": {`{"id":"rep-1","outcome":"later","reason":"no route"}`, []string{"--json"}},
	} {
		env.Stdin = strings.NewReader(c.stdin)
		w.asked = nil
		code, out, errOut := runDemo(env, append([]string{"api", "ack", "--extension", "mail"}, c.args...)...)
		if code != 0 || errOut != "" || len(w.asked) != 1 {
			t.Fatalf("%s: %d %q %q, %d asked", name, code, out, errOut, len(w.asked))
		}
		e, refused := envelope.Decode(w.asked[0].Request)
		if refused != nil || e.ID != "rep-1" || *e.Body.(*envelope.Ack) != want {
			t.Errorf("%s: %+v, %v", name, e, refused)
		}
		if a := w.asked[0]; a.Extension != "mail" || a.Credential != extform.Credential(env.Layout, "mail") {
			t.Errorf("%s: as %s, with another credential", name, a.Extension)
		}
		if line := `{"protocol":2,"type":"answer","id":"rep-1","error":null}` + "\n"; len(c.args) == 1 && out != line || len(c.args) != 1 && out != "Noted: rep-1 is later.\n" {
			t.Errorf("%s: printed %q", name, out)
		}
	}
}

func TestTargetsAndProgressAreSaidInWordsAndTheFormerProgressStaysAsItWas(t *testing.T) {
	env, w := requestEnv(t)
	w.answer = func(e envelope.Envelope) *envelope.Answer {
		if e.Type == "targets" {
			return &envelope.Answer{Of: &envelope.Registered{LeftOut: []envelope.LeftOut{{Name: "bob b", Reason: "a name has no blank"}}}}
		}
		return &envelope.Answer{}
	}
	code, out, errOut := runDemo(env, "api", "targets", "--extension", "mail", "--scheme", "person", "--targets", `[{"name":"amy"},{"name":"bob b"}]`)
	if code != 0 || out != "Registered for person: 1 of 2.\n" || errOut != "\"bob b\" was left out: a name has no blank.\n" {
		t.Errorf("targets: %d %q %q", code, out, errOut)
	}
	code, out, errOut = runDemo(env, "api", "progress", "--extension", "mail", "--message-id", "msg-1", "--state", "unclaimed")
	if code != 0 || out != "Noted: msg-1 is unclaimed.\n" || errOut != "" {
		t.Errorf("progress: %d %q %q", code, out, errOut)
	}
	// One of interface 1 names the message by --id and itself by --from: another operation, and errors of nestbox's own form.
	asked := len(w.asked)
	for _, args := range [][]string{{"--from", "mail", "--id", "msg-1", "--state", "unclaimed"}, {"--id=msg-1", "--colour", "red"}, {"--from", "mail"},
		{"--from", "mail", "--message-id", "msg-1", "--state", "read"}, {"--extension", "mail", "--id", "msg-1", "--state", "read"}} {
		code, out, _ := runDemo(env, append([]string{"--json", "api", "progress"}, args...)...)
		var e struct{ Error console.ErrorForm }
		if err := json.Unmarshal([]byte(out), &e); err != nil || code != 2 || e.Error.Exit != 2 || len(w.asked) != asked ||
			slices.ContainsFunc(args, func(a string) bool { return a == "--message-id" || a == "--extension" }) != strings.Contains(e.Error.Message, "do not go together") {
			t.Errorf("%v: %d %q", args, code, out)
		}
	}
}

func TestTheConfigurationIsShownInWordsAndAsTheEnvelope(t *testing.T) {
	env, w := requestEnv(t)
	w.answer = func(envelope.Envelope) *envelope.Answer {
		return &envelope.Answer{Of: &envelope.Config{Name: "notes", Version: "1.2.0", Skipped: []string{"calendar"},
			Targets: map[string][]envelope.Target{"person": {{Name: "amy"}, {Name: "bob"}}},
			Choices: envelope.Choices{Settings: map[string]json.RawMessage{"count": json.RawMessage("3"), "place": json.RawMessage(`"attic"`), "token": json.RawMessage(`{"set":true}`)},
				Service: envelope.OrNull[envelope.Switch]{Given: true}, Report: &envelope.ReportChoice{On: true, Every: "1h"}}}}
	}
	// A program that nestbox runs need not say whose it is, and nothing is read of its input.
	env.Environ, env.Stdin = func() []string { return []string{"NESTBOX_EXT_NAME=notes"} }, nil
	code, out, errOut := runDemo(env, "api", "config")
	const want = "notes 1.2.0\n  report.every  1h\n  report.on  true\n  service  -\n  settings.count  3\n  settings.place  attic\n" +
		"  settings.token.set  true\n  targets.person  amy, bob\n  skipped  calendar\n"
	if code != 0 || out != want || errOut != "" || w.asked[0].Extension != "notes" {
		t.Errorf("%d %q\n%s\nwant\n%s", code, errOut, out, want)
	}
	code, out, _ = runDemo(env, "api", "config", "--json")
	e, refused := envelope.Decode([]byte(out))
	if code != 0 || refused != nil || e.Type != "answer" || !strings.HasPrefix(e.ID, "cli-") || strings.Count(out, "\n") != 1 || !strings.Contains(out, `"service":null`) {
		t.Errorf("as JSON: %d %v\n%s", code, refused, out)
	}
}

func TestItemsAreAskedForWithTheirWaitAndShownInWordsAndAsTheEnvelope(t *testing.T) {
	env, w := requestEnv(t)
	var items []envelope.Envelope
	w.answer = func(envelope.Envelope) *envelope.Answer { return &envelope.Answer{Of: &envelope.Polled{Items: items}} }
	fake := clocktest.New(time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC))
	env.Clock, env.Stdin = fake, nil
	code, out, errOut := runDemo(env, "api", "poll", "--extension", "notes", "--wait", "90s", "--limit", "2")
	if code != 0 || out != "Nothing waits.\n" || errOut != "" {
		t.Errorf("none: %d %q %q", code, out, errOut)
	}
	e, refused := envelope.Decode(w.asked[0].Request)
	args, _ := json.Marshal(w.asked[0])
	if p, ok := e.Body.(*envelope.Poll); refused != nil || !ok || time.Duration(*p.Wait) != 90*time.Second || *p.Limit != 2 || !w.asked[0].Began.Equal(fake.Now()) || apicmd.WaitOf(args) != 90*time.Second {
		t.Errorf("asked %s, %v", w.asked[0].Request, refused)
	}
	if req := (api.Request{Op: extform.OpRequest, Args: args}); answerWait(req) != api.AnswerWait+90*time.Second {
		t.Errorf("the answer is waited for %s", answerWait(req))
	}
	if got := apicmd.WaitOf([]byte(`{"request": {"protocol": 2, "type": "config", "id": "r-1"}}`)); got != 0 {
		t.Errorf("another request waits %s", got)
	}
	at := envelope.Time{Time: fake.Now()}
	items = []envelope.Envelope{{Type: "item", ID: "msg-1", Body: &envelope.Item{Kind: "message", CreatedAt: at, Text: "Lunch?\nAt one.", To: "extension:notes", From: "studio/web/1"}},
		{Type: "item", ID: "msg-2", Body: &envelope.Item{Kind: "state", CreatedAt: at, ReplyTo: "msg-0", State: "read"}}}
	if code, out, _ = runDemo(env, "api", "poll", "--extension", "notes"); code != 0 || out != "msg-1  message from studio/web/1\nLunch?\nAt one.\nmsg-2  state: msg-0 is read\n" {
		t.Errorf("two: %d\n%s", code, out)
	}
	if code, out, _ = runDemo(env, "api", "poll", "--extension", "notes", "--json"); code != 0 || !strings.Contains(out, `"items":[{"protocol":2,"type":"item","id":"msg-1"`) {
		t.Errorf("as JSON: %d\n%s", code, out)
	}
	for _, args := range [][]string{{"--wait", "3m"}, {"--limit", "33"}, {"--limit", "0"}, {"--wait", "soon"}} {
		if code, _, errOut := runDemo(env, append([]string{"api", "poll", "--extension", "notes"}, args...)...); code != 2 {
			t.Errorf("%v: %d %q", args, code, errOut)
		}
	}
}

func TestEveryRefusalHasItsExitCodeAndWithJSONIsAnEnvelope(t *testing.T) {
	env, w := requestEnv(t)
	for _, e := range envelope.Errors {
		w.answer = func(envelope.Envelope) *envelope.Answer {
			return &envelope.Answer{Error: envelope.Refuse(e.Name, "so it is")}
		}
		want := map[string]int{envelope.BadArguments: 2, envelope.UnknownOperation: 2, envelope.TooMany: 7, envelope.Full: 7, envelope.Internal: 7}[e.Name]
		if want == 0 {
			want = 3
		}
		code, out, errOut := runDemo(env, "api", "config", "--extension", "notes")
		if code != want || out != "" || !strings.HasPrefix(errOut, "error: so it is\n") {
			t.Errorf("%s: %d %q %q, want %d", e.Name, code, out, errOut, want)
		}
		code, out, _ = runDemo(env, "api", "config", "--extension", "notes", "--json")
		got, refused := envelope.Decode([]byte(out))
		if refused != nil || code != want || got.Body.(*envelope.Answer).Error.Code != e.Name || got.Body.(*envelope.Answer).Error.Retry != e.Retry {
			t.Errorf("%s as JSON: %d %s", e.Name, code, out)
		}
	}
}

// What the command line sees to be wrong, it refuses in the same form, and nobody is asked.
func TestAWrongCommandLineIsRefusedAsBadArguments(t *testing.T) {
	env, w := requestEnv(t)
	for name, c := range map[string]struct {
		stdin, says, code string
		exit              int
		args              []string
	}{
		"an unknown option":  {"", "unknown option --colour", envelope.BadArguments, 2, []string{"config", "--extension", "notes", "--colour", "red"}},
		"a field of another": {"", "unknown option --outcome", envelope.BadArguments, 2, []string{"config", "--extension", "notes", "--outcome", "done"}},
		"no value":           {"", "option --outcome needs a value", envelope.BadArguments, 2, []string{"ack", "--extension", "notes", "--id", "x", "--outcome"}},
		"an argument":        {"", `unexpected argument "notes"`, envelope.BadArguments, 2, []string{"config", "notes"}},
		"a missing field":    {"", "outcome is missing", envelope.BadArguments, 2, []string{"ack", "--extension", "notes", "--id", "x"}},
		"a missing id":       {"", "id is missing", envelope.BadArguments, 2, []string{"ack", "--extension", "notes", "--outcome", "done"}},
		"another word":       {"", "none of done, later, failed", envelope.BadArguments, 2, []string{"ack", "--extension", "notes", "--id", "x", "--outcome", "fine"}},
		"nothing at all":     {"", "one JSON object with the fields is read", envelope.BadArguments, 2, []string{"ack", "--extension", "notes"}},
		"no UTF-8":           {"{\"id\":\"\xff\"}", "UTF-8", envelope.BadArguments, 2, []string{"ack", "--extension", "notes"}},
		"too much":           {`{"id":"` + strings.Repeat("x", envelope.ChannelLineMax+9) + `"}`, "longer than 1048576 bytes", envelope.BadArguments, 2, []string{"ack", "--extension", "notes"}},
		"nobody's":           {"", "--extension is missing", envelope.BadArguments, 2, []string{"config"}},
		"no credential":      {"", `no credential of an extension "other" can be read`, envelope.NotAllowed, 3, []string{"config", "--extension", "other"}},
		"a path":             {"", `no credential of an extension "../notes"`, envelope.NotAllowed, 3, []string{"config", "--extension", "../notes"}},
	} {
		env.Stdin = strings.NewReader(c.stdin)
		code, out, errOut := runDemo(env, append([]string{"api"}, c.args...)...)
		if code != c.exit || out != "" || !strings.HasPrefix(errOut, "error: ") || !strings.Contains(errOut, c.says) {
			t.Errorf("%s: %d %q %q", name, code, out, errOut)
		}
		env.Stdin = strings.NewReader(c.stdin)
		code, out, errOut = runDemo(env, append([]string{"--json", "api"}, c.args...)...)
		e, refused := envelope.Decode([]byte(out))
		if refused != nil || code != c.exit || errOut != "" {
			t.Errorf("%s as JSON: %d %q %q", name, code, out, errOut)
			continue
		}
		if got := e.Body.(*envelope.Answer).Error; got.Code != c.code || got.Retry || !strings.Contains(got.Message, c.says) {
			t.Errorf("%s as JSON: %+v", name, got)
		}
	}
	if len(w.asked) != 0 {
		t.Errorf("asked %d times", len(w.asked))
	}
}

func TestARequestThatThisVersionDoesNotHaveIsAnUnknownOperation(t *testing.T) {
	env, _ := requestEnv(t)
	for _, args := range [][]string{{"status-of", "--source-msg-id", "mail-1"}, {"dance", "--extension", "notes"}} {
		if code, out, errOut := runDemo(env, append([]string{"api"}, args...)...); code != 2 || out != "" || !strings.Contains(errOut, `no request "`+args[0]+`"`) {
			t.Errorf("%v: %d %q %q", args, code, out, errOut)
		}
		code, out, _ := runDemo(env, append(append([]string{"api"}, args...), "--json")...)
		e, refused := envelope.Decode([]byte(out))
		if refused != nil || code != 2 || e.Body.(*envelope.Answer).Error.Code != envelope.UnknownOperation || e.ID == "" {
			t.Errorf("%v as JSON: %d %q", args, code, out)
		}
	}
}

func TestAnAnswerCanBeLongerThanALineOfTheExtensionAndTheOptionNamesWhose(t *testing.T) {
	env, w := requestEnv(t)
	long, _ := json.Marshal(strings.Repeat("a", envelope.ChannelLineMax))
	w.answer = func(envelope.Envelope) *envelope.Answer {
		return &envelope.Answer{Of: &envelope.Config{Name: "notes", Version: "1.0.0", Choices: envelope.Choices{Settings: map[string]json.RawMessage{"text": long}}}}
	}
	env.Environ = func() []string { return []string{"NESTBOX_EXT_NAME=mail"} }
	if code, out, errOut := runDemo(env, "api", "config", "--extension", "notes", "--json"); code != 0 || len(out) < envelope.ChannelLineMax || w.asked[0].Extension != "notes" {
		t.Errorf("%d, %d bytes, %q, asked as %s", code, len(out), errOut, w.asked[0].Extension)
	}
}

func TestARequestWaitsAMinuteForNestboxAndAllItsTriesAreOne(t *testing.T) {
	for name, c := range map[string]struct {
		away   int
		starts bool
		code   int
		tries  int
	}{
		"it comes back":          {5, false, 0, 6},
		"it is starting":         {3, true, 0, 4},
		"it stays away":          {-1, false, 7, 31},
		"it never gets to start": {-1, true, 7, 31},
	} {
		env, w := requestEnv(t)
		w.away, w.starts = c.away, c.starts
		fake := clocktest.New(time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC))
		env.Clock = fake
		go func() {
			for range c.tries - 1 {
				fake.BlockUntil(2) // the whole wait, and the one before the next try
				fake.Advance(2 * time.Second)
			}
		}()
		code, out, errOut := runDemo(env, "api", "ack", "--extension", "notes", "--id", "rep-1", "--outcome", "done", "--json")
		if code != c.code || errOut != "" || len(w.asked) < c.tries-1 || len(w.asked) > c.tries { // the last try and the end of the wait fall together
			t.Errorf("%s: %d %q %q after %d tries, want %d", name, code, out, errOut, len(w.asked), c.tries)
		}
		for _, a := range w.asked {
			if string(a.Request) != string(w.asked[0].Request) {
				t.Errorf("%s: another request: %s", name, a.Request)
			}
		}
		if e, refused := envelope.Decode([]byte(out)); refused != nil || (e.Body.(*envelope.Answer).Error != nil) != (c.code == 7) {
			t.Errorf("%s: %s", name, out)
		} else if why := e.Body.(*envelope.Answer).Error; why != nil && (!why.Retry || !strings.Contains(why.Message, "make the request again later")) {
			t.Errorf("%s: %+v", name, why)
		}
	}
}

// One that waits for items and is made again, since nestbox was away, waits for what is left.
func TestAskingAgainWaitsForWhatIsLeft(t *testing.T) {
	env, w := requestEnv(t)
	w.away = 3
	w.answer = func(envelope.Envelope) *envelope.Answer {
		return &envelope.Answer{Of: &envelope.Polled{Items: []envelope.Envelope{}}}
	}
	fake := clocktest.New(time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC))
	env.Clock, env.Stdin = fake, nil
	go func() {
		for range 3 {
			fake.BlockUntil(2)
			fake.Advance(2 * time.Second)
		}
	}()
	if code, _, errOut := runDemo(env, "api", "poll", "--extension", "notes", "--wait", "5s"); code != 0 {
		t.Fatalf("%d %q", code, errOut)
	}
	var waits []string
	ids := map[string]bool{}
	for _, a := range w.asked {
		e, _ := envelope.Decode(a.Request)
		ids[e.ID] = true
		if left := e.Body.(*envelope.Poll).Wait; left != nil {
			waits = append(waits, time.Duration(*left).String())
		} else {
			waits = append(waits, "none")
		}
	}
	if strings.Join(waits, " ") != "5s 3s 1s none" || len(ids) != 1 {
		t.Errorf("waited %v, as %d requests", waits, len(ids))
	}
}

// sendEnv has a warden that takes what is sent, by either way.
func sendEnv(t *testing.T) (console.Env, *requestWarden, *messagesWarden) {
	t.Helper()
	env, w := requestEnv(t)
	form := &messagesWarden{}
	send := decl.Command{Name: "api send", Synopsis: "nestbox api send", Kind: decl.CommandQuery, JSON: extform.APISendReply{},
		Flags: append(envelope.Options(envelope.TypeSend), decl.Flag{Name: "extension", Value: "name"}, decl.Flag{Name: "id", Value: "id"}, decl.Flag{Name: "expires", Value: "t"}, decl.Flag{Name: "person", Value: "p"})}
	env.Decls[0].Command(send)
	for _, typ := range []decl.ProtocolType{envelope.TypeStatusOf, envelope.TypeInboxList, envelope.TypeInboxRead, envelope.TypeInboxClaim, envelope.TypeInboxMark, envelope.TypeInboxReassign, envelope.TypeInboxReply} {
		name := "api " + strings.ReplaceAll(typ.Name, "_", "-")
		env.Decls[0].Command(decl.Command{Name: name, Synopsis: "nestbox " + name, Kind: decl.CommandQuery, NoFields: true, Flags: append(envelope.Options(typ), decl.Flag{Name: "extension", Value: "name"})})
	}
	env.Client = clientFunc(func(r api.Request) (api.Response, error) {
		if r.Op == extform.OpRequest {
			return w.Call(r)
		}
		return form.Call(r)
	})
	return env, w, form
}

func TestASendIsOfTheContractOrOfInterface1ByItsOptionsAndTheProgramThatMakesIt(t *testing.T) {
	env, w, former := sendEnv(t)
	w.answer = func(envelope.Envelope) *envelope.Answer {
		return &envelope.Answer{Of: &envelope.Sent{MessageID: "msg-1", Delivery: "waits"}}
	}
	dir := func(number string) string {
		d := t.TempDir()
		if err := os.WriteFile(filepath.Join(d, "nestbox-extension.json"), []byte(`{"interface": `+number+`}`), 0o600); err != nil {
			t.Fatal(err)
		}
		return d
	}
	one, two := dir("1"), dir("2")
	for name, c := range map[string]struct {
		in, stdin string
		args      []string
		contract  bool
	}{
		"named by --extension":            {"", "", []string{"--extension", "notes", "--text", "x"}, true},
		"named by --from":                 {"", "", []string{"--from", "notes", "--text", "x"}, false},
		"an own id of 1":                  {"", "", []string{"--from", "notes", "--id", "r", "--text", "x"}, false},
		"run by nestbox, of 2":            {two, "", []string{"--text", "x"}, true},
		"run by nestbox, of 1":            {one, "", []string{"--text", "x"}, false},
		"an object, of 2":                 {two, `{"text": "x"}`, nil, true},
		"an object, of 1":                 {one, `{"text": "x", "id": "r"}`, nil, false},
		"an object that says whose it is": {"", `{"text": "x", "from": "notes"}`, nil, false},
		"whose message it brings in":      {two, "", []string{"--from", "person:amy", "--text", "x"}, true},
	} {
		env.Environ = func() []string {
			if c.in == "" {
				return nil
			}
			return []string{"NESTBOX_EXT_NAME=notes", "NESTBOX_EXT_DIR=" + c.in}
		}
		env.Stdin, w.asked, former.sent = strings.NewReader(c.stdin), nil, nil
		code, out, errOut := runDemo(env, append([]string{"api", "send"}, c.args...)...)
		if code != 0 || errOut != "" || (len(w.asked) == 1) != c.contract || (len(former.sent) == 1) == c.contract {
			t.Errorf("%s: %d %q %q, %d by the contract, %d by interface 1", name, code, out, errOut, len(w.asked), len(former.sent))
		}
	}
	for _, args := range [][]string{{"--extension", "notes", "--id", "r"}, {"--from", "notes", "--source-msg-id", "r"}, {"--from", "notes", "--extension", "notes"},
		{"--from", "person:amy", "--person", "{}"}, {"--expires", "2d", "--expires-at", "2d"}} {
		w.asked, former.sent = nil, nil
		if code, _, errOut := runDemo(env, append([]string{"api", "send", "--text", "x"}, args...)...); code != 2 || !strings.Contains(errOut, "do not go together") || len(w.asked)+len(former.sent) != 0 {
			t.Errorf("%v: %d %q", args, code, errOut)
		}
	}
}

// A line that cannot be read is refused in the form of the interface that it is of.
func TestAWrongLineOfASendIsRefusedInTheFormOfItsInterface(t *testing.T) {
	env, _, _ := sendEnv(t)
	for line, contract := range map[string]bool{"--from notes --text x --bogus": false, "--from=notes --bogus": false, "--id r --bogus": false, "--text x --bogus": false,
		"--extension notes --bogus": true, "--from person:amy --bogus": true, "--group g --bogus": true} {
		code, out, _ := runDemo(env, append([]string{"--json", "api", "send"}, strings.Fields(line)...)...)
		if _, refused := envelope.Decode([]byte(out)); code != 2 || (refused == nil) != contract {
			t.Errorf("%s: %d %s", line, code, out)
		}
	}
}

// All tries of one send are one request, with one own id of the message, the caller's or one
// that the command makes.
func TestEveryTryOfASendIsTheSameMessage(t *testing.T) {
	env, w, _ := sendEnv(t)
	w.answer = func(envelope.Envelope) *envelope.Answer {
		return &envelope.Answer{Of: &envelope.Sent{MessageID: "msg-1", Delivery: "subscribed", Next: &envelope.Next{Action: "next_turn"}}}
	}
	for own, args := range map[string][]string{"run-41": {"--source-msg-id", "run-41"}, "": nil} {
		w.away, w.asked = 2, nil
		fake := clocktest.New(time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC))
		env.Clock, env.Stdin = fake, strings.NewReader("Third floor.\n")
		go func() {
			for range 2 {
				fake.BlockUntil(2)
				fake.Advance(2 * time.Second)
			}
		}()
		code, out, errOut := runDemo(env, append([]string{"api", "send", "--extension", "notes", "--text", "-", "--label", "it", "--label", "urgent", "--expires-at", "2026-12-24"}, args...)...)
		if code != 0 || errOut != "" || len(w.asked) != 3 || out != "Message msg-1 was taken; it comes in with the user's next message in its session.\n" {
			t.Fatalf("%d %q %q, %d tries", code, out, errOut, len(w.asked))
		}
		first, _ := envelope.Decode(w.asked[0].Request)
		b := first.Body.(*envelope.Send)
		if own == "" {
			own = first.ID
		}
		if b.SourceMsgID != own || own == "" || b.Text != "Third floor." || !slices.Equal(b.Labels, []string{"it", "urgent"}) || b.ExpiresAt.At.IsZero() {
			t.Errorf("sent: %+v", b)
		}
		for _, a := range w.asked {
			if string(a.Request) != string(w.asked[0].Request) {
				t.Errorf("another request: %s", a.Request)
			}
		}
	}
}

func TestTheRequestsAboutMessagesAreAnsweredInWords(t *testing.T) {
	env, w, _ := sendEnv(t)
	at := envelope.Time{Time: time.Date(2026, 12, 22, 9, 30, 0, 0, time.UTC)}
	env.Zone = time.UTC
	about := envelope.About{ID: "msg-2", Kind: "message", State: "unread", StateChangedAt: at, CreatedAt: at, From: "box/docs/1", To: "extension:notes", Title: "Jam", Labels: []string{"it"}}
	for _, c := range []struct {
		args      []string
		of        any
		out, note string
	}{
		{[]string{"send", "--text", "x"}, &envelope.Sent{MessageID: "msg-1", Delivery: "waits", Duplicate: true}, "Message msg-1 was taken before under this id; it is not sent twice.\n", ""},
		{[]string{"status-of", "--message-id", "msg-1"}, &envelope.Status{MessageID: "msg-1", State: "unclaimed", Reason: "needs_session", StateChangedAt: at}, "msg-1 is unclaimed (needs session) since 2026-12-22 09:30.\n", ""},
		{[]string{"status-of", "--source-msg-id", "r"}, &envelope.Status{MessageID: "msg-1", State: "read", ReplyID: "msg-3", StateChangedAt: at}, "msg-1 is read since 2026-12-22 09:30, answered with msg-3.\n", ""},
		{[]string{"inbox-list", "--all", "--since", "1d"}, &envelope.InboxListed{}, "No messages.\n", ""},
		{[]string{"inbox-list", "--limit", "1"}, &envelope.InboxListed{Total: 3, Truncated: true, Rows: []envelope.Row{{About: about, Excerpt: "Third floor."}}},
			"msg-2  unread  2026-12-22 09:30  Jam: Third floor.\n", "2 more; --limit 0 lists all.\n"},
		{[]string{"inbox-read", "--message-id", "msg-2"}, &envelope.InboxMessage{Message: envelope.Message{About: about, Text: "Third floor.\nAgain."}},
			"ID  msg-2\nKind  message\nState  unread\nFrom  box/docs/1\nTo  extension:notes\nTitle  Jam\nLabels  it\nReceived  2026-12-22 09:30\n\nThird floor.\nAgain.\n", ""},
		{[]string{"inbox-mark", "--message-id", "msg-2", "--state", "read"}, &envelope.InboxMarked{MessageID: "msg-2", State: "read"}, "msg-2 is read.\n", ""},
		{[]string{"inbox-reassign", "--message-id", "msg-2", "--to", "docs"}, &envelope.InboxSent{MessageID: "msg-2", Delivery: "waits"},
			"Message msg-2 was handed over to docs: it comes in only when the user asks for it in a session.\n", ""},
		{[]string{"inbox-reply", "--message-id", "msg-2", "--text", "ok"}, &envelope.InboxSent{MessageID: "msg-4", Delivery: "subscribed", Next: &envelope.Next{Action: "automatic"}},
			"Answer msg-4 to msg-2 was taken; it comes in as soon as its session can take it.\n", ""},
	} {
		w.answer = func(envelope.Envelope) *envelope.Answer { return &envelope.Answer{Of: c.of} }
		code, out, errOut := runDemo(env, append(append([]string{"api"}, c.args...), "--extension", "notes")...)
		if code != 0 || out != c.out || errOut != c.note {
			t.Errorf("%v: %d %q\n%s\nwant\n%s", c.args, code, errOut, out, c.out)
		}
	}
}

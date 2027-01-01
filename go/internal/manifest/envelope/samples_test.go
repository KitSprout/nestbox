package envelope

import (
	"bytes"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"nestbox/internal/decl"
	"nestbox/internal/manifest"
)

func at(hour, minute int) Time { return Time{time.Date(2026, 12, 31, hour, minute, 0, 0, time.UTC)} }

func ptr[T any](v T) *T { return &v }

func raw(s string) json.RawMessage { return json.RawMessage(s) }

func config() *Config {
	return &Config{Name: "relay", Version: "2.0.0", Skipped: []string{"calendar"},
		Targets: map[string][]Target{"person": {{Name: "amy", Title: "Amy"}, {Name: "ζωή"}}, "host": {{Name: "studio-2", Folders: []string{"docs"}}}},
		Choices: Choices{Settings: map[string]json.RawMessage{"dir": raw(`"/home/you/relay"`), "token": raw(`{"set":true}`)},
			Messages: &MessageChoices{Folders: []string{"docs", "website"}, Handling: "task", Task: "Answer it when you can.",
				Deliver: map[string]Deliver{"": {Way: "manual"}, "docs": {Way: "scheduled", Session: "studio/docs/2",
					Timing: &Timing{At: raw(`["09:00","17:30"]`), Days: []string{"mon", "fri"}, CatchUp: ptr(false)}},
					"website": {Way: "scheduled", Timing: &Timing{Every: ptr(Duration(30 * time.Minute))}}},
				Senders: &Senders{All: false, Folders: []string{"docs"}}, Events: map[string]bool{"folder_down": true, "login_expiring": false}},
			Service: OrNull[Switch]{Given: true, Value: &Switch{On: true}}, Health: &HealthChoice{Every: "look"},
			Fetch: &FetchChoice{On: true, Timing: Interval{Every: Duration(30 * time.Minute)}}, Report: &ReportChoice{On: true, Every: "live"}}}
}

func report() *Report {
	ok := Part{State: "ok"}
	return &Report{Since: at(8, 0), Until: at(9, 0), Every: ptr("1h"), TimeZone: "Europe/Berlin",
		Host: ReportHost{ID: "3f9a1c77d2e04b5a", Name: "studio", System: "macos", User: "you", Nestbox: "0.5.0", ClaudeCode: ptr("2.1.352"),
			Login: &Login{Login: "default", Account: ptr("1f2e3d4c"), State: "valid", Expires: Expires{Earlier: ptr(at(12, 0))}}},
		Accounts: Accounts{ok, []Account{{Account: "1f2e3d4c", Email: ptr("you@example.com"), Plan: ptr("max_5x")}}},
		Usage: Usage{ok, []Reading{{Account: "1f2e3d4c", ReadAt: at(8, 30), Login: "default", Plan: ptr("max_5x"), State: "ok",
			Quotas: []Quota{{Kind: "session", Percent: ptr(float64(83) / 2), ResetsAt: ptr(at(11, 0)), Severity: ptr("normal")},
				{Kind: "weekly", Scope: ptr("model-a"), Percent: ptr(float64(12))}}}}},
		Tokens: Tokens{ok, []Hour{{Hour: at(8, 0), Account: ptr("1f2e3d4c"), Model: "model-a", Calls: 14, Input: 5120, Output: 9310,
			CacheWrite5m: 41000, CacheWrite1h: 0, CacheRead: 812000, CostUSD: ptr(0.482113)}}},
		Days: FolderDays{ok, []FolderDay{{Folder: "docs", Day: "2026-12-31", Restarts: 2, UnplannedRestarts: 1, OfflineSeconds: 34,
			UnobservedSeconds: 0, Versions: []string{"2.1.352"}}}}}
}

// samples are envelopes of every type, by the name of their files. A name begins
// with the type; that of an answer goes on with the request it answers, or with
// error and the code.
func samples() map[string]Envelope {
	item := func(id string, i Item) Envelope {
		i.CreatedAt = at(9, 30)
		return Envelope{"item", id, &i}
	}
	ask := func(id, typ string, body any) Envelope { return Envelope{typ, id, body} }
	answer := func(id string, of any) Envelope { return Envelope{"answer", id, &Answer{Of: of}} }
	const asked, own = "msg-01KD7Q2W", "msg-01KD7P9A"
	unknown := report()
	unknown.Every, unknown.Host.ClaudeCode, unknown.Host.Login = ptr("live"), nil, nil
	unknown.Usage = Usage{Part{State: "ok"}, []Reading{{Account: "1f2e3d4c", ReadAt: at(8, 30), Login: "default", State: "unknown", Reason: ptr("no_answer"), Quotas: []Quota{}}}}
	unknown.Tokens, unknown.Days = Tokens{Part{State: "unknown", Reason: ptr("read_failed")}, []Hour{}}, FolderDays{Part{State: "off"}, []FolderDay{}}
	about := About{ID: asked, Kind: "reply", State: "unread", StateChangedAt: at(9, 30), CreatedAt: at(9, 30), From: "studio/docs/2", FromTitle: "Setup", Title: "Lunch on Monday",
		To: "extension:relay", Labels: []string{"release"}, ExpiresAt: ptr(at(18, 0)), ReplyTo: own, SourceMsgID: "mail-4711", Next: &Next{Action: "retry", At: ptr(at(9, 35))}}
	whole := InboxMessage{Message{About: about, Text: "Yes, at noon.\nBring the slides.", Replies: []ReplyID{{ID: "msg-01KD7V2B"}}}}
	claimed := InboxMessage{Message{About: About{ID: asked, Kind: "message", State: "read", StateChangedAt: at(9, 31), CreatedAt: at(9, 30), To: "person:amy", Title: "Lunch on Monday"}, Text: "Lunch?"}}
	out := map[string]Envelope{
		"inbox_list":             ask("r-14", "inbox_list", &InboxList{State: "failed", From: "docs", All: true, Since: &Ago{Before: Duration(24 * time.Hour)}, Until: &Ago{At: at(9, 0)}, Limit: ptr(20)}),
		"inbox_list-unread":      ask("r-15", "inbox_list", &InboxList{}),
		"answer-inbox_list":      answer("r-14", &InboxListed{Total: 21, Truncated: true, Rows: []Row{{about, "Yes, at noon. Bring the slides."}}}),
		"answer-inbox_list-none": answer("r-15", &InboxListed{}),
		"inbox_read":             ask("r-16", "inbox_read", &InboxOne{MessageID: asked}),
		"answer-inbox_read":      answer("r-16", &whole),
		"inbox_claim":            ask("r-17", "inbox_claim", &InboxOne{MessageID: asked}),
		"answer-inbox_claim":     answer("r-17", &claimed),
		"answer-inbox_read-event": answer("r-22", &InboxMessage{Message{About: About{ID: "msg-01KD7S3E", Kind: "event", State: "unread", StateChangedAt: at(9, 30), CreatedAt: at(9, 30), To: "extension:notes"},
			Text: "studio, folder docs: Not online since 2026-12-31 09:20 (exit 1).", Event: &Event{ID: "evt-41", Code: "folder_down", Folder: "docs", State: "open", CreatedAt: at(9, 25)}}}),
		"answer-inbox_claim-event": answer("r-23", &InboxMessage{Message{About: About{ID: "msg-01KD7S3F", Kind: "event", State: "read", StateChangedAt: at(9, 31), CreatedAt: at(9, 30), To: "extension:notes"},
			Text: "studio: ended (login ends soon). It had been open since 2026-12-31 08:00.", Event: &Event{ID: "evt-40", Code: "login_expiring", State: "closed", CreatedAt: at(8, 0), ClosedAt: ptr(at(9, 30))}}}),
		"inbox_mark":            ask("r-18", "inbox_mark", &InboxMark{MessageID: asked, State: "unread"}),
		"answer-inbox_mark":     answer("r-18", &InboxMarked{MessageID: asked, State: "unread"}),
		"inbox_reassign":        ask("r-19", "inbox_reassign", &InboxReassign{MessageID: asked, To: "website"}),
		"answer-inbox_reassign": answer("r-19", &InboxSent{MessageID: asked, Delivery: "waits"}),
		"inbox_reply":           ask("r-21", "inbox_reply", &InboxReply{MessageID: asked, Title: "The demo", Text: "It is online."}),
		"answer-inbox_reply":    answer("r-21", &InboxSent{MessageID: "msg-01KD7V2B", Delivery: "subscribed", Next: &Next{Action: "scheduled", At: ptr(at(17, 30))}}),
		"hello-nestbox":         {"hello", "h-7", &Hello{Nestbox: "0.5.0", Host: &Host{Name: "studio"}, Window: 1, Config: config()}},
		"hello-extension":       {"hello", "h-7", &Hello{}},
		"item-message": item(asked, Item{Kind: "message", Title: "Release notes 1.4", Text: "Post it when it is built.\nBoth languages.", From: "studio/web/1", FromTitle: "Release notes",
			To: "extension:notes", Labels: []string{"release"}, ExpiresAt: ptr(at(18, 0))}),
		"item-message-target": item(asked, Item{Kind: "message", Text: "Lunch?", To: "person:amy"}),
		"item-reply": item(asked, Item{Kind: "reply", Text: "Yes, at noon.", From: "studio/docs/2", FromTitle: "Setup", To: "extension:relay",
			ReplyTo: own, SourceMsgID: "mail-4711"}),
		"item-state":           item("msg-01KD7R5C", Item{Kind: "state", ReplyTo: own, SourceMsgID: "mail-4711", State: "read"}),
		"item-state-unclaimed": item("msg-01KD7R5D", Item{Kind: "state", ReplyTo: own, State: "unclaimed", Reason: "needs_session"}),
		"item-event": item("msg-01KD7S3E", Item{Kind: "event", Text: "studio, folder docs: Not online since 2026-12-31 09:20 (exit 1); nestbox keeps restarting it: if it stays so, see 'nestbox logs --folder docs'.",
			Event: &Event{ID: "evt-41", Code: "folder_down", Folder: "docs", State: "open", CreatedAt: at(9, 25)}}),
		"item-event-closed": item("msg-01KD7S3F", Item{Kind: "event", Text: "studio: ended (login ends soon). It had been open since 2026-12-31 08:00.",
			Event: &Event{ID: "evt-40", Code: "login_expiring", State: "closed", CreatedAt: at(8, 0), ClosedAt: ptr(at(9, 30))}}),
		"report":                {"report", "rep-01KD7T1A", report()},
		"report-unknown":        {"report", "rep-01KD7T1B", unknown},
		"notice-config_changed": {"notice", "n-12", &Notice{What: "config_changed", Config: config()}},
		"notice-stopping":       {"notice", "n-13", &Notice{What: "stopping"}},
		"ack":                   {"ack", asked, &Ack{Outcome: "done"}},
		"ack-later":             {"ack", asked, &Ack{Outcome: "later", Reason: "the server does not answer"}},
		"ack-failed":            {"ack", asked, &Ack{Outcome: "failed", Reason: "the page has no such section"}},
		"health":                {"health", "s-1", &Health{State: "ok", Message: "connected to example.com as amy"}},
		"health-problem":        {"health", "s-2", &Health{State: "problem", Message: "signed out"}},
		"page":                  {"page", "s-3", &Page{URL: "http://127.0.0.1:8420/"}},
		"send": ask("r-1", "send", &Send{Title: "Backup of 31 December", Text: "The backup failed: the disk is full.", To: "docs", SourceMsgID: "backup-2026-12-31",
			Labels: []string{"backup"}, ExpiresAt: &Moment{After: Duration(48 * time.Hour)}, Handling: "data"}),
		"send-reply": ask("r-2", "send", &Send{Text: "built in 41 s", ReplyTo: asked}),
		"send-target": ask("r-3", "send", &Send{Text: "Is the report ready?", SourceMsgID: "mail-4711", From: "person:amy", Group: "team", ExpiresAt: &Moment{At: at(18, 0)},
			Sender: &Sender{Title: "Amy", AccountID: "u-17", Mail: "amy@example.com", Device: "laptop", Host: "amys-laptop", SentAt: ptr(at(9, 29))}}),
		"answer-send":           answer("r-1", &Sent{MessageID: own, Delivery: "subscribed", Next: &Next{Action: "next_turn"}}),
		"answer-send-later":     answer("r-2", &Sent{MessageID: own, Delivery: "subscribed", Next: &Next{Action: "scheduled", At: ptr(at(17, 30))}}),
		"answer-send-waits":     answer("r-3", &Sent{MessageID: own, Delivery: "waits", Duplicate: true}),
		"targets":               ask("r-4", "targets", &Targets{Scheme: "person", Targets: []Target{{Name: "amy", Title: "Amy"}, {Name: "ζωή"}, {Name: "bob b"}}}),
		"targets-folders":       ask("r-5", "targets", &Targets{Scheme: "host", Targets: []Target{{Name: "studio-2", Folders: []string{"docs", "website"}}}}),
		"targets-none":          ask("r-6", "targets", &Targets{Scheme: "person", Targets: []Target{}}),
		"answer-targets":        answer("r-4", &Registered{LeftOut: []LeftOut{{Name: "bob b", Reason: "a name has letters, digits, '.', '_' and '-' only"}}}),
		"progress":              ask("r-7", "progress", &Progress{MessageID: asked, State: "delivered", Note: "on her phone"}),
		"answer-progress":       answer("r-7", nil),
		"config":                ask("r-8", "config", &None{}),
		"answer-config":         answer("r-8", config()),
		"answer-config-service": answer("r-9", &Config{Name: "notes", Version: "1.0.0", Choices: Choices{Service: OrNull[Switch]{Given: true}}}),
		"poll":                  ask("r-10", "poll", &Poll{Wait: ptr(Duration(30 * time.Second)), Limit: ptr(5)}),
		"answer-poll":           answer("r-10", &Polled{Items: []Envelope{item(asked, Item{Kind: "message", Text: "Lunch?", To: "extension:notes", From: "studio/web/1"})}}),
		"answer-poll-none":      answer("r-11", &Polled{Items: []Envelope{}}),
		"answer-ack":            answer(asked, nil),
		"status_of":             ask("r-12", "status_of", &StatusOf{SourceMsgID: "mail-4711"}),
		"status_of-id":          ask("r-13", "status_of", &StatusOf{MessageID: own}),
		"answer-status_of":      answer("r-12", &Status{MessageID: own, SourceMsgID: "mail-4711", State: "read", StateChangedAt: at(9, 31), ReplyID: asked}),
		"answer-status_of-unclaimed": answer("r-13", &Status{MessageID: own, State: "unclaimed", StateChangedAt: at(9, 31), Reason: "waiting",
			Next: &Next{Action: "scheduled", At: ptr(at(17, 30))}}),
		"answer-error-line": {"answer", "", &Answer{Error: Refuse(BadArguments, "the line is not one JSON object")}},
	}
	for i, m := range map[string]string{BadArguments: "text is missing", UnknownOperation: `there is no envelope of the type "sing"`,
		NotAllowed: "the user did not choose the folder website for relay", NotFound: "there is no message msg-01KD7P9A of relay",
		TargetUnknown: "there is no folder nowhere", TargetAmbiguous: "relay and mail both have the target person:amy",
		TooLarge: "the text has 70 KB, more than 64", TooMany: "more than 20 messages in a minute", Full: "the inbox is full",
		Internal: "the message could not be written"} {
		out["answer-error-"+i] = Envelope{"answer", "r-20", &Answer{Error: Refuse(i, "%s", m)}}
	}
	return out
}

// requestOf is the request a sample of an answer answers, by its name.
func requestOf(name string) string {
	return strings.Split(strings.TrimPrefix(name, "answer-"), "-")[0]
}

// writeSamples, set to 1, writes the samples instead of comparing them.
const writeSamples = "NESTBOX_WRITE_SAMPLES"

// published is where the samples stand for the authors of extensions.
var published = filepath.Join("..", "..", "..", "..", "examples", "envelopes", strconv.Itoa(manifest.Interface))

// Each envelope is written as its sample in testdata/envelopes, the sample is read
// back whole and written once more as it was, and the copy for the authors of
// extensions is the same. A sample changes only by what is added to the contract.
func TestTheEnvelopesKeepTheirForm(t *testing.T) {
	have := samples()
	dirs := []string{filepath.Join("testdata", "envelopes", strconv.Itoa(manifest.Interface)), published}
	for name, e := range have {
		line, err := Encode(e)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		for _, dir := range dirs {
			file := filepath.Join(dir, name+".json")
			if os.Getenv(writeSamples) == "1" {
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(file, append(line, '\n'), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if want, err := os.ReadFile(file); err != nil || string(want) != string(line)+"\n" {
				t.Errorf("%s is not as its sample (%v); written with %s=1 it would be\n%s", file, err, writeSamples, line)
			}
		}
		got, refused := Decode(line)
		if refused != nil {
			t.Errorf("%s is refused: %v", name, refused)
			continue
		}
		if a, ok := got.Body.(*Answer); ok && a.Error == nil {
			if a.Of, err = a.To(requestOf(name)); err != nil {
				t.Errorf("%s: %v", name, err)
			}
		} else if ok {
			a.Of = nil
		}
		if again, err := Encode(got); err != nil || !bytes.Equal(again, line) {
			t.Errorf("%s is written again as\n%s\nand was\n%s (%v)", name, again, line, err)
		}
		if got.Type != e.Type || got.ID != e.ID {
			t.Errorf("%s is read as %s %s", name, got.Type, got.ID)
		}
	}
	for _, dir := range dirs {
		files, _ := filepath.Glob(filepath.Join(dir, "*.json"))
		for _, f := range files {
			if _, ok := have[strings.TrimSuffix(filepath.Base(f), ".json")]; !ok {
				t.Errorf("%s is a sample of nothing", f)
			}
		}
	}
}

// No type, no kind of item, no code and no field is without a sample.
func TestEveryPartOfTheContractHasASample(t *testing.T) {
	have := samples()
	types, answered, kinds, codes := map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}
	fields := map[string]map[string]bool{}
	for name, e := range have {
		types[e.Type] = true
		if name != e.Type && !strings.HasPrefix(name, e.Type+"-") {
			t.Errorf("the sample %s is of the type %s", name, e.Type)
		}
		line, _ := Encode(e)
		var top map[string]any
		_ = json.Unmarshal(line, &top)
		of := e.Type
		switch b := e.Body.(type) {
		case *Answer:
			if of = "answer"; b.Error != nil {
				codes[b.Error.Code] = true
			} else {
				of = "answer to " + requestOf(name)
				answered[requestOf(name)] = true
			}
		case *Item:
			kinds[b.Kind] = true
		}
		if fields[of] == nil {
			fields[of] = map[string]bool{}
		}
		pathsOf(top, "", fields[of])
	}
	// lacks names the fields of a form that no sample of it has.
	lacks := func(of string, form any) {
		var want []string
		eachField(reflect.TypeOf(form), "", func(path string, _ reflect.StructField) { want = append(want, path) })
		for _, w := range want {
			if !fields[of][w] {
				t.Errorf("no sample of %s has the field %s", of, w)
			}
		}
	}
	// Two requests with the same form of answer have their samples together.
	for _, x := range Types {
		for _, y := range Types {
			if x.Answer != nil && reflect.TypeOf(x.Answer) == reflect.TypeOf(y.Answer) {
				maps.Copy(fields["answer to "+x.Name], fields["answer to "+y.Name])
			}
		}
	}
	for _, x := range Types {
		if !types[x.Name] {
			t.Errorf("no sample of the type %s", x.Name)
		}
		if x.Name != "answer" {
			lacks(x.Name, x.Form)
		}
		if x.Request() && !answered[x.Name] {
			t.Errorf("no sample of the answer to %s", x.Name)
		}
		if x.Answer != nil {
			lacks("answer to "+x.Name, x.Answer)
		}
	}
	for _, k := range Kinds {
		if !kinds[k.Name] {
			t.Errorf("no sample of the kind %s", k.Name)
		}
	}
	for _, c := range Errors {
		if !codes[c.Name] {
			t.Errorf("no sample of the code %s", c.Name)
		}
	}
}

// pathsOf notes the fields that a value has, a list's by those of its members.
func pathsOf(v any, at string, into map[string]bool) {
	switch v := v.(type) {
	case []any:
		for _, one := range v {
			pathsOf(one, at, into)
		}
	case map[string]any:
		for k, one := range v {
			path := strings.TrimPrefix(at+"."+k, ".")
			into[path] = true
			pathsOf(one, path, into)
			pathsOf(one, strings.TrimPrefix(at+".*", "."), into) // as a member of a map
		}
	}
}

// eachField calls do for the fields of a form, those of a map's values under *.
func eachField(t reflect.Type, at string, do func(path string, f reflect.StructField)) {
	if in, ok := reflect.Zero(t).Interface().(interface{ Inner() reflect.Type }); ok {
		t = in.Inner()
	}
	switch t.Kind() {
	case reflect.Pointer, reflect.Slice:
		eachField(t.Elem(), at, do)
	case reflect.Map:
		eachField(t.Elem(), strings.TrimPrefix(at+".*", "."), do)
	case reflect.Struct:
		if reflect.PointerTo(t).Implements(unmarshaler) {
			return
		}
		for i := range t.NumField() {
			f := t.Field(i)
			if f.Anonymous {
				eachField(f.Type, at, do)
				continue
			}
			name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			path := strings.TrimPrefix(at+"."+name, ".")
			do(path, f)
			eachField(f.Type, path, do)
		}
	}
}

func TestTheContractIsDeclaredWhole(t *testing.T) {
	d := decl.New("test")
	d.ProtocolType(Types...)
	d.ItemKind(Kinds...)
	d.ProtocolError(Errors...)
	for _, err := range decl.Check(d) {
		t.Error(err)
	}
	// Every field at every depth says what it is.
	for _, x := range Types {
		for _, form := range []any{x.Form, x.Answer} {
			if form == nil {
				continue
			}
			eachField(reflect.TypeOf(form), "", func(path string, f reflect.StructField) {
				if f.Tag.Get("doc") == "" || strings.HasPrefix(path, ".") {
					t.Errorf("%s: the field %q has no doc or no name", x.Name, path)
				}
				if f.Tag.Get("need") != "" && strings.Contains(f.Tag.Get("json"), "omit") {
					t.Errorf("%s: %s is always there and may be left out", x.Name, path)
				}
				if f.Tag.Get("need") == "" && !strings.Contains(f.Tag.Get("json"), "omit") {
					t.Errorf("%s: %s may be left out and never is", x.Name, path)
				}
			})
		}
	}
	// The kinds are those a manifest can subscribe to, and their fields are an
	// item's.
	var names []string
	eachField(reflect.TypeFor[Item](), "", func(path string, _ reflect.StructField) { names = append(names, path) })
	for _, k := range Kinds {
		for _, f := range k.Fields {
			if !slices.Contains(names, f) {
				t.Errorf("an item has no field %s, which the kind %s names", f, k.Name)
			}
		}
	}
}

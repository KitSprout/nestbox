package extensions_test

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
	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/installed"
	"nestbox/internal/coretest"
	"nestbox/internal/coretest/laterpart"
	"nestbox/internal/decl"
	"nestbox/internal/extensions"
	"nestbox/internal/extensions/requests"
	"nestbox/internal/extform"
	"nestbox/internal/layout"
	"nestbox/internal/manifest"
	"nestbox/internal/manifest/ack"
	"nestbox/internal/manifest/envelope"
	"nestbox/internal/store"
)

// taker is a module that handed something over.
type taker struct {
	c     core.Core
	waits map[string]string // the extension that has it, by the id
	said  []ack.Said
	far   []string // how far the messages have come, as it was told
	asks  []installed.Poll
	gives func(done func([]envelope.Envelope, error)) // what is asked for
}

func (*taker) Name() string       { return "taker" }
func (*taker) Declare(*decl.Decl) {}
func (k *taker) Start(c core.Core) error {
	k.c = c
	core.Extensions(c).AcknowledgedBy(func(name, id string, said ack.Said) (bool, error) {
		if k.waits[id] != name {
			return false, nil
		}
		k.said = append(k.said, said)
		return true, nil
	})
	core.Extensions(c).PolledBy(func(name string, asks installed.Poll, done func([]envelope.Envelope, error)) {
		asks.Extension = name
		k.asks = append(k.asks, asks)
		k.gives(done)
	})
	core.Extensions(c).ProgressedBy(func(_ *store.Tx, name, id, state, note string) (bool, error) {
		if k.waits[id] != name {
			return false, nil
		}
		k.far = append(k.far, id+" "+state+" "+note)
		return true, nil
	})
	return nil
}

const two = `{"interface": 2, "version": "1.2.0", "brief": "b", "name": `

const withCommand = `, "commands": [{"name": "go", "kind": "query", "brief": "b", "run": ["sh"]}`

type asks struct {
	*coretest.Harness
	t *testing.T
	k *taker
}

// place writes an extension's manifest and its row.
func place(t *testing.T, lay layout.Layout, name, text string, r extform.Record) {
	t.Helper()
	dir := filepath.Join(lay.Home, name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, manifest.File), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	r.Source = extform.Source{Kind: extform.FromFolder, Address: dir}
	save(t, lay, name, r)
}

func newAsks(t *testing.T) *asks {
	t.Helper()
	w := &asks{t: t, k: &taker{waits: map[string]string{"rep-1": "notes", "msg-1": "carries"}}}
	w.Harness = coretest.New(t, coretest.Options{Before: func(lay layout.Layout) {
		place(t, lay, "notes", two+`"notes", "settings": [{"key": "token", "ask": "T", "secret": true, "optional": true},
			{"key": "place", "ask": "P", "default": "attic"}, {"key": "count", "ask": "C", "type": "number", "default": 3}, {"key": "loud", "ask": "L", "type": "switch"},
			{"key": "none", "ask": "N", "optional": true}], "report": {"every": "1h", "run": ["sh"]}, "optional": ["calendar"], "calendar": {}`+withCommand+`]}`,
			extform.Record{Settings: map[string]string{"loud": manifest.On}, Report: &manifest.ReportChoice{On: true, Every: time.Hour}})
		place(t, lay, "former", strings.Replace(two, "2", "1", 1)+`"former"`+withCommand+`]}`, extform.Record{})
		place(t, lay, "rests", two+`"rests", "service": {"run": ["sh"]}}`, extform.Record{})
		place(t, lay, "carries", two+`"carries", "messages": {"subscribe": [{"kind": "message"}]}, "inbox": {"schemes": [
			{"scheme": "person", "names": ["person", "people"]}, {"scheme": "host", "names": ["computer", "computers"], "folders": true}]}}`, extform.Record{})
		place(t, lay, "passes", two+`"passes", "optional": ["messages", "inbox"], "messages": {"subscribe": [{"kind": "message"}], "later": 1}, "inbox": {"schemes": [
			{"scheme": "person", "names": ["person", "people"]}]}`+withCommand+`]}`, extform.Record{})
		place(t, lay, "well", two+`"well", "health": {"run": ["sh"]}`+withCommand+`]}`, extform.Record{})
		place(t, lay, "odd", two+`"odd", "service": {"runs": ["sh"]}}`, extform.Record{})
		place(t, lay, "broken", "{", extform.Record{})
	}}, extensions.New(), w.k)
	return w
}

// ask makes the request that line is, as the extension name with the credential.
func (w *asks) ask(name, credential, line string) (envelope.Envelope, *envelope.Answer) {
	w.t.Helper()
	var reply extform.RequestReply
	w.Decode(w.Call(coretest.Other(), false, extform.OpRequest, extform.RequestArgs{Extension: name, Credential: credential, Request: json.RawMessage(line)}), &reply)
	e, refused := envelope.Decode(reply.Answer)
	if refused != nil {
		w.t.Fatalf("no envelope: %s\n%s", refused.Message, reply.Answer)
	}
	return e, e.Body.(*envelope.Answer)
}

const askConfig = `{"protocol":2,"type":"config","id":"r-1"}`

func TestAnExtensionIsKnownByItsOwnCredentialAloneAndEveryOneHasOne(t *testing.T) {
	t.Parallel()
	w := newAsks(t)
	creds := map[string]string{}
	for _, name := range []string{"notes", "former", "rests", "broken"} {
		if creds[name] = extform.Credential(w.Layout, name); len(creds[name]) != 64 {
			t.Fatalf("%s has the credential %q", name, creds[name])
		}
		at := filepath.Join(w.Layout.ExtensionSecrets(name), ".credential")
		if info, err := os.Stat(at); err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v, %v", at, info, err)
		}
	}
	if _, a := w.ask("notes", creds["notes"], askConfig); a.Error != nil {
		t.Errorf("its own: %+v", a.Error)
	}
	for what, c := range map[string][2]string{"another's": {"notes", creds["former"]}, "none": {"notes", ""}, "the hash": {"notes", w.hash("notes")},
		"nobody": {"nobody", creds["notes"]}, "a path": {"../notes", creds["notes"]}} {
		if e, a := w.ask(c[0], c[1], askConfig); a.Error == nil || a.Error.Code != envelope.NotAllowed || a.Error.Retry || e.ID != "r-1" {
			t.Errorf("%s: %+v", what, a.Error)
		}
	}
	// What it says of itself counts for nothing.
	if _, a := w.ask("former", creds["former"], strings.Replace(askConfig, `"id"`, `"name":"notes","extension":"notes","id"`, 1)); a.Error == nil {
		t.Error("former got the configuration of notes")
	}
	w.Restart()
	w.Settle()
	if got := extform.Credential(w.Layout, "notes"); got != creds["notes"] {
		t.Error("a start made it anew")
	}
	b, err := json.Marshal(w.Logs.Records())
	if err != nil {
		t.Fatal(err)
	}
	log := string(b)
	if !strings.Contains(log, "extensions.request") {
		t.Error("the refusals are not in the log")
	}
	for name, c := range creds {
		if strings.Contains(log, c) || strings.Contains(log, w.hash(name)) {
			t.Errorf("the credential of %s is in the log", name)
		}
	}
}

func (w *asks) hash(name string) string {
	w.t.Helper()
	r, ok := coretest.ExtensionRow(w.Layout, name)
	if !ok {
		w.t.Fatal(name)
	}
	return r.Credential
}

func TestACredentialThatIsGoneOrWrongIsMadeAnewAtTheStart(t *testing.T) {
	t.Parallel()
	w := newAsks(t)
	was := extform.Credential(w.Layout, "notes")
	at := filepath.Join(w.Layout.ExtensionSecrets("notes"), ".credential")
	for what, change := range map[string]func() error{"gone": func() error { return os.Remove(at) }, "cut off": func() error { return os.WriteFile(at, []byte(was[:20]), 0o600) }} {
		if err := change(); err != nil {
			t.Fatal(err)
		}
		w.Restart()
		w.Settle()
		now := extform.Credential(w.Layout, "notes")
		if _, a := w.ask("notes", now, askConfig); now == was || len(now) != 64 || a.Error != nil {
			t.Errorf("%s: %q, %+v", what, now, a.Error)
		}
		if _, a := w.ask("notes", was, askConfig); a.Error == nil {
			t.Errorf("%s: the one before still counts", what)
		}
	}
}

// One of an earlier version that has messages, whose file is gone: its row and what it
// sends by follow the new one.
func TestAnExtensionWithMessagesWhoseCredentialIsGoneIsGivenAnother(t *testing.T) {
	t.Parallel()
	k := &taker{}
	w := coretest.New(t, coretest.Options{Before: func(lay layout.Layout) {
		place(t, lay, "chat", strings.Replace(two, "2", "1", 1)+`"chat", "messages": {"send": "s"}}`, extform.Record{Messages: &extform.Sending{Credential: "gone", Folders: []string{"web"}}})
	}}, extensions.New(), k)
	w.Settle()
	cred := extform.Credential(w.Layout, "chat")
	s, ok := core.Extensions(k.c).Sending("chat")
	r, _ := coretest.ExtensionRow(w.Layout, "chat")
	if !ok || !s.Holds(cred) || !r.Known(cred) || !r.Messages.Holds(cred) {
		t.Errorf("%q: sends %v, the row %+v", cred, ok, r.Record.Messages)
	}
}

// One that is added has a credential before anything of it is run, whatever
// it asks for, and one that a change gives none keeps its own.
func TestAnAddedExtensionHasACredentialAndAChangeLeavesIt(t *testing.T) {
	t.Parallel()
	w := newAsks(t)
	change := func(kind string, content any) {
		t.Helper()
		resp := w.Call(coretest.Terminal(), true, kind, content)
		var p struct{ ID string }
		if !resp.OK || resp.DecodeData(&p) != nil {
			t.Fatalf("%s: %+v", kind, resp.Error)
		}
		w.Call(coretest.Terminal(), true, coredecl.OpConfirm, map[string]string{"id": p.ID})
		w.Settle()
	}
	dir := filepath.Join(w.Layout.Home, "later")
	_ = os.MkdirAll(dir, 0o700)
	if err := os.WriteFile(filepath.Join(dir, manifest.File), []byte(two+`"later"`+withCommand+`]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var l extform.LookReply
	w.Decode(w.Call(coretest.Terminal(), true, extform.OpLook, extform.LookArgs{Source: api.Text(dir), Environ: []api.Text{api.Text("PATH=" + os.Getenv("PATH"))}}), &l)
	change(extform.KindAdd, extform.AddContent{Source: dir, Name: "later", Look: l.Look})
	first := extform.Credential(w.Layout, "later")
	if _, a := w.ask("later", first, askConfig); first == "" || a.Error != nil {
		t.Fatalf("%q, %+v", first, a.Error)
	}
	r, _ := coretest.ExtensionRow(w.Layout, "later")
	change(extform.KindSet, extform.SetContent{Extension: "later", From: r.Revision})
	if now, _ := coretest.ExtensionRow(w.Layout, "later"); now.Revision != r.Revision+1 {
		t.Fatalf("not changed: %+v", now)
	}
	if _, a := w.ask("later", first, askConfig); a.Error != nil || extform.Credential(w.Layout, "later") != first {
		t.Errorf("after a change: %+v", a.Error)
	}
}

func TestTheConfigurationIsWhatTheUserChoseByItsTypes(t *testing.T) {
	t.Parallel()
	w := newAsks(t)
	secret := filepath.Join(w.Layout.ExtensionSecrets("notes"), "token")
	if err := os.WriteFile(secret, []byte("hunter2"), 0o600); err != nil {
		t.Fatal(err)
	}
	e, a := w.ask("notes", extform.Credential(w.Layout, "notes"), askConfig)
	const want = `{"choices":{"report":{"every":"1h","on":true},"settings":{"count":3,"loud":true,"place":"attic","token":{"set":true}}},` +
		`"name":"notes","skipped":["calendar"],"version":"1.2.0"}`
	var of map[string]any
	_ = json.Unmarshal(a.Of.(json.RawMessage), &of)
	if got, _ := json.Marshal(of); string(got) != want || e.ID != "r-1" {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

func TestWhatNobodyChoseOrDeclaresAnyMoreInTheConfiguration(t *testing.T) {
	t.Parallel()
	w := newAsks(t)
	if _, a := w.ask("well", extform.Credential(w.Layout, "well"), askConfig); a.Error != nil || !strings.Contains(string(a.Of.(json.RawMessage)), `"health":{"every":"look"}`) {
		t.Errorf("a check: %+v %s", a.Error, a.Of)
	}
	m := &manifest.Manifest{Inbox: &manifest.Inbox{Schemes: []manifest.Scheme{{Scheme: "person", Names: []string{"person", "people"}}}}}
	out, err := requests.ConfigOf("n", m, &extform.Choices{}, []extform.Target{{Scheme: "person", Name: "amy", Folders: []string{"docs"}}, {Scheme: "ticket", Name: "42"}})
	if got, _ := json.Marshal(out.Targets); err != nil || string(got) != `{"person":[{"name":"amy"}]}` {
		t.Errorf("targets of a manifest before: %s, %v", got, err)
	}
}

func TestEveryRefusalHasItsCodeAndTheIDOfWhatWasAsked(t *testing.T) {
	t.Parallel()
	w := newAsks(t)
	for what, c := range map[string]struct{ name, line, code, id, says string }{
		"of interface 1":        {"former", askConfig, envelope.NotAllowed, "r-1", "former cannot be used now: interface 1 is not served by this version; once it is written for interface 2, run 'nestbox extensions update former'"},
		"a manifest wrong":      {"odd", askConfig, envelope.NotAllowed, "r-1", "odd cannot be used now: "},
		"no inbox, targets":     {"notes", `{"protocol":2,"type":"targets","id":"r-6","scheme":"person","targets":[]}`, envelope.NotAllowed, "r-6", "no inbox extension"},
		"no inbox, progress":    {"notes", `{"protocol":2,"type":"progress","id":"r-7","message_id":"msg-1","state":"read"}`, envelope.NotAllowed, "r-7", "no inbox extension"},
		"an inbox passed over":  {"passes", `{"protocol":2,"type":"targets","id":"r-6","scheme":"person","targets":[]}`, envelope.NotAllowed, "r-6", "passes asks for inbox, which this version of nestbox does not run"},
		"another scheme":        {"carries", `{"protocol":2,"type":"targets","id":"r-8","scheme":"ticket","targets":[]}`, envelope.BadArguments, "r-8", `scheme is "ticket"`},
		"no list of targets":    {"carries", `{"protocol":2,"type":"targets","id":"r-9","scheme":"person"}`, envelope.BadArguments, "r-9", "targets is missing"},
		"a title of two lines":  {"carries", `{"protocol":2,"type":"targets","id":"r-9","scheme":"person","targets":[{"name":"a","title":"x\ny"}]}`, envelope.BadArguments, "r-9", "targets[0].title"},
		"no message of its own": {"carries", `{"protocol":2,"type":"progress","id":"r-10","message_id":"rep-1","state":"read"}`, envelope.NotFound, "r-10", "no message rep-1"},
		"a state of 1":          {"carries", `{"protocol":2,"type":"progress","id":"r-11","message_id":"msg-1","state":"done"}`, envelope.BadArguments, "r-11", "state"},
		"send":                  {"carries", `{"protocol":2,"type":"send","id":"r-12","text":"x"}`, envelope.UnknownOperation, "r-12", "does not answer send"},
		"a broken manifest":     {"broken", askConfig, envelope.NotAllowed, "r-1", "broken cannot be used now"},
		"no type there is":      {"notes", `{"protocol":2,"type":"dance","id":"r-2"}`, envelope.UnknownOperation, "r-2", `"dance"`},
		"one not answered yet":  {"notes", `{"protocol":2,"type":"status_of","id":"r-3","message_id":"msg-1"}`, envelope.UnknownOperation, "r-3", "does not answer status_of"},
		"nothing to ask for":    {"notes", `{"protocol":2,"type":"poll","id":"r-3"}`, envelope.NotAllowed, "r-3", "notes has nothing to ask for: its manifest has no messages"},
		"nestbox's own":         {"notes", `{"protocol":2,"type":"notice","id":"r-4","what":"stopping"}`, envelope.BadArguments, "r-4", "no request"},
		"another number":        {"notes", `{"protocol":3,"type":"config","id":"r-5"}`, envelope.BadArguments, "r-5", "protocol is 3"},
		"a field that is wrong": {"notes", `{"protocol":2,"type":"ack","id":"rep-1","outcome":"fine"}`, envelope.BadArguments, "rep-1", "outcome"},
		"nothing handed over":   {"notes", `{"protocol":2,"type":"ack","id":"rep-2","outcome":"done"}`, envelope.NotFound, "rep-2", "rep-2"},
		"no envelope":           {"notes", `[1]`, envelope.BadArguments, "", "not one JSON object"},
	} {
		e, a := w.ask(c.name, extform.Credential(w.Layout, c.name), c.line)
		if a.Error == nil || a.Error.Code != c.code || e.ID != c.id || a.Error.Retry || !strings.Contains(a.Error.Message, c.says) {
			t.Errorf("%s: id %q, %+v", what, e.ID, a.Error)
		}
	}
	if len(w.k.said) != 0 {
		t.Errorf("taken: %+v", w.k.said)
	}
}

func TestAnInboxExtensionRegistersItsTargetsByTheirSchemesAndIsToldWhatWasLeftOut(t *testing.T) {
	t.Parallel()
	w := newAsks(t)
	cred := extform.Credential(w.Layout, "carries")
	register := func(scheme, list string) *envelope.Registered {
		t.Helper()
		_, a := w.ask("carries", cred, `{"protocol":2,"type":"targets","id":"r-1","scheme":"`+scheme+`","targets":`+list+`}`)
		of, err := a.To("targets")
		if a.Error != nil || err != nil {
			t.Fatalf("%s: %+v, %v", list, a.Error, err)
		}
		return of.(*envelope.Registered)
	}
	register("host", `[{"name":"studio-2","folders":["docs","web/3"]},{"name":"odd","folders":["a\nb"]}]`)
	out := register("person", `[{"name":"amy","title":"Amy"},{"name":"\u5c0f\u660e","folders":["docs"]},{"name":"bob b"},{"name":"Zoe\u0308"},{"name":"Zo\u00eb"}]`).LeftOut
	if len(out) != 2 || out[0].Name != "bob b" || !strings.Contains(out[0].Reason, "not ' '") || !strings.Contains(out[1].Reason, "there twice") {
		t.Errorf("left out: %+v", out)
	}
	targets := func() string {
		t.Helper()
		_, a := w.ask("carries", cred, askConfig)
		of, err := a.To("config")
		if a.Error != nil || err != nil {
			t.Fatalf("%+v, %v", a.Error, err)
		}
		b, _ := json.Marshal(of.(*envelope.Config).Targets)
		return string(b)
	}
	const hosts = `"host":[{"name":"studio-2","folders":["docs","web/3"]}]`
	if got := targets(); got != `{`+hosts+`,"person":[{"name":"amy","title":"Amy"},{"name":"`+"\u5c0f\u660e"+`"},{"name":"Zoë"}]}` {
		t.Errorf("kept: %s", got)
	}
	register("person", `[]`) // the whole list of the scheme, and of that alone
	w.Restart()
	if got := targets(); got != `{`+hosts+`}` {
		t.Errorf("after an empty list and a start: %s", got)
	}
	if e := w.state("carries"); e != "ok " {
		t.Errorf("it rests: %s", e)
	}
	// While it asks for something that is not run yet it rests, and that is answered all the same.
	file := filepath.Join(w.Layout.Home, "carries", manifest.File)
	b, err := os.ReadFile(file)
	if err == nil {
		err = os.WriteFile(file, []byte(strings.Replace(string(b), "{", "{"+laterpart.Field+", ", 1)), 0o600)
	}
	if err != nil {
		t.Fatal(err)
	}
	register("person", `[{"name":"kim"}]`)
	if got := targets(); got != `{`+hosts+`,"person":[{"name":"kim"}]}` {
		t.Errorf("while it rests: %s", got)
	}
	if e := w.state("carries"); e != "problem "+laterpart.Says {
		t.Errorf("it is run: %s", e)
	}
}

func (w *asks) state(name string) string {
	w.t.Helper()
	out := ""
	core.Extensions(w.k.c).Listed(name, func(rows []extform.Listed, _ error) { out = rows[0].State + " " + rows[0].Reason })
	w.Settle()
	return out
}

func TestTheProgressOfAMessageReachesTheInboxInOneLine(t *testing.T) {
	t.Parallel()
	w := newAsks(t)
	cred := extform.Credential(w.Layout, "carries")
	for _, state := range []string{"held", "delivered", "unclaimed", "read", "answered", "failed"} {
		if _, a := w.ask("carries", cred, `{"protocol":2,"type":"progress","id":"r-1","message_id":"msg-1","state":"`+state+`","note":"on her\u0007phone\nmore"}`); a.Error != nil {
			t.Errorf("%s: %+v", state, a.Error)
		}
	}
	if len(w.k.far) != 6 || w.k.far[2] != "msg-1 unclaimed on her phone more" {
		t.Errorf("%q", w.k.far)
	}
}

func TestAnAcknowledgementReachesWhoHandedItOverWithAReasonOfOneLine(t *testing.T) {
	t.Parallel()
	w := newAsks(t)
	cred := extform.Credential(w.Layout, "notes")
	for _, more := range []string{`"outcome":"done"`, `"outcome":"later","reason":"no\u001broute\rmore","colour":"red"`, `"outcome":"failed"`} {
		if _, a := w.ask("notes", cred, `{"protocol":2,"type":"ack","id":"rep-1",`+more+`}`); a.Error != nil {
			t.Errorf("%s: %+v", more, a.Error)
		}
	}
	if want := []ack.Said{{Outcome: "done"}, {Outcome: "later", Reason: "no route"}, {Outcome: "failed", Reason: "it failed and gave no reason"}}; !slices.Equal(w.k.said, want) {
		t.Errorf("%+v", w.k.said)
	}
}

// The parts of capabilities that this version does not run yet have their form already.
func TestEveryPartOfTheChoicesHasItsPlaceInTheConfiguration(t *testing.T) {
	t.Parallel()
	chosen := &extform.Choices{Messages: &extform.MessageChoices{Folders: []string{"docs"}, Handling: "task", Task: "Answer.", Senders: &extform.Who{Folders: []string{"web"}}, Events: map[string]bool{"folder_down": true}},
		Service: &extform.ServiceChoice{On: true}, Health: &extform.EveryChoice{Every: "look"}, Fetch: &extform.FetchChoice{On: true, Timing: extform.FetchTiming{Every: "30m"}},
		Report: &extform.ReportEvery{On: true, Every: "live"}, Sessions: map[string]extform.Who{"go": {All: true}}}
	for what, c := range map[string]struct {
		m    manifest.Manifest
		want string
	}{
		"all": {manifest.Manifest{Messages: &manifest.Messages{Send: "s"}, Service: &manifest.Service{}}, `{"messages":{"folders":["docs"],"handling":"task","task":"Answer.","senders":{"all":false,"folders":["web"]},"events":{"folder_down":true}},` +
			`"service":{"on":true},"health":{"every":"look"},"fetch":{"on":true,"timing":{"every":"30m"}},"report":{"on":true,"every":"live"}}`},
		"it sends nothing": {manifest.Manifest{Messages: &manifest.Messages{}}, `{"messages":{"senders":{"all":false,"folders":["web"]},"events":{"folder_down":true}},"health":{"every":"look"},"fetch":{"on":true,"timing":{"every":"30m"}},"report":{"on":true,"every":"live"}}`},
	} {
		out, err := requests.ConfigOf("n", &c.m, chosen, nil)
		if err != nil {
			t.Fatal(err)
		}
		if got, _ := json.Marshal(out.Choices); string(got) != c.want {
			t.Errorf("%s:\n%s\nwant\n%s", what, got, c.want)
		}
	}
	out, err := requests.ConfigOf("n", &manifest.Manifest{Service: &manifest.Service{}}, &extform.Choices{}, nil)
	if got, _ := json.Marshal(out.Choices); err != nil || string(got) != `{"service":null}` {
		t.Errorf("nobody was asked: %s, %v", got, err)
	}
}

// What a program asks for is asked of the inbox with its limit and its wait, and only where
// the extension has an entry whose items it asks for itself.
func TestAProgramAsksForItsItems(t *testing.T) {
	t.Parallel()
	w := newAsks(t)
	poll := func(name, more string) *envelope.Answer {
		t.Helper()
		_, a := w.ask(name, extform.Credential(w.Layout, name), `{"protocol":2,"type":"poll","id":"r-1"`+more+`}`)
		return a
	}
	w.k.gives = func(done func([]envelope.Envelope, error)) {
		done([]envelope.Envelope{{Type: "item", ID: "msg-7", Body: &envelope.Item{Kind: "message", Text: "x", To: "extension:carries"}}}, nil)
	}
	a := poll("carries", `,"wait":"30s","limit":5`)
	of, err := a.To("poll")
	if a.Error != nil || err != nil || len(of.(*envelope.Polled).Items) != 1 || of.(*envelope.Polled).Items[0].ID != "msg-7" {
		t.Errorf("given: %+v, %v, %v", a.Error, of, err)
	}
	w.k.gives = func(done func([]envelope.Envelope, error)) { done(nil, nil) }
	if a := poll("carries", ""); a.Error != nil || strings.TrimSpace(string(a.Of.(json.RawMessage))) != `{"items":[]}` {
		t.Errorf("none: %+v %s", a.Error, a.Of)
	}
	w.k.gives = func(done func([]envelope.Envelope, error)) { done(nil, errors.New("no such table")) }
	if a := poll("carries", ""); a.Error == nil || a.Error.Code != envelope.Internal || !a.Error.Retry {
		t.Errorf("not read: %+v", a.Error)
	}
	if len(w.k.asks) != 3 || w.k.asks[0].Extension != "carries" || w.k.asks[0].Limit != 5 || w.k.asks[0].Wait != 30*time.Second || w.k.asks[1].Limit != 1 || w.k.asks[1].Wait != 0 {
		t.Errorf("asked: %+v", w.k.asks)
	}
	place(t, w.Layout, "speaks", two+`"speaks", "messages": {"subscribe": [{"kind": "message"}]}, "service": {"run": ["sh"], "channel": "stdio"}}`, extform.Record{ServiceOff: true})
	place(t, w.Layout, "runs", two+`"runs", "messages": {"subscribe": [{"kind": "message", "run": ["sh"]}]}}`, extform.Record{})
	place(t, w.Layout, "unset", two+`"unset", "settings": [{"key": "k", "ask": "Key"}], "messages": {"subscribe": [{"kind": "message"}]}}`, extform.Record{})
	for name, why := range map[string]string{"speaks": "the channel of its background service takes its items", "runs": "no entry of its messages.subscribe is without a run",
		"unset": `cannot be used now: the setting "k" has no value`, "passes": "its manifest has no messages"} {
		cred, err := coretest.IssueCredential(w.Layout, name)
		if err != nil {
			t.Fatal(err)
		}
		if err := coretest.ChangeExtension(w.Layout, name, func(r *extform.Row) { r.Credential = cred }); err != nil {
			t.Fatal(err)
		}
		w.Restart()
		if a := poll(name, ""); a.Error == nil || a.Error.Code != envelope.NotAllowed || !strings.Contains(a.Error.Message, why) {
			t.Errorf("%s: %+v", name, a.Error)
		}
	}
	if len(w.k.asks) != 3 {
		t.Errorf("asked: %+v", w.k.asks[3:])
	}
}

// How the messages come in stands in the configuration in the form of the contract, whatever
// form an item has; what does not read as a time holds nothing up.
func TestTheWaysOfTheMessagesAreInTheConfigurationByTheirForms(t *testing.T) {
	t.Parallel()
	m := &manifest.Manifest{Messages: &manifest.Messages{Send: "news"}}
	ways := extform.WaysOf(map[string]extform.DeliveryWay{"": {Way: "manual"}, "docs": {Way: "scheduled", Timing: map[string]any{"at": "09:00", "days": []any{"mon"}}, Session: "studio/docs/2"},
		"web": {Way: "scheduled", Timing: map[string]any{"every": "60m"}}, "lab": {Way: "manual", Timing: map[string]any{"every": 7}}})
	out, err := requests.ConfigOf("n", m, &extform.Choices{Messages: &extform.MessageChoices{Folders: []string{"docs"}, Handling: "data", Deliver: ways}}, nil)
	const want = `{"":{"way":"manual"},"docs":{"way":"scheduled","timing":{"at":"09:00","days":["mon"]},"session":"studio/docs/2"},"lab":{"way":"manual"},"web":{"way":"scheduled","timing":{"every":"1h"}}}`
	if got, _ := json.Marshal(out.Choices.Messages.Deliver); err != nil || string(got) != want {
		t.Errorf("got\n%s\nwant\n%s\n%v", got, want, err)
	}
	m.Messages.Send = ""
	if out, _ = requests.ConfigOf("n", m, &extform.Choices{Messages: &extform.MessageChoices{Deliver: ways}}, nil); out.Choices.Messages.Deliver != nil {
		t.Error("one that sends nothing has ways")
	}
}

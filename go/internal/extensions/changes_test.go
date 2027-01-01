package extensions_test

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/coretest"
	"nestbox/internal/coretest/extdir"
	"nestbox/internal/extensions"
	"nestbox/internal/extensions/disk"
	"nestbox/internal/extform"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/manifest"
	"nestbox/internal/switchlog"
)

// chooses is the manifest of an extension with one of everything that can be chosen.
var chooses = extdir.Head("chat", "1.0.0", "carry messages") + `,
	"settings": [{"key": "place", "ask": "Where", "type": "path", "default": "~/chat"}, {"key": "port", "ask": "Port", "type": "number"},
		{"key": "lan", "ask": "Open it?", "type": "switch"}, {"key": "mode", "ask": "Mode", "choices": ["a", "b"], "optional": true},
		{"key": "token", "ask": "Token", "secret": true}],
	"commands": [{"name": "list", "kind": "query", "brief": "list", "run": ["sh"]},
		{"name": "put", "kind": "action", "brief": "put a line", "run": ["sh"]}, {"name": "drop", "kind": "action", "brief": "drop a line", "run": ["sh"]}],
	"messages": {"send": "lines", "subscribe": [{"kind": "message", "run": ["sh"]}]},
	"report": {"every": "6h", "run": ["sh"]}, "service": {"run": ["sh", "-c", "sleep 1000"]}}`

// chat is the record of that extension as it was added.
func chat() extform.Record {
	return extform.Record{ServiceAsked: true, Settings: map[string]string{"port": "80"},
		Allowed:  map[string]extform.Allowed{"put": {All: true}, "drop": {Folders: []string{"web"}}},
		Messages: &extform.Sending{Folders: []string{"web"}, Handling: extform.HandlingData, From: extform.Allowed{All: true}},
		Report:   &manifest.ReportChoice{On: true, Every: 6 * time.Hour}}
}

// newChanging is a warden with that extension installed.
func newChanging(t *testing.T, o coretest.Options) *world {
	t.Helper()
	w := &world{t: t, plugin: "1.0.0", claude: "/opt/claude"}
	o.Folders = []string{"web", "docs"}
	before := o.Before
	o.Before = func(lay layout.Layout) {
		put(t, lay, "chat", chooses, chat())
		if err := os.MkdirAll(lay.ExtensionSecrets("chat"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(lay.ExtensionSecrets("chat"), "token"), []byte("former-secret"), 0o600); err != nil {
			t.Fatal(err)
		}
		hash, err := disk.IssueCredential(lay, "chat")
		if err == nil {
			err = coretest.ChangeExtension(lay, "chat", func(r *extform.Row) { r.Messages.Credential = hash })
		}
		if err != nil {
			t.Fatal(err)
		}
		if before != nil {
			before(lay)
		}
	}
	w.mod = extensions.New()
	w.Harness = coretest.New(t, o, w, w.mod)
	w.Settle()
	return w
}

func (w *world) row(name string) extform.Row {
	r, _ := coretest.ExtensionRow(w.Layout, name)
	return r
}

// propose asks for a change in the entry.
func (w *world) propose(kind, content string) (change.Proposed, *api.Error) {
	w.t.Helper()
	r := w.Tool(core.EntryFolder, "e", coredecl.ToolPropose, change.ProposeArgs{Kind: kind, Content: json.RawMessage(content)})
	if !r.OK {
		return change.Proposed{}, r.Error
	}
	var p change.Proposed
	w.Decode(r, &p)
	return p, nil
}

// atTerminal asks for a change as a command does.
func (w *world) atTerminal(kind string, content any) (change.Proposed, *api.Error) {
	w.t.Helper()
	r := w.Call(coretest.Terminal(), true, kind, content)
	if !r.OK {
		return change.Proposed{}, r.Error
	}
	var p change.Proposed
	w.Decode(r, &p)
	return p, nil
}

// yes confirms a change at the terminal.
func (w *world) yes(id string) {
	w.t.Helper()
	if r := w.Call(coretest.Terminal(), true, coredecl.OpConfirm, change.ConfirmArgs{ID: id}); !r.OK {
		w.t.Fatalf("%s: %+v", id, r.Error)
	}
}

func (w *world) state(id string) change.StateReply {
	w.t.Helper()
	var s change.StateReply
	w.Decode(w.Call(coretest.Terminal(), true, coredecl.OpStatus, change.IDArgs{ID: id}), &s)
	return s
}

func (w *world) revert(id string) (change.Proposed, *api.Error) {
	w.t.Helper()
	return w.atTerminal(change.KindRevert, change.RevertContent{ID: id})
}

func TestAnExtensionIsSetInTheEntryAfterAYes(t *testing.T) {
	t.Parallel()
	w := newChanging(t, coretest.Options{})
	before := w.row("chat")
	p, e := w.propose(extform.KindSet, `{"extension":"chat","choices":{"settings":{"place":"~/lines","port":8080,"lan":true,"mode":"b"},
		"sessions":{"put":{"all":false,"folders":["web"]},"drop":{"all":true,"folders":[]}},
		"messages":{"folders":["web","entry"],"handling":"task","task":"sort them","senders":{"all":false,"folders":["docs"]}},
		"report":{"every":"live"},"service":{"on":false}}}`)
	if e != nil {
		t.Fatal(e)
	}
	want := `Change 11 choices of chat; Claude can drop a line in more places; it may send to more folders; Claude acts on its messages.

Claude can put a line: from yes to only in web
Claude can drop a line: from only in web to yes
Sends messages to: from web to web, entry
Its messages are: from information only to handled as: sort them
Claude can send it messages: from yes to only in docs
Gets a report of this host: from every 6h to live, with each usage reading
Runs its background service: from yes to no
Where: from ~/chat to ~/lines
Port: from 80 to 8080
Open it?: from no to yes
Mode: from none to b
Applies at once.`
	if p.Statement != want || !p.NeedsConfirm {
		t.Errorf("the statement:\n%s", p.Statement)
	}
	if r := w.row("chat"); r.Revision != before.Revision {
		t.Fatalf("changed before the yes: %+v", r)
	}
	if r := w.Confirm("e", p.ID); !r.OK {
		t.Fatal(r.Error)
	}
	if s := w.state(p.ID); s.State != "applied" || s.Outcome != "chat was changed." {
		t.Errorf("%+v", s)
	}
	r := w.row("chat")
	if r.Settings["place"] != w.Layout.Home+"/lines" || r.Settings["port"] != "8080" || r.Settings["lan"] != manifest.On || r.Settings["mode"] != "b" ||
		r.Allowed["put"].All || !r.Allowed["put"].In("web") || !r.Allowed["drop"].All || !slices.Equal(r.Messages.Folders, []string{"web", "entry"}) ||
		r.Messages.Task != "sort them" || r.Messages.From.In("web") || !r.Report.Live || !r.ServiceOff || r.Messages.Credential != before.Messages.Credential {
		t.Errorf("%+v %+v %+v", r.Record, r.Messages, r.Report)
	}
	if held := w.listOfHeld("chat"); held != "off" {
		t.Errorf("its service is %q", held)
	}
	// Undone, each choice is as it was, one that nobody had given too.
	back, e := w.revert(p.ID)
	if e != nil {
		t.Fatal(e)
	}
	if !strings.Contains(back.Statement, ", undoing "+p.ID) || !strings.Contains(back.Statement, "\nMode: from b to none\n") ||
		!strings.Contains(back.Statement, "\nPermission: A background service runs") || strings.Contains(back.Statement, "Changed since") {
		t.Errorf("the undoing:\n%s", back.Statement)
	}
	w.yes(back.ID)
	if a, b := w.row("chat"), before; string(choicesText(a)) != string(choicesText(b)) {
		t.Errorf("after it:\n%s\nbefore:\n%s", choicesText(a), choicesText(b))
	}
	// And that undone too.
	again, e := w.revert(back.ID)
	if e != nil {
		t.Fatal(e)
	}
	w.yes(again.ID)
	if a := w.row("chat"); string(choicesText(a)) != string(choicesText(r)) {
		t.Errorf("the undoing undone:\n%s\nnot\n%s", choicesText(a), choicesText(r))
	}
}

func choicesText(r extform.Row) []byte {
	r.Messages.Credential, r.Messages.Subscribe = "", nil
	b, _ := json.Marshal(struct {
		S map[string]string
		A map[string]extform.Allowed
		M *extform.Sending
		R *manifest.ReportChoice
		O bool
	}{r.Settings, r.Allowed, r.Messages, r.Report, r.ServiceOff})
	return b
}

func (w *world) listOfHeld(name string) string {
	w.t.Helper()
	l := listOf(w.Harness, name)
	if len(l) != 1 || l[0].Service == nil {
		return ""
	}
	return l[0].Service.State
}

func TestWhatCannotBeChosenIsRefusedAndNothingIsRecorded(t *testing.T) {
	t.Parallel()
	w := newChanging(t, coretest.Options{Before: func(lay layout.Layout) {
		put(t, lay, "plain", extdir.Head("plain", "1.0.0", "b")+query+`]}`, extform.Record{})
		put(t, lay, "broken", `{"interface": 1,`, extform.Record{})
	}})
	for choices, want := range map[string]string{
		`{"settings":{"colour":"red"}}`:                               `Chat has no setting "colour"; it has place, port, lan, mode, token.`,
		`{"settings":{"token":"hush-hush"}}`:                          `The setting "token" of chat is a secret, which is given at a terminal only: 'nestbox extensions set chat' asks for it.`,
		`{"settings":{"port":"80"}}`:                                  `The setting "port" of chat: it takes a number.`,
		`{"settings":{"port":null}}`:                                  `Chat needs a value for the setting "port" (Port).`,
		`{"settings":{"lan":"yes"}}`:                                  `The setting "lan" of chat: it takes true or false.`,
		`{"settings":{"mode":"c"}}`:                                   `The setting "mode" of chat: "c" is none of a, b.`,
		`{"settings":{"place":"lines"}}`:                              `The setting "place" of chat: a path begins with / or ~/.`,
		`{"sessions":{"list":{"all":true}}}`:                          `Chat has no action "list"; it has put, drop.`,
		`{"sessions":{"put":{"folders":["attic"]}}}`:                  `The action "put" of chat: nestbox lists no folder "attic".`,
		`{"sessions":{"put":{"all":true,"folders":["web"]}}}`:         `The action "put" of chat: give either all or folders.`,
		`{"messages":{"folders":[]}}`:                                 `Chat needs a folder that it may send messages to, in messages.folders.`,
		`{"messages":{"handling":"obey"}}`:                            `Messages.handling is data, task or request, not "obey".`,
		`{"messages":{"handling":"task"}}`:                            `The handling task needs messages.task, the user's words on what to do with each message.`,
		`{"messages":{"task":"x"}}`:                                   `Messages.task goes with the handling task alone.`,
		`{"report":{"every":"1m"}}`:                                   `Report.every of chat: the shortest interval is 5m.`,
		`{"sessions":{"put":{"all":true}},"messages":{"deliver":{}}}`: `A change of kind extension_set does not take "deliver": change folder.deliver of each folder that the extension sends to, entry.deliver, and defaults.deliver for its messages of no folder, by a change of kind settings of its own.`,
		`{"sessions":{"put":{"all":true}}}`:                           `Nothing would change; everything is chosen for chat so already.`,
	} {
		if _, e := w.propose(extform.KindSet, `{"extension":"chat","choices":`+choices+`}`); e == nil || !strings.HasPrefix(e.Message, want) {
			t.Errorf("%s: %+v", choices, e)
		}
	}
	for content, want := range map[string]string{
		`{"extension":"plain","choices":{"service":{"on":true}}}`:                `Plain has no background service, so its choices have no service.`,
		`{"extension":"plain","choices":{"report":{"on":true}}}`:                 `Plain has no report, so its choices have no report.`,
		`{"extension":"plain","choices":{"messages":{"handling":"data"}}}`:       `Plain has no messages, so its choices have no messages.`,
		`{"extension":"broken","choices":{"service":{"on":true}}}`:               `Broken cannot be used: `,
		`{"extension":"other","choices":{}}`:                                     `No extension named "other" is installed.`,
		`{"choices":{}}`:                                                         `A change of an extension's choices needs extension`,
		`{"extension":"chat","from":1,"choices":{"service":{"on":false}}}`:       `A change of kind extension_set has no field "from"`,
		`{"extension":"chat","secrets":["token"],"choices":{}}`:                  `A change of kind extension_set has no field "secrets"`,
		`{"extension":"chat","unasked":["service"],"choices":{}}`:                `A change of kind extension_set has no field "unasked"`,
		`{"extension":"chat","choices":{"service":{"on":false,"off":true}}}`:     `A change of kind extension_set has no field "off"`,
		`{"extension":"chat","choices":{"settings":{"port":81}},"revert":"yes"}`: `A change of kind extension_set has no field "revert"`,
	} {
		if _, e := w.propose(extform.KindSet, content); e == nil || !strings.HasPrefix(e.Message, want) {
			t.Errorf("%s: %+v", content, e)
		}
	}
	for _, kind := range []string{extform.KindSet, extform.KindRemove} { // not from anybody else
		for _, c := range []core.Caller{coretest.Other(), coretest.ToolOf("web", "s")} {
			if r := w.Call(c, true, kind, map[string]string{"extension": "chat"}); r.OK || r.Error.Exit != api.ExitNotAllowed {
				t.Errorf("%s by %s: %+v", kind, c, r)
			}
		}
	}
	if r := w.Tool("web", "s", coredecl.ToolPropose, change.ProposeArgs{Kind: extform.KindRemove, Content: json.RawMessage(`{"extension":"chat"}`)}); r.OK {
		t.Error("a folder's session may propose one")
	}
	all, err := w.c.Changes().Records()
	if err != nil || len(all) != 0 {
		t.Errorf("recorded: %v %+v", err, all)
	}
	coretest.CheckContentFields(t, w.Harness, extform.KindSet)
	coretest.CheckContentFields(t, w.Harness, extform.KindRemove)
}

// everywhere looks for a text in all that the warden wrote: its records, its log, the
// events and every file but those where secrets are.
func (w *world) everywhere(text string) {
	w.t.Helper()
	for _, r := range w.Logs.Records() {
		if strings.Contains(fmt.Sprintf("%+v", r), text) {
			w.t.Errorf("%q is in the log: %+v", text, r)
		}
	}
	_ = filepath.WalkDir(w.Layout.Data, func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() && path == w.Layout.Secrets() {
			return filepath.SkipDir
		}
		if err == nil && d.Type().IsRegular() {
			if b, _ := os.ReadFile(path); strings.Contains(string(b), text) {
				w.t.Errorf("%q is in %s", text, path)
			}
		}
		return nil
	})
}

func (w *world) secret(key string) string {
	b, _ := os.ReadFile(filepath.Join(w.Layout.ExtensionSecrets("chat"), key))
	return string(b)
}

func (w *world) waiting() map[string]string { return disk.WaitingSecrets(w.Layout) }

func TestASecretGoesBesideItsChangeAndIsInNothingElse(t *testing.T) {
	t.Parallel()
	const typed = "hush-hush-4711"
	w := newChanging(t, coretest.Options{})
	ask := func() change.Proposed {
		t.Helper()
		p, e := w.atTerminal(extform.KindSet, extform.SetContent{Extension: "chat", From: w.row("chat").Revision, Secrets: []string{"token"}})
		if e != nil {
			t.Fatal(e)
		}
		return p
	}
	give := func(c core.Caller, id, key string) *api.Error {
		t.Helper()
		return w.Call(c, true, extform.OpSecrets, extform.SecretsArgs{ID: id, Values: map[string]string{key: typed}}).Error
	}
	p := ask()
	if p.Statement != "Change chat: Token, a new value.\n\nToken: a new value, not shown\nApplies at once; its background service is started again." {
		t.Errorf("the statement:\n%s", p.Statement)
	}
	for _, c := range []core.Caller{coretest.Other(), coretest.ToolOf(core.EntryFolder, "e"), coretest.HandToolOf("h", w.Layout.Home)} {
		if e := give(c, p.ID, "token"); e == nil || e.Exit != api.ExitNotAllowed {
			t.Errorf("%s: %+v", c, e)
		}
	}
	for _, c := range [][2]string{{p.ID, "port"}, {p.ID, "../../x"}, {"chg-0000", "token"}} {
		if e := give(coretest.Terminal(), c[0], c[1]); e == nil || strings.Contains(e.Message, typed) {
			t.Errorf("%v: %+v", c, e)
		}
	}
	if r := w.Call(coretest.Terminal(), true, extform.OpSecrets, map[string]any{"id": p.ID, "values": typed}); r.OK || strings.Contains(r.Error.Message, typed) {
		t.Errorf("one that does not read: %+v", r.Error)
	}
	if e := give(coretest.Terminal(), p.ID, "token"); e != nil {
		t.Fatal(e)
	}
	if w.secret("token") != "former-secret" || w.waiting()[p.ID] != "chat" {
		t.Errorf("before the yes: %q, waiting %v", w.secret("token"), w.waiting())
	}
	w.Restart() // it waits for the change, through the end of the warden too
	w.yes(p.ID)
	if s := w.state(p.ID); s.State != "applied" || w.secret("token") != typed || len(w.waiting()) != 0 {
		t.Errorf("%+v, %q, waiting %v", s, w.secret("token"), w.waiting())
	}
	if info, err := os.Stat(filepath.Join(w.Layout.ExtensionSecrets("chat"), "token")); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("%v %v", info, err)
	}
	if e := give(coretest.Terminal(), p.ID, "token"); e == nil {
		t.Error("one that is applied takes another")
	}
	// It has no former value to go back to.
	if _, e := w.revert(p.ID); e == nil || e.Message != p.ID+` gave the secret setting "token" of chat a new value, and the former one is not kept. Run 'nestbox extensions set chat' to give it another.` {
		t.Errorf("undone: %+v", e)
	}
	// With another choice, that one goes back and the secret is named.
	both, e := w.atTerminal(extform.KindSet, extform.SetContent{Extension: "chat", Secrets: []string{"token"},
		Choices: extform.Wanted{Sessions: map[string]extform.Who{"put": {}}}})
	if e != nil {
		t.Fatal(e)
	}
	if e := give(coretest.Terminal(), both.ID, "token"); e != nil {
		t.Fatal(e)
	}
	w.yes(both.ID)
	if back, e := w.revert(both.ID); e != nil || !strings.Contains(back.Statement, "\nNot undone: the secret setting \"token\", whose former value is not kept\n") {
		t.Errorf("%+v %s", e, back.Statement)
	}
	// Rejected, expired or replaced, nothing of it stays; without a value nothing is changed.
	for name, end := range map[string]func(id string){
		"rejected": func(id string) {
			w.Call(coretest.Terminal(), true, coredecl.OpReject, change.IDArgs{ID: id})
		},
		"expired": func(string) { // the computer slept meanwhile: nothing is asked of each minute
			w.Clock.Advance(8 * 24 * time.Hour)
			w.Settle()
		},
		"replaced": func(string) { ask() },
	} {
		id := ask().ID
		if e := give(coretest.Terminal(), id, "token"); e != nil {
			t.Fatal(e)
		}
		end(id)
		if s := w.state(id); s.State == "pending" || len(w.waiting()) != 0 {
			t.Errorf("%s: %+v, waiting %v", name, s, w.waiting())
		}
	}
	// Claude is refused it, and a setting that was none before counts as one at once.
	if _, e := w.propose(extform.KindSet, `{"extension":"chat","choices":{"settings":{"token":"`+typed+`"}}}`); e == nil || strings.Contains(e.Message, typed) {
		t.Errorf("a secret from a session: %+v", e)
	}
	{
		if r := w.Call(coretest.Terminal(), true, extform.OpSecrets, extform.SecretsArgs{ID: ask().ID, Values: map[string]string{"token": ""}}); r.OK {
			t.Error("an empty secret is taken")
		}
	}
	was := w.row("chat").Record
	open := was
	open.Settings = map[string]string{"port": "80", "token": "was-open-4712"}
	save(t, w.Layout, "chat", open)
	core.Extensions(w.c).Changed("chat")
	if p, e := w.propose(extform.KindSet, `{"extension":"chat","choices":{"service":{"on":false}}}`); e != nil {
		t.Error(e)
	} else if r, _ := w.c.Changes().Records(); strings.Contains(r[0].Details+r[0].Statement, "was-open-4712") || r[0].ID != p.ID {
		t.Errorf("the record holds one that became a secret: %+v", r[0])
	}
	save(t, w.Layout, "chat", was)
	core.Extensions(w.c).Changed("chat")
	id := ask().ID
	revision := w.row("chat").Revision
	w.yes(id)
	if s := w.state(id); s.State != "failed" || !strings.HasPrefix(s.Reason, `the value typed for the secret setting "token" is not there, so nothing was changed`) || w.row("chat").Revision != revision {
		t.Errorf("without a value: %+v", s)
	}
	w.everywhere(typed)
}

func TestAChangeIsMadeOfTheExtensionItWasStatedFor(t *testing.T) {
	t.Parallel()
	const off = `{"extension":"chat","choices":{"service":{"on":false}}}`
	for name, meanwhile := range map[string]func(w *world){
		"changed by another": func(w *world) {
			save(w.t, w.Layout, "chat", w.row("chat").Record)
			core.Extensions(w.c).Changed("chat")
		},
		"its folder edited": func(w *world) {
			if err := os.WriteFile(filepath.Join(w.Layout.Home, "chat", manifest.File), []byte(strings.Replace(chooses, "1.0.0", "1.0.1", 1)), 0o600); err != nil {
				w.t.Fatal(err)
			}
		},
		"removed": func(w *world) {
			if err := coretest.RemoveExtension(w.Layout, "chat"); err != nil {
				w.t.Fatal(err)
			}
			core.Extensions(w.c).Changed("chat")
		},
	} {
		w := newChanging(t, coretest.Options{})
		p, e := w.propose(extform.KindSet, off)
		if e != nil {
			t.Fatal(e)
		}
		meanwhile(w)
		w.Settle()
		was := w.row("chat")
		w.Confirm("e", p.ID)
		if s := w.state(p.ID); s.State != "failed" || s.Reason != "chat was changed meanwhile, so nothing was changed; ask for the change again" || w.row("chat").Revision != was.Revision {
			t.Errorf("%s: %+v", name, s)
		}
	}
	w := newChanging(t, coretest.Options{})
	if _, e := w.atTerminal(extform.KindSet, extform.SetContent{Extension: "chat", From: w.row("chat").Revision + 1}); e == nil || !strings.Contains(e.Message, "changed meanwhile") {
		t.Errorf("a menu of another state: %+v", e)
	}
	// The newer of two that wait counts, a removal among them.
	one, _ := w.propose(extform.KindSet, off)
	two, e := w.propose(extform.KindRemove, `{"extension":"chat"}`)
	if e != nil || w.state(one.ID).State != "superseded" {
		t.Errorf("%+v, the first is %s", e, w.state(one.ID).State)
	}
	w.Confirm("e", two.ID)
	if s := w.state(two.ID); s.State != "applied" || w.row("chat").Revision != 0 {
		t.Errorf("the second: %+v", s)
	}
}

// A change that a switch of versions meets waits until that is through.
func TestAChangeOfAnExtensionWaitsForASwitchOfVersions(t *testing.T) {
	t.Parallel()
	w := newChanging(t, coretest.Options{})
	p, e := w.propose(extform.KindSet, `{"extension":"chat","choices":{"service":{"on":false}}}`)
	if e != nil {
		t.Fatal(e)
	}
	j := &switchlog.Journal{ID: switchlog.NewID(w.Clock.Now(), "1.0.0"), Kind: switchlog.KindConversion, Caller: switchlog.CallerInstall, From: "0.9.0", To: "1.0.0", Stage: switchlog.StageStart}
	coretest.PlantJournal(t, w.Layout, j)
	if risk, err := switchlog.Risk(w.Layout.SwitchJournal()); risk == nil || err != nil {
		t.Fatalf("no switch is under way: %v %v", risk, err)
	}
	w.Confirm("e", p.ID)
	if s := w.state(p.ID); s.State != "applying" || w.row("chat").ServiceOff {
		t.Fatalf("during it: %+v", s)
	}
	if err := os.Remove(w.Layout.SwitchJournal()); err != nil {
		t.Fatal(err)
	}
	w.Advance(time.Minute)
	if s := w.state(p.ID); s.State != "applied" || !w.row("chat").ServiceOff {
		t.Fatalf("after it: %+v", s)
	}
}

func TestUndoingSaysWhatChangedSinceAndLeavesOutFoldersThatAreGone(t *testing.T) {
	t.Parallel()
	w := newChanging(t, coretest.Options{})
	set := func(choices string) string {
		t.Helper()
		p, e := w.propose(extform.KindSet, `{"extension":"chat","choices":`+choices+`}`)
		if e != nil {
			t.Fatal(e)
		}
		w.Confirm("e", p.ID)
		return p.ID
	}
	first := set(`{"settings":{"port":81},"sessions":{"drop":{"folders":["docs"]}}}`)
	set(`{"settings":{"port":82}}`)
	back, e := w.revert(first)
	if e != nil || !strings.Contains(back.Statement, "\nPort: from 82 to 80\n") || !strings.Contains(back.Statement, "\nChanged since: Port, which "+first+" set to 81\n") {
		t.Fatalf("%+v\n%s", e, back.Statement)
	}
	w.RemoveFolder("web")
	w.Settle()
	back, e = w.revert(first)
	if e != nil || !strings.Contains(back.Statement, "\nClaude can drop a line: from only in docs to no\n") {
		t.Fatalf("%+v\n%s", e, back.Statement)
	}
	w.yes(back.ID)
	if r := w.row("chat"); len(r.Allowed["drop"].Folders) != 0 || r.Settings["port"] != "80" {
		t.Errorf("%+v", r.Record)
	}
	if err := coretest.RemoveExtension(w.Layout, "chat"); err != nil {
		t.Fatal(err)
	}
	core.Extensions(w.c).Changed("chat")
	if _, e := w.revert(first); e == nil {
		t.Error("undone twice")
	}
}

// What a folder gained later is asked about by set, and undoing that has it unasked again.
func TestWhatAFolderGainedIsAskedAboutAndUndone(t *testing.T) {
	t.Parallel()
	w := newChanging(t, coretest.Options{Before: func(lay layout.Layout) {
		put(t, lay, "chat", chooses, extform.Record{Settings: map[string]string{"port": "80"}})
	}})
	if s := w.listOfHeld("chat"); s != "held" {
		t.Fatalf("its service is %q", s)
	}
	p, e := w.propose(extform.KindSet, `{"extension":"chat","choices":{"service":{"on":true},"messages":{"folders":["web"]},"report":{"on":true}}}`)
	if e != nil || !strings.Contains(p.Statement, "\nRuns its background service: from not asked about to yes\n") ||
		!strings.Contains(p.Statement, "\nPermission: A background service runs all the time and starts with nestbox.\n") ||
		!strings.Contains(p.Statement, "\nPermission: Gets a report every 6h and sends it where it likes") {
		t.Fatalf("%+v\n%s", e, p.Statement)
	}
	w.Confirm("e", p.ID)
	r := w.row("chat")
	if !r.ServiceAsked || r.ServiceOff || r.Messages == nil || !r.Messages.Holds(extform.Credential(w.Layout, "chat")) || !r.Report.On {
		t.Fatalf("%+v %+v", r.Record, r.Messages)
	}
	back, e := w.revert(p.ID)
	if e != nil {
		t.Fatal(e)
	}
	w.yes(back.ID)
	if r := w.row("chat"); r.ServiceAsked || r.Messages != nil || r.Report != nil {
		t.Errorf("undone: %+v", r.Record)
	}
}

func TestAnExtensionIsRemovedInTheEntryAfterAYes(t *testing.T) {
	t.Parallel()
	w := newChanging(t, coretest.Options{Before: func(lay layout.Layout) { data(t, lay, "chat") }})
	if w.listOfHeld("chat") != "running" {
		t.Fatal("its service does not run")
	}
	p, e := w.propose(extform.KindRemove, `{"extension":"chat"}`)
	if e != nil {
		t.Fatal(e)
	}
	want := `Remove chat and keep its data in ~/d/nestbox/extensions/chat/data; its secrets and the copy of its data from before its last update are deleted.

Deleted: its commands, its settings, what Claude may run, its secrets, the copy of its data from before its last update
Stopped: its background service
Messages: messages and replies not handed to it yet end as failed, and what else waits for it is deleted; what it sent stays in the inbox, and the items of the delivery lists that name it are taken out
Not touched: the folder it runs in, ~/chat
Applies at once.`
	if p.Statement != want {
		t.Errorf("the statement:\n%s", p.Statement)
	}
	if w.listOfHeld("chat") != "running" || w.secret("token") == "" {
		t.Fatal("something of it went before the yes")
	}
	w.Confirm("e", p.ID)
	w.gone(p.ID)
	if _, e := w.revert(p.ID); e == nil || e.Message != p.ID+" cannot be undone by a revert. Run 'nestbox extensions add ~/chat' to add it again; it takes up its data." {
		t.Errorf("undone: %+v", e)
	}
}

func data(t *testing.T, lay layout.Layout, name string) {
	t.Helper()
	for _, dir := range []string{lay.ExtensionData(name), lay.ExtensionDataPrev(name)} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "lines"), []byte("one\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// gone checks that the extension chat is removed whole by the change, but for its data.
func (w *world) gone(id string) {
	w.t.Helper()
	if s := w.state(id); s.State != "applied" || s.Outcome != "chat was removed; its data is kept in ~/d/nestbox/extensions/chat/data." {
		w.t.Errorf("%+v", s)
	}
	if _, there := coretest.ExtensionRow(w.Layout, "chat"); there {
		w.t.Error("its row stays")
	}
	if b, _ := os.ReadFile(filepath.Join(w.Layout.ExtensionData("chat"), "lines")); string(b) != "one\n" {
		w.t.Errorf("its data is %q", b)
	}
	for _, path := range []string{w.Layout.ExtensionDataPrev("chat"), w.Layout.ExtensionSecrets("chat")} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			w.t.Errorf("%s stays: %v", path, err)
		}
	}
	if _, err := os.Stat(filepath.Join(w.Layout.Home, "chat", manifest.File)); err != nil {
		w.t.Errorf("the user's folder: %v", err)
	}
	if w.Keeper.PIDOf(ipc.Extension("chat")) != 0 {
		w.t.Error("its service runs")
	}
}

// The warden ends at each step of a removal, and the next one does the rest.
func TestARemovalThatIsCutOffIsDoneByTheNextStart(t *testing.T) {
	t.Parallel()
	for name, cut := range map[string]struct {
		through int // how many of its workers are through when the warden ends
		by      func(w *world)
	}{
		"before its row is gone":     {0, nil},
		"once its row is gone":       {1, nil},
		"with half its files gone":   {1, func(w *world) { _ = os.RemoveAll(w.Layout.ExtensionSecrets("chat")) }},
		"with all of its files gone": {1, func(w *world) { _ = disk.Remove(w.Layout, "chat") }},
	} {
		t.Run(name, func(t *testing.T) {
			w, goesOn := cutAfter(t, cut.through)
			p, e := w.propose(extform.KindRemove, `{"extension":"chat"}`)
			if e != nil {
				t.Fatal(e)
			}
			w.Confirm("e", p.ID)
			if s := w.state(p.ID); s.State != "applying" || (w.row("chat").Revision == 0) != (cut.through > 0) {
				t.Fatalf("%+v", s)
			}
			if cut.by != nil {
				cut.by(w)
			}
			goesOn()
			w.gone(p.ID)
		})
	}
}

// cutAfter is a warden with the extension chat, of whose changes only the first
// workers, as many as through says, get through, until goesOn has the next warden start.
func cutAfter(t *testing.T, through int) (w *world, goesOn func()) {
	t.Helper()
	w = newChanging(t, coretest.Options{Before: func(lay layout.Layout) { data(t, lay, "chat") }, WorkerTakes: func(worker string) time.Duration {
		if worker != "extensions.change_files" {
			return 0
		}
		if through--; through < 0 {
			return time.Hour
		}
		return 0
	}})
	return w, func() {
		w.stopped = w.Keeper.PIDOf(ipc.Extension("chat")) == 0
		through = 1000
		w.Restart()
	}
}

// The same for a change of the choices, whose secret is put in force first.
func TestASetThatIsCutOffIsDoneByTheNextStart(t *testing.T) {
	t.Parallel()
	for name, done := range map[string]func(w *world, id string){
		"before the secret": func(*world, string) {},
		"after the secret": func(w *world, id string) {
			if err := disk.PutInForce(w.Layout, "chat", id, []string{"token"}); err != nil {
				w.t.Fatal(err)
			}
		},
		"after the row, before that was recorded": func(w *world, id string) {
			if err := disk.PutInForce(w.Layout, "chat", id, []string{"token"}); err != nil {
				w.t.Fatal(err)
			}
			r := w.row("chat").Record
			r.Settings["port"] = "81"
			r.Messages.Subscribe = nil
			save(w.t, w.Layout, "chat", r)
		},
	} {
		t.Run(name, func(t *testing.T) {
			w, goesOn := cutAfter(t, 1)
			was := w.row("chat").Revision
			p, e := w.atTerminal(extform.KindSet, extform.SetContent{Extension: "chat", Secrets: []string{"token"},
				Choices: extform.Wanted{Settings: map[string]json.RawMessage{"port": json.RawMessage("81")}}})
			if e != nil {
				t.Fatal(e)
			}
			if r := w.Call(coretest.Terminal(), true, extform.OpSecrets, extform.SecretsArgs{ID: p.ID, Values: map[string]string{"token": "new"}}); !r.OK {
				t.Fatal(r.Error)
			}
			w.yes(p.ID)
			if s := w.state(p.ID); s.State != "applying" {
				t.Fatalf("%+v", s)
			}
			done(w, p.ID)
			goesOn()
			if s := w.state(p.ID); s.State != "applied" || w.secret("token") != "new" || w.row("chat").Settings["port"] != "81" || w.row("chat").Revision != was+1 || len(w.waiting()) != 0 {
				t.Errorf("%+v, %q, %+v", s, w.secret("token"), w.row("chat"))
			}
		})
	}
}

// edit writes the manifest of chat anew, with old replaced by new.
func (w *world) edit(old, new string) {
	w.t.Helper()
	path := filepath.Join(w.Layout.Home, "chat", manifest.File)
	b, err := os.ReadFile(path)
	if err == nil && !strings.Contains(string(b), old) {
		w.t.Fatalf("no %s in %s", old, b)
	}
	if err == nil {
		err = os.WriteFile(path, []byte(strings.Replace(string(b), old, new, 1)), 0o600)
	}
	if err != nil {
		w.t.Fatal(err)
	}
}

const takesMessages = `{"kind": "message", "run": ["sh"]}`

// What the folder gained is taken up by a set, which says so with what it may do then.
func TestASetSaysWhatItTakesUpOfAnEditedManifest(t *testing.T) {
	t.Parallel()
	w := newChanging(t, coretest.Options{})
	w.edit(takesMessages, takesMessages+`, {"kind": "reply", "run": ["sh"]}`)
	p, e := w.propose(extform.KindSet, `{"extension":"chat","choices":{"settings":{"port":81}}}`)
	if e != nil {
		t.Fatal(e)
	}
	if !strings.HasPrefix(p.Statement, "Change chat: Port, from 80 to 81. Its edited manifest is taken up.\n") ||
		!strings.Contains(p.Statement, "\nTaken up: its manifest, which was edited since it was last agreed to\n") ||
		!strings.Contains(p.Statement, "\nPermission: Gets from the inbox, by running its program: the messages sessions send to it and the replies to its own messages\n") ||
		strings.Contains(p.Statement, "Gets a report") {
		t.Errorf("the statement:\n%s", p.Statement)
	}
	w.Confirm("e", p.ID)
	if !manifest.Takes(w.row("chat").Messages.Subscribe, manifest.TakesReply) {
		t.Fatalf("%+v", w.row("chat").Messages)
	}
	if back, e := w.revert(p.ID); e != nil || !strings.Contains(back.Statement, "\nNot undone: what was taken up of its manifest\n") {
		t.Errorf("%+v\n%s", e, back.Statement)
	}
}

// One that did not send and was agreed to for interface 1 is written for the next in its
// folder and sends there: a set says that this is new, as for any other.
func TestASetSaysWhatIsNewOfAnExtensionAgreedToForInterface1(t *testing.T) {
	t.Parallel()
	const sends = "\nPermission: Sends messages into the inbox, for the folders you choose below: "
	for _, number := range []string{extdir.Interface, extdir.Former} {
		w := newChanging(t, coretest.Options{})
		if err := coretest.ChangeExtension(w.Layout, "chat", func(r *extform.Row) {
			r.Messages.Folders = nil
			r.Manifest = `{` + number + `, "name": "chat", "version": "1.0.0", "brief": "b", "messages": {"subscribe": [` + takesMessages + `]}}`
		}); err != nil {
			t.Fatal(err)
		}
		core.Extensions(w.c).Changed("chat")
		w.Settle()
		p, e := w.propose(extform.KindSet, `{"extension":"chat","choices":{"settings":{"port":81}}}`)
		if e != nil {
			t.Fatal(e)
		}
		if !strings.Contains(p.Statement, sends) {
			t.Errorf("agreed to with %s, the statement:\n%s", number, p.Statement)
		}
	}
}

// Edited while the change is under way, the folder is not taken up by it.
func TestAnEditDuringAChangeIsTakenUpByNobody(t *testing.T) {
	t.Parallel()
	for name, secrets := range map[string][]string{"with a secret": {"token"}, "without": nil} {
		w, goesOn := cutAfter(t, 1)
		was := w.row("chat")
		p, e := w.atTerminal(extform.KindSet, extform.SetContent{Extension: "chat", Secrets: secrets,
			Choices: extform.Wanted{Settings: map[string]json.RawMessage{"port": json.RawMessage("81")}}})
		if e != nil {
			t.Fatal(e)
		}
		if secrets != nil {
			if r := w.Call(coretest.Terminal(), true, extform.OpSecrets, extform.SecretsArgs{ID: p.ID, Values: map[string]string{"token": "new"}}); !r.OK {
				t.Fatal(r.Error)
			}
		}
		w.yes(p.ID)
		w.edit(takesMessages, takesMessages+`, {"kind": "reply", "run": ["sh"]}`)
		goesOn()
		s, r := w.state(p.ID), w.row("chat")
		if r.Manifest != was.Manifest {
			t.Errorf("%s: the edit was taken up", name)
		}
		if secrets != nil && (s.State != "applied" || r.Settings["port"] != "81") || secrets == nil && (s.State != "failed" || r.Settings["port"] != "80") {
			t.Errorf("%s: %+v, port %s", name, s, r.Settings["port"])
		}
	}
}

// The summary is true alone: what is allowed anew is in it however much changes.
func TestTheSummaryNamesWhatIsAllowed(t *testing.T) {
	t.Parallel()
	w := newChanging(t, coretest.Options{Before: func(lay layout.Layout) {
		r := chat()
		r.Allowed, r.Report, r.ServiceOff = nil, &manifest.ReportChoice{Every: time.Hour}, true
		put(t, lay, "chat", chooses, r)
	}})
	p, e := w.propose(extform.KindSet, `{"extension":"chat","choices":{"sessions":{"put":{"all":true},"drop":{"all":true}},"report":{"on":true},"service":{"on":true}}}`)
	const want = "Change 4 choices of chat; Claude can run 2 actions in more places; it gets the report of this host; its background service runs.\n"
	if e != nil || !strings.HasPrefix(p.Statement, want) {
		t.Errorf("%+v\n%s", e, p.Statement)
	}
}

func TestWhatIsNotAskedForAnyMoreIsDroppedAndNothingMissingHoldsUpAnother(t *testing.T) {
	t.Parallel()
	w := newChanging(t, coretest.Options{})
	w.edit(`{"name": "put", "kind": "action"`, `{"name": "put", "kind": "query"`)
	w.edit(`"report": {"every": "6h", "run": ["sh"]}, `, "")
	p, e := w.propose(extform.KindSet, `{"extension":"chat","choices":{"settings":{"port":81}}}`)
	if e != nil || !strings.Contains(p.Statement, "\nDropped: what was chosen for the action \"put\", which is a query now\n") ||
		!strings.Contains(p.Statement, "\nPermission: Claude can run \"put\" in every conversation; until now it was yours to allow\n") ||
		!strings.Contains(p.Statement, "\nDropped: what was chosen for its report, which it no longer asks for\n") {
		t.Fatalf("%+v\n%s", e, p.Statement)
	}
	w.Confirm("e", p.ID)
	if r := w.row("chat"); r.Report != nil || r.Allowed["put"].All || !r.Allowed["drop"].In("web") {
		t.Errorf("%+v", r.Record)
	}
	// The one folder that it sends to is gone: that holds up no narrowing.
	w.RemoveFolder("web")
	w.Settle()
	if _, e := w.propose(extform.KindSet, `{"extension":"chat","choices":{"service":{"on":false}}}`); e != nil {
		t.Error(e)
	}
	if _, e := w.propose(extform.KindSet, `{"extension":"chat","choices":{"settings":{"port":null}}}`); e == nil {
		t.Error("a value that it needs is taken out")
	}
}

// Its service is started anew by a set, and stopped before a removal takes anything.
func TestTheServiceFollowsAChange(t *testing.T) {
	t.Parallel()
	w := newChanging(t, coretest.Options{})
	pid := w.Keeper.PIDOf(ipc.Extension("chat"))
	p, _ := w.propose(extform.KindSet, `{"extension":"chat","choices":{"settings":{"port":81}}}`)
	w.Confirm("e", p.ID)
	if now := w.Keeper.PIDOf(ipc.Extension("chat")); pid == 0 || now == 0 || now == pid {
		t.Errorf("after a set it runs as %d, before as %d", now, pid)
	}
	w, goesOn := cutAfter(t, 0)
	p, _ = w.propose(extform.KindRemove, `{"extension":"chat"}`)
	w.Confirm("e", p.ID)
	goesOn()
	if !w.stopped {
		t.Error("its row was to go while the service ran")
	}
	w.gone(p.ID)
}

// A removal whose files are left meets the extension added again: it leaves that alone.
func TestARemovalLeavesAnExtensionAloneThatWasAddedAgain(t *testing.T) {
	t.Parallel()
	w, goesOn := cutAfter(t, 1)
	p, _ := w.propose(extform.KindRemove, `{"extension":"chat"}`)
	w.Confirm("e", p.ID)
	save(t, w.Layout, "chat", chat())
	goesOn()
	if s := w.state(p.ID); s.State != "applied" || w.row("chat").Revision == 0 || w.secret("token") == "" {
		t.Errorf("%+v, its secret %q", s, w.secret("token"))
	}
}

// What a change left that no warden ended is deleted at the next start.
func TestSecretsOfNoChangeAreDeleted(t *testing.T) {
	t.Parallel()
	w := newChanging(t, coretest.Options{Before: func(lay layout.Layout) {
		if err := disk.KeepWaiting(lay, "chat", "chg-ZZZZ", map[string]string{"token": "x"}); err != nil {
			t.Fatal(err)
		}
	}})
	if len(w.waiting()) != 0 || w.secret("token") != "former-secret" {
		t.Errorf("waiting %v, in force %q", w.waiting(), w.secret("token"))
	}
}

// The service alone is switched by a command that shows nothing else: what else its folder has
// by now is not agreed to by it, and what was chosen stays; undoing puts the choice back.
func TestTheServiceAloneIsSwitchedWithoutTheEditedManifest(t *testing.T) {
	t.Parallel()
	w := newChanging(t, coretest.Options{})
	w.edit(`{"name": "drop", "kind": "action"`, `{"name": "drop", "kind": "query"`)
	was := w.row("chat")
	turn := func(on bool) string {
		t.Helper()
		p, e := w.atTerminal(extform.KindSet, extform.SetContent{Extension: "chat", From: w.row("chat").Revision, ServiceAlone: true, Choices: extform.Wanted{Service: &extform.ServiceChoice{On: on}}})
		if e != nil {
			t.Fatal(e)
		}
		w.yes(p.ID)
		return p.ID
	}
	id := turn(false)
	if r := w.row("chat"); !r.ServiceOff || r.Manifest != was.Manifest || !r.Allowed["drop"].In("web") || w.Keeper.PIDOf(ipc.Extension("chat")) != 0 {
		t.Errorf("stopped: %+v", r)
	}
	p, e := w.revert(id)
	if e != nil {
		t.Fatal(e)
	}
	w.yes(p.ID)
	if r := w.row("chat"); r.ServiceOff || w.Keeper.PIDOf(ipc.Extension("chat")) == 0 {
		t.Errorf("undone: %+v", r)
	}
}

// Only the command says that the service alone is meant: a session's proposal has a statement,
// which says all that it does.
func TestASessionDoesNotSayThatTheServiceAloneIsMeant(t *testing.T) {
	t.Parallel()
	w := newChanging(t, coretest.Options{})
	if _, e := w.propose(extform.KindSet, `{"extension":"chat","service_alone":true,"choices":{"service":{"on":false}}}`); e == nil || !strings.Contains(e.Message, "service_alone") {
		t.Errorf("%+v", e)
	}
}

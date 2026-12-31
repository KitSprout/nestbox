package handover

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nestbox/internal/clock"
	"nestbox/internal/coretest"
	"nestbox/internal/coretest/extdir"
	"nestbox/internal/coretest/progtest"
	"nestbox/internal/extform"
	"nestbox/internal/inbox/outgoing"
	"nestbox/internal/layout"
	"nestbox/internal/manifest"
	"nestbox/internal/manifest/envelope"
)

// taker installs an extension whose program is the shell script body, run for
// replies and for messages labelled deploy.
func taker(t *testing.T, body string) (layout.Layout, Runner, []string) {
	t.Helper()
	home := t.TempDir()
	lay := layout.Layout{Home: home, Data: filepath.Join(home, "data")}
	dir := filepath.Join(home, "ci")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	var manifestText = extdir.Head("ci", "1.0.0", "b") + `, "messages": {"subscribe": [
		{"kind": "reply", "run": ["./take.sh"]}, {"kind": "message", "label": "deploy", "run": ["sh", "./take.sh", "deploy"]}]}}`
	if err := os.WriteFile(filepath.Join(dir, manifest.File), []byte(manifestText), 0o600); err != nil {
		t.Fatal(err)
	}
	progtest.Script(t, filepath.Join(dir, "take.sh"), body)
	if err := coretest.SaveExtension(lay, "ci", extform.Record{Source: extform.Source{Kind: extform.FromFolder, Address: dir},
		ServiceAsked: true, Messages: &extform.Sending{Credential: "x"}}); err != nil {
		t.Fatal(err)
	}
	return lay, Programs(func(ctx context.Context, h extform.Handing, environ []string) extform.Outcome {
		return coretest.HandTo(ctx, lay, h, "0.4.0", clock.Real(), environ)
	}, nil), []string{"PATH=/usr/bin:/bin", "NESTBOX_EXT_NAME=other"}
}

// An extension changed in place to what this nestbox does not run gets nothing: its items
// wait, and its program is not started. Nor is that where its background service takes them.
func TestNoProgramIsRunForWhatIsNotRunYetOrTakenByAnotherWay(t *testing.T) {
	lay, run, env := taker(t, "touch started")
	file := filepath.Join(lay.Home, "ci", manifest.File)
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	sends := strings.Replace(string(b), `"subscribe": [`, `"send": "news", "subscribe": [`, 1)
	later := strings.Replace(string(b), `"subscribe": [`, `"later": 1, "subscribe": [`, 1)
	const waits = ", which this version of nestbox does not run"
	task := reply()
	task.Item.Kind = manifest.TakesReply
	for name, c := range map[string]struct{ text, number, why string }{
		"what is not run yet":      {sends, `"interface": 2, "fetch": {"timing": {"every": "1h"}, "run": ["sh"]}`, "it asks for fetch" + waits + " yet"},
		"what it can do without":   {later, `"interface": 2, "optional": ["messages"], "commands": [{"name": "go", "kind": "query", "brief": "b", "run": ["sh"]}]`, "it asks for messages" + waits},
		"a service with a channel": {string(b), `"interface": 2, "service": {"run": ["sh"], "channel": "stdio"}`, "its background service takes it"},
		"a later number":           {string(b), `"interface": 9`, "interface 9 is not served by this version"},
	} {
		if err := os.WriteFile(file, []byte(strings.Replace(c.text, extdir.Interface, c.number, 1)), 0o600); err != nil {
			t.Fatal(err)
		}
		if o := run(context.Background(), task, env); o.End != extform.Later || o.Reason != c.why {
			t.Errorf("%s: %+v", name, o)
		}
	}
	if _, err := os.Stat(filepath.Join(lay.ExtensionData("ci"), "started")); err == nil {
		t.Error("its program was started")
	}
}

// contracted installs the extension ci written for the contract, with the entries.
func contracted(t *testing.T, body, entries string) (layout.Layout, Runner, []string) {
	t.Helper()
	lay, run, env := taker(t, body)
	if err := os.WriteFile(filepath.Join(lay.Home, "ci", manifest.File), []byte(`{"interface": 2, "name": "ci", "version": "1.0.0", "brief": "b",
		"messages": {"subscribe": [`+entries+`]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	return lay, run, env
}

func item(kind, text string) Task {
	it := outgoing.Item{ID: "msg-1", Senders: []string{"web"}, Item: envelope.Item{Kind: kind, CreatedAt: envelope.Time{Time: start}, Text: text, From: "box/web/3", To: "extension:ci"}}
	return Task{ID: "msg-1", Extension: "ci", Item: it}
}

// The number of the manifest in force says in which form an item is given, whatever the
// extension was when the item was made: the same task to both.
//
//gate:slow it starts shell scripts as processes; the time follows the host's load
func TestAProgramOfTheContractGetsTheEnvelopeAndNestboxItself(t *testing.T) {
	lay, run, env := contracted(t, `cat > item.json; printf '%s|%s|%s|%s|%s' "$1" "$NESTBOX_EXT_ITEM_ID" "$NESTBOX_EXT_ITEM_KIND" "$NESTBOX_EXT_ITEM_STATE" "${NESTBOX_EXT_ITEM_TEXT-unset}" > vars; printf %s "$PATH" > path`,
		`{"kind": "state", "state": "read", "run": ["./take.sh", "first"]}, {"kind": "state", "run": ["./take.sh", "second"]}, {"kind": "reply", "from": "web", "run": ["./take.sh", "third"]}`)
	task := reply()
	task.Item = outgoing.Item{ID: "msg-1", Former: task.Item.Former, Item: envelope.Item{Kind: manifest.TakesState, CreatedAt: envelope.Time{Time: start}, ReplyTo: "msg-0", SourceMsgID: "run-41", State: "unclaimed", Reason: "needs_session"}}
	if o := run(context.Background(), task, env); o.End != extform.Done {
		t.Fatalf("outcome: %+v", o)
	}
	read := func(name string) string {
		b, _ := os.ReadFile(filepath.Join(lay.ExtensionData("ci"), name))
		return string(b)
	}
	if got, want := read("item.json"), `{"protocol":2,"type":"item","id":"msg-1","kind":"state","created_at":"2026-12-24T09:00:00Z","reply_to":"msg-0","source_msg_id":"run-41","state":"unclaimed","reason":"needs_session"}`+"\n"; got != want {
		t.Errorf("standard input: %s", got)
	}
	if got := read("vars"); got != "second|msg-1|state|unclaimed|unset" {
		t.Errorf("variables: %q", got)
	}
	if got := read("path"); !strings.HasPrefix(got, filepath.Dir(lay.Bin())+":") {
		t.Errorf("PATH: %q", got)
	}
	if o := run(context.Background(), item(manifest.TakesMessage, "x"), env); o.End != extform.Refused || o.Reason != "no_longer_taken" {
		t.Errorf("a kind without an entry: %+v", o)
	}
}

//gate:slow it starts shell scripts as processes; the time follows the host's load
func TestAProgramThatMisbehavesHoldsNothingUp(t *testing.T) {
	big := strings.Repeat("x", 1<<20)
	for name, c := range map[string]struct {
		body string
		end  extform.End
		why  string
	}{
		"does not read its input": {"exit 0", extform.Done, ""},
		"never ends":              {"while :; do sleep 0.05; done", extform.Fault, "it did not end within 300ms"},
		"prints without a pause":  {"while :; do echo xxxxxxxxxxxxxxxxxxxxxxxx; done", extform.Fault, "it did not end within 300ms"},
		"says why with a colour":  {`printf 'error: \033[31mno route\nmore' >&2; exit 6`, extform.Later, "[31mno route"},
	} {
		_, run, env := contracted(t, c.body, `{"kind": "message", "timeout": "300ms", "run": ["./take.sh"]}`)
		if name == "does not read its input" {
			_, run, env = contracted(t, c.body, `{"kind": "message", "run": ["./take.sh"]}`)
		}
		if o := run(context.Background(), item(manifest.TakesMessage, big), env); o.End != c.end || o.Reason != c.why {
			t.Errorf("%s: %+v", name, o)
		}
	}
	lay, run, env := contracted(t, "exit 0", `{"kind": "message", "run": ["./take.sh"]}`)
	if err := os.Remove(filepath.Join(lay.Home, "ci", "take.sh")); err != nil {
		t.Fatal(err)
	}
	if o := run(context.Background(), item(manifest.TakesMessage, "x"), env); o.End != extform.Later || !o.Unready || o.Reason != "take.sh is missing" {
		t.Errorf("gone: %+v", o)
	}
}

func reply() Task {
	return Task{ID: "msg-1", Extension: "ci", Item: outgoing.Item{Senders: []string{"web"},
		Former: outgoing.Form{Schema: outgoing.FormSchema, ID: "msg-1", Kind: manifest.TakesReply, At: start, Text: "use 'main'\n$HOME", From: "box/web/3",
			To: "extension:ci", ReplyTo: "msg-0", SourceMsgID: "run-41"}}}
}

//gate:slow it starts shell scripts as processes; the time follows the host's load
func TestAProgramGetsTheItemOnStandardInputAndInVariablesInItsDataFolder(t *testing.T) {
	lay, run, env := taker(t, `cat > item.json
printf '%s|%s|%s|%s|%s|%s' "$NESTBOX_EXT_NAME" "$NESTBOX_EXT_CALLER" "$NESTBOX_EXT_ITEM_ID" "$NESTBOX_EXT_ITEM_KIND" "$NESTBOX_EXT_ITEM_FROM" "$NESTBOX_EXT_ITEM_TEXT" > vars
echo "$1" > arg`)
	if o := run(context.Background(), reply(), env); o.End != extform.Done {
		t.Fatalf("outcome: %+v", o)
	}
	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join(lay.ExtensionData("ci"), name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	want := `{"schema":1,"id":"msg-1","kind":"reply","at":"2026-12-24T09:00:00Z","text":"use 'main'\n$HOME","from":"box/web/3",` +
		`"to":"extension:ci","reply_to":"msg-0","source_msg_id":"run-41"}`
	if got := read("item.json"); got != want {
		t.Errorf("standard input: %s", got)
	}
	if got := read("vars"); got != "ci|nestbox|msg-1|reply|box/web/3|use 'main'\n$HOME" {
		t.Errorf("variables: %q", got)
	}
	// A program without a path is found in the environment's PATH, and the entry's words are given.
	task := reply()
	task.Item.Former.Kind, task.Item.Labels = manifest.TakesMessage, []string{"deploy"}
	if o := run(context.Background(), task, env); o.End != extform.Done || read("arg") != "deploy\n" {
		t.Fatalf("the other entry: %+v", o)
	}
	if o := run(context.Background(), task, []string{"PATH=/nowhere"}); o.End != extform.Later {
		t.Fatalf("no program in PATH: %+v", o)
	}
}

//gate:slow it starts shell scripts as processes; the time follows the host's load
func TestTheEndOfAProgramSaysWhetherItsItemIsTriedAgain(t *testing.T) {
	for name, c := range map[string]struct {
		body   string
		end    extform.End
		reason string
	}{
		"offline":    {"echo 'error: no route' >&2; exit 6", extform.Later, "no route"},
		"later":      {"exit 7", extform.Later, "it asked to be tried again"},
		"failed":     {"echo broken >&2; echo more >&2; exit 1", extform.Fault, "broken"},
		"other code": {"exit 42", extform.Fault, "its program failed and gave no reason"},
	} {
		_, run, env := taker(t, c.body)
		if o := run(context.Background(), reply(), env); o.End != c.end || o.Reason != c.reason {
			t.Errorf("%s: %+v", name, o)
		}
	}
}

func TestAnItemWaitsWhileItsExtensionCannotRunAndIsDeclinedOnceItTakesNoSuchThing(t *testing.T) {
	lay, run, env := taker(t, "exit 0")
	dir := filepath.Join(lay.Home, "ci")
	path := filepath.Join(dir, manifest.File)
	good, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	try := func() extform.Outcome { return run(context.Background(), reply(), env) }
	if err := os.Rename(filepath.Join(dir, "take.sh"), filepath.Join(dir, "away")); err != nil {
		t.Fatal(err)
	}
	if o := try(); o.End != extform.Later || o.Reason != "take.sh is missing" {
		t.Errorf("the program missing: %+v", o)
	}
	for text, want := range map[string]extform.End{"{": extform.Later, strings.Replace(string(good), `"reply"`, `"status"`, 1): extform.Refused} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if o := try(); o.End != want {
			t.Errorf("manifest %.20s: %+v", text, o)
		}
	}
}

package handover

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nestbox/internal/clock"
	"nestbox/internal/coretest"
	"nestbox/internal/coretest/extdir"
	"nestbox/internal/extension"
	"nestbox/internal/layout"
	"nestbox/internal/manifest"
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
	for name, text := range map[string]string{manifest.File: manifestText, "take.sh": "#!/bin/sh\n" + body} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := coretest.SaveExtension(lay, "ci", extension.Record{Source: extension.Source{Kind: extension.FromFolder, Address: dir},
		Messages: &extension.Sending{Credential: "x"}}); err != nil {
		t.Fatal(err)
	}
	return lay, Programs(func(ctx context.Context, h extension.Handing, environ []string) extension.Outcome {
		return h.Do(ctx, lay, func(name string) (extension.Row, bool) { return coretest.ExtensionRow(lay, name) }, "0.4.0", clock.Real(), environ)
	}, nil), []string{"PATH=/usr/bin:/bin", "NESTBOX_EXT_NAME=other"}
}

// An extension changed in place to interface 2 gets nothing while this nestbox does
// not run that: its items wait, and its program is not started.
func TestAnItemWaitsForAnExtensionOfAnInterfaceNotRunYet(t *testing.T) {
	lay, run, env := taker(t, "touch started")
	file := filepath.Join(lay.Home, "ci", manifest.File)
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	const command = `, "commands": [{"name": "go", "kind": "query", "brief": "b", "run": ["sh"]}]`
	for number, why := range map[string]string{
		`"interface": 2`: "it asks for messages, which this version of nestbox does not run yet",
		`"interface": 2, "optional": ["messages"]` + command: "it asks for messages, which this version of nestbox does not run",
		`"interface": 9`: "interface 9 is not served by this version",
	} {
		if err := os.WriteFile(file, []byte(strings.Replace(string(b), extdir.Interface, number, 1)), 0o600); err != nil {
			t.Fatal(err)
		}
		if o := run(context.Background(), reply(), env); o.End != extension.Later || o.Reason != why {
			t.Errorf("%s: %+v", number, o)
		}
	}
	if _, err := os.Stat(filepath.Join(lay.ExtensionData("ci"), "started")); err == nil {
		t.Error("its program was started")
	}
}

func reply() Task {
	return Task{ID: "msg-1", Extension: "ci", Kind: manifest.TakesReply, Senders: []string{"web"},
		Form: Form{Schema: FormSchema, ID: "msg-1", Kind: manifest.TakesReply, At: start, Text: "use 'main'\n$HOME", From: "box/web/3",
			To: "extension:ci", ReplyTo: "msg-0", SourceMsgID: "run-41"}}
}

//gate:slow it starts shell scripts as processes; the time follows the host's load
func TestAProgramGetsTheItemOnStandardInputAndInVariablesInItsDataFolder(t *testing.T) {
	lay, run, env := taker(t, `cat > item.json
printf '%s|%s|%s|%s|%s|%s' "$NESTBOX_EXT_NAME" "$NESTBOX_EXT_CALLER" "$NESTBOX_EXT_ITEM_ID" "$NESTBOX_EXT_ITEM_KIND" "$NESTBOX_EXT_ITEM_FROM" "$NESTBOX_EXT_ITEM_TEXT" > vars
echo "$1" > arg`)
	if o := run(context.Background(), reply(), env); o.End != extension.Done {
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
	task.Kind, task.Labels = manifest.TakesMessage, []string{"deploy"}
	if o := run(context.Background(), task, env); o.End != extension.Done || read("arg") != "deploy\n" {
		t.Fatalf("the other entry: %+v", o)
	}
	if o := run(context.Background(), task, []string{"PATH=/nowhere"}); o.End != extension.Later {
		t.Fatalf("no program in PATH: %+v", o)
	}
}

//gate:slow it starts shell scripts as processes; the time follows the host's load
func TestTheEndOfAProgramSaysWhetherItsItemIsTriedAgain(t *testing.T) {
	for name, c := range map[string]struct {
		body   string
		end    extension.End
		reason string
	}{
		"offline":    {"echo 'error: no route' >&2; exit 6", extension.Later, "no route"},
		"later":      {"exit 7", extension.Later, "it asked to be tried again"},
		"failed":     {"echo broken >&2; echo more >&2; exit 1", extension.Fault, "broken"},
		"other code": {"exit 42", extension.Fault, "its program failed and gave no reason"},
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
	try := func() extension.Outcome { return run(context.Background(), reply(), env) }
	release, err := extension.TryLockExtension(lay, "ci")
	if err != nil {
		t.Fatal(err)
	}
	if o := try(); o.End != extension.Later || o.Reason != "it is being updated" {
		t.Errorf("while it is updated: %+v", o)
	}
	release()
	if err := os.Rename(filepath.Join(dir, "take.sh"), filepath.Join(dir, "away")); err != nil {
		t.Fatal(err)
	}
	if o := try(); o.End != extension.Later || o.Reason != "take.sh is missing" {
		t.Errorf("the program missing: %+v", o)
	}
	for text, want := range map[string]extension.End{"{": extension.Later, strings.Replace(string(good), `"reply"`, `"status"`, 1): extension.Refused} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if o := try(); o.End != want {
			t.Errorf("manifest %.20s: %+v", text, o)
		}
	}
}

func TestATextTooLongForAVariableIsOnStandardInputOnly(t *testing.T) {
	f := Form{ID: "msg-1", Text: strings.Repeat("x", variableMax+1), From: "a\x00b"}
	v := f.variables()
	if len(v) != 1 || v["ID"] != "msg-1" {
		t.Errorf("variables: %d", len(v))
	}
	if b, err := json.Marshal(f); err != nil || len(b) < variableMax {
		t.Errorf("standard input: %d %v", len(b), err)
	}
}

package handover

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/extension"
	"nestbox/internal/layout"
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
	const manifest = `{"interface": 1, "name": "ci", "version": "1.0.0", "brief": "b", "messages": {"subscribe": [
		{"kind": "reply", "run": ["./take.sh"]}, {"kind": "message", "label": "deploy", "run": ["sh", "./take.sh", "deploy"]}]}}`
	for name, text := range map[string]string{extension.File: manifest, "take.sh": "#!/bin/sh\n" + body} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := extension.Save(lay, "ci", extension.Record{Source: extension.Source{Kind: extension.FromFolder, Address: dir},
		Messages: &extension.Sending{Credential: "x"}}); err != nil {
		t.Fatal(err)
	}
	return lay, Programs(lay, "0.4.0", clock.Real()), []string{"PATH=/usr/bin:/bin", "NESTBOX_EXT_NAME=other"}
}

func reply() Task {
	return Task{ID: "msg-1", Extension: "ci", Kind: extension.TakesReply, Senders: []string{"web"},
		Form: Form{Schema: FormSchema, ID: "msg-1", Kind: extension.TakesReply, At: start, Text: "use 'main'\n$HOME", From: "box/web/3",
			To: "extension:ci", ReplyTo: "msg-0", SourceMsgID: "run-41"}}
}

//gate:slow it starts shell scripts as processes; the time follows the host's load
func TestAProgramGetsTheItemOnStandardInputAndInVariablesInItsDataFolder(t *testing.T) {
	lay, run, env := taker(t, `cat > item.json
printf '%s|%s|%s|%s|%s|%s' "$NESTBOX_EXT_NAME" "$NESTBOX_EXT_CALLER" "$NESTBOX_EXT_ITEM_ID" "$NESTBOX_EXT_ITEM_KIND" "$NESTBOX_EXT_ITEM_FROM" "$NESTBOX_EXT_ITEM_TEXT" > vars
echo "$1" > arg`)
	if o := run(context.Background(), reply(), env); o.End != Done {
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
	task.Kind, task.Labels = extension.TakesMessage, []string{"deploy"}
	if o := run(context.Background(), task, env); o.End != Done || read("arg") != "deploy\n" {
		t.Fatalf("the other entry: %+v", o)
	}
	if o := run(context.Background(), task, []string{"PATH=/nowhere"}); o.End != Later {
		t.Fatalf("no program in PATH: %+v", o)
	}
}

//gate:slow it starts shell scripts as processes; the time follows the host's load
func TestTheEndOfAProgramSaysWhetherItsItemIsTriedAgain(t *testing.T) {
	for name, c := range map[string]struct {
		body   string
		end    End
		reason string
	}{
		"offline":    {"echo 'error: no route' >&2; exit 6", Later, "no route"},
		"later":      {"exit 7", Later, "it asked to be tried again"},
		"failed":     {"echo broken >&2; echo more >&2; exit 1", Fault, "broken"},
		"other code": {"exit 42", Fault, "its program failed and gave no reason"},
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
	manifest := filepath.Join(dir, extension.File)
	good, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	try := func() Outcome { return run(context.Background(), reply(), env) }
	release, err := extension.TryLockExtension(lay, "ci")
	if err != nil {
		t.Fatal(err)
	}
	if o := try(); o.End != Later || o.Reason != "it is being updated" {
		t.Errorf("while it is updated: %+v", o)
	}
	release()
	if err := os.Rename(filepath.Join(dir, "take.sh"), filepath.Join(dir, "away")); err != nil {
		t.Fatal(err)
	}
	if o := try(); o.End != Later || o.Reason != "take.sh is missing" {
		t.Errorf("the program missing: %+v", o)
	}
	for text, want := range map[string]End{"{": Later, strings.Replace(string(good), `"reply"`, `"status"`, 1): Refused} {
		if err := os.WriteFile(manifest, []byte(text), 0o600); err != nil {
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
	if got := outcome(extension.Result{TimedOut: true, Code: 1}, nil, time.Minute); got.End != Fault || got.Reason != "it did not end within 1m0s" {
		t.Errorf("out of time: %+v", got)
	}
}

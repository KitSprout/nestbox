package app

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/cli"
	"nestbox/internal/clock"
	"nestbox/internal/clocktest"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/docgen"
	"nestbox/internal/extension"
)

// cannedReply answers every operation with one reply of the warden's.
type cannedReply json.RawMessage

func (c cannedReply) Call(api.Request) (api.Response, error) {
	return api.Response{V: api.Version, OK: true, Host: "studio", Data: json.RawMessage(c)}, nil
}

// answerOf is what a command line prints for a reply, which must succeed.
func answerOf(t *testing.T, reply []byte, args ...string) []byte {
	t.Helper()
	var out, errOut strings.Builder
	code := cli.Run(cli.Env{Version: "1.0.0", Decls: Declarations(), Client: coretest.Wire(Declarations(), cannedReply(reply)), Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errOut,
		Clock: clock.Real(), Host: func() string { return "studio" }}, args)
	if code != 0 {
		t.Fatalf("nestbox %s: exit %d\n%s%s", strings.Join(args, " "), code, out.String(), errOut.String())
	}
	return []byte(out.String())
}

// answersDir holds, for each query whose answer the warden lays out, a
// reply of the warden's and the answers made of it: <command>.reply.json,
// .json and, where --verbose adds a field, .verbose.json, and .txt, the text; the spaces of the command written as dashes.
const answersDir = "testdata/answers"

// writeAnswersEnv, when set, writes the answers' files instead of comparing
// them; review the diff.
const writeAnswersEnv = "NESTBOX_WRITE_ANSWERS"

// asWritten is an answer laid out for a reader, its members in their order.
func asWritten(t *testing.T, answer []byte) string {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(string(answer)))
	var v json.RawMessage
	if err := dec.Decode(&v); err != nil {
		t.Fatalf("%v: %s", err, answer)
	}
	if _, err := dec.Token(); err != io.EOF {
		t.Fatalf("more than one answer: %s", answer)
	}
	out, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return string(out) + "\n"
}

// more are the further replies of a query whose answer has more than one shape:
// settings about one folder, a status of which much could not be read, and a restart that
// waits for a session that is not listed.
var more = map[string][]string{"restart": {"restart-all", "restart-all-idle", "restart-all-unshown", "restart-unshown"}, "settings": {"settings-one"}, "status": {"status-unread"}}

// local are the queries, and the update, whose answer is not made of a reply; tests of the
// command line hold them to their form.
var local = map[string]bool{"extensions available": true, "settings keys": true, "update run": true}

func TestEveryQuerysAnswerIsLaidOutFromAReplyAsItsExpectedFilesSay(t *testing.T) {
	seen := map[string]bool{}
	for _, d := range Declarations() {
		for _, c := range d.Commands() {
			if c.JSON == nil || !c.Shaped() || local[c.Name] || c.OfChange() {
				continue
			}
			base := strings.ReplaceAll(c.Name, " ", "-")
			for _, name := range append([]string{base}, more[c.Name]...) {
				seen[name] = true
				name = filepath.Join(answersDir, name)
				reply, err := os.ReadFile(name + ".reply.json")
				if err != nil {
					t.Error(err)
					continue
				}
				checkAnswers(t, c, name, reply)
			}
		}
	}
	files, _ := filepath.Glob(answersDir + "/*.reply.json")
	for _, f := range files {
		if name := strings.TrimSuffix(filepath.Base(f), ".reply.json"); !seen[name] {
			t.Errorf("%s belongs to no query", f)
		}
	}
}

// Whoever makes a change or answers one is told the change as nestbox changes show
// gives it, with the line that a person reads: one form, whether the change waits,
// stands or was turned down.
func TestEveryCommandOfAChangeAnswersWithTheChangeAsItIsShown(t *testing.T) {
	reply, err := os.ReadFile(filepath.Join(answersDir, "changes-show.reply.json"))
	if err != nil {
		t.Fatal(err)
	}
	read := func(answer []byte) map[string]any {
		var m map[string]any
		if err := json.Unmarshal(answer, &m); err != nil {
			t.Fatalf("%v: %s", err, answer)
		}
		return m
	}
	want := read(answerOf(t, reply, "changes", "show", "chg-8AAA", "--json"))
	want["schema"], want["message"] = 2.0, "Done."
	given := bytes.Replace(reply, []byte("{"), []byte(`{"message": "Done.", "needs_confirmation": true, "ask": true, `), 1)
	n := 0
	for _, d := range Declarations() {
		for _, c := range d.Commands() {
			if !c.OfChange() || c.Op == "" {
				continue
			}
			if c.Name == "extensions update" { // as many changes as there is something new for, or none
				if c.JSON != nil {
					t.Error("nestbox extensions update: one form for several changes")
				}
				continue
			}
			n++
			answer, err := c.Public(given, "studio", decl.Pick{}, 0)
			if err != nil {
				t.Errorf("nestbox %s: %v", c.Name, err)
				continue
			}
			if got := read(answer); !reflect.DeepEqual(got, want) {
				t.Errorf("nestbox %s answers\n%v\nwant\n%v", c.Name, got, want)
			}
		}
	}
	if n < 12 {
		t.Errorf("%d commands", n)
	}
}

func TestTheAnswersMadeWithoutTheWardenAreAsTheirFormSays(t *testing.T) {
	defer extension.SetAvailable(extension.Available{Extensions: []extension.Offered{
		{Name: "notes", Repository: "https://example.org/notes", Description: "Keeps notes."}}})()
	for _, c := range commandsNamed("extensions available", "settings keys") {
		for _, verbose := range []bool{false, true} {
			args := append(strings.Fields(c.Name), "--json")
			if verbose {
				args = append(args, "--verbose")
			}
			answer := answerOf(t, nil, args...)
			if err := docgen.CheckJSON(c, answer, verbose); err != nil {
				t.Error(err)
			}
			var v struct {
				Schema int
				Host   string
				Rows   []map[string]any
			}
			if err := json.Unmarshal(answer, &v); err != nil || v.Schema != 3 || v.Host != "studio" || len(v.Rows) == 0 {
				t.Errorf("%v: %v, %.200s", args, err, answer)
			}
		}
	}
	var keys struct {
		Rows []struct{ Key, Default, Scope, Effect, What, Confirm any }
	}
	if err := json.Unmarshal(answerOf(t, nil, "settings", "keys", "--json"), &keys); err != nil {
		t.Fatal(err)
	}
	for _, k := range keys.Rows {
		if k.Key == "backup.destination" && (k.Confirm != true || k.Scope != "host" || k.What == "") || k.Key == "backup.schedule" && k.Confirm != false {
			t.Errorf("%+v", k)
		}
	}
}

// not_read names fields the answer holds, whatever --fields picks.
func TestTheStatusNamesAsNotReadOnlyWhatItHolds(t *testing.T) {
	reply, err := os.ReadFile(filepath.Join(answersDir, "status-unread.reply.json"))
	if err != nil {
		t.Fatal(err)
	}
	for fields, want := range map[string]string{
		"events,summary":         `{"schema":3,"host":"studio","summary":"online","events":null,"not_read":["events"]}`,
		"not_read":               `{"schema":3,"host":"studio","not_read":[]}`,
		"keeper.state":           `{"schema":3,"host":"studio","keeper":{"state":"unknown","not_read":["state"]},"not_read":[]}`,
		"summary":                `{"schema":3,"host":"studio","summary":"online","not_read":[]}`,
		"folders.folder":         `{"schema":3,"host":"studio","folders":[{"folder":"entry","not_read":[]}],"not_read":[]}`,
		"changes.pending":        `{"schema":3,"host":"studio","changes":{"pending":null,"not_read":["pending"]},"not_read":[]}`,
		"inbox.unclaimed,limits": `{"schema":3,"host":"studio","inbox":{"unclaimed":null,"not_read":["unclaimed"]},"not_read":[],"limits":[{"name":"no_active_notification","text":"nestbox has no channel of its own."}]}`,
	} {
		if got := strings.TrimSpace(string(answerOf(t, reply, "status", "--json", "--fields", fields))); got != want {
			t.Errorf("--fields %s:\n%s\nwant\n%s", fields, got, want)
		}
	}
	if reply, err = os.ReadFile(filepath.Join(answersDir, "settings-one.reply.json")); err != nil {
		t.Fatal(err)
	}
	for fields, there := range map[string]bool{"claude_code.rows.key": false, "claude_code.rows.value": true} {
		if got := string(answerOf(t, reply, "settings", "--json", "--fields", fields)); strings.Contains(got, `"not_read":["value"]`) != there || !strings.Contains(got, `"not_read":[]`) {
			t.Errorf("--fields %s: %s", fields, got)
		}
	}
}

func commandsNamed(names ...string) (out []decl.Command) {
	for _, d := range Declarations() {
		for _, c := range d.Commands() {
			if slices.Contains(names, c.Name) {
				out = append(out, c)
			}
		}
	}
	return out
}

// What is done and has no form of its own answers with the line a person reads,
// so its declaration says that line.
func TestEveryActionWithoutAFormHasALine(t *testing.T) {
	for _, d := range Declarations() {
		ops := map[string]decl.Op{}
		for _, op := range d.Ops() {
			ops[op.Name] = op
		}
		for _, c := range d.Commands() {
			if op, ok := ops[c.Op]; ok && c.JSON == nil && op.Kind != decl.Query && op.Kind != decl.Change && c.Render == nil {
				t.Errorf("nestbox %s answers without a message", c.Name)
			}
		}
	}
}

// needed are arguments for those the command cannot do without.
func needed(c decl.Command) (args []string) {
	for _, p := range strings.Fields(c.Synopsis) {
		if v := map[string]string{"<id>": "evt-1", "<name>": "web", "<state>": "read"}[p]; v != "" {
			args = append(args, v)
		}
	}
	return args
}

func checkAnswers(t *testing.T, c decl.Command, name string, reply []byte) {
	t.Helper()
	checkText(t, c, name+".txt", reply)
	for _, level := range []struct {
		file    string
		verbose bool
	}{{".json", false}, {".verbose.json", true}} {
		if level.verbose && len(c.Verbose) == 0 {
			continue // it adds nothing
		}
		args := append(strings.Fields(c.Name), "--json")
		if level.verbose {
			args = append(args, "--verbose")
		}
		args = append(args, needed(c)...)
		answer := answerOf(t, reply, args...)
		if err := docgen.CheckJSON(c, answer, level.verbose); err != nil {
			t.Error(err)
		}
		if os.Getenv(writeAnswersEnv) != "" {
			if err := os.WriteFile(name+level.file, []byte(asWritten(t, answer)), 0o644); err != nil {
				t.Error(err)
			}
			continue
		}
		want, err := os.ReadFile(name + level.file)
		if err != nil {
			t.Error(err)
			continue
		}
		if got := asWritten(t, answer); got != string(want) {
			t.Errorf("nestbox %s prints\n%s\n%s is\n%s", strings.Join(args, " "), got, name+level.file, want)
		}
	}
}

// checkText compares the text that the command prints for the reply, what goes to
// standard error below it, with the expected file.
func checkText(t *testing.T, c decl.Command, file string, reply []byte) {
	t.Helper()
	args := strings.Fields(c.Name)
	args = append(args, needed(c)...)
	local := time.Local // no parallel test runs meanwhile
	time.Local = time.UTC
	defer func() { time.Local = local }()
	var out, errOut strings.Builder
	code := cli.Run(cli.Env{Version: "1.0.0", Decls: Declarations(), Client: coretest.Wire(Declarations(), cannedReply(reply)), Stdin: strings.NewReader(""), Stdout: &out,
		Stderr: &errOut, Clock: clocktest.New(coretest.Start), Terminal: true, Zone: time.UTC, Host: func() string { return "studio" }}, args)
	got := out.String()
	if errOut.Len() > 0 {
		got += "--- standard error\n" + errOut.String()
	}
	if code != 0 {
		t.Errorf("nestbox %s: exit %d\n%s", strings.Join(args, " "), code, got)
	}
	if os.Getenv(writeAnswersEnv) != "" {
		if err := os.WriteFile(file, []byte(got), 0o644); err != nil {
			t.Error(err)
		}
		return
	}
	if want, err := os.ReadFile(file); err != nil || got != string(want) {
		t.Errorf("nestbox %s prints\n%s\n%s is\n%s (%v)", strings.Join(args, " "), got, file, want, err)
	}
}

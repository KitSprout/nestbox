package app

import (
	"bytes"
	"encoding/json"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/backup"
	"nestbox/internal/blocked"
	"nestbox/internal/changes"
	"nestbox/internal/cli"
	"nestbox/internal/core/change"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/refusal"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/extform"
	"nestbox/internal/folders"
	"nestbox/internal/inbox"
	"nestbox/internal/login"
	"nestbox/internal/online"
	"nestbox/internal/versions"
	"nestbox/internal/versions/nestbox"
)

// recordingClient answers every request with an empty object and keeps it.
type recordingClient struct{ reqs []api.Request }

func (c *recordingClient) Call(req api.Request) (api.Response, error) {
	c.reqs = append(c.reqs, req)
	return api.Reply(map[string]any{})
}

func runProgram(t *testing.T, args ...string) (int, string, string, []api.Request) {
	t.Helper()
	c := &recordingClient{}
	var out, errOut bytes.Buffer
	code := cli.Run(cli.Env{Decls: programDecls(), Client: coretest.Wire(programDecls(), c), Stdout: &out, Stderr: &errOut, Terminal: true, Zone: time.UTC}, args)
	return code, out.String(), errOut.String(), c.reqs
}

// The commands moved to their new forms reach the operation the form names,
// with the option or argument in the member the operation takes it from.
func TestTheMovedCommandsReachTheirOperationsWithTheirArguments(t *testing.T) {
	for _, c := range []struct {
		args string
		op   string
		want map[string]any
	}{
		{"changes", coredecl.OpList, nil},
		{"changes show chg-1", coredecl.OpShow, map[string]any{"id": "chg-1"}},
		{"settings", changes.OpShow, nil},
		{"settings --folder web --effective", changes.OpShow, map[string]any{"folder": "web", "effective": true}},
		{"settings --folder entry", changes.OpShow, map[string]any{"folder": "entry"}},
		{"settings set update.claude off", changes.KindSetting, map[string]any{"key": "update.claude", "value": "off"}},
		{"settings set start.mode plan --folder web --now", changes.KindSetting,
			map[string]any{"key": "start.mode", "value": "plan", "folder": "web", "now": true}},
		{"settings set usage.interval --remove", changes.KindSetting, map[string]any{"key": "usage.interval", "remove": true}},
		{"settings set env.exclude --add FOO --add BAR", changes.KindSetting, map[string]any{"key": "env.exclude", "add": []any{"FOO", "BAR"}}},
		{"settings set --drop FOO env.exclude", changes.KindSetting, map[string]any{"key": "env.exclude", "drop": []any{"FOO"}}},
		{"settings set --claude shared permissions.deny Bash --folder web", changes.KindClaudeSetting,
			map[string]any{"key_path": "permissions.deny", "value": "Bash", "folder": "web", "target": "shared"}},
		{"settings set --claude local permissions.allow --add Bash(ls:*) --add 12 --folder web", changes.KindClaudeSetting,
			map[string]any{"key_path": "permissions.allow", "add": []any{"Bash(ls:*)", 12.0}, "folder": "web", "target": "local"}},
		{"settings set --claude=user model --remove", changes.KindClaudeSetting, map[string]any{"key_path": "model", "remove": true, "target": "user"}},
		{"add /x --name web --expires 30d --expire-action disable --yes", folders.KindAdd,
			map[string]any{"path": "/x", "folder": "web", "expires": map[string]any{"at": "30d", "action": "disable"}, "yes": true}},
		{"enable web", folders.KindState, map[string]any{"folder": "web", "state": "enabled"}},
		{"disable web --now", folders.KindState, map[string]any{"folder": "web", "state": "disabled", "now": true}},
		{"remove web", folders.KindRemove, map[string]any{"folder": "web"}},
		{"expire web 30d remove", folders.KindExpiry, map[string]any{"folder": "web", "at": "30d", "action": "remove"}},
		{"expire web --cancel", folders.KindExpiry, map[string]any{"folder": "web", "cancel": true}},
		{"inbox delete msg-1", inbox.KindDelete, map[string]any{"id": "msg-1"}},
		{"restart notes --now", online.OpRestart, map[string]any{"folder": "notes", "now": true}},
		{"update", "update_run", nil},
		{"backup", backup.OpBackup, nil},
		{"backup run", backup.OpBackupNow, nil},
		{"backup restore abc --to /x", backup.KindRestore, map[string]any{"session": "abc", "to": "/x"}},
		{"backup restore --folder web", backup.KindRestore, map[string]any{"folder": "web"}},
		{"blocked --since 7d", blocked.OpList, map[string]any{"since": "7d", "limit": float64(50)}},
		{"blocked read blk-1", blocked.OpRead, map[string]any{"id": "blk-1"}},
		{"blocked delete blk-1", blocked.KindDelete, map[string]any{"id": "blk-1"}},
		{"login", login.OpStatus, nil},
	} {
		code, out, errOut, reqs := runProgram(t, strings.Fields(c.args)...)
		if code != 0 && len(reqs) == 0 {
			t.Errorf("%s: exit %d, nothing sent: %s%s", c.args, code, out, errOut)
			continue
		}
		if c.op == "update_run" { // the command asks how the versions stand too, and stays with the update
			reqs = slices.DeleteFunc(reqs, func(r api.Request) bool { return r.Op == versions.OpVersion || r.Op == nestbox.OpUpdateFollow })
		}
		if len(reqs) != 1 || reqs[0].Op != c.op {
			t.Errorf("%s: sent %v, want one %s", c.args, reqs, c.op)
			continue
		}
		var got map[string]any
		if len(reqs[0].Args) > 0 {
			_ = json.Unmarshal(reqs[0].Args, &got)
		}
		if len(got) != len(c.want) {
			t.Errorf("%s: arguments %v, want %v", c.args, got, c.want)
		}
		for k, v := range c.want {
			if !reflect.DeepEqual(got[k], v) {
				t.Errorf("%s: argument %s is %v, want %v", c.args, k, got[k], v)
			}
		}
	}
}

// What one sort of setting does not have is refused with the option that says which sort
// it is, and nothing is sent.
func TestAnOptionOfNestboxsOwnSettingsDoesNotGoWithClaudeCodes(t *testing.T) {
	code, out, errOut, reqs := runProgram(t, "settings", "set", "--claude", "user", "model", "opus", "--now")
	if code != api.ExitUsage || out != "" || len(reqs) != 0 || !strings.Contains(errOut, "option --now does not go with --claude") {
		t.Errorf("exit %d, %q %q, %d requests", code, out, errOut, len(reqs))
	}
}

// What the help says can be undone is what the kinds of change say. A kind added
// later is missing here until its words are.
func TestTheHelpSaysOfEveryKindOfChangeWhetherItCanBeUndone(t *testing.T) {
	c, _ := decl.CommandNamed(programDecls(), "changes revert")
	can, cannot, ok := strings.Cut(c.Details, " can be undone.")
	if !ok {
		t.Fatalf("%s", c.Details)
	}
	cannot, _, _ = strings.Cut(cannot, "\n")
	words := map[string]string{changes.KindSetting: "Settings", changes.KindClaudeSetting: "Claude Code settings", changes.KindMany: "Settings",
		changes.KindDirectEdit: "Settings", folders.KindState: "enabling or disabling a folder", folders.KindExpiry: "expiries",
		folders.KindAdd: "Adding", folders.KindRemove: "removing a folder", backup.KindRestore: "a restore", inbox.KindDelete: "a deletion", blocked.KindDelete: "a deletion",
		change.KindRevert: "an earlier undoing", extform.KindSet: "what was chosen for an extension", extform.KindRemove: "removing a folder or an extension",
		extform.KindAdd: "Adding", extform.KindUpdate: "an extension's update"}
	for _, k := range decl.ChangeKindsOf(programDecls()) {
		said, there := words[k.Name], can
		if k.Undone == "" {
			there = cannot
		}
		if k.Reserved == "" && (said == "" || !strings.Contains(there, said)) {
			t.Errorf("%s: %q is not in %q", k.Name, said, there)
		}
	}
}

// Every removed form is answered by the line naming the new form and sends
// nothing; the new form is a declared command, and the old one is not.
func TestEveryRemovedFormIsAnsweredAndItsNewFormIsDeclared(t *testing.T) {
	declared := map[string]bool{}
	for _, d := range programDecls() {
		for _, c := range d.Commands() {
			declared[c.Name] = true
		}
	}
	for _, f := range cli.RemovedForms() {
		old := strings.Join(f.Words, " ")
		if f.Flag == "" && !f.Arg && declared[old] {
			t.Errorf("the removed form %q is still declared", old)
		}
		// The new form's command words are the leading words of its text.
		words := strings.Fields(strings.TrimPrefix(f.Now, "nestbox "))
		found := false
		for n := len(words); n > 0 && !found; n-- {
			found = declared[strings.Join(words[:n], " ")]
		}
		if !found {
			t.Errorf("%q names the new form %q, which is no declared command", old, f.Now)
		}
	}
	for _, args := range []string{"changes list", "changes status chg-1", "settings show", "settings --keys",
		"set a.b c", "claude-set a b", "settings claude-set a b --user", "settings set a b --user", "settings set --entry a b", "settings set a b --folder web --shared", "update --now", "update --mode off", "backup --now", "restore x", "login status"} {
		code, out, errOut, reqs := runProgram(t, strings.Fields(args)...)
		if code != api.ExitUsage || out != "" || len(reqs) != 0 || strings.Count(errOut, "\n") != 2 || !strings.Contains(errOut, "\nUsage: nestbox ") {
			t.Errorf("%s: exit %d, out %q, err %q, %d requests", args, code, out, errOut, len(reqs))
		}
	}
}

func TestTheSettingsKeysListNeedsNoWardenAndHasNoOldFlag(t *testing.T) {
	code, out, _, reqs := runProgram(t, "settings", "keys", "-q")
	if code != 0 || len(reqs) != 0 || !strings.Contains(out, "update.claude\n") {
		t.Errorf("exit %d, %d requests, output %q", code, len(reqs), out)
	}
	code, out, _, _ = runProgram(t, "settings", "keys")
	if code != 0 || !strings.HasPrefix(out, "KEY") {
		t.Errorf("the table: exit %d %q", code, out)
	}
}

// cannedClient answers each operation with the reply it was given.
type cannedClient map[string]string

func (c cannedClient) Call(req api.Request) (api.Response, error) {
	r, ok := c[req.Op]
	if !ok {
		return api.Reply(map[string]any{})
	}
	return api.Response{V: api.Version, OK: true, Data: json.RawMessage(r)}, nil
}

func runCanned(t *testing.T, c cannedClient, args ...string) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := cli.Run(cli.Env{Decls: programDecls(), Client: coretest.Wire(programDecls(), c), Stdout: &out, Stderr: &errOut, Terminal: true, Zone: time.UTC}, args)
	return code, out.String(), errOut.String()
}

func TestTheFolderListsPrintTheirTablesWithTheShortNamesForQuiet(t *testing.T) {
	c := cannedClient{
		"folders_list": `{"folders":[{"short":"entry","path":"/e","state":"enabled","expires":null,"deliver":[{"way":"next_turn"}]},` +
			`{"short":"web","path":"/w","state":"enabled","expires":{"at":"2026-12-31T10:00:00Z","action":"disable"},` +
			`"deliver":[{"from":"docs","way":"automatic"},{"way":"manual"}]}]}`,
		"folders_history": `{"days":[{"folder":"web","day":"2026-12-01","restarts":2,"unplanned_restarts":1,"offline_seconds":3725,` +
			`"unobserved_seconds":0,"versions":["2.1.350","2.1.351"]}]}`,
	}
	code, out, _ := runCanned(t, c, "folders")
	// Plain text has no padding: columns are two spaces apart.
	want := "FOLDER  PATH  STATE  EXPIRES  ON EXPIRY  DELIVER\nentry  /e  enabled  -  -  1 item\n" +
		"web  /w  enabled  2026-12-31 10:00  disable  2 items\n"
	if code != 0 || out != want {
		t.Errorf("folders: exit %d\n%q\nwant\n%q", code, out, want)
	}
	if code, out, _ := runCanned(t, c, "folders", "-q"); code != 0 || out != "entry\nweb\n" {
		t.Errorf("folders -q: %d %q", code, out)
	}
	code, out, _ = runCanned(t, c, "folders", "history", "--folder", "web")
	if code != 0 || !strings.Contains(out, "2026-12-01  web  2  1  1h 2m  0s  2.1.350, 2.1.351\n") {
		t.Errorf("folders history: exit %d %q", code, out)
	}
}

func TestUsageHistoryIsCutAtFiftyRowsAndTellsTheRest(t *testing.T) {
	var rows []string
	for i := 1; i <= 55; i++ {
		rows = append(rows, `{"id":`+strconv.Itoa(i)+`,"trigger":"record","login":"default","state":"ok","read_at":"2026-12-01T09:00:00Z","quotas":[{"kind":"five_hour","percent":42}]}`)
	}
	c := cannedClient{"usage_history": `{"records":[` + strings.Join(rows, ",") + `]}`}
	code, out, errOut := runCanned(t, c, "usage", "history", "--kind", "five_hour")
	if code != 0 || strings.Count(out, "\n") != 51 || errOut != "... 5 more (--limit 0 for all)\n" {
		t.Errorf("exit %d, %d lines, stderr %q", code, strings.Count(out, "\n"), errOut)
	} // The count is of the rows, whatever --fields leaves of them.
	code, out, errOut = runCanned(t, c, "usage", "history", "--json", "--fields", "total")
	if code != 0 || !strings.Contains(out, `"total": 55`) || errOut != "... 5 more (--limit 0 for all)\n" {
		t.Errorf("--fields total: exit %d\n%s%s", code, out, errOut)
	}

	if code, out, errOut := runCanned(t, c, "usage", "history", "--limit", "0"); code != 0 || strings.Count(out, "\n") != 56 || errOut != "" {
		t.Errorf("--limit 0: exit %d, %d lines, stderr %q", code, strings.Count(out, "\n"), errOut)
	}
}

// A recorded reading without figures shows its reason in words in the
// text, as the usage command's failure line does; the JSON keeps the code.
func TestUsageHistoryShowsAReasonInWordsAndItsJSONTheCode(t *testing.T) {
	c := cannedClient{"usage_history": `{"records":[{"id":1,"trigger":"record","login":"default",` +
		`"state":"unknown","reason":"timeout","read_at":"2026-12-01T09:00:00Z"},` +
		`{"id":2,"trigger":"record","login":"default","state":"unknown","reason":"not_available",` +
		`"read_at":"2026-12-01T09:10:00Z"}]}`}
	code, out, _ := runCanned(t, c, "usage", "history", "--plain")
	if code != 0 || !strings.Contains(out, "  unknown  Claude Code did not answer in time\n") ||
		!strings.Contains(out, "  unknown  Claude Code gives no usage for this login\n") {
		t.Errorf("text: exit %d\n%s", code, out)
	}
	if code, out, _ := runCanned(t, c, "usage", "history", "--json"); code != 0 || !strings.Contains(out, `"reason": "timeout"`) || strings.Contains(out, "in time") {
		t.Errorf("json: exit %d\n%s", code, out)
	}
}

// The program's help shows a new user how to add and manage a folder: the
// everyday list has the folder commands, help all the folder list and the
// expiry, add's help an example; uninstall's help says what it does and
// what --purge adds.
func TestTheHelpShowsTheFolderCommandsAndExplainsUninstall(t *testing.T) {
	_, out, _, _ := runProgram(t, "help", "--plain")
	for _, want := range []string{"  add <path>  ", "  remove <name>  ", "  enable <name>  ", "  disable <name>  ", "  restart <name>  "} {
		if !strings.Contains(out, want) {
			t.Errorf("the help lacks %q:\n%s", want, out)
		}
	}
	_, out, _, _ = runProgram(t, "help", "all", "--plain")
	for _, want := range []string{"\n  folders  ", "\n  expire <name> "} {
		if !strings.Contains(out, want) {
			t.Errorf("help all lacks %q:\n%s", want, out)
		}
	}
	if _, out, _, _ = runProgram(t, "help", "add", "--plain"); !strings.Contains(out, "  nestbox add ~/") {
		t.Errorf("add's help has no example:\n%s", out)
	}
	_, out, _, _ = runProgram(t, "help", "uninstall", "--plain")
	if !strings.HasPrefix(out, "Remove nestbox from this host.\n") || !strings.Contains(out, "--purge  also delete") {
		t.Errorf("uninstall's help:\n%s", out)
	}
}

// Every declared command has its line in the help, once, and what the help
// holds by hand follows the declarations.
func TestTheHelpFollowsEveryDeclaredCommand(t *testing.T) {
	for _, p := range cli.HelpProblems(programDecls()) {
		t.Error(p)
	}
	_, everyday, _, _ := runProgram(t, "help", "--plain")
	_, all, _, _ := runProgram(t, "help", "all", "--plain")
	for _, d := range programDecls() {
		for _, c := range d.Commands() {
			line := regexp.MustCompile(`(?m)^  ` + regexp.QuoteMeta(c.Name) + `( [<\[-].*)?  +` + regexp.QuoteMeta(c.Brief) + `$`)
			if n := len(line.FindAllString(everyday, -1)) + len(line.FindAllString(all, -1)); n != 1 {
				t.Errorf("%s has %d lines in help and help all together, want 1", c.Name, n)
			}
			word, _, _ := strings.Cut(c.Name, " ")
			if !regexp.MustCompile(`(?m)^  (.*, )?` + word + `\b`).MatchString(everyday) {
				t.Errorf("the help does not name %s", word)
			}
		}
	}
}

// A command a session may not run says where it can be run and which tool
// does the same in a session, so that Claude does not take the refusal for
// "not possible". A command added later is missing here until its row is.
func TestARefusedCommandNamesTheToolThatDoesTheSameInASession(t *testing.T) {
	const here = "Not from a terminal of your own; run it in your own terminal on the host"
	tool := func(name string) string { return ". In a session nestbox started the tool " + name + " does it." }
	entry := func(name string) string { return ". In an entry session the tool " + name + " does it." }
	const propose = ", or ask in an entry session, where the tool changes_propose does it."
	want := map[string]string{
		"backup run": tool("backup_run"), "blocked read": tool("blocked_read"), "events ack": tool("events_ack"),
		"login renew": tool("login_renew"), "restart": tool("folder_restart"), "update": tool("update_run"),
		"changes confirm": entry("changes_confirm"), "changes reject": entry("changes_reject"),
		"add": propose, "enable": propose, "disable": propose, "remove": propose, "expire": propose,
		"settings set": propose, "inbox delete": propose, "blocked delete": propose,
		"changes revert": propose, "backup restore": propose, "extensions add": propose, "extensions update": propose, "extensions set": propose, "extensions start": propose, "extensions stop": propose, "extensions remove": propose, "report send": ".",
	}
	decls := programDecls()
	ops := map[string]decl.Op{}
	for _, d := range decls {
		for _, o := range d.Ops() {
			ops[o.Name] = o
		}
	}
	for _, d := range decls {
		for _, c := range d.Commands() {
			op, ok := ops[c.Op]
			if !ok || decl.MayCall(decl.Other, op.Kind, false) || decl.MayCallAsCommand(decl.Other, op) {
				continue
			}
			w, ok := want[c.Name]
			if !ok {
				t.Errorf("nestbox %s is refused in a session and has no row here", c.Name)
				continue
			}
			if got := refusal.Text(decls, op); got != here+w {
				t.Errorf("nestbox %s: %q, want %q", c.Name, got, here+w)
			}
			delete(want, c.Name)
		}
	}
	for name := range want {
		t.Errorf("nestbox %s is not refused in a session, or is no command", name)
	}
	// nestbox changes confirm asks for the change's display first and is
	// refused there.
	if got := refusal.Text(decls, ops[coredecl.OpDisplay]); got != here+entry("changes_confirm") {
		t.Errorf("the display before a confirmation: %q", got)
	}
}

// What programs of the host may do without a terminal is a fixed, short list:
// restart, nestbox update, by which the command stays with the update or ends it,
// and backup run.
func TestOnlyThreeActionsMayRunWithoutATerminal(t *testing.T) {
	var got []string
	for _, d := range programDecls() {
		for _, o := range d.Ops() {
			if o.Unattended {
				got = append(got, o.Name)
			}
		}
	}
	slices.Sort(got)
	if want := []string{backup.OpBackupNow, online.OpRestart, nestbox.OpUpdateCancel, nestbox.OpUpdateFollow, "update_run"}; !slices.Equal(got, want) {
		t.Fatalf("%v, want %v", got, want)
	}
}

// The texts that name how many rows a list gives, and the schemas that name the
// largest limit of a tool, name the numbers the program goes by.
func TestTheTextsNameTheRowsOfTheLists(t *testing.T) {
	said := regexp.MustCompile(`(\d+) (?:rows )?unless --limit`)
	texts, largest := map[string]bool{}, map[string]bool{}
	for _, d := range programDecls() {
		for _, c := range d.Commands() {
			for _, m := range said.FindAllStringSubmatch(c.Help+" "+c.Details, -1) {
				if c.List == nil {
					t.Errorf("%s: %q, and it gives no list", c.Name, m[0])
				} else if m[1] != strconv.Itoa(c.List.Limit) {
					t.Errorf("%s: %q, and the list gives %d", c.Name, m[0], c.List.Limit)
				}
				texts[c.Name] = true
			}
		}
		for _, tool := range d.Tools() {
			var schema struct {
				Properties struct {
					Limit struct {
						Maximum *int `json:"maximum"`
					} `json:"limit"`
				} `json:"properties"`
			}
			if len(tool.Schema) == 0 {
				continue
			}
			if err := json.Unmarshal(tool.Schema, &schema); err != nil {
				t.Fatalf("%s: %v", tool.Name, err)
			}
			if n := schema.Properties.Limit.Maximum; n != nil {
				if *n != coredecl.ListMaxRows {
					t.Errorf("%s: a limit of at most %d", tool.Name, *n)
				}
				largest[tool.Name] = true
			}
		}
	}
	for _, name := range []string{"usage history", "folders history", "folders states", "sessions history"} {
		if !texts[name] {
			t.Errorf("the help of %s does not say how many rows it gives", name)
		}
	}
	if !largest["sessions_list"] {
		t.Error("the schema of sessions_list names no largest limit")
	}
}

// The help of nestbox inbox mark names the states that a message can be marked with.
func TestTheHelpOfMarkingAMessageNamesTheStatesItTakes(t *testing.T) {
	code, out, errOut := runCanned(t, cannedClient{}, "inbox", "mark", "--help")
	if code != 0 || !strings.Contains(out, "read or unread\n") || strings.Contains(out, "skipped") {
		t.Errorf("exit %d\n%s%s", code, out, errOut)
	}
}

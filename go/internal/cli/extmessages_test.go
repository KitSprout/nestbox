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
	"nestbox/internal/cli/console"
	"nestbox/internal/clocktest"
	"nestbox/internal/coretest"
	"nestbox/internal/coretest/extdir"
	"nestbox/internal/decl"
	"nestbox/internal/extform"
	"nestbox/internal/extrun"
	"nestbox/internal/manifest"
)

// messagesWarden answers what the commands of an extension with messages ask
// of the warden, and keeps what they sent.
type messagesWarden struct {
	down      bool
	into      []string
	now       extform.DeliveryShown // how the messages come in by the lists; next_turn where into has a folder
	own       []string              // the folders that get a list of their own
	asked     []extform.DeliveryArgs
	saved     []string // the settings changed, as key folder value
	confirm   int
	unshown   string // which folders must restart for the change of the lists
	sent      []extform.APISendArgs
	duplicate bool // the message was taken before
	noLists   bool // the settings cannot be changed
	refuse    *api.Error
}

func (w *messagesWarden) Call(req api.Request) (api.Response, error) {
	if w.down {
		return api.Response{}, &api.Error{Code: console.CodeWardenDown, Exit: api.ExitWardenDown, Message: "nestbox's background process is not running."}
	}
	reply := func(v any) (api.Response, error) { return api.Reply(v) }
	switch req.Op {
	case extform.OpDelivery:
		var a extform.DeliveryArgs
		_ = req.DecodeArgs(&a)
		w.asked = append(w.asked, a)
		shown := w.now
		if shown.Way == "" && len(shown.Differs) == 0 && len(w.into) > 0 && len(a.Had) > 0 {
			shown.Way = "next_turn"
		}
		if a.Shown != nil {
			shown = *a.Shown
		}
		d, err := coretest.Delivery(shown, a.Do)
		if err != nil {
			return api.Response{}, err
		}
		if d.Own = w.own; a.Shown == nil {
			return reply(d)
		}
		on := d.Shown.Way != "manual"
		for _, f := range a.Folders {
			if !slices.Contains(w.into, f) && on {
				d.Edits = append(d.Edits, extform.DeliveryEdit{Key: "folder.deliver", Folder: f, Value: "[on]"})
			}
		}
		for _, f := range w.into {
			if !slices.Contains(a.Folders, f) || !on {
				d.Edits = append(d.Edits, extform.DeliveryEdit{Key: "folder.deliver", Folder: f, Value: "[]"})
			}
		}
		return reply(d)
	case "settings":
		if w.noLists {
			return api.Fail(&api.Error{Code: "file_write", Exit: api.ExitError, Message: "The settings cannot be written."}), nil
		}
		var a struct {
			Changes []extform.DeliveryEdit `json:"changes"`
		}
		_ = req.DecodeArgs(&a)
		for _, k := range a.Changes {
			w.saved = append(w.saved, k.Key+" "+k.Folder+" "+k.Value)
		}
		return reply(map[string]any{"id": "chg-1", "needs_confirmation": true})
	case "changes_confirm":
		w.confirm++
		return reply(map[string]any{"id": "chg-1", "state": "applied", "outcome": "1 setting was changed. " + w.unshown, "unshown": w.unshown})
	case extform.OpAPISend:
		var a extform.APISendArgs
		_ = req.DecodeArgs(&a)
		w.sent = append(w.sent, a)
		if w.refuse != nil {
			return api.Fail(w.refuse), nil
		}
		return reply(extform.APISendReply{Schema: extform.APISendSchema, ID: "msg-1", Delivery: "waits", Duplicate: w.duplicate})
	}
	return api.Fail(&api.Error{Code: api.CodeUnknownOp, Exit: api.ExitError, Message: "unknown " + req.Op}), nil
}

var sendingManifest = extdir.Head("nightly", "1.0.0", "report each nightly backup") + `,
	"messages": {"send": "the result of each backup"}}`

func sendDecls() []*decl.Decl {
	ds := extensionDecls()
	ds[0].Command(decl.Command{Name: "api send", Synopsis: "nestbox api send [--text <text>]", Kind: decl.CommandQuery,
		Flags: []decl.Flag{{Name: "text", Value: "text"}, {Name: "from", Value: "extension"}, {Name: "to", Value: "target"},
			{Name: "reply-to", Value: "id"}, {Name: "id", Value: "own-id"}, {Name: "label", Value: "label"}, {Name: "expires", Value: "time"}}})
	return ds
}

func TestAnExtensionWithOnlyMessagesIsAddedSetAndRemovedWithItsCredential(t *testing.T) {
	env := demo(t, nil)
	w := &messagesWarden{own: []string{"web"}, unshown: "web must restart before you see them."}
	env.Client = extWarden{t: t, lay: env.Layout, next: w}
	writeExtension(t, env.Layout.Home, "nightly", sendingManifest, nil)

	// With the warden away nothing is written.
	w.down = true
	code, _, errOut := inMenu(env, enter, "extensions", "add", "./nightly")
	if _, err := os.Stat(env.Layout.Extension("nightly")); code != api.ExitWardenDown || !strings.Contains(errOut, "nothing was added") || !os.IsNotExist(err) {
		t.Fatalf("the warden away: %d %q %v", code, errOut, err)
	}
	w.down = false
	// A terminal without a menu cannot choose the folders.
	if code, _, errOut := manage(env, []string{"y"}, "extensions", "add", "./nightly"); code != 1 || !strings.Contains(errOut, `needs a value for "Sends messages to"`) {
		t.Fatalf("no menu: %d %q", code, errOut)
	}
	keys := enter + // Add goes to the folders, which have no default
		enter + down + " " + enter + // web
		down + enter + down + enter + // next turn
		down + down + enter + down + enter + "find out why" + enter + // handled as written, past the session
		down + enter // Add
	code, out, errOut := inMenu(env, keys, "extensions", "add", "./nightly")
	want := "Permissions\n  Sends messages into the inbox, for the folders you choose below: the result of each backup\n"
	summary := "Sends messages to:  web\nMessage delivery:   Next turn\nSession:            The one it is for\n" +
		"Its messages are:   handled as: find out why\n\nnightly was added. The delivery list of web was changed. Web has a list of its own now and follows the host default no longer. web must restart before you see them.\n"
	if code != 0 || !strings.Contains(out, want) || !strings.HasSuffix(out, summary) || strings.Contains(out, "Commands") {
		t.Fatalf("add: %d %q\n%s", code, errOut, out)
	}
	s, ok := coretest.SendingOf(env.Layout, "nightly")
	cred := extform.Credential(env.Layout, "nightly")
	if !ok || !s.Holds(cred) || strings.Join(s.Folders, ",") != "web" || s.Handling != extform.HandlingTask || s.Task != "find out why" {
		t.Fatalf("the record: %+v %v", s, ok)
	}
	if last := w.asked[len(w.asked)-1]; last.Shown.Way != "next_turn" || strings.Join(last.Shown.Picked, ",") != "way" || last.Had == nil || len(last.Had) > 0 {
		t.Fatalf("asked for: %+v", last)
	}
	if strings.Join(w.saved, "; ") != "folder.deliver web [on]" || w.confirm != 1 {
		t.Fatalf("the lists: %v, %d confirmed", w.saved, w.confirm)
	}
	// The list gives what was chosen.
	installed, _ := coretest.OpenExtension(env.Layout, manifest.ThisHost("0.3.0"), "nightly")
	for _, x := range coretest.ListExtensions([]*extform.Installed{installed}, manifest.ThisHost("0.3.0")).Rows {
		if b, _ := json.Marshal(x.Choices.Messages); x.Name == "nightly" &&
			(string(b) != `{"folders":["web"],"deliver":null,"handling":"task","task":"find out why","senders":null,"events":null}` || x.Messages.Send != "the result of each backup") {
			t.Fatalf("the list: %s", b)
		}
	}
	// set starts from what is there, keeps the credential and takes the item out again.
	w.into, w.saved, w.own, w.unshown = []string{"web"}, nil, nil, ""
	keys = down + enter + up + enter + // messages no longer come in
		down + enter + up + enter + // information only
		down + enter // Save
	if code, out, errOut := inMenu(env, keys, "extensions", "set", "nightly"); code != 0 || !strings.HasSuffix(out, "nightly was changed. The delivery list of web was changed.\n") {
		t.Fatalf("set: %d %q\n%s", code, errOut, out)
	}
	if s, _ := coretest.SendingOf(env.Layout, "nightly"); !s.Holds(cred) || s.Handling != extform.HandlingData || s.Task != "" ||
		strings.Join(w.saved, "; ") != "folder.deliver web []" {
		t.Fatalf("after set: %+v %v", s, w.saved)
	}
	// Scheduled is asked for with its timing; a Save that leaves the rows alone picks nothing.
	last := func() (a extform.DeliveryArgs, picked string) {
		if a = w.asked[len(w.asked)-1]; a.Shown == nil {
			t.Fatalf("only asked how it is: %+v", a)
		}
		return a, strings.Join(a.Shown.Picked, ",")
	}
	w.into = []string{"web"}
	if code, _, errOut := inMenu(env, down+enter+down+down+enter+down+down+down+down+enter, "extensions", "set", "nightly"); code != 0 {
		t.Fatalf("set scheduled: %d %q", code, errOut)
	}
	if a, picked := last(); a.Shown.Way != "scheduled" || a.Shown.Timing["every"] != "30m" || picked != "way" || strings.Join(a.Folders, ",") != "web" || strings.Join(a.Had, ",") != "web" {
		t.Fatalf("scheduled asked for: %+v", a)
	}
	if code, _, errOut := inMenu(env, down+down+down+down+enter, "extensions", "set", "nightly"); code != 0 {
		t.Fatalf("set untouched: %d %q", code, errOut)
	}
	if a, picked := last(); picked != "" || a.Shown.Way != "next_turn" {
		t.Fatalf("untouched asked for: %+v", a)
	}
	// A timing written by hand that the menu does not offer is shown and kept.
	w.now = extform.DeliveryShown{DeliveryWay: extform.DeliveryWay{Way: "scheduled", Timing: map[string]any{"every": "6h"}}}
	code, out, errOut = inMenu(env, down+down+down+down+down+enter, "extensions", "set", "nightly")
	if a, picked := last(); code != 0 || picked != "" || a.Shown.Timing["every"] != "6h" || !strings.Contains(out, "Every 6 hours") {
		t.Fatalf("by hand: %d %q %+v\n%s", code, errOut, a, out)
	}
	// Where the folders differ the row says so.
	w.now = extform.DeliveryShown{Differs: []string{"way"}}
	coretest.ChangeExtension(env.Layout, "nightly", func(r *extform.Row) { r.Messages.Folders = []string{"web", "docs"} })
	w.saved = nil
	code, out, errOut = inMenu(env, down+down+down+enter, "extensions", "set", "nightly")
	if a, picked := last(); code != 0 || picked != "" || strings.Join(a.Shown.Differs, ",") != "way" || strings.Join(a.Had, ",") != "web,docs" || !strings.Contains(out, "Message delivery   differs by folder") {
		t.Fatalf("differing: %d %q %+v\n%s", code, errOut, a, out)
	}
	// So does an update that asks for something else.
	writeExtension(t, env.Layout.Home, "nightly", strings.Replace(strings.Replace(sendingManifest, "1.0.0", "1.1.0", 1), `"messages":`,
		`"settings": [{"key": "where", "ask": "Where the backups are", "type": "text"}], "messages":`, 1), nil)
	asked := len(w.asked)
	code, out, errOut = inMenu(env, enter+enter+"here"+enter+down+enter, "extensions", "update", "nightly")
	if a, picked := last(); code != 0 || len(w.asked) != asked+3 || picked != "" || strings.Join(a.Had, ",") != "web,docs" || strings.Join(a.Folders, ",") != "web,docs" {
		t.Fatalf("updated: %d %q %+v\n%s", code, errOut, a, out)
	}
	// Where the lists cannot be changed the answer names them: a next Save would not.
	coretest.ChangeExtension(env.Layout, "nightly", func(r *extform.Row) { r.Messages.Folders = []string{"web"} })
	w.now, w.into, w.noLists = extform.DeliveryShown{}, nil, true
	code, out, errOut = inMenu(env, down+down+enter+down+enter+down+down+down+enter, "extensions", "set", "nightly")
	if code != 1 || !strings.Contains(strings.Join(strings.Fields(errOut), " "), "nightly was changed; the delivery list of web was not changed: The settings cannot be written; change them with 'nestbox settings set --folder <name>'") {
		t.Fatalf("lists that cannot be changed: %d %q\n%s", code, errOut, out)
	}
	w.noLists, w.into = false, []string{"web"}
	// remove takes the credential back; the items of the lists the inbox takes out once it is gone.
	w.saved = nil
	if code, _, errOut := manage(env, []string{"y"}, "extensions", "remove", "nightly"); code != 0 {
		t.Fatalf("remove: %d %q", code, errOut)
	}
	if extform.Credential(env.Layout, "nightly") != "" || len(w.saved) != 0 {
		t.Fatalf("after remove: %v", w.saved)
	}
}

func TestAPISendSendsWithTheExtensionsCredentialAndEndsWithTheCodeItsProgramActsOn(t *testing.T) {
	env := demo(t, nil)
	env.Decls = sendDecls()
	w := &messagesWarden{}
	env.Client = extWarden{t: t, lay: env.Layout, next: w}
	hash, err := coretest.IssueCredential(env.Layout, "nightly")
	if err != nil {
		t.Fatal(err)
	}
	send := func(stdin string, args ...string) (int, string, string) {
		env.Stdin = strings.NewReader(stdin)
		return runDemo(env, append([]string{"api", "send"}, args...)...)
	}
	code, out, _ := send("", "--from", "nightly", "--text", "the disk is full", "--label", "a", "--label", "b", "--id", "run-1")
	if code != 0 || out != "Message msg-1 was taken; it comes in only when the user asks for it in a session.\n" {
		t.Fatalf("send: %d %q", code, out)
	}
	got := w.sent[0]
	if (extform.Sending{Credential: hash}).Holds(got.Credential) == false || got.Text != "the disk is full" ||
		strings.Join(got.Labels, ",") != "a,b" || got.ID != "run-1" {
		t.Fatalf("sent: %+v", got)
	}
	// Sent again, it may long have been read: nothing is said of its waiting.
	w.duplicate = true
	if code, out, _ := send("", "--from", "nightly", "--text", "the disk is full", "--id", "run-1"); code != 0 ||
		out != "Message msg-1 was taken before under this id; it is not sent twice.\n" {
		t.Fatalf("sent again: %d %q", code, out)
	}
	w.duplicate, w.sent = false, w.sent[:1]
	// The text from standard input, the whole message as JSON, and the name from a program nestbox runs.
	env.Environ = func() []string { return []string{"NESTBOX_EXT_NAME=nightly"} }
	if code, _, errOut := send("two\nlines\n", "--text", "-"); code != 0 || w.sent[1].Text != "two\nlines" || w.sent[1].From != "nightly" {
		t.Fatalf("standard input: %d %q %+v", code, errOut, w.sent[1])
	}
	code, out, _ = send(`{"text": "as JSON", "to": "web", "reply_to": "msg-9", "labels": ["x"]}`, "--json")
	var reply extform.APISendReply
	if json.Unmarshal([]byte(out), &reply) != nil || code != 0 || reply.Schema != 2 || reply.ID != "msg-1" || w.sent[2].To != "web" || w.sent[2].ReplyTo != "msg-9" {
		t.Fatalf("JSON: %d %q %+v", code, out, w.sent[2])
	}
	env.Environ = func() []string { return nil }
	for name, c := range map[string]struct {
		args []string
		code int
	}{"no sender": {[]string{"--text", "x"}, 2}, "no text": {[]string{"--from", "nightly", "--text", " "}, 2},
		"no such extension": {[]string{"--from", "other", "--text", "x"}, 3}} {
		if code, _, _ := send("", c.args...); code != c.code {
			t.Errorf("%s: exit %d", name, code)
		}
	}
	// A refusal is 3; a warden that stays away is 7, after the wait.
	w.refuse = &api.Error{Code: "message_not_allowed", Exit: api.ExitNotAllowed, Message: "Extension nightly may not send to docs."}
	if code, _, errOut := send("", "--from", "nightly", "--to", "docs", "--text", "x"); code != 3 || !strings.Contains(errOut, "may not send to docs") {
		t.Fatalf("refused: %d %q", code, errOut)
	}
	fake := clocktest.New(time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC))
	env.Clock, w.down = fake, true
	go func() {
		for range 30 { // the wait, in steps of one try
			fake.BlockUntil(2)
			fake.Advance(2 * time.Second)
		}
	}()
	if code, _, errOut := send("", "--from", "nightly", "--text", "x"); code != extrun.ExitLater || !strings.Contains(errOut, "nothing is kept to send later") {
		t.Fatalf("the warden away: %d %q", code, errOut)
	}
}

var takingManifest = extdir.Head("ci", "1.0.0", "build and report") + `,
	"messages": {"subscribe": [{"kind": "message", "run": ["./take.sh"]}, {"kind": "reply", "run": ["./take.sh"]}]}}`

func TestAnExtensionThatOnlyTakesMessagesAsksWhoMaySendToItAndNoFolder(t *testing.T) {
	env := demo(t, nil)
	w := &messagesWarden{}
	env.Client = extWarden{t: t, lay: env.Layout, next: w}
	writeExtension(t, env.Layout.Home, "ci", takingManifest, map[string]string{"take.sh": "#!/bin/sh\n"})
	code, out, errOut := inMenu(env, enter, "extensions", "add", "./ci")
	want := "Permissions\n  Gets from the inbox, by running its program: the messages sessions send to it and the replies to its own messages\n"
	if code != 0 || !strings.Contains(out, want) || !strings.HasSuffix(out, "Claude can send it messages:  yes\n\nci was added.\n") ||
		strings.Contains(out, "Sends messages") {
		t.Fatalf("add: %d %q\n%s", code, errOut, out)
	}
	s, ok := coretest.SendingOf(env.Layout, "ci")
	if !ok || !s.From.All || !manifest.Takes(s.Subscribe, manifest.TakesReply) {
		t.Fatalf("the record: %+v %v", s, ok)
	}
	// Only one folder's sessions may send to it.
	if code, out, errOut := inMenu(env, enter+down+enter+down+" "+enter+down+enter, "extensions", "set", "ci"); code != 0 {
		t.Fatalf("set: %d %q\n%s", code, errOut, out)
	}
	if s, _ := coretest.SendingOf(env.Layout, "ci"); s.From.All || strings.Join(s.From.Folders, ",") != "web" || !s.From.In("web") || s.From.In("docs") {
		t.Fatalf("after set: %+v", s.From)
	}
	installed, _ := coretest.OpenExtension(env.Layout, manifest.ThisHost("0.3.0"), "ci")
	for _, x := range coretest.ListExtensions([]*extform.Installed{installed}, manifest.ThisHost("0.3.0")).Rows {
		if b, _ := json.Marshal(x.Choices); x.Name == "ci" && !strings.Contains(string(b), `"senders":{"all":false,"folders":["web"]}`) {
			t.Fatalf("the list: %s", b)
		}
	}
	// What it takes is read again from its folder by update, and what the user chose stays.
	writeExtension(t, env.Layout.Home, "ci", strings.Replace(takingManifest, `"kind": "reply"`, `"kind": "status"`, 1), nil)
	if code, out, errOut := manage(env, []string{"y"}, "extensions", "update", "ci"); code != 0 || !strings.Contains(out, "how its own messages ended") {
		t.Fatalf("update: %d %q\n%s", code, errOut, out)
	}
	if s, _ := coretest.SendingOf(env.Layout, "ci"); manifest.Takes(s.Subscribe, manifest.TakesReply) ||
		!manifest.Takes(s.Subscribe, manifest.TakesStatus) || !s.From.In("web") {
		t.Fatalf("after update: %+v", s)
	}
	// An item it could not take is a problem of its state, and nothing else.
	if err := coretest.ChangeExtension(env.Layout, "ci", func(r *extform.Row) { r.Failure = "no token" }); err != nil {
		t.Fatal(err)
	}
	if _, out, _ := manage(env, nil, "extensions"); !strings.Contains(out, "a message could not be handed to it: no token") {
		t.Fatalf("the list: %s", out)
	}
	if code, _, errOut := manage(env, []string{"y"}, "extensions", "remove", "ci"); code != 0 {
		t.Fatalf("remove: %d %q", code, errOut)
	}
	if _, there := coretest.ExtensionRow(env.Layout, "ci"); there {
		t.Fatal("it is still installed")
	}
}

func TestAnUpdateAsksForWhatANewVersionTakesAndKeepsWhatWasChosen(t *testing.T) {
	env := demo(t, nil)
	w := &messagesWarden{into: []string{"web"}}
	env.Client = extWarden{t: t, lay: env.Layout, next: w}
	home := env.Layout.Home
	env.Environ = func() []string { return testGitEnv(home) }
	repo := home + "/repo"
	manifestJSON := func(version, messages string) string {
		return extdir.Head("chat", version, "b") + `, "messages": {"send": "what others write"` + messages + `}}`
	}
	tagged(t, repo, "1.0.0", map[string]string{manifest.File: manifestJSON("1.0.0", ""), "take.sh": "#!/bin/sh\n"})
	if code, out, errOut := inMenu(env, enter+enter+down+" "+enter+down+enter+down+enter+down+down+down+enter, "extensions", "add", "file://"+repo); code != 0 {
		t.Fatalf("add: %d %q\n%s", code, errOut, out)
	}
	cred := extform.Credential(env.Layout, "chat")
	tagged(t, repo, "1.1.0", map[string]string{manifest.File: manifestJSON("1.1.0", `, "subscribe": [{"kind": "message", "run": ["./take.sh"]}]`)})
	w.saved = nil
	code, out, errOut := inMenu(env, enter, "extensions", "update", "chat")
	if code != 0 || !strings.Contains(out, "Claude can send it messages:  yes\n") {
		t.Fatalf("update: %d %q\n%s", code, errOut, out)
	}
	s, _ := coretest.SendingOf(env.Layout, "chat")
	if !s.Holds(cred) || strings.Join(s.Folders, ",") != "web" || !s.From.All || !manifest.Takes(s.Subscribe, manifest.TakesMessage) || len(w.saved) != 0 {
		t.Fatalf("after the update: %+v, saved %v", s, w.saved)
	}
	// What needs no choice is shown and asked about too.
	tagged(t, repo, "1.2.0", map[string]string{manifest.File: manifestJSON("1.2.0", `, "subscribe": [{"kind": "message", "run": ["./take.sh"]}, {"kind": "reply", "run": ["./take.sh"]}]`)})
	if code, out, _ := inMenu(env, "\x1b", "extensions", "update", "chat"); !strings.Contains(out, "chat 1.2.0 adds") || !strings.Contains(out, "Gets from the inbox") || !strings.Contains(out, "Not updated.") {
		t.Fatalf("new permissions: %d\n%s", code, out)
	}
	// A version that asks for nothing new asks nothing, and back takes what the older one takes.
	if code, _, errOut := manage(env, nil, "extensions", "update", "chat", "--back"); code != 0 {
		t.Fatalf("back: %d %q", code, errOut)
	}
	if s, _ := coretest.SendingOf(env.Layout, "chat"); len(s.Subscribe) != 0 || !s.Holds(cred) {
		t.Fatalf("after going back: %+v", s)
	}
}

// inPlace is an extension that runs in place, installed with what s says.
func inPlace(t *testing.T, env console.Env, initial string, s extform.Sending) (put func(manifest string)) {
	t.Helper()
	dir := filepath.Join(env.Layout.Home, "ext", "chat")
	put = func(m string) {
		t.Helper()
		if err := errors.Join(os.MkdirAll(dir, 0o700), os.WriteFile(filepath.Join(dir, manifest.File), []byte(m), 0o600),
			os.WriteFile(filepath.Join(dir, "take.sh"), []byte("#!/bin/sh\n"), 0o700)); err != nil {
			t.Fatal(err)
		}
	}
	put(initial)
	s.Credential, _ = coretest.IssueCredential(env.Layout, "chat")
	if err := coretest.SaveExtension(env.Layout, "chat", extform.Record{Source: extform.Source{Kind: extform.FromFolder, Address: dir},
		Settings: map[string]string{}, Allowed: map[string]extform.Allowed{}, Messages: &s}); err != nil {
		t.Fatal(err)
	}
	if err := coretest.ChangeExtension(env.Layout, "chat", func(r *extform.Row) { r.Manifest = initial }); err != nil {
		t.Fatal(err)
	}
	return put
}

var chatHead = extdir.Head("chat", "1.0.0", "b") + `, "commands": [{"name": "go", "kind": "query", "brief": "b", "run": ["./take.sh"]}]`

const chatTake = `"subscribe": [{"kind": "message", "run": ["./take.sh"]}]`

// An extension in place that its author changed to a number of which nothing is run
// says so, and what the user chose for it stays.
func TestUpdateAndSetSayThatAnExtensionRests(t *testing.T) {
	for _, command := range []string{"update", "set"} {
		env := demo(t, nil)
		w := &messagesWarden{into: []string{"web"}}
		env.Client = extWarden{t: t, lay: env.Layout, next: w}
		put := inPlace(t, env, chatHead+`, "messages": {"send": "what others write", `+chatTake+`}}`, extform.Sending{Folders: []string{"web"},
			From: extform.Allowed{All: true}, Handling: extform.HandlingData, Subscribe: []manifest.Take{{Kind: "message", Run: []string{"./take.sh"}}}})
		put(strings.Replace(chatHead, extdir.Interface, `"interface": 2`, 1) + `, "messages": {"send": "what others write"}, "fetch": {"timing": {"every": "1h"}, "run": ["sh"]}}`)
		code, _, errOut := manage(env, nil, "extensions", command, "chat")
		if code != 1 || !strings.Contains(errOut, "chat cannot be used: it asks for fetch, which this version of nestbox does not run yet") {
			t.Errorf("%s: %d %q", command, code, errOut)
		}
		if s, ok := coretest.SendingOf(env.Layout, "chat"); !ok || len(s.Folders) != 1 {
			t.Errorf("%s: what was chosen is %+v", command, s)
		}
	}
}

func TestAnExtensionInPlaceWhoseManifestHasNoMessagesAnyMoreLosesWhatWasChosenForThem(t *testing.T) {
	env := demo(t, nil)
	w := &messagesWarden{into: []string{"web"}}
	env.Client = extWarden{t: t, lay: env.Layout, next: w}
	put := inPlace(t, env, chatHead+`, "messages": {"send": "what others write", `+chatTake+`}}`, extform.Sending{Folders: []string{"web"},
		From: extform.Allowed{All: true}, Handling: extform.HandlingData, Subscribe: []manifest.Take{{Kind: "message", Run: []string{"./take.sh"}}}})
	put(chatHead + `}`)
	if code, out, errOut := manage(env, nil, "extensions", "update", "chat"); code != 0 {
		t.Fatalf("update: %d %s%s", code, out, errOut)
	}
	if s, ok := coretest.SendingOf(env.Layout, "chat"); ok {
		t.Errorf("it may still send and take: %+v", s)
	}
	if len(w.saved) != 0 { // the inbox takes the items out by itself
		t.Errorf("a delivery list: saved %v", w.saved)
	}
}

// Nobody is asked where the messages of such an extension come in, so a
// subscription to it is the user's own.
func TestSettingAnExtensionThatOnlyAnswersLeavesTheSubscriptionsToItAlone(t *testing.T) {
	env := demo(t, nil)
	w := &messagesWarden{into: []string{"web"}}
	env.Client = extWarden{t: t, lay: env.Layout, next: w}
	inPlace(t, env, extdir.Head("chat", "1.0.0", "b")+`, "settings": [{"key": "a", "ask": "A", "default": "1"}], "messages": {`+chatTake+`}}`,
		extform.Sending{From: extform.Allowed{All: true}, Handling: extform.HandlingData, Subscribe: []manifest.Take{{Kind: "message", Run: []string{"./take.sh"}}}})
	if code, out, errOut := inMenu(env, down+down+enter, "extensions", "set", "chat"); code != 0 {
		t.Fatalf("set: %d %s%s", code, out, errOut)
	}
	if len(w.saved) != 0 {
		t.Errorf("a subscription was changed: %v", w.saved)
	}
}

// Its answers come in by the same subscription, so that stays.
func TestAnExtensionInPlaceThatOnlyAnswersFromNowOnMayNoLongerSendByItself(t *testing.T) {
	env := demo(t, nil)
	w := &messagesWarden{into: []string{"web"}}
	env.Client = extWarden{t: t, lay: env.Layout, next: w}
	put := inPlace(t, env, chatHead+`, "messages": {"send": "what others write", `+chatTake+`}}`, extform.Sending{Folders: []string{"web"},
		From: extform.Allowed{All: true}, Handling: extform.HandlingTask, Task: "tell me", Subscribe: []manifest.Take{{Kind: "message", Run: []string{"./take.sh"}}}})
	put(chatHead + `, "messages": {` + chatTake + `}}`)
	if code, out, errOut := manage(env, nil, "extensions", "update", "chat"); code != 0 {
		t.Fatalf("update: %d %s%s", code, out, errOut)
	}
	s, ok := coretest.SendingOf(env.Layout, "chat")
	if !ok || len(s.Folders) != 0 || s.Task != "" || !s.From.All || s.Credential == "" || len(s.Subscribe) != 1 {
		t.Errorf("what is kept for its messages: %v %+v", ok, s)
	}
	if len(w.saved) != 0 {
		t.Errorf("a subscription was changed: %v", w.saved)
	}
}

// A removal touches no delivery list by the command, also one that is refused: the inbox takes
// the items out once the extension is gone.
func TestARemovalTouchesNoDeliveryListByTheCommand(t *testing.T) {
	env := demo(t, nil)
	w := &messagesWarden{into: []string{"web"}}
	env.Client = extWarden{t: t, lay: env.Layout, next: w}
	writeExtension(t, env.Layout.Home, "nightly", sendingManifest, nil)
	hash, err := coretest.IssueCredential(env.Layout, "nightly")
	if err == nil {
		err = coretest.SaveExtension(env.Layout, "nightly", extform.Record{Source: extform.Source{Kind: extform.FromFolder, Address: filepath.Join(env.Layout.Home, "nightly")},
			Messages: &extform.Sending{Credential: hash, Folders: []string{"web"}}})
	}
	if err != nil {
		t.Fatal(err)
	}
	// Changed while the question stands.
	env.Terminal = true
	var out, errb safeBuffer
	env.Stdout, env.Stderr = &out, &errb
	env.Stdin = &typist{out: &out, err: &errb, lines: []func(string) string{func(string) string {
		if err := coretest.ChangeExtension(env.Layout, "nightly", func(r *extform.Row) { r.Revision++ }); err != nil {
			t.Fatal(err)
		}
		return "y\n"
	}}}
	if code := Run(env, []string{"extensions", "remove", "nightly"}); code != 1 || !strings.Contains(errb.String(), "was changed meanwhile") || len(w.saved) != 0 {
		t.Errorf("%d %q, saved %q", code, errb.String(), w.saved)
	}
	if code, _, errOut := manage(env, []string{"y"}, "extensions", "remove", "nightly"); code != 0 || len(w.saved) != 0 {
		t.Errorf("%d %q, saved %q", code, errOut, w.saved)
	}
}

package cli

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/cli/console"
	"nestbox/internal/clocktest"
	"nestbox/internal/decl"
	"nestbox/internal/extension"
)

// messagesWarden answers what the commands of an extension with messages ask
// of the warden, and keeps what they sent.
type messagesWarden struct {
	down    bool
	into    []string
	asked   []extension.DeliveryArgs
	saved   []string // the settings changed, as key folder value
	confirm int
	sent    []extension.APISendArgs
	refuse  *api.Error
}

func (w *messagesWarden) Call(req api.Request) (api.Response, error) {
	if w.down {
		return api.Response{}, &api.Error{Code: console.CodeWardenDown, Exit: api.ExitWardenDown, Message: "The nestbox warden is not running."}
	}
	reply := func(v any) (api.Response, error) { return api.Reply(v) }
	switch req.Op {
	case extension.OpDelivery:
		var a extension.DeliveryArgs
		_ = req.DecodeArgs(&a)
		w.asked = append(w.asked, a)
		d := extension.DeliveryReply{Into: append([]string{}, w.into...), Covered: []string{"docs"}, Edits: []extension.DeliveryEdit{}}
		for _, f := range a.Folders {
			if !strings.Contains(strings.Join(w.into, " "), f) {
				d.Edits = append(d.Edits, extension.DeliveryEdit{Key: "folder.subscribe", Folder: f, Value: "[on]"})
			}
		}
		for _, f := range w.into {
			if !strings.Contains(strings.Join(a.Folders, " "), f) {
				d.Edits = append(d.Edits, extension.DeliveryEdit{Key: "folder.subscribe", Folder: f, Value: "[]"})
			}
		}
		return reply(d)
	case "settings_save":
		var a struct {
			Keys []extension.DeliveryEdit `json:"keys"`
		}
		_ = req.DecodeArgs(&a)
		for _, k := range a.Keys {
			w.saved = append(w.saved, k.Key+" "+k.Folder+" "+k.Value)
		}
		return reply(map[string]any{"id": "chg-1", "needs_confirmation": true})
	case "change_confirm":
		w.confirm++
		return reply(map[string]any{"id": "chg-1", "state": "applied"})
	case extension.OpAPISend:
		var a extension.APISendArgs
		_ = req.DecodeArgs(&a)
		w.sent = append(w.sent, a)
		if w.refuse != nil {
			return api.Fail(w.refuse), nil
		}
		return reply(extension.APISendReply{ID: "msg-1", Delivery: "waits"})
	}
	return api.Fail(&api.Error{Code: api.CodeUnknownOp, Exit: api.ExitError, Message: "unknown " + req.Op}), nil
}

const sendingManifest = `{"interface": 1, "name": "nightly", "version": "1.0.0", "brief": "report each nightly backup",
	"messages": {"send": "the result of each backup"}}`

func sendDecls() []*decl.Decl {
	ds := extensionDecls()
	ds[0].Command(decl.Command{Name: "api send", Synopsis: "nestbox api send [--text <text>]", Kind: decl.CommandQuery,
		Flags: []decl.Flag{{Name: "text", Value: "text"}, {Name: "from", Value: "extension"}, {Name: "to", Value: "target"},
			{Name: "reply-to", Value: "id"}, {Name: "id", Value: "own-id"}, {Name: "label", Value: "label"}, {Name: "expires", Value: "time"}}})
	return ds
}

func TestAnExtensionWithOnlyMessagesIsAddedSetAndRemovedWithItsCredentialAndTheFoldersSubscriptions(t *testing.T) {
	env := demo(t, nil)
	w := &messagesWarden{}
	env.Client = w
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
		down + enter + down + enter + // at the next turn
		down + enter + down + enter + "find out why" + enter + // handled as written
		down + enter // Add
	code, out, errOut := inMenu(env, keys, "extensions", "add", "./nightly")
	want := "Permissions\n  Sends messages into the inbox, for the folders you choose below: the result of each backup\n"
	summary := "Sends messages to:                     web\nIts messages come into conversations:  at the next turn\n" +
		"Its messages are:                      handled as: find out why\n\nnightly was added.\n"
	if code != 0 || !strings.Contains(out, want) || !strings.HasSuffix(out, summary) || strings.Contains(out, "Commands") {
		t.Fatalf("add: %d %q\n%s", code, errOut, out)
	}
	s, ok := extension.SendingOf(env.Layout, "nightly")
	cred := extension.Credential(env.Layout, "nightly")
	if !ok || !s.Holds(cred) || strings.Join(s.Folders, ",") != "web" || s.Handling != extension.HandlingTask || s.Task != "find out why" {
		t.Fatalf("the record: %+v %v", s, ok)
	}
	if strings.Join(w.saved, "; ") != "folder.subscribe web [on]" || w.confirm != 1 {
		t.Fatalf("the subscription: %v, %d confirmed", w.saved, w.confirm)
	}
	// The list gives what was chosen.
	for _, x := range extension.ListAll(env.Layout, extension.ThisHost("0.3.0")).Extensions {
		if b, _ := json.Marshal(x.Messages); x.Name == "nightly" &&
			string(b) != `{"send":"the result of each backup","folders":["web"],"handling":"task","task":"find out why"}` {
			t.Fatalf("the list: %s", b)
		}
	}
	// set starts from what is there, keeps the credential and takes the item out again.
	w.into, w.saved = []string{"web"}, nil
	keys = down + enter + up + enter + // messages no longer come in
		down + enter + up + enter + // information only
		down + enter // Save
	if code, out, errOut := inMenu(env, keys, "extensions", "set", "nightly"); code != 0 || !strings.HasSuffix(out, "nightly was changed.\n") {
		t.Fatalf("set: %d %q\n%s", code, errOut, out)
	}
	if s, _ := extension.SendingOf(env.Layout, "nightly"); !s.Holds(cred) || s.Handling != extension.HandlingData || s.Task != "" ||
		strings.Join(w.saved, "; ") != "folder.subscribe web []" {
		t.Fatalf("after set: %+v %v", s, w.saved)
	}
	// remove takes the subscription items and the credential back.
	w.saved = nil
	if code, _, errOut := manage(env, []string{"y"}, "extensions", "remove", "nightly"); code != 0 {
		t.Fatalf("remove: %d %q", code, errOut)
	}
	if extension.Credential(env.Layout, "nightly") != "" || strings.Join(w.saved, "; ") != "folder.subscribe web []" {
		t.Fatalf("after remove: %v", w.saved)
	}
}

func TestAPISendSendsWithTheExtensionsCredentialAndEndsWithTheCodeItsProgramActsOn(t *testing.T) {
	env := demo(t, nil)
	env.Decls = sendDecls()
	w := &messagesWarden{}
	env.Client = w
	hash, err := extension.IssueCredential(env.Layout, "nightly")
	if err != nil {
		t.Fatal(err)
	}
	send := func(stdin string, args ...string) (int, string, string) {
		env.Stdin = strings.NewReader(stdin)
		return runDemo(env, append([]string{"api", "send"}, args...)...)
	}
	code, out, _ := send("", "--from", "nightly", "--text", "the disk is full", "--label", "a", "--label", "b", "--id", "run-1")
	if code != 0 || out != "Message msg-1 was taken; it waits in the inbox until it is asked for.\n" {
		t.Fatalf("send: %d %q", code, out)
	}
	got := w.sent[0]
	if (extension.Sending{Credential: hash}).Holds(got.Credential) == false || got.Text != "the disk is full" ||
		strings.Join(got.Labels, ",") != "a,b" || got.ID != "run-1" {
		t.Fatalf("sent: %+v", got)
	}
	// The text from standard input, the whole message as JSON, and the name from a program nestbox runs.
	env.Environ = func() []string { return []string{"NESTBOX_EXT_NAME=nightly"} }
	if code, _, errOut := send("two\nlines\n", "--text", "-"); code != 0 || w.sent[1].Text != "two\nlines" || w.sent[1].From != "nightly" {
		t.Fatalf("standard input: %d %q %+v", code, errOut, w.sent[1])
	}
	code, out, _ = send(`{"text": "as JSON", "to": "web", "reply_to": "msg-9", "labels": ["x"]}`, "--json")
	var reply extension.APISendReply
	if json.Unmarshal([]byte(out), &reply) != nil || code != 0 || reply.ID != "msg-1" || w.sent[2].To != "web" || w.sent[2].ReplyTo != "msg-9" {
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
	if code, _, errOut := send("", "--from", "nightly", "--text", "x"); code != extension.ExitLater || !strings.Contains(errOut, "nothing is kept to send later") {
		t.Fatalf("the warden away: %d %q", code, errOut)
	}
}

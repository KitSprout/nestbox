package inbox_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/coretest"
	"nestbox/internal/coretest/laterpart"
	"nestbox/internal/coretest/progtest"
	"nestbox/internal/extform"
	"nestbox/internal/inbox"
	"nestbox/internal/inbox/handover"
	"nestbox/internal/inbox/messaging"
	"nestbox/internal/inbox/outgoing"
	"nestbox/internal/manifest/ack"
	"nestbox/internal/store"
)

// contract installs an extension of interface 2, or changes it, in a folder of its own: rest
// is its manifest after messages.subscribe, which has an entry for each of kinds, a kind
// alone or with fields after it, run by the program body.
type contract struct {
	w         *world
	name, dir string
	kinds     []string
	rest      string
	from      extform.Allowed
	send      string   // what it sends of its own accord, "" for nothing
	folders   []string // those that it may send to
	handling  string
}

const tickets = `, "inbox": {"schemes": [{"scheme": "ticket", "names": ["ticket", "tickets"]}]}`

func (w *world) contract(name, rest string, kinds ...string) *contract {
	w.t.Helper()
	x := &contract{w: w, name: name, dir: w.t.TempDir(), kinds: kinds, rest: rest, from: extform.Allowed{All: true}, folders: []string{"notes", "web"}}
	x.program("exit 0")
	x.taken()
	return x
}

// manifest writes the file as it is now, which nobody agreed to yet.
func (x *contract) manifest() {
	x.w.t.Helper()
	var entries []string
	for _, k := range x.kinds {
		kind, more, _ := strings.Cut(k, ",")
		if more != "" {
			more = ", " + more
		}
		entries = append(entries, `{"kind": "`+kind+`", "run": ["./take.sh"]`+more+`}`)
	}
	messages := `"subscribe": [` + strings.Join(entries, ", ") + `]`
	if x.send != "" {
		messages = `"send": "` + x.send + `"` + strings.TrimSuffix(", "+messages, `, "subscribe": []`)
	}
	write(x.w.t, filepath.Join(x.dir, "nestbox-extension.json"), `{"interface": 2, "name": "`+x.name+`", "version": "1.0.0", "brief": "b",
		"messages": {`+messages+`}`+x.rest+`}`)
}

// taken is that the user agreed to it, by an add, a set or an update.
func (x *contract) taken() {
	x.w.t.Helper()
	x.manifest()
	lay := x.w.c.Layout()
	hash := ""
	if row, there := coretest.ExtensionRow(lay, x.name); there && row.Messages != nil {
		hash = row.Messages.Credential
	} else {
		var err error
		if hash, err = coretest.IssueCredential(lay, x.name); err != nil {
			x.w.t.Fatal(err)
		}
	}
	if err := coretest.SaveExtension(lay, x.name, extform.Record{Source: extform.Source{Kind: extform.FromFolder, Address: x.dir},
		Messages: &extform.Sending{Credential: hash, Folders: x.folders, From: x.from, Handling: x.handling}}); err != nil {
		x.w.t.Fatal(err)
	}
	x.w.changed(x.name)
}

func (x *contract) program(body string) {
	x.w.t.Helper()
	progtest.Script(x.w.t, filepath.Join(x.dir, "take.sh"), body)
}

func (x *contract) registers(scheme string, names ...string) {
	x.w.t.Helper()
	var list []extform.Target
	for _, n := range names {
		list = append(list, extform.Target{Scheme: scheme, Name: n})
	}
	if err := x.w.c.Tx(func(tx *store.Tx) error { return core.Extensions(x.w.c).SetTargets(tx, x.name, scheme, list) }); err != nil {
		x.w.t.Fatal(err)
	}
}

// brings writes a message of the extension's own to a folder or a session, as it did before
// this version, which does not take one yet.
func (x *contract) brings(to, text, own string, more ...func(*inbox.Draft)) string {
	x.w.t.Helper()
	d := inbox.Draft{Source: inbox.Source{Type: inbox.SourceExtension, ID: x.name, Address: "extension:" + x.name}, To: to, Body: text, SourceMsgID: own,
		MayReach: func(inbox.Target) bool { return true }}
	for _, f := range more {
		f(&d)
	}
	r, err := x.w.m.Write(d)
	if err != nil {
		x.w.t.Fatal(err)
	}
	x.w.h.Settle()
	return r.ID
}

// by has a message be one that the extension brought in from a target.
func by(address, extension string) func(*inbox.Draft) {
	return func(d *inbox.Draft) {
		_, name, _ := strings.Cut(address, ":")
		d.Source, d.Via = inbox.Source{Type: inbox.SourcePerson, ID: name, Address: address}, extension
	}
}

// says is a request of the extension's program on what it was handed.
func (w *world) says(extension, id, outcome string) (known bool) {
	known, _ = core.Extensions(w.c).(interface {
		Acknowledged(name, id string, said ack.Said) (bool, error)
	}).Acknowledged(extension, id, ack.Said{Outcome: outcome, Reason: "said so"})
	return known
}

// programs has the items handed to the extensions' own programs, as the warden does it.
func (w *world) programs() {
	w.run = handover.Programs(func(ctx context.Context, h extform.Handing, environ []string) extform.Outcome {
		return core.Extensions(w.c).Hand(ctx, h, environ)
	}, w.c.Log())
}

// states are the states that the extensions were given, each with its reason and the
// extension's own id of the message, and the replies.
func (w *world) states() []string {
	var out []string
	for _, h := range w.handed {
		switch it := h.Item; it.Kind {
		case "state":
			out = append(out, strings.TrimSpace(it.SourceMsgID+" "+it.State+" "+it.Reason))
		case "reply":
			out = append(out, it.SourceMsgID+" reply")
		}
	}
	return out
}

func (w *world) wantTold(when string, want ...string) {
	w.t.Helper()
	if got := w.states(); !slices.Equal(got, want) {
		w.t.Errorf("%s: told %q, want %q", when, got, want)
	}
	w.handed = nil
}

// started is a world past the time after its start in which nothing is told yet.
func started(t *testing.T, o opt) *world {
	t.Helper()
	w := newWorld(t, o)
	w.h.Advance(time.Minute)
	return w
}

// Neither the folder nor the session of the sender goes out with a message for a target, by
// whatever way: what the program reads, its variables, its folder, and what is recorded
// of a failure. The extension itself is told who wrote to it.
func TestAnItemForATargetNamesNeitherTheSessionNorTheFolderItComesFrom(t *testing.T) {
	t.Parallel()
	w := started(t, opt{})
	w.programs()
	w.open("sess-77", "notes", "1")
	w.title("sess-77", "Quarterly plan")
	x := w.contract("desk", tickets, "message")
	x.program(`cat > "$NESTBOX_EXT_DATA/$NESTBOX_EXT_ITEM_ID.json"; { env; pwd; echo "$*"; } > "$NESTBOX_EXT_DATA/env"; exit 1`)
	x.registers("ticket", "42")
	text, e := w.tool("notes", "sess-77", "inbox_send", messaging.SendArgs{To: "ticket:42", Title: "Paper jam", Text: "Third floor.", Labels: []string{"it"}, Expires: "2h"})
	if e != nil {
		t.Fatal(e)
	}
	w.h.Settle()
	id, data := idOf(t, text), w.c.Layout().ExtensionData("desk")
	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join(data, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	written := w.read(id)
	want := fmt.Sprintf(`{"protocol":2,"type":"item","id":"%s","kind":"message","created_at":%s,"title":"Paper jam","text":"Third floor.","to":"ticket:42","labels":["it"],"expires_at":%s}`+"\n",
		id, asJSON(written.CreatedAt), asJSON(written.ExpiresAt))
	if got := read(id + ".json"); got != want {
		t.Errorf("the item:\n%swant:\n%s", got, want)
	}
	env := read("env")
	contains(t, env, "NESTBOX_EXT_ITEM_TEXT=Third floor.\n")
	contains(t, env, "NESTBOX_EXT_ITEM_KIND=message\n")
	for _, secret := range []string{"ITEM_FROM", "NESTBOX_EXT_FOLDER", "NESTBOX_EXT_SESSION", "notes", "sess-77", "Quarterly"} {
		lacks(t, env, secret)
	}
	w.h.Advance(time.Minute)
	if r := w.read(id); r.State != "failed" || r.Target.Type != inbox.TargetPerson {
		t.Fatalf("after two failures: %+v", r)
	}
	records := w.h.Logs.Find("", "inbox.handover", "", "")
	if len(records) == 0 {
		t.Error("no failure in the log")
	}
	for _, r := range records {
		if line := fmt.Sprintf("%+v", r); strings.Contains(line, "notes") || strings.Contains(line, "sess-77") {
			t.Errorf("the log of a failure: %s", line)
		}
	}
	// To the extension itself, with who wrote it.
	x.program(`cat > "$NESTBOX_EXT_DATA/item"; printf %s "$NESTBOX_EXT_ITEM_FROM" > "$NESTBOX_EXT_DATA/from"`)
	text, e = w.sendTool("notes", "sess-77", "extension:desk", "are you there?")
	if e != nil {
		t.Fatal(e)
	}
	if id = idOf(t, text); w.state(id) != "read" || read("from") != "box/notes/1" {
		t.Fatalf("%s, from %q", w.state(id), read("from"))
	}
	contains(t, read("item"), `"text":"are you there?","from":"box/notes/1","from_title":"Quarterly plan","to":"extension:desk"}`)
}

// What the program says by a request counts at once, and before its exit code; the next item
// waits until the program has ended.
func TestTheFirstWordOnAnItemCounts(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		says  []string
		ends  extform.Outcome
		state string // of the first, and its next step
		order string // the items handed over in the first minute
	}{
		"done, then exit 1":        {[]string{"done"}, extform.Outcome{End: extform.Fault, Reason: "broken"}, "read ", "one two"},
		"done, and once more":      {[]string{"done", "failed"}, extform.Outcome{End: extform.Done}, "read ", "one two"},
		"later, then exit 0":       {[]string{"later"}, extform.Outcome{End: extform.Done}, "unread retry 1m0s", "one"},
		"failed, then done":        {[]string{"failed", "done"}, extform.Outcome{End: extform.Done}, "unread retry 1m0s", "one"},
		"nothing, and then exit 0": {nil, extform.Outcome{End: extform.Done}, "read ", "one two"},
	} {
		w := started(t, opt{})
		w.open("a", "notes", "1")
		w.contract("mail", "", "message")
		w.contract("chat", "", "message")
		order, checked := []string{}, false
		w.ends = func(tk handover.Task) extform.Outcome {
			order = append(order, tk.Item.Text)
			if tk.Item.Text != "one" {
				return extform.Outcome{End: extform.Done}
			}
			if w.says("chat", tk.ID, "done") || w.says("mail", "msg-none", "done") {
				t.Errorf("%s: the word on what it does not have is known", name)
			}
			for _, s := range c.says {
				if !w.says("mail", tk.ID, s) {
					t.Errorf("%s: %s is not known", name, s)
				}
			}
			checked = true
			return c.ends
		}
		one := w.mustSend("a", "extension:mail", "one")
		w.mustSend("a", "extension:mail", "two")
		if got := w.state(one) + " " + w.next(one); got != c.state || !checked || strings.Join(order, " ") != c.order {
			t.Errorf("%s: %q, want %q; handed %v", name, got, c.state, order)
		}
		if known := w.says("mail", one, "done"); known != (len(c.says) > 0) {
			t.Errorf("%s: a word after the end is known: %v", name, known)
		}
		if got := w.state(one) + " " + w.next(one); got != c.state {
			t.Errorf("%s: a word after the end made it %q", name, got)
		}
	}
}

// A message of the extension's own through all that can become of it: each new state once,
// the reply before what it brought about, and nothing for what changes nothing.
func TestAnExtensionIsToldEachNewStateOfItsMessageOnce(t *testing.T) {
	t.Parallel()
	w := started(t, opt{folders: folderOf("notes", firstOf("notes")) + folderOf("web")})
	w.open("a", "notes", "1")
	w.open("b", "web", "1")
	x := w.contract("ci", "", "state", "reply")
	id := x.brings("web", "build 7", "b-7") // no item of web's names a session
	w.wantTold("at the writing", "b-7 unclaimed needs_session")
	w.h.Restart()
	w.h.Advance(time.Hour)
	w.wantTold("after a restart and an hour")
	if _, e := w.tool("web", "b", inbox.OpClaim, inbox.IDArgs{ID: id}); e != nil {
		t.Fatal(e)
	}
	w.h.Settle()
	w.wantTold("claimed", "b-7 read")
	w.mark(id, "read")
	w.wantTold("marked as it is")
	w.mark(id, "unread")
	w.wantTold("marked unread, and nobody has it", "b-7 unclaimed needs_session")
	if _, err := w.m.Reassign(id, "notes/1", inbox.Source{}, true); err != nil {
		t.Fatal(err)
	}
	w.h.Settle()
	w.wantTold("handed to a session", "b-7 unread")
	if _, e := w.tool("notes", "a", "inbox_reply", messaging.ReplyArgs{ID: id, Text: "thanks"}); e != nil {
		t.Fatal(e)
	}
	w.h.Settle()
	w.wantTold("answered", "b-7 reply", "b-7 read")
	if _, e := w.tool("notes", "a", "inbox_reply", messaging.ReplyArgs{ID: id, Text: "again"}); e != nil {
		t.Fatal(e)
	}
	w.h.Settle()
	w.wantTold("answered once more", "b-7 reply")
	w.delete(id)
	w.wantTold("deleted", "b-7 deleted")
	// One whose session is gone, and one that expires.
	id = x.brings("notes/1", "build 8", "b-8")
	w.wantTold("to a session")
	w.end("a")
	w.wantTold("its session archived", "b-8 unclaimed session_gone")
	x.brings("web", "build 9", "b-9", func(d *inbox.Draft) { d.ExpiresAt = w.h.Clock.Now().Add(time.Hour) })
	w.h.Advance(time.Hour)
	w.wantTold("expired", "b-9 unclaimed needs_session", "b-9 expired")
	// What told it is no message of its own: nothing is told of that.
	for _, r := range w.list(inbox.ListArgs{All: true}).Messages {
		if r.Kind == "state" && r.State != "read" {
			t.Errorf("an item that waits: %+v", r)
		}
	}
	w.mark(id, "read")
	w.wantTold("marked read", "b-8 read")
}

func (w *world) delete(id string) {
	w.t.Helper()
	r := w.h.Call(coretest.Terminal(), true, inbox.KindDelete, map[string]string{"id": id})
	if !r.OK {
		w.t.Fatal(r.Error)
	}
	var made struct {
		ID string `json:"id"`
	}
	w.h.Decode(r, &made)
	if r = w.h.Call(coretest.Terminal(), true, "changes_confirm", map[string]string{"id": made.ID}); !r.OK {
		w.t.Fatal(r.Error)
	}
	w.h.Settle()
}

// The turn in which a session was given it is broken off; and a message that an extension
// brought in from a target is told of like one that it sent.
func TestAMessageBrokenOffIsUnclaimedForItsExtension(t *testing.T) {
	t.Parallel()
	w := started(t, opt{folders: toFirst})
	w.open("a", "notes", "1")
	x := w.contract("desk", tickets, "message", "reply", "state")
	id := x.brings("notes", "it is paid", "t-1", by("ticket:42", "desk"))
	w.prompt("notes", "a", "hello")
	w.ack("notes", "a")
	w.h.Settle()
	w.wantTold("given", "t-1 read")
	w.h.Signal("notes", "a", "Interrupt", map[string]string{})
	w.h.Settle()
	if r := w.read(id); r.Unclaimed == nil {
		t.Fatalf("not broken off: %+v", r)
	}
	w.wantTold("broken off", "t-1 unclaimed broken_off")
	if _, e := w.tool("notes", "a", "inbox_reply", messaging.ReplyArgs{ID: id, Text: "good"}); e != nil {
		t.Fatal(e)
	}
	w.h.Settle()
	if got := w.handed[0].Item; got.To != "ticket:42" || got.From != "" || got.FromTitle != "" || got.ReplyTo != id {
		t.Errorf("the reply for the target: %+v", got)
	}
	w.wantTold("answered", "t-1 reply", "t-1 read")
}

func TestOnlyTheStatesAskedForAreToldAndNothingOfBefore(t *testing.T) {
	t.Parallel()
	w := started(t, opt{})
	w.open("a", "notes", "1")
	x := w.contract("ci", "", "message")
	old := x.brings("notes", "build 1", "b-1")
	w.mark(old, "read")
	waits := x.brings("notes", "build 2", "b-2")
	x.kinds = []string{`state, "state": ["expired", "read"]`}
	x.taken()
	w.wantTold("asked for since")
	w.mark(waits, "read")
	w.wantTold("read", "b-2 read")
	w.mark(waits, "unread")
	w.delete(waits)
	w.wantTold("what it does not ask for")
	x.kinds = []string{`state, "state": "deleted"`}
	x.taken()
	w.delete(x.brings("notes", "build 3", "b-3"))
	w.wantTold("deleted alone", "b-3 deleted")
}

// One that rests, or whose record does not read, is told later and loses nothing.
func TestNothingToTellIsLostWhileAnExtensionCannotBeRead(t *testing.T) {
	t.Parallel()
	w := started(t, opt{})
	w.programs()
	w.open("a", "notes", "1")
	x := w.contract("ci", "", "state")
	id := x.brings("notes", "build 1", "b-1")
	w.wantTold("at the writing", "b-1 unclaimed needs_session")
	unread := func(why string) {
		t.Helper()
		if err := coretest.ChangeExtension(w.c.Layout(), "ci", func(r *extform.Row) { r.Unread = why }); err != nil {
			t.Fatal(err)
		}
		w.changed("ci")
	}
	unread("its record cannot be read")
	w.mark(id, "read")
	w.wantTold("with a record that does not read")
	unread("")
	w.wantTold("once it reads", "b-1 read")
	if err := os.Rename(x.dir, x.dir+"-away"); err != nil {
		t.Fatal(err)
	}
	w.mark(id, "unread")
	item := w.handed[0].ID
	if s := w.state(item); s != "unread" || !strings.HasPrefix(w.next(item), "retry ") {
		t.Fatalf("with its folder away: %s %q", s, w.next(item))
	}
	if err := os.Rename(x.dir+"-away", x.dir); err != nil {
		t.Fatal(err)
	}
	w.changed("ci")
	if s := w.state(item); s != "read" {
		t.Errorf("once it is back: %s", s)
	}
}

// An item that no entry of the manifest in force takes: what somebody wrote is failed with
// the reason, and holds up nothing; what nestbox had to tell is deleted.
func TestWhatNoEntryTakesAnyMoreFailsOrIsDeleted(t *testing.T) {
	t.Parallel()
	w := started(t, opt{})
	w.programs()
	w.open("a", "notes", "1")
	x := w.contract("desk", tickets, "message", "reply", "state")
	x.registers("ticket", "42")
	x.program("exit 7")
	first, target := w.mustSend("a", "extension:desk", "one"), w.mustSend("a", "ticket:42", "two")
	own := x.brings("notes", "it is paid", "t-1")
	w.tool("notes", "a", inbox.OpClaim, inbox.IDArgs{ID: own})
	if _, e := w.tool("notes", "a", "inbox_reply", messaging.ReplyArgs{ID: own, Text: "good"}); e != nil {
		t.Fatal(e)
	}
	w.h.Settle()
	var states, replies []string
	for _, r := range w.list(inbox.ListArgs{}).Messages {
		switch r.Kind {
		case "state":
			states = append(states, r.ID)
		case "reply":
			replies = append(replies, r.ID)
		}
	}
	if len(states) != 2 || len(replies) != 1 {
		t.Fatalf("waiting: %q, %q", states, replies)
	}
	last := w.mustSend("a", "extension:desk", "three", func(d *inbox.Draft) { d.Labels = []string{"keep"} })
	// Taken out by hand, and tried then: the user agreed to nothing else yet, so all wait.
	x.kinds = []string{`message, "label": "keep"`}
	x.manifest()
	x.program("exit 0")
	w.h.Advance(time.Hour)
	for _, id := range slices.Concat([]string{first, target, last}, replies, states) {
		if s := w.state(id); s != "unread" {
			t.Errorf("changed in its folder alone: %s is %s", id, s)
		}
	}
	x.taken()
	for _, id := range append([]string{first, target}, replies...) {
		if s := w.state(id); s != "failed" {
			t.Errorf("%s is %s", id, s)
		}
	}
	if s := w.state(last); s != "read" {
		t.Errorf("one that is taken still is %s", s)
	}
	all := ids(w.list(inbox.ListArgs{All: true}))
	for _, id := range states {
		if slices.Contains(all, id) {
			t.Errorf("the state %s is there", id)
		}
	}
	if len(core.Extensions(w.c).Failing()) != 0 {
		t.Error("it counts as a failure of the extension")
	}
	text, e := w.tool("notes", "a", "inbox_sent_status", messaging.StatusArgs{ID: target})
	if e != nil {
		t.Fatal(e)
	}
	contains(t, text, "failed, the extension could not take it: the extension takes no such message any more; delivery: failed (the extension takes no such message any more)")
	if r := w.read(first); r.Steps[len(r.Steps)-1].Note != "no_longer_taken" {
		t.Errorf("the reason: %+v", r.Steps)
	}
	// Removed: the same, by its own reason.
	x.program("exit 7")
	first = w.mustSend("a", "extension:desk", "four", func(d *inbox.Draft) { d.Labels = []string{"keep"} })
	if err := coretest.RemoveExtension(w.c.Layout(), "desk"); err != nil {
		t.Fatal(err)
	}
	w.changed("desk")
	if r := w.read(first); r.State != "failed" || r.Steps[len(r.Steps)-1].Note != "extension_removed" {
		t.Errorf("removed: %+v", r.Steps)
	}
}

// A manifest that cannot be read, or asks for what is not run yet, ends nothing.
func TestItemsWaitWhileTheManifestDoesNotReadOrRests(t *testing.T) {
	t.Parallel()
	w := started(t, opt{})
	w.programs()
	w.open("a", "notes", "1")
	x := w.contract("desk", tickets, "message", "state")
	x.registers("ticket", "42")
	x.program("exit 7")
	id := w.mustSend("a", "ticket:42", "one")
	for name, change := range map[string]func(){
		"broken":                   func() { write(t, filepath.Join(x.dir, "nestbox-extension.json"), "{") },
		"asks for what is not run": func() { x.rest = tickets + `, ` + laterpart.Field; x.manifest() },
		"of a number that comes":   func() { write(t, filepath.Join(x.dir, "nestbox-extension.json"), `{"interface": 3}`) },
		"its record does not read": func() {
			x.rest = tickets
			x.manifest()
			if err := coretest.ChangeExtension(w.c.Layout(), "desk", func(r *extform.Row) { r.Unread = "it cannot be read" }); err != nil {
				t.Fatal(err)
			}
		},
		"its program is not there": func() { x.rest = tickets; x.manifest(); os.Remove(filepath.Join(x.dir, "take.sh")) },
	} {
		change()
		w.changed("desk")
		w.h.Advance(time.Minute)
		if s := w.state(id); s != "unread" {
			t.Fatalf("%s: %s", name, s)
		}
	}
	if err := coretest.ChangeExtension(w.c.Layout(), "desk", func(r *extform.Row) { r.Unread = "" }); err != nil {
		t.Fatal(err)
	}
	x.rest = tickets
	x.manifest()
	x.program("exit 0")
	w.changed("desk")
	if s := w.state(id); s != "read" {
		t.Errorf("once it is whole again: %s", s)
	}
}

// An extension goes over to the contract while items wait and one is with it.
func TestAnExtensionThatGoesOverToTheContractIsGivenWhatWaitsInItsWords(t *testing.T) {
	t.Parallel()
	w := started(t, opt{})
	w.open("a", "notes", "1")
	cred := w.takes("ci", []string{"message", "reply", "status"})
	var got []string
	form := 1
	w.run = func(_ context.Context, tk handover.Task, _ []string) extform.Outcome {
		kind, state := tk.Item.Former.Kind, tk.Item.Former.State
		if form == 2 {
			kind, state = tk.Item.Kind, tk.Item.State
		}
		got = append(got, strings.TrimSpace(kind+" "+state+" "+tk.Item.Reason))
		if len(got) == 1 {
			return extform.Outcome{End: extform.Later, Reason: "offline"}
		}
		return extform.Outcome{End: extform.Done}
	}
	r, e := w.apiSend(inbox.APISendArgs{From: "ci", Credential: cred, To: "notes", Text: "build 1", ID: "b-1"})
	if e != nil {
		t.Fatal(e)
	}
	w.mark(r.ID, "read")
	w.mustSend("a", "extension:ci", "go")
	form = 2
	w.contract("ci", "", "message", "reply", "state")
	w.mark(r.ID, "unread")
	if want := []string{"status done", "state read", "message", "state unclaimed needs_session"}; !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
}

func TestAMessageIsHandedOverToAnExtensionAndItsTargetByTheChecksOfASend(t *testing.T) {
	t.Parallel()
	w := started(t, opt{keep: true, folders: folderOf("notes") + "[folder.messaging]\nscope = \"folder\"\n" + folderOf("web")})
	w.open("a", "notes", "1")
	w.open("b", "web", "1")
	desk := w.contract("desk", `, "inbox": {"schemes": [{"scheme": "ticket", "names": ["ticket", "tickets"]}], "max_text_kb": 1}`, `message, "label": "it"`, "state")
	desk.from = extform.Allowed{Folders: []string{"notes"}}
	desk.taken()
	desk.registers("ticket", "42", "7")
	w.contract("shop", tickets, "message").registers("ticket", "7")
	w.contract("mute", "", "state")
	label := func(d *inbox.Draft) { d.Labels = []string{"it"} }
	jam := w.mustSend("b", "notes", "paper jam", label)
	long := w.mustSend("b", "notes", strings.Repeat("x", 1025), label)
	other := w.mustSend("b", "notes", "lunch?")
	assign := func(folder, session, id, to string) string {
		text, e := w.tool(folder, session, inbox.OpReassign, inbox.ReassignArgs{ID: id, To: to})
		w.h.Settle()
		if e != nil {
			return e.Message
		}
		return text
	}
	for name, c := range map[string]struct{ folder, session, id, to, want string }{
		"who may not":       {"web", "b", jam, "extension:desk", "Sessions of web may not send to extension desk; run 'nestbox extensions set desk' in a terminal to allow it."},
		"nor to a target":   {"web", "b", jam, "ticket:42", "Sessions of web may not write to tickets through extension desk; run 'nestbox extensions set desk' in a terminal to allow it."},
		"not taken":         {"notes", "a", other, "extension:desk", "Extension desk takes only messages labelled it; nothing was sent."},
		"no messages":       {"notes", "a", jam, "extension:mute", "Extension mute takes no messages; a session can only reply to a message the extension sent."},
		"too large":         {"notes", "a", long, "ticket:42", "The message is 2 KB, over the 1 KB extension desk allows; a ticket elsewhere cannot read a file of this host, so shorten the message or split it."},
		"too large for it":  {"notes", "a", long, "extension:desk", "The message is 2 KB, over the 1 KB extension desk allows; write the content to a file and send its path instead."},
		"two of the name":   {"notes", "a", jam, "ticket:7", "Ticket 7 is registered by desk and shop; nothing was sent. Write ticket:7@desk, or another of them, to pick one."},
		"nobody":            {"notes", "a", jam, "ticket:9", "No ticket ticket:9 is registered; call inbox_targets to see whom this session can write to. Nothing was sent."},
		"not installed":     {"notes", "a", jam, "extension:gone", "No installed extension gone takes messages; nothing was sent."},
		"no folder of that": {"notes", "a", jam, "attic", "This host has no folder or session attic."},
	} {
		if got := assign(c.folder, c.session, c.id, c.to); got != c.want {
			t.Errorf("%s: %q", name, got)
		}
		if to := w.read(c.id).To; to != "box/notes" {
			t.Fatalf("%s: it is for %s now", name, to)
		}
	}
	w.ends = func(handover.Task) extform.Outcome { return extform.Outcome{Reason: "offline"} }
	if got := assign("notes", "a", jam, "ticket:7@desk"); got != "Message "+jam+" was handed over to ticket:7@desk: it is handed to its extension." {
		t.Errorf("handed over: %q", got)
	}
	it := w.handed[len(w.handed)-1]
	if it.Extension != "desk" || it.Item.To != "ticket:7" || it.Item.From != "" || it.Item.Kind != "message" || w.read(jam).Remote == nil {
		t.Errorf("the item: %+v", it)
	}
	// From the target to the extension itself, and to a folder again: each starts anew.
	if got := assign("notes", "a", jam, "extension:desk"); !strings.HasSuffix(got, "it is handed to its extension.") {
		t.Errorf("to the extension: %q", got)
	}
	if it = w.handed[len(w.handed)-1]; it.Item.To != "extension:desk" || it.Item.From != "box/web/1" || w.next(jam) != "retry 1m0s" {
		t.Errorf("the item: %+v, %q", it.Item, w.next(jam))
	}
	if _, err := w.m.Reassign(jam, "notes", inbox.Source{}, true); err != nil {
		t.Fatal(err)
	}
	if r := w.read(jam); r.To != "box/notes" || r.ExpiresAt != nil || r.Remote != nil || r.Via != "" {
		t.Errorf("back in the folder: %+v", r)
	}
	// The user at a terminal is bound by no row, and by what is taken all the same.
	if _, err := w.m.Reassign(other, "extension:shop", inbox.Source{}, true); err != nil {
		t.Errorf("by the user: %v", err)
	}
	if _, err := w.m.Reassign(jam, "extension:mute", inbox.Source{}, true); err == nil {
		t.Error("the user hands over what is not taken")
	}
}

// What an extension brought in goes to a target of another: both are known, and each is
// told its own. A reply to somebody else's message is a message there.
func TestAMessageOfOneExtensionGoesToATargetOfAnother(t *testing.T) {
	t.Parallel()
	w := started(t, opt{})
	w.open("a", "notes", "1")
	w.open("b", "web", "1")
	desk := w.contract("desk", tickets, "message", "state")
	shop := w.contract("shop", `, "inbox": {"schemes": [{"scheme": "order", "names": ["order", "orders"]}]}`, "message", "state")
	shop.registers("order", "5")
	id := desk.brings("notes", "it is paid", "t-1", by("ticket:42", "desk"))
	w.wantTold("brought in", "t-1 unclaimed needs_session")
	if _, err := w.m.Reassign(id, "order:5", inbox.Source{}, true); err != nil {
		t.Fatal(err)
	}
	w.h.Settle()
	var got []string
	for _, h := range w.handed {
		got = append(got, h.Extension+" "+h.Item.Kind+" "+h.Item.State+h.Item.To)
		if h.Item.From != "" {
			t.Errorf("the item names who wrote it: %+v", h.Item)
		}
	}
	if slices.Sort(got); !slices.Equal(got, []string{"desk state read", "desk state unread", "shop message order:5"}) {
		t.Errorf("%q", got)
	}
	// Handed to the extension that wrote it, it did itself what became of it.
	w.handed = nil
	own := desk.brings("notes", "once more", "t-2")
	w.wantTold("brought in", "t-2 unclaimed needs_session")
	if _, err := w.m.Reassign(own, "extension:desk", inbox.Source{}, true); err != nil {
		t.Fatal(err)
	}
	w.h.Settle()
	if got := w.states(); slices.Contains(got, "t-2 read") || w.state(own) != "read" {
		t.Errorf("told of what it did itself: %q, %s", got, w.state(own))
	}
	w.handed = nil
	asked := w.mustSend("b", "notes/1", "which branch?")
	reply := w.mustSend("a", "b", "main", func(d *inbox.Draft) { d.Kind, d.ReplyTo = "reply", asked })
	if _, err := w.m.Reassign(reply, "extension:shop", inbox.Source{}, true); err != nil {
		t.Fatal(err)
	}
	w.h.Settle()
	if len(w.handed) != 1 || w.handed[0].Item.Kind != "message" || w.handed[0].Item.ReplyTo != "" {
		t.Errorf("a reply to another: %+v", w.handed)
	}
}

// A reply for a target whose extension takes none is kept as read, and the sender is told.
func TestAReplyThatNoEntryTakesIsKept(t *testing.T) {
	t.Parallel()
	w := started(t, opt{})
	w.open("a", "notes", "1")
	x := w.contract("desk", tickets, "message")
	id := x.brings("notes", "it is paid", "t-1", by("ticket:42", "desk"))
	if _, e := w.tool("notes", "a", inbox.OpClaim, inbox.IDArgs{ID: id}); e != nil {
		t.Fatal(e)
	}
	text, e := w.tool("notes", "a", "inbox_reply", messaging.ReplyArgs{ID: id, Text: "good"})
	w.h.Settle()
	if e != nil || !strings.HasSuffix(text, " is kept in the inbox; extension desk takes no such reply.") {
		t.Fatalf("%q %v", text, e)
	}
	replies := w.read(id).Replies
	if len(w.handed) != 0 || len(replies) != 1 || w.state(replies[0].ID) != "read" {
		t.Errorf("handed %+v, the replies %+v", w.handed, replies)
	}
}

// The message is handed over to another target of the same extension while the program has
// it for the first: that one is not what the other gets.
func TestAnItemHandedToAnotherTargetWhileItsProgramRunsIsHandedOverThereToo(t *testing.T) {
	t.Parallel()
	for _, end := range []extform.Outcome{{End: extform.Later, Reason: "offline"}, {End: extform.Done}, {End: extform.Fault, Reason: "broken"}, {End: extform.Refused, Reason: "no_longer_taken"}} {
		w := started(t, opt{})
		w.open("a", "notes", "1")
		w.contract("desk", tickets, "message").registers("ticket", "1", "2")
		w.ends = func(tk handover.Task) extform.Outcome {
			if tk.Item.To == "ticket:1" {
				if _, err := w.m.Reassign(tk.ID, "ticket:2", inbox.Source{}, true); err != nil {
					t.Error(err)
				}
				return end
			}
			return extform.Outcome{End: extform.Done}
		}
		id := w.mustSend("a", "ticket:1", "one")
		if len(w.handed) != 2 || w.handed[1].Item.To != "ticket:2" || w.state(id) != "read" {
			t.Errorf("after %+v: handed %d times, %s %q", end, len(w.handed), w.state(id), w.next(id))
		}
	}
}

// Several changes in one moment: each that lasts until the inbox looks is told, in order, and
// the last one is how the message stands.
func TestManyChangesInAMomentAreToldInOrder(t *testing.T) {
	t.Parallel()
	w := started(t, opt{})
	w.open("a", "notes", "1")
	offline := true
	w.ends = func(handover.Task) extform.Outcome {
		if offline {
			return extform.Outcome{Reason: "offline"}
		}
		return extform.Outcome{End: extform.Done}
	}
	x := w.contract("ci", "", "state")
	id := x.brings("notes", "build 1", "b-1")
	for _, state := range []string{"read", "unread", "read", "unread", "read"} {
		if r := w.h.Call(coretest.Terminal(), false, inbox.OpMark, inbox.MarkArgs{ID: id, State: state}); !r.OK {
			t.Fatal(r.Error)
		}
	}
	w.h.Settle()
	w.handed, offline = nil, false
	w.changed("ci")
	const no = "b-1 unclaimed needs_session"
	w.wantTold("once it is back", no, "b-1 read", no, "b-1 read", no, "b-1 read")
}

// The row has a manifest that this nestbox does not run, as after going back from a later
// one, or passes over: what is written waits, and what is to be told is told later.
func TestNothingEndsWhileTheAgreedManifestIsNotRunHere(t *testing.T) {
	t.Parallel()
	for name, more := range map[string]string{"another number": `"interface": 3, `, "passed over": `"interface": 2, "optional": ["messages", "inbox"], "service": {"run": ["sh"], "channel": "stdio"}, `} {
		w := started(t, opt{})
		w.programs()
		w.open("a", "notes", "1")
		x := w.contract("desk", tickets, "message", "state")
		x.registers("ticket", "42")
		x.program("exit 7")
		own := x.brings("notes", "it is paid", "t-1")
		target := w.mustSend("a", "ticket:42", "one")
		file := filepath.Join(x.dir, "nestbox-extension.json")
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		agreed := func(text string) {
			t.Helper()
			write(t, file, text)
			if err := coretest.ChangeExtension(w.c.Layout(), "desk", func(r *extform.Row) { r.Manifest = text }); err != nil {
				t.Fatal(err)
			}
			w.changed("desk")
		}
		agreed(strings.Replace(string(b), `"interface": 2, `, more, 1))
		w.h.Restart()
		w.h.Advance(time.Hour)
		w.mark(own, "read")
		itself := w.mustSend("a", "extension:desk", "two")
		for _, id := range []string{target, itself} {
			if s := w.state(id); s != "unread" {
				t.Errorf("%s: %s is %s", name, id, s)
			}
		}
		x.program("exit 0")
		w.handed = nil
		agreed(string(b))
		w.h.Advance(time.Minute)
		if a, b := w.state(target), w.state(itself); a != "read" || b != "read" {
			t.Errorf("%s: once it runs: %s, %s", name, a, b)
		}
		if got := w.states(); !slices.Contains(got, "t-1 read") {
			t.Errorf("%s: told %q", name, got)
		}
	}
}

// Of a later number not even what it takes may be read here: nothing is known against what
// waits, and nothing counts as told.
func TestNothingEndsWhileTheAgreedManifestIsOfAnotherForm(t *testing.T) {
	t.Parallel()
	w := started(t, opt{})
	w.programs()
	w.open("a", "notes", "1")
	x := w.contract("desk", tickets, "message", "state")
	x.registers("ticket", "42")
	x.program("exit 7")
	own := x.brings("notes", "it is paid", "t-1")
	target := w.mustSend("a", "ticket:42", "one")
	x.program("exit 0")
	row, _ := coretest.ExtensionRow(w.c.Layout(), "desk")
	agreed := func(text string) {
		t.Helper()
		write(t, filepath.Join(x.dir, "nestbox-extension.json"), text)
		if err := coretest.ChangeExtension(w.c.Layout(), "desk", func(r *extform.Row) { r.Manifest = text }); err != nil {
			t.Fatal(err)
		}
		w.changed("desk")
	}
	agreed(`{"interface": 3, "name": "desk", "version": "2.0.0", "brief": "b", "messages": {"takes": ["message", "state"]}, "carries": ["ticket"]}`)
	w.h.Restart()
	w.h.Advance(time.Hour)
	w.mark(own, "read")
	if s := w.state(target); s != "unread" {
		t.Errorf("%s is %s", target, s)
	}
	w.handed = nil
	agreed(row.Manifest)
	if got := w.states(); w.state(target) != "read" || !slices.Contains(got, "t-1 read") {
		t.Errorf("once it runs: %s, told %q", w.state(target), got)
	}
}

// A word that could not be stored does not count: the program is told, and its exit code
// counts.
func TestAWordThatCannotBeKeptIsNotTheFirst(t *testing.T) {
	t.Parallel()
	w := started(t, opt{})
	w.open("a", "notes", "1")
	w.contract("mail", "", "message")
	sql := func(q string) {
		t.Helper()
		if err := w.c.Tx(func(tx *store.Tx) error { _, err := tx.Exec(q); return err }); err != nil {
			t.Fatal(err)
		}
	}
	w.ends = func(tk handover.Task) extform.Outcome {
		sql(`CREATE TRIGGER stuck BEFORE UPDATE ON inbox_history BEGIN SELECT RAISE(ABORT, 'stuck'); END`)
		_, err := core.Extensions(w.c).(interface {
			Acknowledged(name, id string, said ack.Said) (bool, error)
		}).Acknowledged("mail", tk.ID, ack.Said{Outcome: "done"})
		if sql(`DROP TRIGGER stuck`); err == nil {
			t.Error("a word that is not kept is answered as taken")
		}
		return extform.Outcome{End: extform.Fault, Reason: "said nothing that counts"}
	}
	id := w.mustSend("a", "extension:mail", "one")
	if s, next := w.state(id), w.next(id); s != "unread" || next != "retry 1m0s" {
		t.Errorf("the exit code after it: %s %q", s, next)
	}
}

// The query for what is not told yet goes by the indexes, however many messages have ended.
func TestWhatIsNotToldIsLookedForByItsIndex(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{})
	var plan []string
	if err := w.c.Tx(func(tx *store.Tx) error {
		rows, err := tx.Query("EXPLAIN QUERY PLAN SELECT m.id FROM inbox_messages m JOIN inbox_history h ON h.msg_id = m.id WHERE "+outgoing.Untold+" ORDER BY m.created_at, m.rowid", "extension", "person")
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var a, b, c int
			var line string
			if err := rows.Scan(&a, &b, &c, &line); err != nil {
				return err
			}
			plan = append(plan, line)
		}
		return rows.Err()
	}); err != nil {
		t.Fatal(err)
	}
	if text := strings.Join(plan, "\n"); strings.Contains(text, "SCAN m") || !strings.Contains(text, "inbox_history_untold") || !strings.Contains(text, "inbox_history_state") {
		t.Errorf("the plan:\n%s", text)
	}
}

func TestAnExtensionOfTheContractAsksByItsRequestsAlone(t *testing.T) {
	t.Parallel()
	w := started(t, opt{keep: true})
	x := w.contract("desk", tickets, "message")
	cred := extform.Credential(w.c.Layout(), "desk")
	const why = "it is written for interface 2, and this request is one of interface 1"
	if _, e := w.apiSend(inbox.APISendArgs{From: x.name, Credential: cred, To: "notes", Text: "x"}); e == nil || !strings.Contains(e.Message, why) {
		t.Errorf("send: %v", e)
	}
	if e := w.people(x.name, cred, extform.Person{Name: "amy"}); e == nil || !strings.Contains(e.Message, why) {
		t.Errorf("people: %v", e)
	}
	if e := w.progress(extform.ProgressArgs{From: x.name, Credential: cred, ID: "msg-1", State: "read"}); e == nil || !strings.Contains(e.Message, why) {
		t.Errorf("progress: %v", e)
	}
}

// The item is a sample of the contract whatever a message has in it.
func TestAMessageWithOddTextIsAnItemAllTheSame(t *testing.T) {
	t.Parallel()
	w := started(t, opt{})
	w.programs()
	w.open("a", "notes", "1")
	x := w.contract("desk", "", "message")
	x.program(`cat > "$NESTBOX_EXT_DATA/item"; printf %s "${NESTBOX_EXT_ITEM_TEXT-none}" > "$NESTBOX_EXT_DATA/text"`)
	id := w.mustSend("a", "extension:desk", "nul \x00 bad \xff <b>&\u2028", func(d *inbox.Draft) { d.Title = "a\tb" })
	b, err := os.ReadFile(filepath.Join(w.c.Layout().ExtensionData("desk"), "item"))
	var item struct{ Title, Text string }
	if err != nil || json.Unmarshal(b, &item) != nil || item.Title != "a b" || !strings.HasPrefix(item.Text, "nul \x00 bad ") || w.state(id) != "read" {
		t.Errorf("%s: %q %v", w.state(id), b, err)
	}
	if b, _ := os.ReadFile(filepath.Join(w.c.Layout().ExtensionData("desk"), "text")); string(b) != "none" {
		t.Errorf("the variable: %q", b)
	}
}

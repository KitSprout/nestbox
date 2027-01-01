package integration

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

	"nestbox/internal/clock"
	"nestbox/internal/coretest/extdir"
	"nestbox/internal/switchlog"
)

// outsideExt is an extension that a message of a session, a reply to one of its own and how
// one of its own ended are handed to. Its program writes down what it is given.
type outsideExt struct{ dir string }

// write has its author write its files for the interface, which calls how a message ended ended.
func (x outsideExt) write(t *testing.T, number, version, ended string) {
	t.Helper()
	var takes []string
	for _, kind := range []string{"message", "reply", ended} {
		takes = append(takes, `{"kind": "`+kind+`", "run": ["./take.sh"]}`)
	}
	for name, text := range map[string]string{
		"nestbox-extension.json": `{` + number + `, "name": "outside", "version": "` + version + `", "brief": "write to people outside",
			"messages": {"send": "what people write", "subscribe": [` + strings.Join(takes, ", ") + `]}}`,
		"take.sh": "#!/bin/sh\n{ cat; echo; } | grep . >> '" + x.dir + "/given-" + version + "'\n" +
			"[ \"$NESTBOX_EXT_ITEM_TEXT\" = refused ] && { echo 'nobody has this address' >&2; exit 1; }\n" +
			"[ -e '" + x.dir + "/away' ] && { echo 'no network' >&2; exit 6; }\n" +
			"while [ -e '" + x.dir + "/slow' ]; do sleep 0.1; done\n",
	} {
		if err := os.WriteFile(filepath.Join(x.dir, name), []byte(text), 0o700); err != nil {
			t.Fatal(err)
		}
	}
}

// given is what the program of the version was given: the ids and the items.
func (x outsideExt) given(t *testing.T, version string) (ids []string, items []map[string]any) {
	t.Helper()
	b, _ := os.ReadFile(filepath.Join(x.dir, "given-"+version))
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if l == "" {
			continue
		}
		var item map[string]any
		if err := json.Unmarshal([]byte(l), &item); err != nil {
			t.Fatalf("an item: %v\n%s", err, l)
		}
		id, _ := item["id"].(string)
		ids, items = append(ids, id), append(items, item)
	}
	return ids, items
}

// times is how often the program of the version was given the item.
func (x outsideExt) times(t *testing.T, id, version string) (n int) {
	t.Helper()
	ids, _ := x.given(t, version)
	for _, i := range ids {
		if i == id {
			n++
		}
	}
	return n
}

func (x outsideExt) file(t *testing.T, name string, there bool) {
	t.Helper()
	at := filepath.Join(x.dir, name)
	err := os.WriteFile(at, nil, 0o600)
	if !there {
		err = os.Remove(at)
	}
	if err != nil {
		t.Fatal(err)
	}
}

// A host of the release before goes to this version and has an extension that is written for
// the interface of then, with one item that failed, one that is being handed over as that
// release ends, and a reply and an ending behind it. Here nothing of the extension runs and
// nothing of it is lost; the version that its author writes for the interface of now is
// given each item once, in the form of now, and asks for no choice again. After the way back it
// goes on there as it was, and forward again as well.
func TestAnExtensionOfTheInterfaceBeforeRestsUntilItIsUpdatedAndIsGivenWhatWaited(t *testing.T) {
	before := releaseProgram(t)
	scenario(t)
	o := olderOf(t, before, func(o *older) { ofTheRelease(t, o.p.layout(o.home)) }, "web")
	x := outsideExt{dir: filepath.Join(o.home, "outside")}
	if err := os.MkdirAll(x.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	x.write(t, extdir.Former, "1.0.0", "status")
	// From the row that adds up to the folders it sends to: web, then its messages come in at the next turn.
	o.termAnswer = strings.Repeat(menuUp, 4) + "\r" + menuDown + " \r" + menuDown + "\r" + menuDown + "\r" + strings.Repeat(menuDown, 3) + "\r"
	if out, code := o.onTerminal("extensions", "add", x.dir); code != 0 || !strings.Contains(out, "outside was added") {
		t.Fatalf("add: exit %d\n%s", code, out)
	}
	o.termAnswer = ""
	o.released("")
	o.look()

	tool := func(name string, args map[string]any) string {
		t.Helper()
		id := fmt.Sprintf("s-%d", dropSeq.Add(1))
		hookAs(t, o.session, o.pids["web"], "SessionStart", id)
		out, isErr := toolText(t, ask(t, o.session, o.pids["web"], "call-"+id, call(1, name, args))[1])
		if isErr {
			t.Fatalf("%s: %s", name, out)
		}
		return reMsg.FindString(out)
	}
	becomes := func(id, state string) {
		t.Helper()
		if !within(2*commandTime, func() bool { return o.inboxState(id) == state }) {
			t.Fatalf("%s is %s, not %s\n%s", id, o.inboxState(id), state, o.logLines("inbox.handover"))
		}
	}
	posts := func(text string, args ...string) string {
		t.Helper()
		r := o.command(append([]string{"api", "send", "--to", "web", "--text", text}, args...)...)
		id := reMsg.FindString(r.stdout)
		if r.code != 0 || id == "" {
			t.Fatalf("api send: %s", r)
		}
		return id
	}

	taken := tool("send", map[string]any{"to": "extension:outside", "body": "taken"})
	becomes(taken, "done") // the word of that release
	refused := tool("send", map[string]any{"to": "extension:outside", "body": "refused"})
	given := func(id string, n int) {
		t.Helper()
		if !within(commandTime, func() bool { return x.times(t, id, "1.0.0") == n }) {
			t.Fatalf("%s was given %d times, not %d\n%s", id, x.times(t, id, "1.0.0"), n, o.logLines("inbox.handover"))
		}
	}
	again := func() { // saving what was chosen has what waits tried at once
		t.Helper()
		o.termAnswer = menuUp + menuUp + "\r"
		if out, code := o.onTerminal("extensions", "set", "outside"); code != 0 {
			t.Fatalf("set: exit %d\n%s", code, out)
		}
		o.termAnswer = ""
	}
	given(refused, 1)
	if !within(commandTime, func() bool { return strings.Contains(o.command("inbox").stdout, "retry ") }) {
		t.Fatalf("no retry in the list:\n%s", o.command("inbox").stdout)
	}
	again()
	becomes(refused, "failed")
	question := posts("Lunch?", "--from", "outside", "--id", "q-1")
	advert := posts("Buy now", "--from", "outside", "--id", "q-2")
	x.file(t, "away", true)
	later := tool("send", map[string]any{"to": "extension:outside", "body": "later"})
	given(later, 1)
	answer := tool("reply", map[string]any{"id": question, "body": "At noon"})
	tool("inbox_mark", map[string]any{"id": advert, "state": "skipped", "reason": "an advert"})

	x.file(t, "slow", true) // the next run of it is under way as the release before ends
	x.file(t, "away", false)
	again()
	given(later, 2)
	o.updateRun()()
	first := o.journal()
	o.wantResult(first.ID, switchlog.OutcomeDone, switchlog.StageDone, "")
	o.onlineOn(newVersion)
	o.look()
	x.file(t, "slow", false)

	const rests = "interface 1 is not served by this version; once it is written for interface 2, run 'nestbox extensions update outside'"
	restsHere := func(ids ...string) {
		t.Helper()
		if state, why := o.extension("outside"); state != "problem" || why != rests {
			t.Errorf("it is %q: %q", state, why)
		}
		for _, id := range ids {
			if s := o.inboxState(id); s != "unread" {
				t.Errorf("%s, which waits for it, is %s", id, s)
			}
		}
	}
	restsHere(later, answer)
	if s := o.inboxState(refused); s != "failed" {
		t.Errorf("what had failed is %s", s)
	}
	meanwhile := tool("inbox_send", map[string]any{"to": "extension:outside", "text": "meanwhile"})
	for what, r := range map[string]result{"extensions": o.command("extensions"), "the inbox": o.command("inbox"), "the message": o.command("inbox", "read", later)} {
		if text := unwrapped(r.stdout); !strings.Contains(text, "outside") || !strings.Contains(text, "interface 1 is not served by this version") || !strings.Contains(text, "nestbox extensions update outside") {
			t.Errorf("%s does not say what it is, why and what to do: %s", what, r)
		}
	}
	if r := o.command("status"); !strings.Contains(r.stdout, "extension problem: outside") {
		t.Errorf("status does not name it: %s", r)
	}
	runs := func(version string) int { ids, _ := x.given(t, version); return len(ids) }
	had := runs("1.0.0")

	x.write(t, extdir.Interface, "2.0.0", "state")
	o.termAnswer = "y"
	out, code := o.onTerminal("extensions", "update", "outside")
	o.termAnswer = ""
	if code != 0 {
		t.Fatalf("the update: exit %d\n%s", code, out)
	}
	t.Logf("the update of the extension:\n%s", stripEscapes(out))
	if !within(2*commandTime, func() bool { return runs("2.0.0") >= 4 }) {
		t.Fatalf("it was given %v\n%s", runs("2.0.0"), o.logLines("inbox.handover"))
	}
	_ = clock.Sleep(context.Background(), realClock, time.Second) // for one too many
	ids, items := x.given(t, "2.0.0")
	if n := runs("1.0.0"); n != had {
		t.Errorf("the program of the interface before ran %d times more", n-had)
	}
	if len(ids) != 4 || ids[0] != later || ids[1] != answer || ids[3] != meanwhile {
		t.Fatalf("it was given %q, not %s, %s, an ending and %s", ids, later, answer, meanwhile)
	}
	for i, want := range []map[string]any{
		{"kind": "message", "text": "later", "to": "extension:outside"},
		{"kind": "reply", "text": "At noon", "reply_to": question, "source_msg_id": "q-1"},
		{"kind": "state", "state": "read", "reply_to": advert, "source_msg_id": "q-2"},
		{"kind": "message", "text": "meanwhile"},
	} {
		for k, v := range want {
			if items[i][k] != v {
				t.Errorf("item %d has the %s %v, not %v: %v", i, k, items[i][k], v, items[i])
			}
		}
	}
	posts("Dinner?", "--extension", "outside", "--source-msg-id", "q-3") // to a folder chosen in the release before

	// Back on the release before, with the files of then, it goes on as it was there; what waited
	// in the copy is given to it. Forward again nothing of that is given a second time.
	x.write(t, extdir.Former, "1.0.0", "status")
	c := o.version(newVersion)
	c.cmdEnv = append(append(slices.Clone(c.cmdEnv), o.extraEnv...), o.oldRelease()...)
	c.termTime, c.termAnswer = 2*patience, "y\r"
	if out, code := c.onTerminal("install", "--version", oldVersion); code != 0 {
		t.Fatalf("the way back: exit %d\n%s", code, out)
	}
	o.wantResult(o.journal().ID, switchlog.OutcomeDone, switchlog.StageDone, "")
	o.onlineOn(oldVersion)
	o.look()
	becomes(later, "done")
	becomes(answer, "done")
	// Later, the reply and the ending, which comes once the reply is done.
	within(2*commandTime, func() bool { return runs("1.0.0") >= had+3 })
	if n := runs("1.0.0"); n != had+3 {
		t.Errorf("after the way back it was given %d items, not 3", n-had)
	}
	had = runs("1.0.0")
	o.updateRun()()
	o.wantResult(o.journal().ID, switchlog.OutcomeDone, switchlog.StageDone, "")
	o.onlineOn(newVersion)
	o.look()
	restsHere()
	last := tool("inbox_send", map[string]any{"to": "extension:outside", "text": "last"})
	x.write(t, extdir.Interface, "2.0.0", "state")
	if out, code := o.onTerminal("extensions", "update", "outside"); code != 0 {
		t.Fatalf("the second update: exit %d\n%s", code, out)
	}
	becomes(last, "read")
	if now, _ := x.given(t, "2.0.0"); runs("1.0.0") != had || !slices.Equal(now, append(ids, last)) {
		t.Errorf("forward again it was given %q", now[len(ids):])
	}
	o.sys.down()
}

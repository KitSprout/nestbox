package integration

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"nestbox/internal/coretest/extdir"
)

// listens is a service on a channel in a shell: it notes what it reads, answers a hello, and
// says of each item what the file outcome has, nothing where there is none. What is written
// into the pipe say it writes on its channel.
const listens = `#!/bin/sh
echo $$ > pid
[ -p say ] || mkfifo say
( while :; do cat say; done ) &
while IFS= read -r l; do
	printf '%s\n' "$l" >> heard
	id=$(printf '%s' "$l" | sed 's/^{"protocol":2,"type":"[a-z]*","id":"\([^"]*\)".*/\1/')
	case $l in
	*'"type":"hello"'*) printf '{"protocol":2,"type":"hello","id":"%s"}\n' "$id" ;;
	*'"type":"item"'*) [ -e outcome ] && printf '{"protocol":2,"type":"ack","id":"%s","outcome":"%s","reason":"as told"}\n' "$id" "$(cat outcome)" ;;
	esac
done
kill 0
`

// addExtension adds an extension of interface 2 from its files by the menu's defaults.
func (m *host) addExtension(name, more string, files map[string]string) {
	m.t.Helper()
	dir := filepath.Join(m.home, name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		m.t.Fatal(err)
	}
	files["nestbox-extension.json"] = extdir.Head(name, "1.0.0", "b") + more + "}"
	for file, text := range files {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(text), 0o700); err != nil {
			m.t.Fatal(err)
		}
	}
	m.termAnswer = "\r"
	if out, code := m.onTerminal("extensions", "add", dir); code != 0 || !strings.Contains(out, name+" was added") {
		m.t.Fatalf("add %s: exit %d\n%s", name, code, out)
	}
	m.termAnswer = ""
}

// The same message to three extensions, one with a program for each item, one with a channel
// and one that asks for its items: each gets the same object, and what each says of it, by an
// exit code or an acknowledgement, leads to the same states.
func TestAMessageIsTheSameByWhateverWayAnExtensionTakesIt(t *testing.T) {
	scenario(t)
	m, records, session := sessionHost(t)
	m.waitEntryOnline("online", isOnline)
	_, pids := folderServices(t, m, records, "web")
	hookAs(t, session, pids["web"], "SessionStart", "local-web")
	const message = `, "messages": {"subscribe": [{"kind": "message"`
	m.addExtension("taker", message+`, "run": ["./take.sh"]}]}`, map[string]string{
		"take.sh": "#!/bin/sh\ncat >> heard\necho 'as told' >&2\ncase $(cat outcome) in done) exit 0 ;; later) exit 7 ;; esac\nexit 1\n"})
	m.addExtension("listens", message+`}]}, "service": {"run": ["./serve.sh"], "channel": "stdio"}`, map[string]string{"serve.sh": listens})
	m.addExtension("asks", message+`}]}`, map[string]string{})
	names := []string{"taker", "listens", "asks"}
	in := func(name, file string) string { return m.data("extensions", name, "data", file) }
	send := func(text string) (ids []string) {
		t.Helper()
		for _, name := range names {
			out, isErr := toolText(t, ask(t, session, pids["web"], fmt.Sprintf("web-send-%d", dropSeq.Add(1)),
				call(1, "inbox_send", map[string]any{"to": "extension:" + name, "title": "For all", "text": text, "labels": []string{"x", "y"}, "expires": "2h"}))[1])
			if isErr {
				t.Fatal(out)
			}
			ids = append(ids, reMsg.FindString(out))
		}
		return ids
	}
	outcome := func(s string) {
		t.Helper()
		for _, name := range names[:2] {
			if err := os.MkdirAll(filepath.Dir(in(name, "outcome")), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(in(name, "outcome"), []byte(s), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	// polled asks for one item and says what became of it.
	polled := func(says string) string {
		t.Helper()
		r := m.command("api", "poll", "--extension", "asks", "--wait", "20s", "--json")
		var a struct{ Items []json.RawMessage }
		if err := json.Unmarshal([]byte(r.stdout), &a); err != nil || r.code != 0 || len(a.Items) != 1 {
			t.Fatalf("poll: exit %d, %v\n%s%s", r.code, err, r.stdout, r.stderr)
		}
		var item struct{ ID string }
		_ = json.Unmarshal(a.Items[0], &item)
		if r := m.command("api", "ack", "--extension", "asks", "--id", item.ID, "--outcome", says, "--reason", "as told"); r.code != 0 {
			t.Fatalf("ack: exit %d\n%s", r.code, r.stderr)
		}
		return string(a.Items[0])
	}
	stand := func(ids []string) string {
		var out []string
		list := m.command("inbox", "--all").stdout
		for _, id := range ids {
			for _, l := range strings.Split(list, "\n") {
				if f := strings.Fields(l); len(f) > 2 && f[0] == id {
					out = append(out, f[1]+" "+f[2])
				}
			}
		}
		return strings.Join(out, ", ")
	}
	three := func(when string, ids []string, want string) {
		t.Helper()
		want = strings.Join([]string{want, want, want}, ", ")
		if !within(commandTime, func() bool { return stand(ids) == want }) {
			t.Fatalf("%s: they stand %q, not %q\n%s", when, stand(ids), want, m.logLines("inbox.handover"))
		}
	}
	again := func() { // saving what was chosen has what waits tried at once
		t.Helper()
		for _, name := range names {
			m.termAnswer = menuUp + menuUp + "\r"
			if out, code := m.onTerminal("extensions", "set", name); code != 0 {
				t.Fatalf("set %s: exit %d\n%s", name, code, out)
			}
			m.termAnswer = ""
		}
	}

	outcome("done")
	ids := send("Lunch?")
	items := []string{"", "", polled("done")}
	three("done", ids, "read -")
	for i, name := range names[:2] {
		b, err := os.ReadFile(in(name, "heard"))
		if err != nil {
			t.Fatal(err)
		}
		all := strings.Split(strings.TrimSpace(string(b)), "\n")
		items[i] = all[len(all)-1]
	}
	for i, id := range ids {
		var of map[string]any
		if err := json.Unmarshal([]byte(items[i]), &of); err != nil || of["id"] != id || of["to"] != "extension:"+names[i] || of["created_at"] == nil || of["expires_at"] == nil {
			t.Errorf("the item of %s: %v\n%s", names[i], err, items[i])
		}
		for _, own := range []string{"id", "to", "created_at", "expires_at"} { // three messages, to three
			delete(of, own)
		}
		b, _ := json.Marshal(of)
		items[i] = string(b)
	}
	if items[0] != items[1] || items[1] != items[2] || !strings.Contains(items[0], `"labels":["x","y"]`) || !strings.Contains(items[0], `"title":"For all"`) {
		t.Errorf("the items differ:\n%s", strings.Join(items, "\n"))
	}
	outcome("later")
	ids = send("Dinner?")
	polled("later")
	three("later", ids, "unread retry")
	outcome("failed")
	again()
	polled("failed")
	three("failed once", ids, "unread retry")
	again()
	polled("failed")
	three("failed twice", ids, "failed -")
	for _, id := range ids {
		if r := m.command("inbox", "read", id); !strings.Contains(r.stdout, "as told") {
			t.Errorf("why it failed is not told:\n%s", r.stdout)
		}
	}
	m.stopSystemService()
}

// A service with a channel has items when the warden is killed, and when it is killed itself;
// a setting that is saved reaches it without a restart.
func TestAServiceKeepsItsItemsThroughTheEndOfTheWardenAndItsOwn(t *testing.T) {
	scenario(t)
	m, records, session := sessionHost(t)
	m.waitEntryOnline("online", isOnline)
	_, pids := folderServices(t, m, records, "web")
	hookAs(t, session, pids["web"], "SessionStart", "local-web")
	m.addExtension("listens", `, "settings": [{"key": "server", "ask": "Server", "default": "one"}], "messages": {"subscribe": [{"kind": "message"}]},
		"service": {"run": ["./serve.sh"], "channel": "stdio", "window": 2}`, map[string]string{"serve.sh": listens})
	in := func(file string) string { return m.data("extensions", "listens", "data", file) }
	send := func(text string) string {
		t.Helper()
		out, isErr := toolText(t, ask(t, session, pids["web"], fmt.Sprintf("web-send-%d", dropSeq.Add(1)), call(1, "inbox_send", map[string]any{"to": "extension:listens", "text": text}))[1])
		if isErr {
			t.Fatal(out)
		}
		return reMsg.FindString(out)
	}
	// heard is what it read: a hello, a notice by what it tells, an answer by its id, an item by its text.
	heard := func() (out []string) {
		b, _ := os.ReadFile(in("heard"))
		for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
			var of struct{ Type, ID, Text, What string }
			_ = json.Unmarshal([]byte(l), &of)
			switch of.Type {
			case "item":
				out = append(out, of.Text)
			case "notice":
				out = append(out, of.What)
			case "answer":
				out = append(out, "answer "+of.ID)
			default:
				out = append(out, of.Type)
			}
		}
		return out
	}
	hears := func(when string, want ...string) {
		t.Helper()
		if !within(2*commandTime, func() bool { return slices.Equal(heard(), want) }) {
			t.Fatalf("%s it had read %q, not %q\n%s", when, heard(), want, m.logLines("extensions."))
		}
	}
	becomes := func(id, state string) {
		t.Helper()
		if !within(commandTime, func() bool { return m.inboxState(id) == state }) {
			t.Fatalf("%s is %s, not %s\n%s", id, m.inboxState(id), state, m.logLines("inbox.handover"))
		}
	}
	says := func(lines ...string) {
		t.Helper()
		if err := os.WriteFile(in("say"), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	pid := func() int {
		b, _ := os.ReadFile(in("pid"))
		n, _ := strconv.Atoi(strings.TrimSpace(string(b)))
		return n
	}
	ack := func(id string) string {
		return `{"protocol":2,"type":"ack","id":"` + id + `","outcome":"done"}`
	}

	one, two, three := send("one"), send("two"), send("three")
	hears("at first", "hello", "one", "two")
	served := pid()
	m.killWarden()
	says(ack(two), `{"protocol":2,"type":"config","id":"r1"}`)
	if !eventually(func() bool { return m.command("inbox").code == 0 }) { // the new one can take longer to answer than a command waits
		t.Fatalf("no command is answered after the warden was killed\n%s", m.systemServiceOutput())
	}
	becomes(two, "read")
	want := heard()
	if !within(2*commandTime, func() bool {
		want = heard()
		return slices.Contains(want, "three") && slices.Contains(want, "answer r1")
	}) {
		t.Fatalf("after the warden was killed it had read %q\n%s", want, m.logLines("extensions."))
	}
	if count := func(s string) (n int) {
		for _, h := range want {
			if h == s {
				n++
			}
		}
		return n
	}; count("hello") != 2 || count("one") != 2 || count("two") > 2 || count("three") != 1 || slices.Index(want, "three") < slices.Index(want[3:], "one")+3 {
		// The new warden may hand "two" over again before it reads that it was done.
		t.Errorf("after the warden was killed it had read %q", want)
	}
	if pid() != served {
		t.Error("its service was started anew")
	}
	kill := func() {
		t.Helper()
		was := pid()
		if err := syscall.Kill(was, syscall.SIGKILL); err != nil {
			t.Fatal(err)
		}
	}
	kill()
	want = append(want, "hello", "one", "three")
	hears("after it was killed", want...)
	becomes(one, "unread")
	kill()
	becomes(one, "failed")
	want = append(want, "hello", "three")
	hears("after it was killed again", want...)
	says(ack(three))
	becomes(three, "read")

	served = pid()
	m.termAnswer = "\r" + strings.Repeat("\x7f", 3) + "two\r" + menuDown + menuDown + menuDown + "\r"
	if out, code := m.onTerminal("extensions", "set", "listens"); code != 0 {
		t.Fatalf("set: exit %d\n%s", code, out)
	}
	m.termAnswer = ""
	hears("after a setting was saved", append(want, "config_changed")...)
	if pid() != served {
		t.Error("saving a setting started its service anew")
	}
	m.stopSystemService()
}

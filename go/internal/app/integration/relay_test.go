package integration

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The example of an inbox extension over its channel, with files in place of a server: a
// session writes to a person by the title and the text, and sees how far that came; what the
// person answers comes in at the session's next turn, its answer goes to them, and their side
// is told that it was read.
func TestTheExampleOfAnInboxExtensionCarriesMessagesBothWays(t *testing.T) {
	scenario(t)
	m, records, session := sessionHost(t, "NESTBOX_TEST_WARDEN_TIMER_SCALE=0.1") // a state is told a minute after the start at the soonest
	m.waitEntryOnline("online", isOnline)
	_, pids := folderServices(t, m, records, "web")
	server := filepath.Join(m.home, "relay")
	put := func(name, text string) {
		t.Helper()
		at := filepath.Join(server, name)
		if err := os.MkdirAll(filepath.Dir(at), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(at+".new", []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(at+".new", at); err != nil {
			t.Fatal(err)
		}
	}
	put("people.json", `[{"name": "amy", "title": "Amy"}, {"name": "bob"}]`)
	dir, err := filepath.Abs("../../../../examples/extensions/relay")
	if err != nil {
		t.Fatal(err)
	}
	// From the row that adds up to how often it looks, every second; then it sends to web,
	// where its messages come in at the next turn.
	m.termAnswer = strings.Repeat(menuUp, 6) + "\r\x7f\x7f1\r" + menuDown + "\r" + menuDown + " \r" + menuDown + "\r" + menuDown + "\r" + strings.Repeat(menuDown, 5) + "\r"
	out, code := m.onTerminal("extensions", "add", dir)
	m.termAnswer = ""
	if code != 0 || !strings.Contains(out, "relay was added") {
		t.Fatalf("add: exit %d\n%s", code, out)
	}
	hookAs(t, session, pids["web"], "SessionStart", "local-web")
	tool := func(name string, args map[string]any) string {
		t.Helper()
		text, isErr := toolText(t, ask(t, session, pids["web"], "web-"+name+"-"+strings.ReplaceAll(t.TempDir(), "/", "-"), call(1, name, args))[1])
		if isErr {
			t.Fatalf("%s: %s", name, text)
		}
		return text
	}
	until := func(what string, is func() bool) {
		t.Helper()
		if !within(2*commandTime, is) {
			t.Fatalf("%s\n%s\n%s", what, m.command("extensions", "-v").stdout, m.logLines("extensions.", "inbox."))
		}
	}
	// carried is what lies on the other side of the message that holds the text.
	carried := func(text string) (found map[string]any) {
		t.Helper()
		until("nothing with "+text+" was carried", func() bool {
			files, _ := filepath.Glob(filepath.Join(server, "out", "*.json"))
			for _, f := range files {
				var item map[string]any
				if b, err := os.ReadFile(f); err == nil && json.Unmarshal(b, &item) == nil && item["text"] == text {
					found = item
					return true
				}
			}
			return false
		})
		return found
	}

	until("the people were not registered", func() bool {
		return strings.Contains(m.command("inbox", "targets").stdout, "person:amy")
	})
	sent := reMsg.FindString(tool("inbox_send", map[string]any{"to": "person:amy", "title": "Lunch", "text": "At noon?"}))
	if item := carried("At noon?"); item["title"] != "Lunch" || item["to"] != "person:amy" || item["id"] != sent {
		t.Errorf("carried %v", item)
	}
	stands := func(state string) {
		t.Helper()
		until("the sender is not told that it is "+state, func() bool { return strings.Contains(tool("inbox_sent_status", map[string]any{"id": sent}), state) })
	}
	stands("delivered")
	put("progress/"+sent+".json", `{"state": "read", "note": "on the phone"}`)
	stands("on the phone")

	put("in/a.json", `{"from": "amy", "sender": {"title": "Amy", "device": "laptop"}, "title": "Dinner", "text": "Or at eight?", "reply_to": "`+sent+`", "id": "amy-1"}`)
	until("the person's answer is not in the inbox", func() bool { return strings.Contains(m.command("inbox").stdout, "Or at eight?") })
	in := hookAs(t, session, pids["web"], "UserPromptSubmit", "local-web")
	if !strings.Contains(in, "Or at eight?") || !strings.Contains(in, "Dinner") || !strings.Contains(in, "Amy (via relay, laptop)") {
		t.Errorf("what came in: %s\n%s", in, m.command("inbox").stdout)
	}
	tool("inbox_reply", map[string]any{"id": reMsg.FindString(in), "text": "Eight is fine"})
	if item := carried("Eight is fine"); item["source_msg_id"] != "amy-1" || item["to"] != "person:amy" || item["kind"] != "reply" {
		t.Errorf("the answer: %v", item)
	}
	until("the other side is not told that it was read", func() bool {
		b, _ := os.ReadFile(filepath.Join(server, "states.log"))
		return strings.Contains(string(b), "amy-1") && strings.Contains(string(b), "read")
	})
	m.stopSystemService()
}

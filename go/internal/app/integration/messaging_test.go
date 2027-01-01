package integration

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// hookAs runs the hook program for event as the session (its local session id localSession) of the
// service pid and returns what it wrote for Claude Code.
func hookAs(t *testing.T, session string, pid int, event, localSession string) string {
	t.Helper()
	return hookWith(t, session, pid, event, localSession, "hi")
}

// hookWith is hookAs with the prompt the hook is given.
func hookWith(t *testing.T, session string, pid int, event, localSession, prompt string) string {
	t.Helper()
	dir := filepath.Join(session, strconv.Itoa(pid))
	in := filepath.Join(dir, fmt.Sprintf("hook.%s.%d.in", event, dropSeq.Add(1)))
	body, err := json.Marshal(map[string]string{"session_id": localSession, "hook_event_name": event, "prompt": prompt})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(in+".tmp", body, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(in+".tmp", in); err != nil {
		t.Fatal(err)
	}
	var out []byte
	if !within(commandTime, func() bool {
		b, err := os.ReadFile(strings.TrimSuffix(in, ".in") + ".out")
		out = b
		return err == nil
	}) {
		t.Fatalf("the hook %s did not run", event)
	}
	return string(out)
}

// folderServices adds the folders under the host's home and returns the
// process id of each folder's service and of the entry's.
func folderServices(t *testing.T, m *host, records string, shorts ...string) (entry int, folders map[string]int) {
	t.Helper()
	for _, s := range shorts {
		dir := filepath.Join(m.home, s)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		m.confirmAtTerminal("add", dir, "--name", s)
	}
	if !within(onlinePatience, func() bool {
		entry, folders = 0, map[string]int{}
		for _, r := range m.services(records) {
			matched := false
			for _, s := range shorts {
				if strings.HasSuffix(r.Cwd, "/"+s) {
					folders[s], matched = r.PID, true
				}
			}
			if !matched {
				entry = r.PID
			}
		}
		return entry != 0 && len(folders) == len(shorts)
	}) {
		t.Fatalf("the services did not start: %+v\n%s", m.services(records), m.systemServiceOutput())
	}
	for _, s := range shorts {
		m.waitFolderOnline(s)
	}
	return entry, folders
}

var addressPattern = regexp.MustCompile(`(?m)^Address: +([\w.-]+/\d+)$`)

// addressOf asks a session who it is and returns its address, without the
// host's name as every text shows it.
func addressOf(t *testing.T, session string, pid int, name string) string {
	t.Helper()
	text, isErr := toolText(t, ask(t, session, pid, name, call(1, "whoami", map[string]any{}))[1])
	if isErr {
		t.Fatalf("whoami: %s", text)
	}
	a := addressPattern.FindStringSubmatch(text)
	if a == nil {
		t.Fatalf("no address in %q", text)
	}
	return a[1]
}

// A session sends to another by address and learns that it
// comes in there; the next turn of the user's there brings it in under nestbox's
// header, one that a subagent's report starts does not; the sender then sees it read; the receiver's reply reaches the sender's inbox,
// linked to the original.
func TestASessionSendsToAnotherAndTheReplyComesBackLinkedThroughTheInbox(t *testing.T) {
	scenario(t)
	m, records, session := sessionHost(t)
	m.waitEntryOnline("online", isOnline)
	entryPID, services := folderServices(t, m, records, "web")
	webPID := services["web"]
	hookAs(t, session, entryPID, "SessionStart", "s-entry")
	hookAs(t, session, webPID, "SessionStart", "s-web")
	entryAddr := addressOf(t, session, entryPID, "who-entry")
	m.confirmAtTerminal("settings", "set", "entry.deliver", `[{way = "next_turn"}]`)

	text, isErr := toolText(t, ask(t, session, webPID, "send", call(1, "inbox_send", map[string]any{"to": entryAddr, "text": "please look at the logs"}))[1])
	id := regexp.MustCompile(`msg-\w+`).FindString(text)
	if isErr || id == "" || !strings.Contains(text, ": it comes in ") {
		t.Fatalf("send: %q\n%s", text, m.systemServiceOutput())
	}
	status := func(name string) string {
		s, _ := toolText(t, ask(t, session, webPID, name, call(1, "inbox_sent_status", map[string]any{"id": id}))[1])
		return s
	}
	if s := status("status-1"); !strings.Contains(s, "unread") {
		t.Fatalf("before the turn: %q", s)
	}

	// A turn that a subagent's report starts brings nothing in.
	report := "<agent-message from=\"a1\">\n[Subagent hand-back] done\n</agent-message>"
	if out := hookWith(t, session, entryPID, "UserPromptSubmit", "s-entry", report); strings.Contains(out, id) {
		t.Fatalf("brought in with nobody there: %s", out)
	}
	if s := status("status-2"); !strings.Contains(s, "unread") {
		t.Fatalf("after a turn the user did not start: %q", s)
	}

	out := hookAs(t, session, entryPID, "UserPromptSubmit", "s-entry")
	for _, want := range []string{"[nestbox message " + id, "type: request from a peer session", "please look at the logs"} {
		if !strings.Contains(out, want) {
			t.Fatalf("the turn's text lacks %q: %s", want, out)
		}
	}
	n := 0
	if !within(commandTime, func() bool { n++; return strings.Contains(status(fmt.Sprintf("status-r%d", n)), "read by") }) {
		t.Fatalf("the sender does not see it read: %q", status("status-last"))
	}

	rtext, isErr := toolText(t, ask(t, session, entryPID, "reply", call(1, "inbox_reply", map[string]any{"id": id, "text": "the logs are clean"}))[1])
	rid := regexp.MustCompile(`msg-\w+`).FindString(rtext)
	if isErr || rid == "" || rid == id {
		t.Fatalf("reply: %q\n%s", rtext, m.logLines("core.refuse"))
	}
	read, _ := toolText(t, ask(t, session, webPID, "read-reply", call(1, "inbox_read", map[string]any{"id": rid}))[1])
	if !strings.Contains(strings.Join(strings.Fields(read), " "), "Reply to: "+id) || !strings.Contains(read, "the logs are clean") {
		t.Fatalf("the reply in the sender's inbox: %q", read)
	}

	// With the way scheduled a message comes in at the item's time: the sender is told
	// so, and a turn of the user's before it brings nothing in.
	at := realClock.Now().Add(2 * time.Hour).Format("15:04")
	set := strings.Join(strings.Fields(m.confirmAtTerminal("settings", "set", "entry.deliver", `[{way = "scheduled", timing = {at = "`+at+`"}}]`)), " ")
	if !strings.Contains(set, at) {
		t.Fatalf("the answer to the setting: %q", set)
	}
	text, _ = toolText(t, ask(t, session, webPID, "send-held", call(1, "inbox_send", map[string]any{"to": entryAddr, "text": "no hurry"}))[1])
	held := regexp.MustCompile(`msg-\w+`).FindString(text)
	if held == "" || !strings.Contains(text, "it comes in at 20") {
		t.Fatalf("send to one that has a time: %q", text)
	}
	if out := hookAs(t, session, entryPID, "UserPromptSubmit", "s-entry"); strings.Contains(out, held) {
		t.Fatalf("brought in before its time: %s", out)
	}
	m.stopSystemService()
}

// A folder at scope folder is refused with an explicit answer, which is
// recorded; the reply to a message it was sent passes.
func TestAFolderAtScopeFolderIsRefusedExplicitlyWhileTheReplyToItPasses(t *testing.T) {
	scenario(t)
	m, records, session := sessionHost(t)
	m.waitEntryOnline("online", isOnline)
	_, services := folderServices(t, m, records, "web", "docs")
	webPID, docsPID := services["web"], services["docs"]
	hookAs(t, session, webPID, "SessionStart", "s-web")
	hookAs(t, session, docsPID, "SessionStart", "s-docs")
	webAddr := addressOf(t, session, webPID, "who-web")
	m.confirmAtTerminal("settings", "set", "folder.messaging.scope", `"folder"`, "--folder", "web")

	text, isErr := toolText(t, ask(t, session, webPID, "send", call(1, "inbox_send", map[string]any{"to": "docs", "text": "hello docs"}))[1])
	if !isErr || !strings.Contains(text, "folder.messaging.scope") || !strings.Contains(text, "nothing was sent") {
		t.Fatalf("the refusal: %q (error %v)", text, isErr)
	}
	if r := m.command("events", "--all", "--json"); !strings.Contains(r.stdout, "message_rejected") || !strings.Contains(r.stdout, "scope") {
		t.Fatalf("not recorded: %s", r)
	}
	// The refused content is kept and read by command.
	kept := m.command("blocked", "--json")
	blockedID := regexp.MustCompile(`blk-\w+`).FindString(kept.stdout)
	if blockedID == "" || strings.Contains(kept.stdout, "hello docs") {
		t.Fatalf("kept list: %s", kept)
	}
	if out := m.confirmAtTerminal("blocked", "read", blockedID); !strings.Contains(out, "hello docs") {
		t.Fatalf("kept content: %s", out)
	}

	text, isErr = toolText(t, ask(t, session, docsPID, "send", call(1, "inbox_send", map[string]any{"to": webAddr, "text": "question for web"}))[1])
	id := regexp.MustCompile(`msg-\w+`).FindString(text)
	if isErr || id == "" {
		t.Fatalf("docs to web: %q", text)
	}
	text, isErr = toolText(t, ask(t, session, webPID, "reply", call(1, "inbox_reply", map[string]any{"id": id, "text": "answer from web"}))[1])
	if isErr || !strings.Contains(text, "Reply msg-") {
		t.Fatalf("the reply was refused: %q", text)
	}
	m.stopSystemService()
}

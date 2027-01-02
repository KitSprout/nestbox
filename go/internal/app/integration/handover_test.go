package integration

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nestbox/internal/coretest/extdir"
)

// A session sends to an extension; nestbox runs the extension's program with
// the message, in the environment of the services; the program answers with
// nestbox api send, and the answer comes into the asking session at its next
// turn. While the outside is away the message waits and is tried again.
func TestAMessageToAnExtensionIsHandedToItsProgramWhichAnswersTheSession(t *testing.T) {
	scenario(t)
	m, records, session := sessionHost(t)
	m.waitEntryOnline("online", isOnline)
	_, pids := folderServices(t, m, records, "web")
	m.confirmAtTerminal("settings", "set", "folder.deliver", `[{way = "next_turn"}]`, "--folder", "web")

	dir := filepath.Join(m.home, "ci")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	away := filepath.Join(m.home, "away")
	for name, text := range map[string]string{
		"nestbox-extension.json": extdir.Head("ci", "1.0.0", "build and report") + `,
			"messages": {"subscribe": [{"kind": "message", "run": ["./take.sh"]}]}}`,
		"take.sh": fmt.Sprintf("#!/bin/sh\n[ -e '%s' ] && { echo 'no network' >&2; exit 6; }\ncat > item.json\n"+
			"exec '%s' api send --reply-to \"$NESTBOX_EXT_ITEM_ID\" --text \"built $NESTBOX_EXT_ITEM_TEXT\"\n", away, m.p.exe),
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	m.termAnswer = "\r"
	if out, code := m.onTerminal("extensions", "add", dir); code != 0 || !strings.Contains(out, "ci was added") {
		t.Fatalf("add: exit %d\n%s", code, out)
	}
	m.termAnswer = ""

	tool := func(name string, args map[string]any) string {
		t.Helper()
		text, isErr := toolText(t, ask(t, session, pids["web"], fmt.Sprintf("web-%s-%d", name, dropSeq.Add(1)), call(1, name, args))[1])
		if isErr {
			t.Fatalf("%s: %s", name, text)
		}
		return text
	}
	hookAs(t, session, pids["web"], "SessionStart", "local-web")
	sent := func(body string) string {
		return reMsg.FindString(tool("inbox_send", map[string]any{"to": "extension:ci", "text": body}))
	}
	first := sent("main")
	if !within(commandTime, func() bool { return m.inboxState(first) == "answered" }) {
		t.Fatalf("the message is %s\n%s", m.inboxState(first), m.logLines("inbox.handover"))
	}
	if b, err := os.ReadFile(m.data("extensions", "ci", "data", "item.json")); err != nil || !strings.Contains(string(b), `"text":"main"`) {
		t.Errorf("the item: %s %v", b, err)
	}
	if out := hookAs(t, session, pids["web"], "UserPromptSubmit", "local-web"); !strings.Contains(out, "built main") {
		t.Errorf("the answer did not come in: %s", out)
	}

	if err := os.WriteFile(away, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	second := sent("docs")
	if !within(commandTime, func() bool { return strings.Contains(m.command("inbox").stdout, "retry ") }) {
		t.Fatalf("no retry in the list:\n%s", m.command("inbox").stdout)
	}
	if err := os.Remove(away); err != nil {
		t.Fatal(err)
	}
	// Saving its settings tries at once.
	m.termAnswer = menuDown + "\r"
	if out, code := m.onTerminal("extensions", "set", "ci"); code != 0 {
		t.Fatalf("set: exit %d\n%s", code, out)
	}
	m.termAnswer = ""
	if !within(commandTime, func() bool { return m.inboxState(second) == "answered" }) {
		t.Fatalf("after set the message is %s\n%s", m.inboxState(second), m.logLines("inbox.handover"))
	}
	m.stopSystemService()
}

// Two extensions of interface 2 are added: one keeps notes, a target that a script of its
// registers, and says by a request what became of an item; the other registers nothing and
// is written to by its name. Sessions find the target, and nothing of theirs goes to it.
func TestAnExtensionOfTheContractIsGivenWhatIsWrittenToItAndToItsTargets(t *testing.T) {
	scenario(t)
	m, records, session := sessionHost(t)
	m.waitEntryOnline("online", isOnline)
	_, pids := folderServices(t, m, records, "web")
	away := filepath.Join(m.home, "away")
	add := func(name, more, body string) {
		t.Helper()
		dir := filepath.Join(m.home, name)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		for file, text := range map[string]string{
			"nestbox-extension.json": `{"interface": 2, "name": "` + name + `", "version": "1.0.0", "brief": "keep what is written to it",
				"messages": {"subscribe": [{"kind": "message", "run": ["./take.sh"]}]}` + more + `}`,
			"take.sh": "#!/bin/sh\n" + body,
		} {
			if err := os.WriteFile(filepath.Join(dir, file), []byte(text), 0o700); err != nil {
				t.Fatal(err)
			}
		}
		m.termAnswer = "\r"
		if out, code := m.onTerminal("extensions", "add", dir); code != 0 || !strings.Contains(out, name+" was added") {
			t.Fatalf("add %s: exit %d\n%s", name, code, out)
		}
		m.termAnswer = ""
	}
	// Its last word comes with an exit code that says something else, which counts no more.
	add("notebook", `, "inbox": {"schemes": [{"scheme": "notes", "names": ["notebook", "notebooks"]}]}`, fmt.Sprintf(
		"[ -e '%s' ] && { echo 'no network' >&2; exit 6; }\ncat >> items; env >> env\n'%s' api ack --id \"$NESTBOX_EXT_ITEM_ID\" --outcome done >> said || exit 3\nexit 1\n", away, m.p.exe))
	add("plain", "", "cat >> items\n")
	kept := func(extension, file string) string {
		b, _ := os.ReadFile(m.data("extensions", extension, "data", file))
		return string(b)
	}
	if r := m.run(`{"scheme": "notes", "targets": [{"name": "ideas", "title": "Ideas"}]}`, nil, "api", "targets", "--extension", "notebook"); r.code != 0 {
		t.Fatalf("targets: exit %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	tool := func(name string, args map[string]any) string {
		t.Helper()
		text, isErr := toolText(t, ask(t, session, pids["web"], fmt.Sprintf("web-%s-%d", name, dropSeq.Add(1)), call(1, name, args))[1])
		if isErr {
			t.Fatalf("%s: %s", name, text)
		}
		return text
	}
	hookAs(t, session, pids["web"], "SessionStart", "local-web")
	if list := tool("inbox_targets", map[string]any{}); !strings.Contains(list, "notes:ideas  notebook  Ideas") || strings.Contains(list, "plain") {
		t.Errorf("the targets:\n%s", list)
	}
	becomes := func(id, state string) {
		t.Helper()
		if !within(commandTime, func() bool { return m.inboxState(id) == state }) {
			t.Fatalf("%s is %s, not %s\n%s", id, m.inboxState(id), state, m.logLines("inbox.handover"))
		}
	}
	two := reMsg.FindAllString(tool("inbox_send", map[string]any{"to": []string{"notes:ideas", "web"}, "text": "a treehouse"}), -1)
	if len(two) != 2 {
		t.Fatalf("one call to two: %q", two)
	}
	becomes(two[0], "read")
	becomes(reMsg.FindString(tool("inbox_send", map[string]any{"to": "extension:plain", "text": "are you there?"})), "read")
	// What the other folder's neighbour was sent is handed over to the notebook.
	tool("inbox_reassign", map[string]any{"id": two[1], "to": "notes:ideas"})
	becomes(two[1], "read")
	// The item counts as read with the request; the answer is written down after that.
	if !within(commandTime, func() bool {
		return kept("notebook", "said") == "Noted: "+two[0]+" is done.\nNoted: "+two[1]+" is done.\n"
	}) {
		t.Errorf("what its program was answered: %q", kept("notebook", "said"))
	}
	items, env := kept("notebook", "items"), kept("notebook", "env")
	if strings.Count(items, "\n") != 2 || strings.Count(items, `"kind":"message"`) != 2 || strings.Count(items, `"text":"a treehouse","to":"notes:ideas"`) != 2 {
		t.Errorf("the items:\n%s", items)
	}
	for _, secret := range []string{"from", "web", "cse_"} {
		if strings.Contains(items, secret) || strings.Contains(env, "NESTBOX_EXT_ITEM_FROM") || strings.Contains(env, "NESTBOX_EXT_SESSION") {
			t.Errorf("the item names who wrote it (%s):\n%s", secret, items)
		}
	}
	if got := kept("plain", "items"); !strings.Contains(got, `"to":"extension:plain"`) || !strings.Contains(got, `/web/1"`) {
		t.Errorf("the item for the extension itself: %s", got)
	}
	// The outside is away: the first is tried again, the other waits behind it, and both come in order.
	if err := os.WriteFile(away, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	var waiting []string
	for _, text := range []string{"first", "second"} {
		waiting = append(waiting, reMsg.FindString(tool("inbox_send", map[string]any{"to": "notes:ideas", "text": text})))
	}
	if !within(commandTime, func() bool {
		out := m.command("inbox").stdout
		return strings.Contains(out, "retry ") && strings.Contains(out, "queued")
	}) {
		t.Fatalf("no retry in the list:\n%s", m.command("inbox").stdout)
	}
	if err := os.Remove(away); err != nil {
		t.Fatal(err)
	}
	m.termAnswer = menuDown + "\r"
	if out, code := m.onTerminal("extensions", "set", "notebook"); code != 0 {
		t.Fatalf("set: exit %d\n%s", code, out)
	}
	m.termAnswer = ""
	for _, id := range waiting {
		becomes(id, "read")
	}
	if items = kept("notebook", "items"); strings.Index(items, waiting[0]) > strings.Index(items, waiting[1]) {
		t.Errorf("not in order:\n%s", items)
	}
	// Removed while something waits: who sent it sees why.
	if err := os.WriteFile(away, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	last := reMsg.FindString(tool("inbox_send", map[string]any{"to": "notes:ideas", "text": "too late"}))
	m.termAnswer = "y\n"
	if out, code := m.onTerminal("extensions", "remove", "notebook"); code != 0 {
		t.Fatalf("remove: exit %d\n%s", code, out)
	}
	m.termAnswer = ""
	becomes(last, "failed")
	if got := tool("inbox_sent_status", map[string]any{"id": last}); !strings.Contains(got, "the extension was removed") {
		t.Errorf("the sender sees %q", got)
	}
	m.stopSystemService()
}

// An extension with targets that are no people is written to, answers, and brings in what is
// written to it elsewhere, all by nestbox's own commands. A message whose answer was lost, sent
// again, is one, also after a restart. Removed, its own messages stay and cannot be answered.
func TestAnExtensionOfTheContractBringsInAndAnswersForItsTargets(t *testing.T) {
	scenario(t)
	m, records, session := sessionHost(t)
	m.waitEntryOnline("online", isOnline)
	_, pids := folderServices(t, m, records, "web")
	dir := filepath.Join(m.home, "desk")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for file, text := range map[string]string{
		"nestbox-extension.json": `{"interface": 2, "name": "desk", "version": "1.0.0", "brief": "keep tickets",
			"messages": {"send": "what is written in a ticket", "subscribe": [{"kind": "message", "run": ["./take.sh"]}, {"kind": "reply", "run": ["./reply.sh"]}]},
			"inbox": {"schemes": [{"scheme": "ticket", "names": ["ticket", "tickets"]}]}}`,
		"take.sh":  fmt.Sprintf("#!/bin/sh\nexec '%s' api send --from ticket:42 --reply-to \"$NESTBOX_EXT_ITEM_ID\" --text \"noted: $NESTBOX_EXT_ITEM_TEXT\" >> said 2>&1\n", m.p.exe),
		"reply.sh": "#!/bin/sh\ncat >> replies\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(text), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	// The folder web is ticked, its messages come in with Next turn, then it is added. Both
	// services were started before any message came in: the answer says so, and that of a later
	// change does not.
	m.termAnswer = "\r\r" + menuDown + " \r" + menuDown + "\r" + menuDown + "\r" + strings.Repeat(menuDown, 4) + "\r"
	out, code := m.onTerminal("extensions", "add", dir)
	if said := strings.Join(strings.Fields(out), " "); code != 0 || !strings.Contains(said, "desk was added. The delivery list of the host was changed; messages of desk for web and no folder go by it. "+
		"The entry and web must restart before messages that come in are shown above Claude's answer; until then they are listed below it.") {
		t.Fatalf("add: exit %d\n%s", code, out)
	}
	m.termAnswer = ""
	if out := m.confirmAtTerminal("settings", "set", "folder.deliver", `[{way = "next_turn"}]`, "--folder", "web"); strings.Contains(out, "must restart") {
		t.Errorf("a change that brings in nothing new: %s", out)
	}
	api := func(code int, args ...string) string {
		t.Helper()
		r := m.command(append([]string{"api"}, append(args, "--extension", "desk")...)...)
		if r.code != code {
			t.Fatalf("%q: exit %d\n%s%s", args, r.code, r.stdout, r.stderr)
		}
		return r.stdout + r.stderr
	}
	api(0, "targets", "--scheme", "ticket", "--targets", `[{"name": "42", "title": "The printer"}]`)
	tool := func(name string, args map[string]any) (string, bool) {
		t.Helper()
		return toolText(t, ask(t, session, pids["web"], fmt.Sprintf("web-%s-%d", name, dropSeq.Add(1)), call(1, name, args))[1])
	}
	hookAs(t, session, pids["web"], "SessionStart", "local-web")
	text, _ := tool("inbox_send", map[string]any{"to": "ticket:42", "text": "paper jam"})
	sent := reMsg.FindString(text)
	if !within(commandTime, func() bool { return m.inboxState(sent) == "answered" }) {
		b, _ := os.ReadFile(m.data("extensions", "desk", "data", "said"))
		t.Fatalf("the message is %s\n%s\n%s", m.inboxState(sent), b, m.logLines("inbox.handover"))
	}
	if out := hookAs(t, session, pids["web"], "UserPromptSubmit", "local-web"); !strings.Contains(out, "noted: paper jam") || !strings.Contains(out, "from ticket:42") {
		t.Errorf("the answer did not come in: %s", out)
	}

	brought := []string{"send", "--from", "ticket:42", "--sender", `{"title": "The printer", "device": "third floor"}`, "--to", "web", "--source-msg-id", "t-1", "--text", "out of ink"}
	own := reMsg.FindString(api(0, brought...))
	warden := m.wardenPID()
	if out, code := m.onTerminal("restart", "--all"); code != 0 {
		t.Fatalf("restart --all: exit %d\n%s", code, out)
	}
	if again := api(0, brought...); !strings.Contains(again, own) || !strings.Contains(again, "taken before") {
		t.Errorf("sent again: %s", again)
	}
	if !eventually(func() bool { w := m.wardenPID(); return w != 0 && w != warden }) {
		t.Fatal("the same warden runs on")
	}
	m.waitStatus() // what follows is not asked again when the warden ends
	if out := api(3, "send", "--to", "attic", "--text", "x"); !strings.Contains(out, "desk may not write to attic") {
		t.Errorf("to a folder that is not there: %s", out)
	}
	if out := m.command("inbox", "read", own).stdout; !strings.Contains(out, "The printer (via desk, third floor)") {
		t.Errorf("read:\n%s", out)
	}
	if _, isErr := tool("inbox_reply", map[string]any{"id": own, "text": "ordered"}); isErr {
		t.Error("it could not be answered")
	}
	if !within(commandTime, func() bool {
		b, _ := os.ReadFile(m.data("extensions", "desk", "data", "replies"))
		return strings.Contains(string(b), `"source_msg_id":"t-1"`) && !strings.Contains(string(b), `"from"`)
	}) {
		t.Errorf("the reply was not handed over\n%s", m.logLines("inbox.handover"))
	}
	if out := api(0, "status-of", "--source-msg-id", "t-1"); !strings.Contains(out, own+" is read") || !strings.Contains(out, "answered with msg-") {
		t.Errorf("how it stands: %s", out)
	}

	m.termAnswer = "y\n"
	if out, code := m.onTerminal("extensions", "remove", "desk"); code != 0 {
		t.Fatalf("remove: exit %d\n%s", code, out)
	}
	m.termAnswer = ""
	if out := m.command("inbox", "targets").stdout; strings.Contains(out, "ticket") {
		t.Errorf("its targets stay:\n%s", out)
	}
	if out, isErr := tool("inbox_reply", map[string]any{"id": own, "text": "too late"}); !isErr || !strings.Contains(out, "which was removed") {
		t.Errorf("an answer once it was removed: %s", out)
	}
	m.stopSystemService()
}

// Nestbox's own events with real processes: a settings file that does not read opens one and
// its repair ends it, with a restart of the warden in between. The extension is given the
// opening and the end once each, and nothing any more once it was removed.
func TestAnExtensionIsGivenNestboxsEventsOverARestart(t *testing.T) {
	scenario(t)
	m, _, _ := sessionHost(t)
	m.waitEntryOnline("online", isOnline)
	notified := func() bool { // by the program itself: it holds while nobody is told
		return !strings.Contains(m.command("status", "--json", "--verbose").stdout, "no_active_notification")
	}
	if notified() {
		t.Error("the status does not say that nothing notifies")
	}
	dir := filepath.Join(m.home, "alarm")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{
		"nestbox-extension.json": `{"interface": 2, "name": "alarm", "version": "1.0.0", "brief": "ring for what happens",
			"messages": {"subscribe": [{"kind": "event", "code": ["config_invalid", "folder_down"], "state": ["open", "closed"], "run": ["./ring.sh"]}]}}`,
		"ring.sh": "#!/bin/sh\ncat >> items\necho \"$NESTBOX_EXT_ITEM_CODE $NESTBOX_EXT_ITEM_STATE\" >> rings\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	m.termAnswer = "\r"
	if out, code := m.onTerminal("extensions", "add", dir); code != 0 || !strings.Contains(out, "alarm was added") || !strings.Contains(out, "Gets these events:  config_invalid, folder_down") {
		t.Fatalf("add: exit %d\n%s", code, out)
	}
	m.termAnswer = ""
	if !notified() {
		t.Error("the status still says that nothing notifies")
	}
	kept := func(file string) string {
		b, _ := os.ReadFile(m.data("extensions", "alarm", "data", file))
		return string(b)
	}
	rings := func(want string) {
		t.Helper()
		if !within(commandTime, func() bool { return kept("rings") == want }) {
			t.Fatalf("given %q, want %q\n%s\n%s", kept("rings"), want, m.command("events", "--all").stdout, m.logLines("inbox.handover"))
		}
	}
	rules := m.data("config", "rules.toml")
	was, err := os.ReadFile(rules)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err := os.WriteFile(rules, []byte("schema = = 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	rings("config_invalid open\n")
	// It is noted as given once its program has ended, a moment after the line; stopped
	// before that, it is given once more.
	if !within(commandTime, func() bool { return strings.Contains(m.logLines("inbox.handover"), "was handed to its extension") }) {
		t.Fatalf("not noted as given\n%s", m.logLines("inbox."))
	}
	m.stopSystemService()
	m.startSystemService()
	m.waitStatus()
	if err := os.WriteFile(rules, was, 0o600); err != nil {
		t.Fatal(err)
	}
	const all = "config_invalid open\nconfig_invalid closed\n"
	rings(all)
	if items := kept("items"); strings.Count(items, `"kind":"event"`) != 2 || strings.Count(items, "rules.toml cannot be read") != 1 || !strings.Contains(items, ": ended (settings file invalid). It had been open since 20") {
		t.Errorf("the items:\n%s", items)
	}
	if out := m.command("inbox", "--all").stdout; strings.Contains(out, "alarm") {
		t.Errorf("the inbox lists them:\n%s", out)
	}
	m.termAnswer = "y\n"
	if out, code := m.onTerminal("extensions", "remove", "alarm"); code != 0 {
		t.Fatalf("remove: exit %d\n%s", code, out)
	}
	m.termAnswer = ""
	if notified() {
		t.Error("removed, the status does not say that nothing notifies")
	}
	m.stopSystemService()
}

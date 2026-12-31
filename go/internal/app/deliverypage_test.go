package app

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/changes"
	"nestbox/internal/claudetext"
	"nestbox/internal/cli"
	"nestbox/internal/clocktest"
	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/records"
	"nestbox/internal/coretest"
	"nestbox/internal/coretest/claudeways"
	"nestbox/internal/decl"
	"nestbox/internal/extensions"
	"nestbox/internal/extensions/disk"
	"nestbox/internal/extform"
	"nestbox/internal/inbox"
	"nestbox/internal/inbox/lists"
	"nestbox/internal/layout"
	"nestbox/internal/manifest/envelope"
	"nestbox/internal/settings"
	"nestbox/internal/store"
)

// menuPlace is a warden with the inbox and the settings, the settings menu on it, and the
// sessions that a test gives it.
type menuPlace struct {
	*menuHost
	sessions []records.SessionRecord
	modes    map[string]string // by folder
	late     map[string]bool   // folders whose service was started before messages came in there
	c        core.Core
}

func (p *menuPlace) Name() string { return "place" }
func (p *menuPlace) Declare(d *decl.Decl) {
	d.Key(settings.String("folder.path", "", decl.Folder, settings.Required(), settings.Doc("path")),
		settings.String("folder.short", "", decl.Folder, settings.Required(), settings.Doc("short")))
}
func (p *menuPlace) Start(c core.Core) error {
	p.c = c
	c.Contribute(core.BootReader(func(answer func(string)) { answer("on") }))
	c.Contribute(core.SessionReader(func(*store.Tx) ([]records.SessionRecord, error) { return slices.Clone(p.sessions), nil }))
	c.Contribute(core.TalkReader(func(_ *store.Tx, folder string) (out []records.Talk, _ error) {
		for _, s := range p.sessions {
			if s.Folder == folder && !s.Gone {
				out = append(out, records.Talk{ID: s.ID, LocalID: s.LocalID, Open: s.Active, Mode: p.modes[folder], Tokens: 48_200})
			}
		}
		return out, nil
	}))
	c.Contribute(core.FolderReader(func(*store.Tx) (records.FolderRecords, error) {
		return records.FolderRecords{HostNames: []string{"box"}, Known: []records.KnownFolder{{Short: "git", Path: "/x/git"}, {Short: "docs", Path: "/x/docs"}}}, nil
	}))
	c.Contribute(core.ModeReader(func(folder string) string { return p.modes[folder] }))
	c.Contribute(core.UnshownPart(unshownOf(c, func(folder string) bool { return p.late[folder] })))
	c.Contribute(core.LineTaker(func(string, int, string) bool { return true }, func(string) bool { return true }, nil))
	for _, s := range p.sessions {
		c.Publish(facts.SetSession(s.ID, &facts.Session{ID: s.ID, Folder: s.Folder, Address: s.Address}))
	}
	return nil
}

// place starts it with the host's list and those of git and docs, "-" for none of its own.
// git/1 and git/3 are open, git/2 is archived, git/4 is another account's.
func place(t *testing.T, host, git, docs string) *menuPlace {
	t.Helper()
	p := &menuPlace{menuHost: &menuHost{}, modes: map[string]string{}}
	for _, s := range []struct{ address, title, account string }{{"git/1", "Fix the login", ""}, {"git/2", "Old work", ""}, {"git/3", "The release", ""}, {"git/4", "Elsewhere", "other"},
		{"docs/1", "The manual", ""}, {"entry/1", "The entry", ""}} {
		folder, n, _ := strings.Cut(s.address, "/")
		id := "cse_" + folder[:1] + n
		p.sessions = append(p.sessions, records.SessionRecord{ID: id, LocalID: "l-" + id, Address: "box/" + s.address, Folder: folder, Title: s.title, State: "active",
			Active: s.address != "git/2", Gone: s.address == "git/2", Organization: s.account})
	}
	own := func(list string) string {
		if list == "-" {
			return ""
		}
		return "deliver = [" + list + "]\n"
	}
	mods := []core.Module{p, extensions.New(), changes.New(changes.WithManagedDir("")), claudeways.New(claudeways.WithHost(claudeways.Host{
		Open: func() map[string]claudetext.OpenSession { return map[string]claudetext.OpenSession{} },
		Send: func(context.Context, string, string) error { return nil }})), inbox.New()}
	p.Harness = coretest.New(t, coretest.Options{Folders: []string{"git", "docs"}, Before: func(l layout.Layout) {
		putFile(t, l.HostSettings(), "schema = 2\n[defaults]\ndeliver = ["+host+"]\n")
		putFile(t, l.FolderSettings(), "schema = 2\n[[folder]]\nshort = \"git\"\npath = \"/g\"\n"+own(git)+"[[folder]]\nshort = \"docs\"\npath = \"/d\"\n"+own(docs))
	}}, mods...)
	p.c.Publish(facts.SetAccount("mine"))
	p.Settle()
	clk, stop := clocktest.Pumped()
	t.Cleanup(stop)
	p.env = cli.Env{Decls: core.Decls(mods...), Client: harnessTerminal{p.Harness}, Terminal: true, Layout: p.Layout, Zone: time.UTC,
		Clock: clk, KeysMode: func() (func(), error) { return func() {}, nil }}
	return p
}

// lists are the lists as the files have them: the host's, git's and docs', "-" for none.
func (p *menuPlace) lists(t *testing.T) string {
	t.Helper()
	host, folders := p.file(t, p.Layout.HostSettings()), p.file(t, p.Layout.FolderSettings())
	list := func(text string) string {
		if _, v, ok := strings.Cut(text, "deliver = "); ok {
			v, _, _ = strings.Cut(v, "\n")
			return v
		}
		return "-"
	}
	git, docs, _ := strings.Cut(folders, `short = "docs"`)
	return "host " + list(host) + "\ngit " + list(git) + "\ndocs " + list(docs)
}

const (
	keyEnd = "\x1b[F"
	// hostList and folderList open the page of a list from the top of the menu, the latter
	// where it was opened on a folder.
	hostList   = "defaults.deliver" + keyEnter
	folderList = keyDown + keyDown + keyEnter
	leaveSave  = keyEsc + keyEsc + keyEnter // from a folder's list: its page, and Save on the list of what changes
)

// ask asks for a list as the menu does.
func (p *menuPlace) ask(t *testing.T, a decl.ListAsk) decl.ListShown {
	t.Helper()
	r := p.Call(coretest.Terminal(), false, lists.OpPage, a)
	if !r.OK {
		t.Fatalf("%+v: %+v", a, r.Error)
	}
	var out decl.ListShown
	p.Decode(r, &out)
	return out
}

// told is what a list's page shows of its items, a line each, the marks behind it.
func told(s decl.ListShown) string {
	var out []string
	for _, x := range s.Items {
		out = append(out, strings.Join(append([]string{x.Name + x.Tail}, x.Marks...), " | "))
	}
	return strings.Join(out, "\n")
}

// shown says whether the text was on a screen, wherever its lines were broken.
func shown(all, text string) bool {
	words := func(s string) string {
		return strings.Join(strings.Fields(regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`).ReplaceAllString(s, "")), " ")
	}
	return strings.Contains(words(all), words(text))
}

const lateItem = `{ from = "docs", since = 2026-12-01, tries = 3, way = "run" }`

// Nothing but what was changed is written: not another order, and an item of a later
// version goes where it is carried as it stands, its dates and numbers too.
func TestAnItemOfALaterVersionIsCarriedAndWrittenBackAsItStands(t *testing.T) {
	const hook = `{ kind = "webhook", way = "next_turn" }`
	list := `{ way = "next_turn" }, ` + lateItem + `, ` + hook
	p := place(t, "", list, "-")
	before := p.lists(t)
	code, left, all := p.run(folderList+keyDown+keyEnter+keyEsc+keyDown+keyEsc+keyEsc, "settings", "set", "--folder", "git")
	if code != 0 || left != "Nothing was changed.\n" || p.lists(t) != before {
		t.Fatalf("looked at: %d %q\n%s", code, left, p.lists(t))
	}
	for _, want := range []string{"2  " + lateItem, "Its messages wait in the inbox: no field \"since\"", `This version of nestbox does not know kind "webhook", which matches nothing.`} {
		if !shown(all, want) {
			t.Errorf("no %q in\n%s", want, all)
		}
	}
	code, left, all = p.run(folderList+keyDown+" "+keyDown+" "+leaveSave, "settings", "set", "--folder", "git")
	if want := "host []\ngit [{ way = \"next_turn\" }, " + hook + ", " + lateItem + "]\ndocs -"; code != 0 || p.lists(t) != want {
		t.Errorf("%d %q\n%s\nwant\n%s\n%s", code, left, p.lists(t), want, all)
	}
	// Its session can be set, and nothing else of it.
	code, left, all = p.run(folderList+keyEnd+keyUp+keyUp+keyEnter+keyEnter+keyDown+keyEnter+keyEsc+leaveSave, "settings", "set", "--folder", "git")
	if want := `{ from = "docs", session = "git/1", since = 2026-12-01, tries = 3, way = "run" }`; code != 0 || !strings.Contains(p.lists(t), want) {
		t.Errorf("%d %q\n%s\n%s", code, left, p.lists(t), all)
	}
}

// A page that is left without a change, or by Ctrl+C or Esc and no yes, writes nothing.
func TestAListsPageLeftWritesNothing(t *testing.T) {
	p := place(t, `{ way = "next_turn" }, { from = "docs", way = "automatic", session = "git/3" }`, "-", "-")
	before := p.lists(t)
	for name, keys := range map[string]string{
		"looked at":                 folderList + keyEsc + keyEsc,
		"looked at, saved":          folderList + keyEsc + keyEnd + keyUp + keyEnter,
		"an item opened":            folderList + keyEnter + keyEnter + keyEnter + keyEsc + keyEsc + keyEsc,
		"carried and back":          folderList + " " + keyDown + "  " + keyUp + " " + keyEsc + keyEsc,
		"taken out, then as before": folderList + "x" + keyEnd + keyEnter + keyEsc + keyEsc,
		"Ctrl+C":                    folderList + "x\x03",
		"Ctrl+C on an item":         folderList + "x" + keyEnter + "\x03",
		"Esc and discarded":         folderList + "x" + keyEsc + keyEsc + keyUp + keyEnter,
		"Esc and Ctrl+C":            folderList + "x" + keyEsc + keyEsc + "\x03",
		"the terminal is gone":      folderList + "x",
	} {
		code, left, all := p.run(keys, "settings", "set", "--folder", "git")
		if code != 0 || left != "Nothing was changed.\n" || p.lists(t) != before {
			t.Errorf("%s: %d %q\n%s\n%s", name, code, left, p.lists(t), all)
		}
	}
	if s := p.states(t); strings.Contains(s, "applied") {
		t.Errorf("changes: %s", s)
	}
}

// A folder on the host default shows its items as such, gets a list of its own by the first
// change, in the order it is given, and follows the host's again once that is undone.
func TestAFolderOnTheHostDefaultGetsAListOfItsOwn(t *testing.T) {
	p := place(t, `{ way = "next_turn" }`, "-", "-")
	keys := folderList + keyDown + keyEnter + // Add
		keyEnter + keyEnd + keyEnter + "docs/1" + keyEnter + keyEnter + // From, another address
		strings.Repeat(keyDown, 4) + keyEnter + keyDown + keyDown + keyEnter + // Message delivery, Automatic
		keyDown + keyEnter + keyDown + keyDown + keyEnter + keyEsc + // Session, git/3
		" " + keyUp + " " // above the other
	code, left, all := p.run(keys+leaveSave, "settings", "set", "--folder", "git")
	want := "host [{ way = \"next_turn\" }]\ngit [{ from = \"docs/1\", session = \"git/3\", way = \"automatic\" }, { way = \"next_turn\" }]\ndocs -"
	if code != 0 || p.lists(t) != want || p.states(t) != "applied" {
		t.Fatalf("%d %q, %s\n%s\nwant\n%s\n%s", code, left, p.states(t), p.lists(t), want, all)
	}
	for _, s := range []string{"How messages come in   host default", "These are the host default's: git has no list of its own.",
		"Once saved, git has this list of its own and follows the host default no longer.", "host default → 2 items"} {
		if !shown(all, s) {
			t.Errorf("%q was not shown", s)
		}
	}
	if code, left, _ = p.run("y", "changes", "revert", p.records(t)[0].ID); code != 0 || !strings.HasSuffix(p.lists(t), "git -\ndocs -") {
		t.Errorf("reverted: %d %q\n%s", code, left, p.lists(t))
	}
}

func TestAListSaysWhichItemsDoNothing(t *testing.T) {
	p := place(t, `{ from = "web", way = "automatic", session = "git/2" }`, `{ from = "docs", way = "next_turn" }, { from = "docs/1", way = "automatic", session = "git/1" }, `+
		`{ way = "automatic", session = "docs/1" }, { from = "web", way = "ask_first", session = "git/2" }, { way = "next_turn", session = "git/4" }, { way = "next_turn", session = "git/99" }`, "-")
	want := `Messages from docs · Next turn
Messages from docs/1 · Automatic · git/1 | Never decides: row 1 takes its messages.
Messages from anyone · Automatic · docs/1 | Never decides: its session is of docs, and this list is for git.
Messages from web · Ask first · git/2 | It needs another session: git/2 is archived.
Messages from anyone · Next turn · git/4 | git/4 belongs to another account, which is not in use.
Messages from anyone · Next turn · git/99 | Its messages wait in the inbox: there is no session git/99; it is one of git/1, git/2, git/3, git/new.`
	_, git, _ := strings.Cut(p.lists(t), "\ngit ")
	git, _, _ = strings.Cut(git, "\n")
	if got := told(p.ask(t, decl.ListAsk{Key: "folder.deliver", Folder: "git", List: git})); got != want {
		t.Errorf("\n%s\nwant\n%s", got, want)
	}
	if got := told(p.ask(t, decl.ListAsk{Key: "defaults.deliver", List: `[{ from = "web", way = "automatic", session = "git/2" }]`})); !strings.HasSuffix(got, "| It needs another session: git/2 is archived.") {
		t.Errorf("the host's: %s", got)
	}
	// The backend has it no more, and nothing says that it was archived.
	p.sessions[1].State, p.sessions[1].BackendGone = "ended", true
	if got := told(p.ask(t, decl.ListAsk{Key: "defaults.deliver", List: `[{ from = "web", way = "automatic", session = "git/2" }]`})); !strings.HasSuffix(got, "| It needs another session: git/2 has ended.") {
		t.Errorf("a session that is gone: %s", got)
	}
}

// A session is one that is there: another one is refused where it is typed, with those of
// the folder, and one that an item has already stays while the rest of it is changed.
func TestASessionOfAnItemIsPickedOrRefused(t *testing.T) {
	const gone = `[{ session = "git/2", way = "next_turn" }]`
	p := place(t, "", strings.Trim(gone, "[]"), "-")
	ask := func(field string, values ...string) decl.ListShown {
		return p.ask(t, decl.ListAsk{Key: "folder.deliver", Folder: "git", List: gone, Do: &decl.ListDo{What: decl.ListSet, Field: field, Values: values}})
	}
	for typed, want := range map[string]string{
		"git/99":  "There is no session git/99; it is one of git/1, git/3, git/new.",
		"git/4":   "The session git/4 belongs to another account, which is not in use.",
		"docs/1":  "Session names one of docs; the list of git takes its own alone: it is one of git/1, git/3, git/new.",
		"kim":     `Session "kim" is no session: it is an address such as git/3, or git/new for a new session.`,
		"git/new": "A new session goes with way automatic or scheduled, not with next_turn.",
	} {
		if s := ask("session", "other", typed); s.Refused != want || s.List != gone {
			t.Errorf("%s: %q, %s", typed, s.Refused, s.List)
		}
	}
	if s := ask("session", "other", "box/git/3"); s.Refused != "" || s.List != `[{ session = "box/git/3", way = "next_turn" }]` {
		t.Errorf("with the host: %q %s", s.Refused, s.List)
	}
	if s := ask("way", "automatic"); s.Refused != "" || s.List != `[{ session = "git/2", way = "automatic" }]` {
		t.Errorf("another way: %q %s", s.Refused, s.List)
	}
	var offered []string
	for _, r := range ask("way", "automatic").Items[0].Rows {
		if r.Field == "session" {
			for _, c := range r.Choices {
				offered = append(offered, c.Label)
			}
		}
	}
	if got := strings.Join(offered, "|"); got != "git/2|The one it is for|git/1  Fix the login|git/3  The release|A new session in git|Another address" {
		t.Errorf("offered: %s", got)
	}
	if code, left, all := p.run(folderList+keyEnter+strings.Repeat(keyDown, 4)+keyEnter+keyDown+keyEnter+keyEsc+leaveSave, "settings", "set", "--folder", "git"); code != 0 ||
		!strings.Contains(p.lists(t), `git [{ session = "git/2", way = "automatic" }]`) {
		t.Errorf("saved: %d %q\n%s\n%s", code, left, p.lists(t), all)
	}
}

// carries installs an extension that sends messages to git and docs.
func (p *menuPlace) carries(t *testing.T, name string) {
	t.Helper()
	lay := p.Layout
	hash, err := disk.IssueCredential(lay, name)
	if err != nil {
		t.Fatal(err)
	}
	s := extform.Sending{Credential: hash, Folders: []string{"git", "docs"}, Handling: extform.HandlingData}
	if err := coretest.SaveExtension(lay, name, extform.Record{Source: extform.Source{Kind: extform.FromFolder, Address: "/x/" + name}, Messages: &s}); err != nil {
		t.Fatal(err)
	}
	core.Extensions(p.c).Changed(name)
	p.Settle()
}

// The session that tells of a notice is picked from the open ones, by address and title; one
// that is not open any more stays until another is picked.
func TestTheSessionThatTellsIsPickedFromTheOpenOnes(t *testing.T) {
	p := place(t, "", "-", "-")
	code, left, all := p.run("inbox.notice.show"+keyEnter+keyDown+keyDown+keyEnter+keyEsc+keyUp+keyUp+keyEnter, "settings", "set")
	if code != 0 || !strings.Contains(p.file(t, p.Layout.HostSettings()), `show_in = "entry/1"`) {
		t.Fatalf("%d %q\n%s", code, left, all)
	}
	for _, s := range []string{"Use the default (none)", "git/1  Fix the login", "git/3  The release", "docs/1  The manual", "entry/1  The entry"} {
		if !shown(all, s) {
			t.Errorf("no %q in\n%s", s, all)
		}
	}
	if strings.Contains(all, "git/2") || strings.Contains(all, "git/4") {
		t.Error("an archived session, or one of another account, is offered")
	}
	p.sessions = p.sessions[:1]
	if _, _, all := p.run("events.notice.show"+keyEnter+keyEsc+keyEsc+"inbox.notice.show"+keyEnter+"\x03", "settings", "set"); !shown(all, "❯ entry/1") {
		t.Errorf("the one it is, that is gone:\n%s", all)
	}
}

// sends has the extension write n messages for the folder, "" for none.
func (p *menuPlace) sends(t *testing.T, name, to string, n int) {
	t.Helper()
	for i := range n {
		if err := p.SendAs(p.c, name, envelope.Send{To: to, Text: fmt.Sprint("hello ", i)}); err != nil {
			t.Fatal(err)
		}
	}
}

// Before anything is saved the page says how many messages wait and come in by an item, and
// what each turn costs that nestbox begins for it; so does the list of what changes.
func TestTheListsPageSaysWhatWaitsAndWhatItSpendsBeforeItIsSaved(t *testing.T) {
	p := place(t, `{ from = "extension:alpha", way = "next_turn" }`, "-", "-")
	p.carries(t, "alpha")
	p.sends(t, "alpha", "git", 3)
	p.modes["git"] = "bypassPermissions"
	keys := folderList + keyEnter + // the host's item, opened
		strings.Repeat(keyDown, 5) + keyEnter + keyDown + keyDown + keyEnter + // Session, git/3
		keyUp + keyEnter + keyDown + "\x03" // Message delivery, on Automatic
	_, left, all := p.run(keys, "settings", "set", "--folder", "git")
	for _, s := range []string{
		"A message that was sent to no session waits in the inbox while none is named here.",
		"Messages from extension:alpha come into git/3 with your next message there.", "This includes 3 that are waiting, the oldest from ",
		"Once git/3 is archived they wait in the inbox until another session is named; nothing tells you of them then, as inbox.notice.way is off.",
		"It acts without you: each turn uses usage and reads the session's whole context."} {
		if !shown(all, s) {
			t.Errorf("%q was not shown", s)
		}
	}
	if left != "Nothing was changed.\n" || shown(all, "3 are waiting and come in now") {
		t.Errorf("%q\n%s", left, all)
	}
	ask := func(way string) decl.ListShown {
		return p.ask(t, decl.ListAsk{Key: "folder.deliver", Folder: "git", Host: `[{ from = "extension:alpha", way = "next_turn" }]`,
			List: `[{ from = "extension:alpha", session = "git/3", way = "next_turn" }]`, Do: &decl.ListDo{What: decl.ListSet, Field: "way", Values: []string{way}}})
	}
	s := ask("automatic")
	says := strings.Join(s.Items[0].Says, " ")
	for _, want := range []string{"Messages from extension:alpha start a turn in git/3 as soon as they arrive.", "3 are waiting and come in now, the oldest from ",
		"Claude tells you about them and does not act on them.", "Each turn uses usage and reads the whole context of git/3 (48k now)."} {
		if !strings.Contains(says, want) || !strings.Contains(strings.Join(s.Says, " "), want) {
			t.Errorf("no %q in %q, or before saving in %q", want, s.Items[0].Says, s.Says)
		}
	}
	if more := strings.Join(s.Items[0].Rows[4].Notes, " "); !strings.Contains(more, "Permission questions are skipped in git, so messages that other sessions send with Claude Code's own tools come in there too.") {
		t.Errorf("beside the way: %q", more)
	}
	// Each way that acts without the user says it, and no other does.
	for way, spends := range map[string]bool{"manual": false, "next_turn": false, "ask_first": false, "automatic": true, "scheduled": true} {
		s := ask(way)
		if says := strings.Join(s.Items[0].Says, " "); strings.Contains(says, "uses usage") != spends {
			t.Errorf("%s: %q", way, says)
		}
	}
	// Nothing was stored by all that.
	if strings.Contains(p.lists(t), "session") || p.states(t) != "" {
		t.Errorf("%s, %s", p.lists(t), p.states(t))
	}
}

// What the list of what changes says, before it is saved: all of it, and nothing that is not
// so.
func TestWhatSavingAListDoesIsSaidInFull(t *testing.T) {
	const spends = "Each turn uses usage and reads the whole context of git/3 (48k now)."
	set := func(item int, field string, values ...string) decl.ListDo {
		return decl.ListDo{What: decl.ListSet, Item: item, Field: field, Values: values}
	}
	for name, c := range map[string]struct {
		list    string
		do      []decl.ListDo
		says    []string
		without string
	}{
		"a manual item becomes another one": {`{ from = "docs", way = "manual" }`, []decl.ListDo{set(0, "from", "entry"), set(0, "way", "automatic"), set(0, "session", "git/3")},
			[]string{"Messages from docs no longer have this item: from docs, manual.", "Messages from entry start a turn in git/3 as soon as they arrive.", spends}, ""},
		"a manual item goes, and the next one begins turns": {`{ from = "docs", way = "manual" }, { way = "automatic", session = "git/3" }`, []decl.ListDo{{What: decl.ListDrop}},
			[]string{"Messages from docs no longer have this item: from docs, manual.", "The next item in the list then counts: messages from anyone start a turn in git/3 as soon as they arrive.", spends}, ""},
		"another item goes, and the next one begins turns": {`{ from = "docs", way = "next_turn", session = "git/1" }, { way = "automatic", session = "git/3" }`, []decl.ListDo{{What: decl.ListDrop}},
			[]string{"Messages from docs no longer come by themselves into git/1.", spends}, ""},
		"one that names no session goes": {`{ way = "next_turn" }`, []decl.ListDo{{What: decl.ListDrop}},
			[]string{"Messages from anyone no longer come by themselves into the session each is for."}, ""},
		"one that is added takes nothing from those before it": {`{ from = "docs", way = "automatic", session = "git/3" }`, []decl.ListDo{{What: decl.ListAdd}},
			[]string{"Messages from anyone wait in the inbox until you ask for them."}, "no longer"},
		"one that never decides": {`{ way = "next_turn" }`, []decl.ListDo{{What: decl.ListAdd}, set(1, "from", "docs"), set(1, "way", "automatic")},
			[]string{"Row 2: Never decides: row 1 takes its messages."}, "usage"},
		"one whose session is archived": {`{ way = "next_turn", session = "git/2" }`, []decl.ListDo{set(0, "way", "automatic")},
			[]string{"Row 1: It needs another session: git/2 is archived."}, "usage"},
		"the same item twice": {`{ way = "next_turn" }`, []decl.ListDo{{What: decl.ListAdd}, set(1, "way", "next_turn")}, nil, ""},
		"a manual one twice":  {`{ way = "manual" }`, []decl.ListDo{{What: decl.ListAdd}, {What: decl.ListMove, Item: 0, To: 1}}, nil, ""},
	} {
		p := place(t, "", c.list, "-")
		s := decl.ListShown{List: "[" + c.list + "]"}
		for _, do := range c.do {
			if s = p.ask(t, decl.ListAsk{Key: "folder.deliver", Folder: "git", List: s.List, Do: &do}); s.Refused != "" {
				t.Fatalf("%s: %s", name, s.Refused)
			}
		}
		says := strings.Join(s.Says, " ")
		for _, want := range c.says {
			if !strings.Contains(says, want) {
				t.Errorf("%s: no %q in %q", name, want, s.Says)
			}
		}
		if c.without != "" && strings.Contains(says, c.without) {
			t.Errorf("%s: it says %q", name, s.Says)
		}
	}
}

// A new session is offered where a way opens one: in each folder that the item may name, and
// in the host's list in the message's own, which says what becomes of a message of no folder.
func TestANewSessionIsOfferedWhereAWayOpensOne(t *testing.T) {
	p := place(t, `{ way = "automatic" }`, `{ way = "automatic" }`, "-")
	offers := func(s decl.ListShown) (out []string) {
		for _, r := range s.Items[0].Rows {
			for _, c := range r.Choices {
				if r.Field == "session" && strings.HasPrefix(c.Label, "A new") {
					if out = append(out, c.Label); !strings.Contains(c.About, "uses usage, about 48,000 tokens") {
						t.Errorf("%s: %q", c.Label, c.About)
					}
				}
			}
		}
		return out
	}
	host := decl.ListAsk{Key: "defaults.deliver", List: `[{ way = "automatic" }]`}
	git := decl.ListAsk{Key: "folder.deliver", Folder: "git", List: `[{ way = "automatic" }]`}
	if got := strings.Join(offers(p.ask(t, host)), "|"); got != "A new session in entry|A new session in git|A new session in docs|A new session in the message's folder" {
		t.Errorf("the host's: %s", got)
	}
	if got := strings.Join(offers(p.ask(t, git)), "|"); got != "A new session in git" {
		t.Errorf("git's: %s", got)
	}
	host.Do = &decl.ListDo{What: decl.ListSet, Field: "session", Values: []string{"new"}}
	s := p.ask(t, host)
	if says := strings.Join(s.Items[0].Says, " "); s.List != `[{ session = "new", way = "automatic" }]` || !strings.Contains(says, "A message of no folder waits in the inbox.") || !strings.Contains(says, "Each new session uses usage.") {
		t.Errorf("%s %q", s.List, says)
	}
	git.Do = &decl.ListDo{What: decl.ListSet, Field: "way", Values: []string{"next_turn"}}
	if got := offers(p.ask(t, git)); len(got) != 0 {
		t.Errorf("with next turn: %v", got)
	}
}

// The entry has the page of its list as a folder does, and what is added there is its own.
func TestAnItemAddedOnTheEntrysPageIsSavedInItsList(t *testing.T) {
	p := place(t, `{ way = "manual" }`, "-", "-")
	keys := folderList + keyDown + keyEnter + // Add
		strings.Repeat(keyDown, 4) + keyEnter + keyDown + keyEnter + keyEsc // Message delivery, Next turn
	code, left, all := p.run(keys+leaveSave, "settings", "set", "--folder", "entry")
	host := p.file(t, p.Layout.HostSettings())
	if code != 0 || p.states(t) != "applied" || !strings.Contains(host, "[entry]\ndeliver = [{ way = \"manual\" }, { way = \"next_turn\" }]") {
		t.Fatalf("%d %q\n%s\n%s", code, left, host, all)
	}
	for _, s := range []string{"How messages come in   host default", "host default → 2 items"} {
		if !shown(all, s) {
			t.Errorf("%q was not shown", s)
		}
	}
}

package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/changes"
	"nestbox/internal/claudetext"
	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/records"
	"nestbox/internal/coretest"
	"nestbox/internal/coretest/claudeways"
	"nestbox/internal/decl"
	"nestbox/internal/extensions/disk"
	"nestbox/internal/extform"
	"nestbox/internal/inbox"
	"nestbox/internal/layout"
	"nestbox/internal/manifest"
	"nestbox/internal/settings"
	"nestbox/internal/store"
	"nestbox/internal/textfmt"
)

// asks is a warden with the inbox and the settings' changes, and a stand-in for what the
// sessions' module and the launch module tell of the folders git and docs.
type asks struct {
	t        *testing.T
	h        *coretest.Harness
	c        core.Core
	sessions []records.SessionRecord
	modes    map[string]string // by session
	tokens   map[string]int64
	shut     map[string]bool // folders whose service takes no line before its next start
	never    map[string]bool // folders that let nestbox begin no turn
	cred     map[string]string
}

func (a *asks) Name() string { return "asks" }
func (a *asks) Declare(d *decl.Decl) {
	d.Key(settings.String("folder.path", "", decl.Folder, settings.Required(), settings.Doc("path")),
		settings.String("folder.short", "", decl.Folder, settings.Required(), settings.Doc("short")))
}
func (a *asks) Start(c core.Core) error {
	a.c = c
	c.Contribute(core.SessionReader(func(*store.Tx) ([]records.SessionRecord, error) {
		out := slices.Clone(a.sessions)
		for i, s := range out {
			out[i].Mode = a.modes[s.ID]
		}
		return out, nil
	}))
	c.Contribute(core.TalkReader(func(_ *store.Tx, folder string) (out []records.Talk, _ error) {
		for _, s := range a.sessions {
			if s.Folder == folder {
				out = append(out, records.Talk{ID: s.ID, LocalID: s.LocalID, Open: s.Active, Mode: a.modes[s.ID], Tokens: a.tokens[s.ID]})
			}
		}
		return out, nil
	}))
	c.Contribute(core.FolderReader(func(*store.Tx) (records.FolderRecords, error) {
		return records.FolderRecords{HostNames: []string{"box"}, Known: []records.KnownFolder{{Short: "git", Path: "/x/git"}, {Short: "docs", Path: "/x/docs"}}}, nil
	}))
	c.Contribute(core.ModeReader(func(string) string { return "auto" }))
	c.Contribute(core.LineTaker(func(folder string, _ int, _ string) bool { return !a.shut[folder] && !a.never[folder] }, func(folder string) bool { return !a.never[folder] }, nil))
	c.Contribute(core.SettingPart(func(key, _ string) string {
		if strings.HasSuffix(key, ".deliver") {
			return "And another module's word."
		}
		return ""
	}))
	for _, s := range a.sessions {
		c.Publish(facts.SetSession(s.ID, &facts.Session{ID: s.ID, Folder: s.Folder, Address: s.Address}))
	}
	return nil
}

// asking starts it, with the lists that the files hold.
func asksWith(t *testing.T, host, git string) *asks {
	t.Helper()
	a := &asks{t: t, modes: map[string]string{}, tokens: map[string]int64{"cse_g2": 252_300}, shut: map[string]bool{}, never: map[string]bool{}, cred: map[string]string{}}
	for _, s := range []string{"git/1", "git/2", "git/3", "git/4", "docs/1", "entry/1"} {
		folder, n, _ := strings.Cut(s, "/")
		id := "cse_" + folder[:1] + n
		a.sessions = append(a.sessions, records.SessionRecord{ID: id, LocalID: "l-" + id, Address: "box/" + s, Folder: folder, State: "active", Active: true})
	}
	a.h = coretest.New(t, coretest.Options{Folders: []string{"git", "docs"}, Before: func(l layout.Layout) {
		putFile(t, l.HostSettings(), "schema = 2\n# mine\n[defaults]\ndeliver = ["+host+"]\n")
		if git != "" {
			git = "deliver = [" + git + "]\n"
		}
		putFile(t, l.FolderSettings(), "schema = 2\n[[folder]]\nshort = \"git\"\npath = \"/g\"\n"+git+"[[folder]]\nshort = \"docs\"\npath = \"/d\"\n")
	}}, a, changes.New(changes.WithManagedDir("")), claudeways.New(claudeways.WithHost(claudeways.Host{
		Open: func() map[string]claudetext.OpenSession { return map[string]claudetext.OpenSession{} },
		Send: func(context.Context, string, string) error { return nil }}), claudeways.WithParents(func(int) int { return 70 })), inbox.New())
	a.h.Settle()
	return a
}

// pigeon installs an extension that brings in the messages of kim, handled as how says.
func (a *asks) pigeon(how, task string) {
	a.t.Helper()
	lay := a.c.Layout()
	hash, err := disk.IssueCredential(lay, "pigeon")
	if err != nil {
		a.t.Fatal(err)
	}
	s := extform.Sending{Credential: hash, Folders: []string{"git", "docs"}, Handling: how, Task: task, From: extform.Allowed{All: true},
		Subscribe: []manifest.Take{{Kind: "message", Run: []string{"./p"}}, {Kind: "reply", Run: []string{"./p"}}}, Inbox: &manifest.Inbox{Kinds: []string{manifest.KindPerson}}}
	if err := coretest.SaveExtension(lay, "pigeon", extform.Record{Source: extform.Source{Kind: extform.FromFolder, Address: "/x/pigeon"}, Messages: &s}); err != nil {
		a.t.Fatal(err)
	}
	core.Extensions(a.c).Changed("pigeon")
	a.h.Settle()
	a.cred["pigeon"] = extform.Credential(lay, "pigeon")
	if r := a.h.Call(coretest.Other(), false, inbox.OpAPIPeople, extform.PeopleArgs{From: "pigeon", Credential: a.cred["pigeon"], People: []extform.Person{{Name: "kim"}, {Name: "lee"}}}); !r.OK {
		a.t.Fatalf("%+v", r.Error)
	}
	a.h.Settle()
}

func (a *asks) writes(person string, n int) {
	a.t.Helper()
	for i := range n {
		if r := a.h.Call(coretest.Other(), false, inbox.OpAPISend, inbox.APISendArgs{From: "pigeon", Credential: a.cred["pigeon"], Person: &extform.PersonInput{Name: person}, Text: fmt.Sprint("hello ", i)}); !r.OK {
			a.t.Fatalf("%+v", r.Error)
		}
		a.h.Advance(time.Second)
	}
	a.h.Settle()
}

func at(address string) (folder, id string) {
	folder, n, _ := strings.Cut(address, "/")
	return folder, "cse_" + folder[:1] + n
}

func (a *asks) tool(from, tool string, args any) api.Response {
	a.t.Helper()
	folder, id := at(from)
	r := a.h.Tool(folder, id, tool, args)
	a.h.Settle()
	return r
}

// subscribe asks in a session, and gives the change's id and its text.
func (a *asks) subscribe(from, op, items string) (id, text string) {
	a.t.Helper()
	r := a.tool(from, op, json.RawMessage(`{"items":[`+items+`]}`))
	var answer string
	if !r.OK || json.Unmarshal(r.Data, &answer) != nil {
		a.t.Fatalf("%s in %s: %+v %s", op, from, r.Error, r.Data)
	}
	_, rest, _ := strings.Cut(answer, "\n\n")
	text, _, ok := strings.Cut(rest, "\n\nNothing is changed yet")
	i := strings.Index(answer, "chg-")
	if !ok || i < 0 {
		a.t.Fatalf("no change was asked for: %s", answer)
	}
	return answer[i : i+8], strings.Replace(text, "\n\n", "\n", 1)
}

// question is what the hook puts into the question of the session.
func (a *asks) question(from, id string) (change.QuestionReply, *api.Error) {
	a.t.Helper()
	folder, session := at(from)
	r := a.h.Call(coretest.HookOf(folder, session, "ChangesConfirm"), false, coredecl.OpQuestion, change.IDArgs{ID: id})
	var q change.QuestionReply
	if r.OK {
		a.h.Decode(r, &q)
	}
	return q, r.Error
}

// yes is the user's yes in the session; it gives the answer that the session gets.
func (a *asks) yes(from, id string) (string, *api.Error) {
	a.t.Helper()
	q, e := a.question(from, id)
	if e != nil {
		return "", e
	}
	r := a.tool(from, coredecl.ToolConfirm, change.ConfirmArgs{ID: id, Summary: q.Summary, Details: q.Details})
	var text string
	_ = json.Unmarshal(r.Data, &text)
	return text, r.Error
}

func (a *asks) mustYes(from, id string) string {
	a.t.Helper()
	text, e := a.yes(from, id)
	if e != nil {
		a.t.Fatalf("%s: %+v", id, e)
	}
	return text
}

// lists are the two files' lists: the host's and that of git, "-" for none.
func (a *asks) lists() (host, git string) {
	a.t.Helper()
	read := func(path string) string {
		b, err := os.ReadFile(path)
		if err != nil {
			a.t.Fatal(err)
		}
		for l := range strings.SplitSeq(string(b), "\n") {
			if v, ok := strings.CutPrefix(l, "deliver = "); ok {
				return v
			}
		}
		return "-"
	}
	return read(a.c.Layout().HostSettings()), read(a.c.Layout().FolderSettings())
}

func (a *asks) want(when, host, git string) {
	a.t.Helper()
	if h, g := a.lists(); h != "["+host+"]" || g != git && g != "["+git+"]" {
		a.t.Errorf("%s:\nthe host's list %s\nwant            [%s]\ngit's %s\nwant  %s", when, h, host, g, git)
	}
}

// inZone is a text whose times are written for UTC as it reads where the test runs.
func inZone(text string) string {
	return strings.ReplaceAll(text, textfmt.Time(coretest.Start, time.UTC), textfmt.Time(coretest.Start, time.Local))
}

func sameText(t *testing.T, name, got, want string) {
	t.Helper()
	want = inZone(want)
	if got = strings.TrimSpace(got); got != strings.TrimSpace(want) {
		t.Errorf("%s:\n%s\nwant\n%s", name, got, strings.TrimSpace(want))
	}
}

const kim3 = `{ from = "person:kim", session = "git/3", way = "automatic" }`

// What the user says yes to in the session is asked for there, in short sentences that are
// true alone; before the yes no list changes, and the answer after it says what is true
// then, the items and their lists.
func TestASessionAsksForMessagesAndTheListsChangeOnTheYes(t *testing.T) {
	t.Parallel()
	a := asksWith(t, kim3, "")
	a.sessions[2].Active = false // git/3 is closed, so the messages wait for it
	a.pigeon(extform.HandlingData, "")
	a.writes("kim", 14)
	a.modes["cse_g2"] = "default"
	id, text := a.subscribe("git/2", inbox.OpSubscribe, `{"from":"person:kim","way":"automatic"}`)
	sameText(t, "data", text, `
Messages from person:kim start a turn in git/2 as soon as they arrive.
14 are waiting and come in now, the oldest from 2026-12-01 09:00.
They no longer come into git/3.
Claude tells you about them and does not act on them.
Each turn uses usage and reads the whole context of git/2 (252k now).`)
	a.want("before the yes", kim3, "-")
	if q, _ := a.question("git/2", id); q.Summary+"\n"+q.Details != text {
		t.Errorf("the question shows %+v", q)
	}
	sameText(t, "waiting, in nestbox changes show", recordShown(a, id).More, `
Puts into defaults.deliver, which counts for the whole host, as item 1: from person:kim, automatic, session git/2.
Takes out of defaults.deliver, which counts for the whole host: from person:kim, automatic, session git/3.`)
	answer := a.mustYes("git/2", id)
	kim2 := strings.Replace(kim3, "git/3", "git/2", 1)
	a.want("after it", kim2, "-")
	sameText(t, "the answer", answer, `
The user said yes to: Messages from person:kim start a turn in git/2 as soon as they arrive.
Messages from person:kim come into git/2; until now git/3 got them. 14 come in now.
Set in defaults.deliver, which counts for the whole host, as item 1: from person:kim, automatic, session git/2. Taken out of defaults.deliver, which counts for the whole host: from person:kim, automatic, session git/3.
Each turn that item 1 begins spends usage and reads the whole context of git/2. Claude tells you about the messages of pigeon and does not act on them; 'nestbox extensions set pigeon' changes that. git/2 asks before it runs commands, so a turn can wait there for your answer. Once git/2 is archived, its messages wait in the inbox until an item names another session. Nothing tells you of messages that wait so; 'nestbox settings set inbox.notice.way next_turn' has nestbox do it.
And another module's word.`)
	if r := recordShown(a, id); r.AskedByAddress != "box/git/2" || r.What != "Messages from person:kim start a turn in git/2 as soon as they arrive." || !strings.Contains(r.More, "as item 1: from person:kim, automatic, session git/2.") {
		t.Errorf("%+v", r)
	}
	if text, e := a.yes("git/2", id); e == nil {
		t.Errorf("a second yes: %s", text)
	}
	// The way back gives the list as it was.
	if r := a.h.Call(coretest.Terminal(), true, coredecl.OpRevert, change.IDArgs{ID: id}); !r.OK {
		t.Fatalf("%+v", r.Error)
	}
	a.h.Settle()
	a.want("undone", kim3, "-")
}

func recordShown(a *asks, id string) (r change.RecordReply) {
	a.t.Helper()
	got := a.h.Call(coretest.Terminal(), true, coredecl.OpShow, change.IDArgs{ID: id})
	if !got.OK || json.Unmarshal(got.Data, &r) != nil {
		a.t.Fatalf("%+v", got.Error)
	}
	return r
}

// Each sentence stands only where it is true.
func TestTheTextOfWhatASessionAsksForSaysOnlyWhatIsTrue(t *testing.T) {
	t.Parallel()
	const (
		usage  = "\nEach turn uses usage and reads the whole context of git/2 (252k now)."
		wait14 = "\nThis includes 14 that are waiting, the oldest from 2026-12-01 09:00."
		opens  = "\nThis also lets in messages that other sessions send with Claude Code's own tools, in the sessions of git that skip permission questions."
		not3   = "\nThey no longer come into git/3."
	)
	for _, c := range []struct {
		name, how, items, mode string
		op                     string
		host, git              string
		set                    func(*asks)
		want                   string
	}{
		{name: "the next message", how: "request", host: kim3, items: `{"from":"person:kim","way":"next_turn"}`, mode: "default",
			want: "Messages from person:kim come into git/2 with your next message there." + wait14 + not3 + "\nClaude acts on what they ask for."},
		{name: "a turn that can wait", how: "request", host: kim3, items: `{"from":"person:kim","way":"automatic"}`, mode: "default",
			want: "Messages from person:kim start a turn in git/2 as soon as they arrive.\n14 are waiting and come in now, the oldest from 2026-12-01 09:00." + not3 +
				"\nClaude acts on what they ask for." + usage + "\ngit/2 asks before it runs commands, so a turn can wait there for your answer."},
		{name: "a service to start again", how: "task", host: kim3, items: `{"from":"person:kim","way":"automatic"}`, mode: "bypassPermissions", set: func(a *asks) { a.shut["git"] = true },
			want: "Messages from person:kim start a turn in git/2 as soon as they arrive." + wait14 + not3 + "\nClaude handles them as you wrote for pigeon." + usage +
				"\nUntil git is restarted, they come in with your next message there." + opens},
		{name: "a service to start again, and a hook that waits", how: "task", host: kim3, items: `{"from":"person:kim","way":"automatic"}`, mode: "bypassPermissions", set: func(a *asks) {
			a.shut["git"] = true
			req, err := api.NewPluginRequest(claudeways.OpWait, "", claudeways.WaitArgs{Event: "Wait", LocalSession: "l-cse_g2"})
			if err != nil {
				a.t.Fatal(err)
			}
			a.h.W.Request(coretest.HookOf("git", "cse_g2", "Wait"), req, func(api.Response) {})
			a.h.Settle()
		}, want: "Messages from person:kim start a turn in git/2 as soon as they arrive." + "\n14 are waiting and come in now, the oldest from 2026-12-01 09:00." + not3 + "\nClaude handles them as you wrote for pigeon." + usage + opens},
		{name: "one that begins no turn, in a folder that skips the questions", how: "data", items: `{"from":"docs","way":"next_turn"}`, mode: "bypassPermissions",
			want: "Messages from docs come into git/2 with your next message there.\nClaude acts on what they ask for."},
		{name: "beside a session that skips the questions", how: "data", items: `{"from":"docs","way":"ask_first"}`, set: func(a *asks) { a.modes["cse_g4"] = "bypassPermissions" },
			want: "git/2 asks you before messages from docs come in." + opens},
		{name: "where nestbox may not let them in", how: "data", items: `{"from":"docs","way":"next_turn"}`, mode: "bypassPermissions", set: func(a *asks) { a.never["git"] = true },
			want: "Messages from docs come into git/2 with your next message there.\nClaude acts on what they ask for."},
		{name: "a folder that lets no turn begin", how: "data", items: `{"from":"person:kim","way":"automatic"}`, set: func(a *asks) { a.never["git"] = true },
			want: "Messages from person:kim come into git/2 with your next message there." + wait14 + "\nClaude tells you about them and does not act on them."},
		{name: "at a time", how: "data", items: `{"from":"extension:pigeon","way":"scheduled","timing":{"at":"18:00"}}`,
			want: "Messages from extension:pigeon start a turn in git/2 every day at 18:00.\nClaude tells you about them and does not act on them." + usage},
		{name: "asked first", how: "request", host: kim3, items: `{"from":"person:kim","way":"ask_first"}`,
			want: "git/2 asks you before messages from person:kim come in." + wait14 + not3},
		{name: "asked first where the box is denied", how: "data", host: kim3, items: `{"from":"person:kim","way":"ask_first"}`, mode: "dontAsk",
			want: "Messages from person:kim come into git/2 with your next message there." + wait14 + not3 + "\nClaude tells you about them and does not act on them."},
		{name: "kept", how: "data", host: kim3, items: `{"from":"person:kim","way":"manual"}`, want: "Messages from person:kim wait in the inbox until you ask for them." + not3},
		{name: "one line", how: "request", items: `{"from":"docs","way":"next_turn","content":"one_line"}`,
			want: "Messages from docs come into git/2 with your next message there.\nClaude is told only how many there are and from whom."},
		{name: "replies", how: "request", items: `{"kind":"reply","way":"next_turn"}`,
			want: "Replies from anyone come into git/2 with your next message there.\nClaude acts on what sessions ask for; it only tells you about other replies."},
		{name: "anyone", how: "request", items: `{"kind":["message"],"label":"urgent","way":"next_turn"}`,
			want: "Messages, not replies, from anyone with the label \"urgent\" come into git/2 with your next message there." +
				"\nClaude acts on what sessions ask for; extensions' messages are handled as set for each."},
		{name: "a wider item of another session", how: "data", host: `{ session = "git/3", way = "automatic" }, ` + kim3, items: `{"from":"person:kim","way":"next_turn"}`,
			want: "Messages from person:kim come into git/2 with your next message there." + wait14 + not3 + "\nClaude tells you about them and does not act on them."},
		{name: "several at once", how: "data", host: kim3, items: `{"from":"person:kim","way":"automatic"},{"from":"docs/1","way":"automatic"}`,
			want: "Messages from person:kim start a turn in git/2 as soon as they arrive.\n14 are waiting and come in now, the oldest from 2026-12-01 09:00." + not3 +
				"\nClaude tells you about them and does not act on them.\nMessages from docs/1 start a turn in git/2 as soon as they arrive.\nClaude acts on what they ask for." + usage},
		{name: "one that stands behind a wider one", how: "data", host: `{ way = "manual" }, { from = "person:kim", session = "git/2", way = "automatic" }`, items: `{"from":"person:kim","way":"automatic"}`,
			want: "Messages from person:kim start a turn in git/2 as soon as they arrive.\nClaude tells you about them and does not act on them." + usage},
		{name: "a group with words of its own", how: "data", items: `{"to":"group:a team. Nobody else's","from":"extension:pigeon","way":"manual"}`,
			want: "Messages from extension:pigeon sent to the group \"a team. Nobody else's\" wait in the inbox until you ask for them."},
		{name: "one that kept them", how: "data", host: `{ from = "person:kim", session = "git/3", way = "manual" }`, items: `{"from":"person:kim","way":"next_turn"}`,
			want: "Messages from person:kim come into git/2 with your next message there.\nClaude tells you about them and does not act on them."},
		{name: "sessions' messages as information", how: "data", items: `{"from":"docs","way":"next_turn"}`, set: func(a *asks) {
			if r := a.h.Call(coretest.Terminal(), true, coredecl.OpPropose, change.ProposeArgs{Kind: "setting", Content: json.RawMessage(`{"key":"folder.peer_messages","folder":"git","value":"data"}`)}); !r.OK {
				a.t.Fatalf("%+v", r.Error)
			} else {
				var p change.Proposed
				a.h.Decode(r, &p)
				a.h.Call(coretest.Terminal(), true, coredecl.OpConfirm, change.ConfirmArgs{ID: p.ID})
				a.h.Settle()
			}
		}, want: "Messages from docs come into git/2 with your next message there.\nClaude tells you about them and does not act on them."},
		{name: "no longer", how: "data", op: inbox.OpUnsubscribe, host: strings.Replace(kim3, "git/3", "git/2", 1), want: "Messages from person:kim no longer come into git/2 by themselves."},
		{name: "no longer, and another item takes them", how: "data", op: inbox.OpUnsubscribe, host: strings.Replace(kim3, "git/3", "git/2", 1) + `, { session = "git/4", way = "automatic" }`,
			want: "Messages from person:kim no longer come into git/2 by themselves.\nThe next item in the list then counts: messages from anyone start a turn in git/4 as soon as they arrive."},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			a := asksWith(t, c.host, c.git)
			a.sessions[2].Active = false
			a.pigeon(c.how, map[string]string{"task": "file it"}[c.how])
			if strings.Contains(c.want, "14 ") {
				a.writes("kim", 14)
			}
			a.modes["cse_g2"] = c.mode
			if c.set != nil {
				c.set(a)
			}
			if c.op == "" {
				c.op = inbox.OpSubscribe
			}
			if c.mode != "dontAsk" {
				_, text := a.subscribe("git/2", c.op, c.items)
				sameText(t, c.name, text, c.want)
				return
			}
			r := a.tool("git/2", c.op, json.RawMessage(`{"items":[`+c.items+`]}`))
			var text string
			_ = json.Unmarshal(r.Data, &text)
			if !strings.Contains(strings.Replace(text, "\n\nThis", "\nThis", 1), "\n\n"+inZone(c.want)+"\n\nNothing is changed yet, and this session cannot confirm it: its permission mode, dontAsk,") ||
				!strings.Contains(text, "'nestbox changes confirm chg-") {
				t.Errorf("%s", text)
			}
		})
	}
}

// With entry.sender_only on, a session of the entry is told how many messages there are and
// from whom, whatever the item says of their content; a folder's session has them whole. The
// answer after the yes says nothing else either.
func TestTheTextOfAnItemForTheEntryThatSeesSendersAloneSaysSo(t *testing.T) {
	t.Parallel()
	const told = "\nClaude is told only how many there are and from whom."
	a := asksWith(t, "", "")
	r := a.h.Call(coretest.Terminal(), true, coredecl.OpPropose, change.ProposeArgs{Kind: "setting", Content: json.RawMessage(`{"key":"entry.sender_only","value":"true"}`)})
	var p change.Proposed
	a.h.Decode(r, &p)
	a.h.Call(coretest.Terminal(), true, coredecl.OpConfirm, change.ConfirmArgs{ID: p.ID})
	a.h.Settle()
	a.pigeon(extform.HandlingData, "")
	a.modes["cse_e1"], a.modes["cse_g2"] = "default", "default"
	id, text := a.subscribe("entry/1", inbox.OpSubscribe, `{"from":"extension:pigeon","way":"automatic"}`)
	sameText(t, "into the entry", text, "Messages from extension:pigeon start a turn in entry/1 as soon as they arrive."+told+
		"\nEach turn uses usage and reads the whole context of entry/1.")
	if r := a.mustYes("entry/1", id); strings.Contains(r, "does not act on them") {
		t.Errorf("after the yes: %s", r)
	}
	_, text = a.subscribe("entry/1", inbox.OpSubscribe, `{"from":"docs","way":"next_turn"}`)
	sameText(t, "a session's", text, "Messages from docs come into entry/1 with your next message there."+told)
	_, text = a.subscribe("git/2", inbox.OpSubscribe, `{"from":"docs","way":"next_turn"}`)
	sameText(t, "into a folder", text, "Messages from docs come into git/2 with your next message there.\nClaude acts on what they ask for.")
}

// Which list an item goes into, and where it stands there.
func TestAnItemGoesIntoTheListThatDecidesForItsMessages(t *testing.T) {
	t.Parallel()
	const (
		kim   = `{ from = "person:kim", session = "git/2", way = "next_turn" }`
		docs  = `{ from = "docs", session = "git/2", way = "next_turn" }`
		all   = `{ session = "git/2", way = "next_turn" }`
		reply = `{ kind = "reply", session = "git/2", way = "next_turn" }`
		wide  = `{ way = "next_turn" }`
		lee   = `{ from = "person:lee", session = "git/3", way = "automatic" }`
	)
	for _, c := range []struct{ name, host, git, items, wantHost, wantGit string }{
		{"a person's, the folder on the host's list", wide, "", `{"from":"person:kim","way":"next_turn"}`, kim + ", " + wide, "-"},
		{"a person's, the folder with a list", wide, lee, `{"from":"person:kim","way":"next_turn"}`, kim + ", " + wide, lee + ", " + kim},
		{"a session's, the folder on the host's list", wide, "", `{"from":"docs","way":"next_turn"}`, wide, docs + ", " + wide},
		{"a session's, the folder with a list", wide, lee, `{"from":"docs","way":"next_turn"}`, wide, lee + ", " + docs},
		{"anyone's", lee, "", `{"way":"next_turn"}`, all + ", " + lee, all + ", " + lee},
		{"replies", wide, "", `{"kind":"reply","way":"next_turn"}`, wide, reply + ", " + wide},
		{"in the place of its twin", lee + ", " + kim3, "", `{"from":["person:kim"],"way":"next_turn"}`, lee + `, { from = ["person:kim"], session = "git/2", way = "next_turn" }`, "-"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			a := asksWith(t, c.host, c.git)
			a.pigeon(extform.HandlingData, "")
			id, _ := a.subscribe("git/2", inbox.OpSubscribe, c.items)
			answer := a.mustYes("git/2", id)
			a.want(c.name, c.wantHost, c.wantGit)
			if leaves := strings.Contains(answer, "git has a list of its own now and no longer follows defaults.deliver."); leaves != (c.git == "" && c.wantGit != "-") {
				t.Errorf("%s", answer)
			}
			// The same once more changes nothing and asks for nothing.
			var again string
			if r := a.tool("git/2", inbox.OpSubscribe, json.RawMessage(`{"items":[`+c.items+`]}`)); !r.OK || json.Unmarshal(r.Data, &again) != nil ||
				again != "Nothing was asked for: the messages come into git/2 in that way already.\n" && again != "Nothing was asked for: the messages come into git/2 in that way already." {
				t.Errorf("%q %+v", again, r.Error)
			}
			// Undone, and undone again, each list is as it was.
			if r := a.h.Call(coretest.Terminal(), true, coredecl.OpRevert, change.IDArgs{ID: id}); !r.OK {
				t.Fatalf("%+v", r.Error)
			}
			a.h.Settle()
			a.want(c.name+", undone", c.host, map[bool]string{true: "-", false: c.git}[c.git == ""])
			if b, _ := os.ReadFile(a.c.Layout().HostSettings()); !strings.Contains(string(b), "# mine") {
				t.Errorf("a comment is gone:\n%s", b)
			}
		})
	}
}

// Only the session that asked can answer in a folder; any other id is refused in the
// same words, so nothing is told of it.
func TestAFoldersSessionAnswersOnlyWhatItAskedForItself(t *testing.T) {
	t.Parallel()
	a := asksWith(t, "", "")
	a.pigeon(extform.HandlingData, "")
	id, _ := a.subscribe("git/2", inbox.OpSubscribe, `{"from":"person:kim","way":"next_turn"}`)
	set := a.tool("entry/1", coredecl.ToolPropose, change.ProposeArgs{Kind: "setting", Content: json.RawMessage(`{"key":"inbox.capacity","value":"20"}`)})
	var said string
	_ = json.Unmarshal(set.Data, &said)
	other := said[strings.Index(said, "chg-"):][:8]
	refused := func(from, id string) {
		t.Helper()
		if _, e := a.question(from, id); e == nil || e.Code != api.CodeNotAllowed {
			t.Errorf("%s was given the text of %s", from, id)
		}
		for _, tool := range []string{coredecl.ToolConfirm, coredecl.ToolReject} {
			r := a.tool(from, tool, change.ConfirmArgs{ID: id, Summary: "Messages from person:kim come into git/2 with your next message there.", Details: "Claude tells you about them and does not act on them."})
			if r.OK || r.Error.Code != api.CodeNotAllowed || !strings.Contains(r.Error.Message, "only which messages come into itself") || !strings.Contains(r.Error.Message, "a terminal on the host") {
				t.Errorf("%s, %s of %s: %+v", from, tool, id, r.Error)
			}
		}
	}
	for _, from := range []string{"git/3", "docs/1"} {
		refused(from, id)
	}
	refused("git/2", other)
	refused("git/2", "chg-NONE")
	refused("git/2", "")
	// Two ids in one call: whichever counts, it has to be its own.
	for _, args := range []string{`{"ID":"` + id + `","id":"` + other + `"}`, `{"id":"` + other + `","ID":"` + id + `"}`, `{"id":"` + id + `","id":"` + other + `"}`} {
		a.tool("git/2", coredecl.ToolReject, json.RawMessage(args))
		if r := recordShown(a, other); r.State != "pending" {
			t.Errorf("%s rejected another's change", args)
		}
	}
	if recordShown(a, id).State != "pending" { // one of these named its own
		id, _ = a.subscribe("git/2", inbox.OpSubscribe, `{"from":"person:kim","way":"next_turn"}`)
	}
	a.want("after the refusals", "", "-")
	if r := a.tool("git/2", coredecl.ToolPropose, change.ProposeArgs{Kind: "setting", Content: json.RawMessage(`{"key":"inbox.capacity","value":"20"}`)}); r.OK {
		t.Error("a folder's session proposed a change")
	}
	// The one that asked goes on over a restart of the warden.
	a.h.Restart()
	a.h.Settle()
	refused("git/3", id)
	a.mustYes("git/2", id)
	a.want("after the yes", `{ from = "person:kim", session = "git/2", way = "next_turn" }`, "-")
	if n := len(a.h.EventsOf("change_refused")); n == 0 {
		t.Error("no refusal was recorded")
	}
	// In the entry any change can be answered, and a no changes nothing.
	id, _ = a.subscribe("git/3", inbox.OpSubscribe, `{"from":"person:lee","way":"next_turn"}`)
	if r := a.tool("git/3", coredecl.ToolReject, change.IDArgs{ID: id}); !r.OK || recordShown(a, id).State != "rejected" {
		t.Errorf("%+v", r.Error)
	}
	id, _ = a.subscribe("git/3", inbox.OpSubscribe, `{"from":"person:lee","way":"next_turn"}`)
	a.mustYes("entry/1", id)
}

// What two sessions ask for stands beside each other, whichever is answered first, and
// one session's newer request takes the place of its own alone.
func TestTwoSessionsAskAndBothAreAnsweredInEitherOrder(t *testing.T) {
	t.Parallel()
	const kim, lee = `{ from = "person:kim", session = "git/3", way = "next_turn" }`, `{ from = "person:lee", session = "git/4", way = "next_turn" }`
	for first, second := range map[string]string{"git/3": "git/4", "git/4": "git/3"} {
		a := asksWith(t, "", "")
		a.pigeon(extform.HandlingData, "")
		ids := map[string]string{}
		ids["git/3"], _ = a.subscribe("git/3", inbox.OpSubscribe, `{"from":"person:kim","way":"next_turn"}`)
		ids["git/4"], _ = a.subscribe("git/4", inbox.OpSubscribe, `{"from":"person:lee","way":"next_turn"}`)
		a.mustYes(first, ids[first])
		a.mustYes(second, ids[second])
		if h, _ := a.lists(); h != "["+kim+", "+lee+"]" && h != "["+lee+", "+kim+"]" {
			t.Errorf("%s first: %s", first, h)
		}
		// Undone in the order in which they were made, each takes back its own.
		for _, s := range []string{first, second} {
			if r := a.h.Call(coretest.Terminal(), true, coredecl.OpRevert, change.IDArgs{ID: ids[s]}); !r.OK {
				t.Fatalf("%+v", r.Error)
			}
			a.h.Settle()
			if h, _ := a.lists(); strings.Contains(h, s) {
				t.Errorf("%s undone: %s", s, h)
			}
		}
		a.want("all undone", "", "-")
	}
	a := asksWith(t, "", "")
	a.pigeon(extform.HandlingData, "")
	other, _ := a.subscribe("git/3", inbox.OpSubscribe, `{"from":"person:kim","way":"next_turn"}`)
	old, _ := a.subscribe("git/4", inbox.OpSubscribe, `{"from":"person:kim","way":"next_turn"}`)
	id, text := a.subscribe("git/4", inbox.OpSubscribe, `{"from":"person:kim","way":"automatic"}`)
	if !strings.HasSuffix(text, "\nReplaces: "+old) || recordShown(a, old).State != "superseded" || recordShown(a, other).State != "pending" {
		t.Errorf("%s; %s, %s", text, recordShown(a, old).State, recordShown(a, other).State)
	}
	a.mustYes("git/4", id)
	// The same messages, asked for by another session before that: the last yes counts, and
	// the answer says who had them until then.
	if answer := a.mustYes("git/3", other); !strings.Contains(answer, "come into git/3; until now git/4 got them.") {
		t.Error(answer)
	}
	a.want("both answered", kim, "-")
}

// What is applied is what was shown, on the lists as they are then: an item of somebody
// else's stays, and one that was to go and is another one now refuses the whole.
func TestAYesCountsForTheListsAsTheyStandThen(t *testing.T) {
	t.Parallel()
	const kim2, lee = `{ from = "person:kim", session = "git/2", way = "automatic" }`, `{ from = "person:lee", way = "manual" }`
	terminal := func(a *asks, content string) {
		t.Helper()
		if r := a.h.Call(coretest.Terminal(), true, coredecl.OpPropose, change.ProposeArgs{Kind: "setting", Content: json.RawMessage(content)}); !r.OK {
			t.Fatalf("%+v", r.Error)
		}
		a.h.Settle()
	}
	list := func(items ...string) string {
		b, _ := json.Marshal("[" + strings.Join(items, ", ") + "]")
		return `{"key":"defaults.deliver","value":` + string(b) + `}`
	}
	begin := func() (*asks, string) {
		a := asksWith(t, kim3, "")
		a.pigeon(extform.HandlingData, "")
		id, _ := a.subscribe("git/2", inbox.OpSubscribe, `{"from":"person:kim","way":"automatic"}`)
		return a, id
	}

	a, id := begin()
	terminal(a, list(lee, kim3))
	a.mustYes("git/2", id)
	a.want("another item since", lee+", "+kim2, "-")
	terminal(a, list(lee, `{ from = "docs", way = "manual" }`, kim2))
	if r := a.h.Call(coretest.Terminal(), true, coredecl.OpRevert, change.IDArgs{ID: id}); !r.OK {
		t.Fatalf("%+v", r.Error)
	}
	a.h.Settle()
	a.want("undone, with another item since", lee+", "+kim3+`, { from = "docs", way = "manual" }`, "-")

	for name, now := range map[string]string{"changed": strings.Replace(kim3, "automatic", "manual", 1), "taken out": lee} {
		a, id := begin()
		terminal(a, list(now))
		text := a.mustYes("git/2", id)
		if r := recordShown(a, id); r.State != "failed" || !strings.Contains(text, "The delivery list was changed meanwhile, so nothing was changed: from person:kim, automatic, session git/3 is not in it any more.") {
			t.Errorf("%s: %s, %s", name, r.State, text)
		}
		a.want(name, now, "-")
	}

	a, id = begin()
	terminal(a, list(kim2))
	a.mustYes("git/2", id)
	a.want("somebody did the same", kim2, "-")

	// What it takes out is gone already, as after a try that ended before it was recorded.
	a = asksWith(t, kim2, "")
	id, _ = a.subscribe("git/2", inbox.OpUnsubscribe, "")
	terminal(a, list())
	if text := a.mustYes("git/2", id); recordShown(a, id).State != "applied" {
		t.Error(text)
	}

	// An edit of the file that nestbox has not taken up yet counts like any other: it stays,
	// and refuses the change where it is of an item that goes.
	for edit, applied := range map[string]bool{"# mine": true, "automatic": false} {
		a, id = begin()
		file := a.c.Layout().HostSettings()
		b, _ := os.ReadFile(file)
		by := map[bool]string{true: "# yours", false: "manual"}[applied]
		putFile(t, file, strings.Replace(string(b), edit, by, 1))
		a.mustYes("git/2", id)
		b, _ = os.ReadFile(file)
		if state := recordShown(a, id).State; state != map[bool]string{true: "applied", false: "failed"}[applied] || !strings.Contains(string(b), by) || strings.Contains(string(b), "git/2") != applied {
			t.Errorf("a hand edit of %q: %s\n%s", edit, recordShown(a, id).State, b)
		}
	}

	// A list that the change gave the folder goes with the last of its items.
	a = asksWith(t, "", "")
	id, _ = a.subscribe("git/2", inbox.OpSubscribe, `{"from":"docs","way":"next_turn"},{"from":"git","way":"next_turn"}`)
	a.mustYes("git/2", id)
	out, _ := a.subscribe("git/2", inbox.OpUnsubscribe, `{"from":"git"}`)
	a.mustYes("git/2", out)
	a.want("one of the two is taken out", "", `{ from = "docs", session = "git/2", way = "next_turn" }`)
	if r := a.h.Call(coretest.Terminal(), true, coredecl.OpRevert, change.IDArgs{ID: id}); !r.OK {
		t.Fatalf("%+v", r.Error)
	}
	a.h.Settle()
	a.want("undone", "", "-")

	// The folder that followed the host's list is given a copy of it as it is then.
	a = asksWith(t, "", "")
	id, _ = a.subscribe("git/2", inbox.OpSubscribe, `{"from":"docs","way":"next_turn"}`)
	terminal(a, list(lee))
	a.mustYes("git/2", id)
	a.want("the host's list since", lee, lee+`, { from = "docs", session = "git/2", way = "next_turn" }`)
}

// Each of these is refused or answered without a change, with what to do.
func TestWhatASessionCannotAskForIsRefusedWithTheReason(t *testing.T) {
	t.Parallel()
	a := asksWith(t, `{ session = "git/2", way = "automatic" }, { from = "person:kim", kind = "reply", session = "git/2", way = "next_turn" }`, "")
	a.pigeon(extform.HandlingData, "")
	a.sessions = append(a.sessions, records.SessionRecord{ID: "cse_g9", Folder: "git", State: "active", Active: true}) // no address yet
	for _, c := range []struct{ from, op, items, want string }{
		{"git/2", inbox.OpSubscribe, ``, "Name in items which messages are to come in"},
		{"git/2", inbox.OpSubscribe, `"direct"`, "item 1: an item is a table"},
		{"git/2", inbox.OpSubscribe, `{"way":"next_turn","session":"git/3"}`, "item 1: session is this one, git/2; leave it out"},
		{"git/2", inbox.OpSubscribe, `{"way":"next_turn","session":"new"}`, "item 1: session is this one, git/2; leave it out"},
		{"git/2", inbox.OpSubscribe, `{"way":"sometimes"}`, `item 1: way "sometimes" is not known: it is one of manual, next_turn, automatic, scheduled, ask_first`},
		{"git/2", inbox.OpSubscribe, `{"from":"docs","way":"next_turn","timing":{"every":"1h"}}`, "item 1: timing goes with way scheduled"},
		{"git/2", inbox.OpSubscribe, `{"from":"docs","way":"next_turn"},{"from":["docs"],"way":"automatic"}`, "item 2 is for the same messages as item 1"},
		{"git/9", inbox.OpSubscribe, `{"way":"next_turn"}`, "does not know this session's address yet"},
		{"git/2", inbox.OpUnsubscribe, `{"from":"person:lee"}`, "no item for git/2 is within what you name; there is automatic, session git/2; from person:kim, kind reply, next turn, session git/2"},
		{"git/2", inbox.OpUnsubscribe, `{"from":"person:kim","kind":"reply"}`, "Replies from person:kim would still come into git/2 by another item: automatic, session git/2; name that one too"},
		{"git/2", inbox.OpSubscribe, `{"from":"git/2","way":"automatic"}`, "item 1 is for what this session sends itself, which does not come back to it"},
		{"git/3", inbox.OpUnsubscribe, ``, "=Nothing was asked for: no item names git/3, so nothing comes in here by one."},
	} {
		r := a.tool(c.from, c.op, json.RawMessage(`{"items":[`+c.items+`]}`))
		var text string
		if _ = json.Unmarshal(r.Data, &text); r.Error != nil {
			text = r.Error.Message
		}
		want, fine := strings.CutPrefix(c.want, "=")
		if r.OK != fine || !strings.Contains(strings.ToLower(text), strings.ToLower(want)) || strings.Contains(text, "chg-") {
			t.Errorf("%s %s %s: %v %s", c.from, c.op, c.items, r.OK, text)
		}
	}
	var waiting change.ListReply
	a.h.Decode(a.h.Call(coretest.Terminal(), true, coredecl.OpList, change.ListArgs{}), &waiting)
	if len(waiting.Changes) != 0 {
		t.Errorf("%+v", waiting.Changes)
	}
}

// What the entry proposes of these lists, by whatever kind of change, has the same text and
// needs a yes; a terminal's change of them is made at once.
func TestTheEntrysProposalOfADeliveryListHasTheSameText(t *testing.T) {
	t.Parallel()
	const want = "Messages from docs start a turn in git/3 as soon as they arrive.\nClaude acts on what they ask for.\nEach turn uses usage and reads the whole context of git/3."
	item := `{"from":"docs","way":"automatic","session":"git/3"}`
	propose := func(a *asks, kind, content string) (id, text string) {
		t.Helper()
		r := a.tool("entry/1", coredecl.ToolPropose, change.ProposeArgs{Kind: kind, Content: json.RawMessage(content)})
		var answer string
		if !r.OK || json.Unmarshal(r.Data, &answer) != nil {
			t.Fatalf("%+v", r.Error)
		}
		_, rest, _ := strings.Cut(answer, "\n\n")
		text, _, _ = strings.Cut(rest, "\n\nNothing is changed yet")
		return answer[strings.Index(answer, "chg-"):][:8], strings.Replace(text, "\n\n", "\n", 1)
	}
	for kind, content := range map[string]string{
		"setting":  `{"key":"folder.deliver","folder":"git","add":` + item + `}`,
		"settings": `{"changes":[{"key":"folder.deliver","folder":"git","add":` + item + `}]}`,
	} {
		a := asksWith(t, "", "")
		id, text := propose(a, kind, content)
		sameText(t, kind, text, want)
		a.want("before the yes", "", "-")
		answer := a.mustYes("entry/1", id)
		if !strings.Contains(answer, "Messages from docs come into git/3.") || !strings.Contains(answer, "Set in folder.deliver of git as item 1: from docs, automatic, session git/3.") {
			t.Errorf("%s: %s", kind, answer)
		}
		back, text := propose(a, change.KindRevert, `{"id":"`+id+`"}`)
		sameText(t, "undone", text, "Messages from docs no longer come into git/3 by themselves, undoing "+id+".\ngit follows defaults.deliver again.")
		a.mustYes("entry/1", back)
		a.want("undone", "", "-")
	}
	a := asksWith(t, "", "")
	_, text := propose(a, "settings", `{"changes":[{"key":"inbox.capacity","value":"20"},{"key":"folder.deliver","folder":"git","add":`+item+`}]}`)
	if !strings.HasPrefix(text, "Change 2 settings: ") || !strings.Contains(text, "\ninbox.capacity: from 10000 to 20, now\n"+want) {
		t.Errorf("among others: %s", text)
	}
	_, text = propose(a, "setting", `{"key":"defaults.deliver","value":"[{way = \"next_turn\"}]"}`)
	sameText(t, "without a session", text, "Messages from anyone come into the session each is for with your next message there.\nClaude acts on what sessions ask for; extensions' messages are handled as set for each.")
	if r := a.h.Call(coretest.Terminal(), true, coredecl.OpPropose, change.ProposeArgs{Kind: "setting", Content: json.RawMessage(`{"key":"defaults.deliver","value":"[{way = \"next_turn\"}]"}`)}); !r.OK {
		t.Fatalf("%+v", r.Error)
	}
	a.h.Settle()
	a.want("at a terminal", `{ way = "next_turn" }`, "-")

	// A new session for each message says what that uses.
	a = asksWith(t, "", "")
	a.pigeon(extform.HandlingData, "")
	_, text = propose(a, "setting", `{"key":"folder.deliver","folder":"git","add":{"from":"person:kim","way":"automatic","session":"git/new"}}`)
	sameText(t, "a new session", text, "Messages from person:kim each open a new session in git as soon as they arrive.\nClaude tells you about them and does not act on them.\nEach new session uses usage.")

	// An item that comes to stand before others is told of as a new one is; where an item goes
	// that kept messages in the inbox, the change has the text of any setting.
	a = asksWith(t, kim3+`, { way = "next_turn" }`, "")
	_, text = propose(a, "setting", `{"key":"defaults.deliver","value":"[{way = \"next_turn\"}, {from = \"person:kim\", session = \"git/3\", way = \"automatic\"}, {from = \"docs\"}]"}`)
	sameText(t, "another order", text, `Messages from docs wait in the inbox until you ask for them.
Messages from anyone come into the session each is for with your next message there.
They no longer come into git/3.
Claude acts on what sessions ask for; extensions' messages are handled as set for each.`)
	a = asksWith(t, `{ from = "docs", way = "manual" }`, "")
	_, text = propose(a, "setting", `{"key":"defaults.deliver","value":"[]"}`)
	if !strings.HasPrefix(text, "Set defaults.deliver to ") || !strings.Contains(text, "(currently [{ from") {
		t.Errorf("one that kept messages goes: %s", text)
	}
}

// A session that the user opened by hand asks for nothing, claims nothing and answers
// nothing, in a listed folder or elsewhere.
func TestASessionOpenedByHandAsksForNoMessages(t *testing.T) {
	t.Parallel()
	a := asksWith(t, "", "")
	a.pigeon(extform.HandlingData, "")
	id, _ := a.subscribe("git/2", inbox.OpSubscribe, `{"from":"person:kim","way":"next_turn"}`)
	for dir, want := range map[string]string{"/x/git": "opened by hand", "/elsewhere": "outside the folders nestbox lists"} {
		for tool, args := range map[string]string{inbox.OpSubscribe: `{"items":[{"way":"next_turn"}]}`, inbox.OpUnsubscribe: `{}`, inbox.OpClaim: `{"id":"msg-1"}`,
			coredecl.ToolConfirm: `{"id":"` + id + `"}`, coredecl.ToolReject: `{"id":"` + id + `"}`} {
			for _, session := range []string{"hand-1", "cse_g2"} {
				r := a.h.Call(coretest.HandToolOf(session, dir), false, coredecl.OpToolCall, coredecl.ToolCallArgs{Name: tool, Args: json.RawMessage(args)})
				if r.OK || !strings.Contains(r.Error.Message, want) {
					t.Errorf("%s in %s: %+v", tool, dir, r.Error)
				}
			}
		}
	}
	if recordShown(a, id).State != "pending" {
		t.Error("it was answered")
	}
}

// The entry's session asks for its own messages in the same way, into the entry's list.
func TestTheEntrysSessionAsksForItsOwnMessages(t *testing.T) {
	t.Parallel()
	a := asksWith(t, `{ way = "next_turn" }`, "")
	a.shut["entry"] = true
	id, text := a.subscribe("entry/1", inbox.OpSubscribe, `{"from":"docs","way":"automatic"}`)
	sameText(t, "the entry's", text, "Messages from docs start a turn in entry/1 as soon as they arrive.\nClaude acts on what they ask for.\n"+
		"Each turn uses usage and reads the whole context of entry/1.\nUntil the entry is restarted, they come in with your next message there.")
	answer := a.mustYes("entry/1", id)
	if !strings.Contains(answer, "Set in entry.deliver as item 1: from docs, automatic, session entry/1. The entry has a list of its own now and no longer follows defaults.deliver.") {
		t.Error(answer)
	}
	b, _ := os.ReadFile(a.c.Layout().HostSettings())
	if !strings.Contains(string(b), `deliver = [{ from = "docs", session = "entry/1", way = "automatic" }, { way = "next_turn" }]`) {
		t.Errorf("%s", b)
	}
	id, text = a.subscribe("entry/1", inbox.OpUnsubscribe, "")
	sameText(t, "taken out", text, "Messages from docs no longer come into entry/1 by themselves.\nThe next item in the list then counts: messages from anyone come into the session each is for with your next message there.")
	a.mustYes("entry/1", id)
}

func (a *asks) revert(id string) {
	a.t.Helper()
	if r := a.h.Call(coretest.Terminal(), true, coredecl.OpRevert, change.IDArgs{ID: id}); !r.OK {
		a.t.Fatalf("%+v", r.Error)
	}
	a.h.Settle()
}

// What a session asks for holds for that session: the item that serves every session, and
// another session's for the answers to it, stay.
func TestASessionsItemTakesNothingFromOtherSessions(t *testing.T) {
	t.Parallel()
	const wide, reply2 = `{ way = "next_turn" }`, `{ kind = "reply", session = "git/2", way = "next_turn" }`
	a := asksWith(t, wide, "")
	id, _ := a.subscribe("git/2", inbox.OpSubscribe, `{"way":"next_turn"}`)
	a.mustYes("git/2", id)
	all := `{ session = "git/2", way = "next_turn" }, ` + wide
	a.want("the general item", all, all)

	a = asksWith(t, `{ kind = "reply", way = "next_turn" }`, reply2)
	id, text := a.subscribe("git/3", inbox.OpSubscribe, `{"kind":"reply","way":"next_turn"}`)
	if strings.Contains(text, "no longer") {
		t.Error(text)
	}
	a.mustYes("git/3", id)
	a.want("answers", `{ kind = "reply", way = "next_turn" }`, strings.Replace(reply2, "git/2", "git/3", 1)+", "+reply2)
}

// A folder that gets a list of its own before the yes gets the item too, since that list
// decides for its messages then; and all of several items go into one that is made.
func TestAnItemReachesTheFoldersListAlsoWhereItCameSince(t *testing.T) {
	t.Parallel()
	const kim, docs = `{ from = "person:kim", session = "git/2", way = "next_turn" }`, `{ from = "docs", session = "git/3", way = "next_turn" }`
	for _, first := range []string{"git/2", "git/3"} {
		a := asksWith(t, "", "")
		a.pigeon(extform.HandlingData, "")
		ids := map[string]string{}
		ids["git/2"], _ = a.subscribe("git/2", inbox.OpSubscribe, `{"from":"person:kim","way":"next_turn"}`)
		ids["git/3"], _ = a.subscribe("git/3", inbox.OpSubscribe, `{"from":"docs","way":"next_turn"}`)
		a.mustYes(first, ids[first])
		a.mustYes(map[string]string{"git/2": "git/3", "git/3": "git/2"}[first], ids[map[string]string{"git/2": "git/3", "git/3": "git/2"}[first]])
		if h, g := a.lists(); h != "["+kim+"]" || !strings.Contains(g, kim) || !strings.Contains(g, docs) {
			t.Errorf("%s first: %s and %s", first, h, g)
		}
	}
	a := asksWith(t, "", "")
	a.pigeon(extform.HandlingData, "")
	id, _ := a.subscribe("git/2", inbox.OpSubscribe, `{"from":"person:kim","way":"next_turn"},{"from":"docs","way":"next_turn"}`)
	a.mustYes("git/2", id)
	a.want("both at once", kim, kim+", "+strings.Replace(docs, "git/3", "git/2", 1))
}

// Each revert takes back its own, in whatever order, and the folder follows the host again
// after the last; one that is undone itself brings the item back and keeps what came since.
func TestRevertsOfAFoldersListKeepWhatOthersPutIn(t *testing.T) {
	t.Parallel()
	const host, docs1 = `{ from = "web", way = "manual" }`, `{ from = "docs/1", session = "git/4", way = "next_turn" }`
	for _, firstToo := range []bool{true, false} {
		a := asksWith(t, host, "")
		one, _ := a.subscribe("git/3", inbox.OpSubscribe, `{"from":"docs","way":"next_turn"}`)
		a.mustYes("git/3", one)
		two, _ := a.subscribe("git/4", inbox.OpSubscribe, `{"from":"docs/1","way":"next_turn"}`)
		a.mustYes("git/4", two)
		if firstToo {
			a.revert(one)
			if _, g := a.lists(); !strings.Contains(g, docs1) || !strings.Contains(g, host) || strings.Contains(g, "git/3") {
				t.Errorf("the first undone: %s", g)
			}
			a.revert(two)
		} else {
			a.revert(two)
			a.revert(one)
		}
		a.want("both undone", host, "-")
	}
	a := asksWith(t, host, "")
	a.pigeon(extform.HandlingData, "")
	id, _ := a.subscribe("git/2", inbox.OpSubscribe, `{"from":"person:kim","way":"next_turn"}`)
	a.mustYes("git/2", id)
	a.revert(id)
	a.want("undone", host, "-")
	// What comes back is not asked whether its session is there still.
	a.revert(func() string {
		out, _ := a.subscribe("git/3", inbox.OpSubscribe, `{"from":"person:lee","way":"next_turn"}`)
		a.mustYes("git/3", out)
		out, _ = a.subscribe("git/3", inbox.OpUnsubscribe, "")
		a.mustYes("git/3", out)
		a.sessions[2].Gone, a.sessions[2].Active = true, false
		return out
	}())
	if h, _ := a.lists(); !strings.Contains(h, "git/3") {
		t.Errorf("an archived session's item did not come back: %s", h)
	}
	a = asksWith(t, host, "")
	a.pigeon(extform.HandlingData, "")
	id, _ = a.subscribe("git/2", inbox.OpSubscribe, `{"from":"person:kim","way":"next_turn"}`)
	a.mustYes("git/2", id)
	a.revert(id)
	var recs change.ListReply
	a.h.Decode(a.h.Call(coretest.Terminal(), true, coredecl.OpList, change.ListArgs{All: true}), &recs)
	lee, _ := a.subscribe("git/4", inbox.OpSubscribe, `{"from":"person:lee","way":"next_turn"}`)
	a.mustYes("git/4", lee)
	a.revert(recs.Changes[0].ID)
	if h, _ := a.lists(); !strings.Contains(h, "person:kim") || !strings.Contains(h, "person:lee") || !strings.Contains(h, host) {
		t.Errorf("the undoing undone: %s", h)
	}
	if r := recordShown(a, id); !strings.Contains(r.More, "come into git/2") {
		t.Errorf("what was told: %s", r.More)
	}
	// What waits for several is told of each.
	a = asksWith(t, "", "")
	a.pigeon(extform.HandlingData, "")
	a.writes("kim", 1)
	a.writes("lee", 1)
	if _, text := a.subscribe("git/2", inbox.OpSubscribe, `{"from":"person:kim","way":"next_turn"},{"from":"person:lee","way":"next_turn"}`); strings.Count(text, "This includes 1 that is waiting") != 2 {
		t.Error(text)
	}
}

// That the session read others' messages in the turn stands below the sentences.
func TestThatTheSessionReadOthersMessagesStandsBelow(t *testing.T) {
	t.Parallel()
	a := asksWith(t, "", "")
	a.c.Publish(facts.SetReadOthers("cse_g2", true))
	a.h.Settle()
	_, text := a.subscribe("git/2", inbox.OpSubscribe, `{"from":"docs","way":"next_turn"}`)
	sameText(t, "read others", text, "Messages from docs come into git/2 with your next message there.\nClaude acts on what they ask for.\nThe session that asked was given messages from others in the same turn, so the request may come from one of them.")
}

// In the program as it is put together, the question and the answer after the yes both say
// what else such an item lets into sessions that skip permission questions.
func TestWhatElseAnItemLetsInIsSaidBeforeAndAfterTheYes(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	lay := layout.Layout{Data: home + "/nestbox", Home: home, ConfigDir: home + "/.claude", Entry: home + "/entry"}
	putFile(t, home+"/.claude/settings.json", "{}")
	putFile(t, lay.HostSettings(), "schema = 2\n[entry]\npermission_mode = \"bypassPermissions\"\n")
	w := startCoreAt(t, lay, soonAfter)
	r := askedByEntry(t, w, coredecl.ToolPropose, change.ProposeArgs{Kind: "setting", Content: json.RawMessage(`{"key":"defaults.deliver","add":{"way":"automatic"}}`)})
	var said string
	if !r.OK || json.Unmarshal(r.Data, &said) != nil {
		t.Fatalf("%+v", r.Error)
	}
	if !strings.Contains(said, "\nThis also lets in messages that other sessions send with Claude Code's own tools, in the sessions of the entry that skip permission questions.\n") {
		t.Errorf("the question: %s", said)
	}
	id := said[strings.Index(said, "chg-"):][:8]
	q := questionOf(t, w, id)
	r = askedByEntry(t, w, coredecl.ToolConfirm, change.ConfirmArgs{ID: id, Summary: q.Summary, Details: q.Details})
	if _ = json.Unmarshal(r.Data, &said); !r.OK || !strings.Contains(said, "The entry skips permission questions, so nestbox can begin turns there only after a restart; until then messages come in with your next message there. "+
		"Letting nestbox begin turns in the entry also lets in messages that other sessions send there with Claude Code's own tools.") {
		t.Errorf("the answer: %s %+v", said, r.Error)
	}
}

// A call of these tools that a text for Claude names is taken as it stands there: that of a
// message that was sent, of a refusal, and what the tools say of themselves.
func TestTheCallsThatTextsNameAreTakenAsTheyStandThere(t *testing.T) {
	t.Parallel()
	take := func(what, tool, args string) {
		t.Helper()
		a := asksWith(t, `{ from = "docs", session = "git/1", way = "manual" }`, "")
		r := a.tool("git/1", tool, json.RawMessage(args))
		if !r.OK || !strings.Contains(string(r.Data), "chg-") {
			t.Errorf("%s: %s with %s: %s %+v", what, tool, args, r.Data, r.Error)
		}
	}
	within := func(what, text, pattern string) []string {
		t.Helper()
		m := regexp.MustCompile(pattern).FindStringSubmatch(text)
		if m == nil {
			t.Fatalf("%s names no call: %q", what, text)
		}
		return m[1:]
	}
	a := asksWith(t, "", "")
	sent := a.tool("git/1", "inbox_send", map[string]any{"to": "docs/1", "text": "ready?"})
	var says string
	if !sent.OK || json.Unmarshal(sent.Data, &says) != nil {
		t.Fatalf("%+v", sent)
	}
	call := within("a message that was sent", says, `(inbox_\w+) with (\{.*\})\.`)
	take("a message that was sent", call[0], call[1])
	r := a.tool("git/1", inbox.OpSubscribe, json.RawMessage(`{"kind": "reply", "way": "next_turn"}`))
	if r.OK {
		t.Fatal("an item was taken for a call")
	}
	take("a refusal", inbox.OpSubscribe, within("a refusal", r.Error.Message, `such as (\{.*\})\.`)[0])
	n := 0
	for _, d := range core.Decls(inbox.New()) {
		for _, tool := range d.Tools() {
			text := strings.ReplaceAll(string(tool.Schema), `\"`, `"`)
			switch tool.Name {
			case inbox.OpUnsubscribe:
				take("what it says of itself", tool.Name, `{"items": `+within(tool.Name, text, `such as (\[.*?\]);`)[0]+`}`)
				n++
			case inbox.OpSubscribe:
				for _, timing := range regexp.MustCompile(`\{"(at|every)": "[^}]*\}`).FindAllString(text, -1) {
					take("what it says of itself", tool.Name, `{"items": [{"way": "scheduled", "timing": `+timing+`}]}`)
					n++
				}
			}
		}
	}
	if n != 3 {
		t.Errorf("%d calls stand in the tools' own words, want 3", n)
	}
}

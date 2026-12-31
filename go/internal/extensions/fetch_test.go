package extensions_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/coretest"
	"nestbox/internal/extform"
	"nestbox/internal/layout"
	"nestbox/internal/manifest"
	"nestbox/internal/manifest/envelope"
)

const (
	feedsHead = `{"interface": 2, "name": "feeds", "version": "1.0.0", "brief": "read feeds", "settings": [{"key": "url", "ask": "Address", "default": "a"}],
		"messages": {"send": "each article"}`
	feedsLook = `, "fetch": {"timing": {"every": "30m"}, "run": ["sh"]}`
)

func feeds() extform.Record {
	return extform.Record{Messages: &extform.Sending{Folders: []string{"web"}, Handling: extform.HandlingData}, Fetch: &manifest.FetchChoice{On: true, Every: 30 * time.Minute}}
}

func fetchOf(w *world, name string) string {
	w.t.Helper()
	b, _ := json.Marshal(listOf(w.Harness, name)[0].Choices.Fetch)
	return string(b)
}

// How often it looks is a choice like any other: said, undone, refused where it cannot be.
func TestWhenAnExtensionLooksForMessagesIsChosenAndUndone(t *testing.T) {
	t.Parallel()
	w := newChanging(t, coretest.Options{Before: func(lay layout.Layout) { put(t, lay, "feeds", feedsHead+feedsLook+"}", feeds()) }})
	if got := fetchOf(w, "feeds"); got != `{"on":true,"timing":{"every":"30m"}}` {
		t.Errorf("as it was added: %s", got)
	}
	if got := fetchOf(w, "chat"); got != "null" {
		t.Errorf("one that looks for none: %s", got)
	}
	set := func(choices, statement string) string {
		t.Helper()
		p, e := w.propose(extform.KindSet, `{"extension":"feeds","choices":{"fetch":`+choices+`}}`)
		if e != nil || !strings.HasPrefix(p.Statement, statement) {
			t.Fatalf("%s: %+v\n%s", choices, e, p.Statement)
		}
		w.Confirm("e", p.ID)
		return p.ID
	}
	set(`{"timing":{"every":"2h"}}`, "Change feeds: Looks for messages, from every 30m to every 2h.\n")
	off := set(`{"on":false}`, "Change feeds: Looks for messages, from every 2h to no.\n")
	if got := fetchOf(w, "feeds"); got != `{"on":false,"timing":{"every":"2h"}}` {
		t.Errorf("turned off: %s", got)
	}
	back, e := w.revert(off)
	if e != nil || !strings.Contains(back.Statement, "from no to every 2h") || !strings.Contains(back.Statement, "\nPermission: Runs by itself every 2h to look for messages.\n") {
		t.Fatalf("the undoing: %+v\n%s", e, back.Statement)
	}
	w.yes(back.ID)
	if got := fetchOf(w, "feeds"); got != `{"on":true,"timing":{"every":"2h"}}` {
		t.Errorf("undone: %s", got)
	}
	for choices, want := range map[string]string{
		`{"timing":{"every":"1m"}}`:    "Fetch.timing.every of feeds: the shortest interval is 5m.",
		`{"timing":{"every":"often"}}`: `Fetch.timing.every of feeds: "often" is not a duration, such as 1h or 1d.`,
	} {
		if _, e := w.propose(extform.KindSet, `{"extension":"feeds","choices":{"fetch":`+choices+`}}`); e == nil || e.Message != want {
			t.Errorf("%s: %+v", choices, e)
		}
	}
	if _, e := w.propose(extform.KindSet, `{"extension":"chat","choices":{"fetch":{"on":true}}}`); e == nil || e.Message != "Chat has no program that looks for messages, so its choices have no fetch." {
		t.Errorf("one that has none: %+v", e)
	}
}

// Runs that its folder gained wait for the user, and one that loses them drops the choice.
func TestLooksThatAFolderGainedWaitForTheUser(t *testing.T) {
	t.Parallel()
	dir := ""
	w := newChanging(t, coretest.Options{Before: func(lay layout.Layout) {
		r := feeds()
		r.Fetch = nil
		dir = put(t, lay, "feeds", feedsHead+"}", r)
	}})
	is := func(rest string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, manifest.File), []byte(feedsHead+rest+"}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	is(feedsLook)
	w.Advance(time.Hour)
	if e := listOf(w.Harness, "feeds")[0]; e.Fetch == nil || e.Fetch.NextAt != nil || e.Choices.Fetch != nil {
		t.Errorf("before the user was asked: %+v %+v", e.Fetch, e.Choices.Fetch)
	}
	p, e := w.propose(extform.KindSet, `{"extension":"feeds","choices":{"fetch":{"on":true}}}`)
	if e != nil || !strings.Contains(p.Statement, "from not asked about to every 30m") || strings.Count(p.Statement, "to look for messages.") != 1 {
		t.Fatalf("%+v\n%s", e, p.Statement)
	}
	w.Confirm("e", p.ID)
	back, e := w.revert(p.ID)
	if e != nil {
		t.Fatal(e)
	}
	w.yes(back.ID)
	if got := fetchOf(w, "feeds"); got != "null" {
		t.Errorf("undone: %s", got)
	}
	w.must(extform.KindSet, `{"extension":"feeds","choices":{"fetch":{"on":true}}}`)
	is("")
	if p, e = w.propose(extform.KindSet, `{"extension":"feeds","choices":{"settings":{"url":"b"}}}`); e != nil ||
		!strings.Contains(p.Statement, "\nDropped: what was chosen for when it looks for messages, which it no longer does\n") {
		t.Errorf("gone: %+v\n%s", e, p.Statement)
	}
}

// An add says that it runs by itself, and an update that brings it asks; another interval that
// a version proposes changes nothing for the user.
func TestAnAddAndAnUpdateSayThatItLooksForMessages(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	tag := func(version, rest string) {
		t.Helper()
		r.tag(version, `, "messages": {"send": "each article"}`+rest)
		file := filepath.Join(r.address()[len("file://"):], "v"+version, manifest.File)
		b, err := os.ReadFile(file)
		if err == nil {
			err = os.WriteFile(file, []byte(strings.Replace(string(b), `"interface": 1`, `"interface": 2`, 1)), 0o600)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	tag("1.0.0", "")
	w, _ := newVersions(t, 1<<30, nil)
	w.must(extform.KindAdd, `{"source":"`+r.address()+`","choices":{"messages":{"folders":["web"]}}}`)
	if got := fetchOf(w, "notes"); got != "null" {
		t.Fatalf("without it: %s", got)
	}
	const line = "Runs by itself every 30m to look for messages."
	tag("1.1.0", feedsLook)
	p, e := w.propose(extform.KindAdd, `{"source":"`+r.address()+`","name":"other","choices":{"messages":{"folders":["web"]}}}`)
	if e != nil || !strings.Contains(p.Statement, line) || !strings.Contains(strings.SplitN(p.Statement, "\n", 2)[0], "it looks for messages by itself") {
		t.Errorf("an add: %+v\n%s", e, p.Statement)
	}
	if p, e = w.propose(extform.KindUpdate, `{"extension":"notes"}`); e != nil || !strings.Contains(p.Statement, line) || !strings.Contains(p.Statement, "Looks for messages: every 30m") ||
		!strings.Contains(strings.SplitN(p.Statement, "\n", 2)[0], "it looks for messages by itself") {
		t.Errorf("an update: %+v\n%s", e, p.Statement)
	}
	w.must(extform.KindUpdate, `{"extension":"notes","choices":{"fetch":{"timing":{"every":"1h"}}}}`)
	if got := fetchOf(w, "notes"); got != `{"on":true,"timing":{"every":"1h"}}` {
		t.Errorf("updated: %s", got)
	}
	tag("1.2.0", strings.Replace(feedsLook, "30m", "10m", 1))
	if p, e = w.propose(extform.KindUpdate, `{"extension":"notes"}`); e != nil || strings.Contains(p.Statement, "look") {
		t.Errorf("another interval proposed: %+v\n%s", e, p.Statement)
	}
	w.must(extform.KindUpdate, `{"extension":"notes"}`)
	if got := fetchOf(w, "notes"); got != `{"on":true,"timing":{"every":"1h"}}` {
		t.Errorf("updated again: %s", got)
	}
}

// taking stands in for the inbox: it takes every message that is found.
type taking struct{ found []string }

func (*taking) Answer(*extform.Installed, envelope.Envelope) (envelope.Answer, bool) {
	return envelope.Answer{}, false
}
func (x *taking) Found(_ *extform.Installed, e envelope.Envelope) (envelope.Answer, time.Time) {
	x.found = append(x.found, e.Body.(*envelope.Send).SourceMsgID)
	return envelope.Answer{}, time.Time{}
}
func (*taking) Refused(string, envelope.Envelope)                    {}
func (*taking) Ways(string, []string) map[string]extform.DeliveryWay { return nil }

// An update ends the program that looks for messages, which would hold it up; the new version
// looks at once for the same, and how far it was is kept.
func TestAnUpdateDuringARunHasItDoneAnew(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	const look = `, "messages": {"send": "each article"}, "fetch": {"timing": {"every": "30m"}, "run": ["sh", "-c", "echo $NESTBOX_EXT_SINCE >> since`
	tag := func(version, does string) {
		t.Helper()
		r.tag(version, look+does+`"]}`)
		file := filepath.Join(r.address()[len("file://"):], "v"+version, manifest.File)
		b, err := os.ReadFile(file)
		if err == nil {
			err = os.WriteFile(file, []byte(strings.Replace(string(b), `"interface": 1`, `"interface": 2`, 1)), 0o600)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	tag("1.0.0", "")
	w, _ := newVersions(t, 1<<30, nil)
	inbox := &taking{}
	core.Extensions(w.c).MessagesBy(inbox)
	w.must(extform.KindAdd, `{"source":"`+r.address()+`","choices":{"messages":{"folders":["web"]}}}`)
	since := func() []string { // the first run comes with the add
		b, _ := os.ReadFile(filepath.Join(w.Layout.ExtensionData("notes"), "since"))
		return strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
	}
	if got := since(); len(got) != 1 || got[0] != "" {
		t.Fatalf("the first run: %q", got)
	}
	was := w.row("notes").Fetched
	tag("1.1.0", `; echo '{\"protocol\": 2, \"type\": \"send\", \"id\": \"r\", \"text\": \"x\", \"source_msg_id\": \"of 1.1.0\"}'`)
	w.must(extform.KindUpdate, `{"extension":"notes"}`)
	if now := w.row("notes").Fetched; now != was || was.Since.IsZero() {
		t.Errorf("an update changed how far it is: %+v, was %+v", now, was)
	}
	w.Advance(30 * time.Minute)
	if got := since(); len(got) != 2 || got[1] != "2026-12-01T09:00:00Z" || len(inbox.found) != 1 {
		t.Errorf("after it: %q, found %q", got, inbox.found)
	}
	w.takes = map[string]time.Duration{"extensions.extensions.fetch": time.Minute}
	tag("1.2.0", `; echo '{\"protocol\": 2, \"type\": \"send\", \"id\": \"r\", \"text\": \"x\", \"source_msg_id\": \"of 1.2.0\"}'`)
	w.Advance(30 * time.Minute) // at 10:00 a run begins, whose worker takes a minute
	w.must(extform.KindUpdate, `{"extension":"notes"}`)
	if f := w.row("notes").Fetched; f.Began.IsZero() {
		t.Fatal("the update came after the run")
	}
	w.Advance(time.Minute + time.Second)
	if got := since(); len(got) != 2 {
		t.Errorf("the run that the update met went on: %q", got)
	}
	w.Advance(time.Minute)
	got := since()
	if f := w.row("notes").Fetched; len(got) != 3 || got[2] != "2026-12-01T09:30:00Z" || len(inbox.found) != 2 || inbox.found[1] != "of 1.2.0" || f.Reason != "" || !f.Began.IsZero() {
		t.Errorf("after an update in the middle: %q, found %q, %+v", got, inbox.found, f)
	}
	w.Advance(20 * time.Minute)
	if len(since()) != 3 {
		t.Errorf("run once more: %q", since())
	}
	// What fell due while it was changed is made up for at once after it.
	w.takes = nil
	w.rests("notes")
	w.Advance(20 * time.Minute) // over 10:30
	if len(since()) != 3 {
		t.Errorf("run while it is changed: %q", since())
	}
	core.Extensions(w.c).Changed("notes")
	w.Settle()
	if len(since()) != 4 {
		t.Errorf("not run at once: %q", since())
	}
}

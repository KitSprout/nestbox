package app

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/clocktest"
	"nestbox/internal/core"
	"nestbox/internal/core/hooktext"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/inbox"
	"nestbox/internal/layout"
)

// inboxStatus are the messages with their status after the conversion, each as one line.
const inboxStatus = `SELECT m.body || ' | ' || h.state || ' | ' || coalesce((SELECT address FROM sessions WHERE id = h.session AND address != ''), h.session) ||
	' | ' || h.ended_at || ' | ' || h.unclaimed || ' ' || coalesce((SELECT address FROM sessions WHERE id = h.unclaimed_session AND address != ''), h.unclaimed_session) ||
	' ' || h.unclaimed_since || ' | ' || h.looked || ' | ' || h.answered FROM inbox_messages m JOIN inbox_history h ON h.msg_id = m.id `

// Every message of the release's data, with what is said of its state in the first
// form beside it. The conversion is at 1803996607000.
func TestEveryMessageOfAReleaseHasItsStateOfNow(t *testing.T) {
	t.Parallel()
	lay := releaseLocation(t, "0.4.1")
	db := openRaw(t, lay.DB())
	kept := `SELECT msg_id || state_changed_at || unread_since || notices || target_removed || steps FROM inbox_history ORDER BY rowid`
	texts := `SELECT id || schema || body || created_at || reply_to || labels || coalesce(expires_at, '') || source_msg_id || source_folder || target_folder FROM inbox_messages ORDER BY rowid`
	history, messages := queryAll(t, db, kept), queryAll(t, db, texts)

	convertData(t, newSwitching(lay))

	want := []string{
		"The weekly disk check passed. | unread |  | 0 |   0 |  | 0",
		"Your backup finished. | read | studio/notes/1 | 1798387186483 |   0 |  | 0",                    // done, had whole
		"A reminder that is no longer needed. | read |  | 1798387188490 |   0 |  | 0",                   // skipped in a terminal
		"Please check the release notes. | read | studio/api/1 | 1803996607000 |   0 |  | 0",            // in_progress, its session idle
		"Can you test the new layout on a phone? | read | studio/mobile/1 | 1798387188961 |   0 |  | 1", // done, answered
		"Tested on two phones, it looks fine. | read | studio/web/1 | 1798387189025 |   0 |  | 0",
		"The page about folders needs a section on expiry. | expired |  | 1798387228567 |   0 |  | 0",
		"The build is green. | read | studio/entry/2 | 1803996607000 |   0 |  | 0", // read, kept for good until now
		"Which branch is the release on? | read | studio/web/1 | 1803996607000 |   0 |  | 0",
		"The nightly run is over. | unread |  | 0 |   0 |  | 0",
		"A second run started. | read | studio/web/1 | 1798387195456 |   0 |  | 0", // skipped after a session had it
		"The message to studio/web is done, without a reply: A second run started. | read |  | 1798387195355 |   0 |  | 0",
		"hello | read |  | 1798387195360 |   0 |  | 0", // handed to an extension
		"retry | unread |  | 0 |   0 |  | 0",
		"boom | failed |  | 1798387228567 |   0 |  | 0",
		"disk_low: Free disk 4.0% (limit 10%): free some space. | read |  | 1798387228567 |   0 |  | 0",
	}
	if got := queryAll(t, db, inboxStatus+`ORDER BY m.rowid`); !slices.Equal(got, want) {
		t.Errorf("the states are\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if got := queryAll(t, db, kept); !slices.Equal(got, history) {
		t.Errorf("the history was\n%s\nand is\n%s", strings.Join(history, "\n"), strings.Join(got, "\n"))
	}
	if got := queryAll(t, db, texts); !slices.Equal(got, messages) {
		t.Errorf("the messages were\n%s\nand are\n%s", strings.Join(messages, "\n"), strings.Join(got, "\n"))
	}

	for q, want := range map[string][]string{
		`SELECT kind || ' ' || count(*) FROM inbox_messages GROUP BY kind ORDER BY kind`:                          {"event 1", "message 13", "reply 1", "state 1"},
		`SELECT ended FROM inbox_messages WHERE ended != ''`:                                                      {`{"state":"read","reason":"it was handled without a reply"}`},
		`SELECT event FROM inbox_messages WHERE event != ''`:                                                      {`{"id":"evt-1","code":"disk_low","folder":"","state":"closed"}`},
		`SELECT count(*) FROM inbox_messages WHERE organization || sender || group_name || via || handling != ''`: {"0"},
		`SELECT receiver || ' ' || kind || ' ' || tries || ' ' || faults || ' ' || last_at || ' ' || next_at || ' ' || result FROM inbox_progress`: {
			"extension:relay item 1 0 1798387195364 1798387255364 not now"},
	} {
		if got := queryAll(t, db, q); !slices.Equal(got, want) {
			t.Errorf("%s\n got  %q\n want %q", q, got, want)
		}
	}
	record := filesOf(t, lay)["logs/switch.jsonl"]
	if n := strings.Count(record, "3 messages that sessions had read or claimed were kept until you marked them done. Read messages are deleted after "+
		"30 days now (inbox.finished_retention): these on 2027-04-01."); n != 1 {
		t.Errorf("%d lines say what becomes of the messages that were kept for good:\n%s", n, record)
	}
}

// What the release's data does not hold: a claim whose session is at work, has ended
// or is not known; questions that were answered; one written to a session that nestbox
// claude opened; two sessions that looked at one message; and what does not read.
func TestTheMessagesOfAReleaseThatNeedALook(t *testing.T) {
	t.Parallel()
	lay := releaseLocation(t, "0.4.1")
	id := func(address string) string {
		return queryAll(t, openRaw(t, lay.DB()), `SELECT id FROM sessions WHERE address = ?`, address)[0]
	}
	busy, over, idle, web := id("studio/web/2"), id("studio/docs/1"), id("studio/api/1"), id("studio/web/1")
	const hand = "d7eaceef-954c-4e87-a283-5f0aa153dfd8" // of infra
	add := func(name, message, status string) []string {
		return []string{`INSERT INTO inbox_messages (id, schema, kind, body, created_at, source_type, source_id, source_address, source_folder,
			target_type, target_address, target_folder, target_session) VALUES ('msg-` + name + `', 1, 'message', '` + name + `', 100, ` + message + `)`,
			`INSERT INTO inbox_history (msg_id, state, state_changed_at, unread_since, claimed_by, read_by, target_removed, steps) VALUES ('msg-` + name + `', ` + status + `)`}
	}
	const web1 = `'session', 'x', 'studio/x/1', 'x', 'folder', 'studio/web', 'web', ''`
	var q []string
	for _, x := range [][3]string{
		{"busy", web1, `'in_progress', 200, 100, '` + busy + `', '["` + busy + `"]', 0, ''`},
		{"over", web1, `'in_progress', 200, 100, '` + over + `', '', 0, ''`},
		{"unknown", web1, `'in_progress', 200, 100, 'cse_gone', '', 0, ''`},
		{"later", web1, `'unread', 100, 100, '', '', 0, ''`},
		{"later, marked unread since", web1, `'unread', 900, 900, '', '', 0, ''`},
		{"a box stands", web1, `'unread', 100, 100, '', '', 0, ''`},
		{"brought in", web1, `'done', 700, 100, '', '["` + web + `"]', 0,
			'[{"at":"1970-01-01T00:00:00.7Z","what":"delivered","by":"` + web + `"},{"what":"state","by":"` + web + `","state":"done","note":"had whole"}]'`},
		{"did not fit", web1, `'unread', 100, 100, '', '', 0, ''`},
		{"looked at", web1, `'read', 300, 100, '', '["` + idle + `","` + web + `"]', 1,
			'[{"what":"written","by":"x","state":"unread"},{"what":"state","by":"` + web + `","state":"read"}]'`},
		{"read, marked unread, done", web1, `'done', 300, 250, '', '["` + web + `"]', 0,
			'[{"what":"state","by":"` + web + `","state":"read"},{"what":"state","by":"terminal","state":"unread"},{"what":"state","by":"terminal","state":"done"}]'`},
		{"skipped unread", web1, `'skipped', 300, 100, '', '', 0, '[{"what":"state","by":"` + web + `","state":"skipped"}]'`},
		{"what does not read", web1, `'read', 300, 100, '', 'x', 0, 'y'`},
		{"to by hand", `'session', '` + web + `', 'studio/web/1', 'web', 'session', '', 'infra', '` + hand + `'`, `'unread', 100, 100, '', '', 0, ''`},
		{"address not known then", `'session', '` + web + `', '', 'web', 'folder', 'studio/docs', 'docs', ''`, `'unread', 100, 100, '', '', 0, ''`},
	} {
		q = append(q, add(x[0], x[1], x[2])...)
	}
	for _, r := range []string{`'msg-later', '` + web + `', 'question', 400, 'answered'`, `'msg-later', '` + idle + `', 'question', 500, 'answered'`,
		`'msg-later, marked unread since', '` + web + `', 'question', 400, 'answered'`, `'msg-a box stands', '` + web + `', 'question', 400, 'shown'`,
		`'msg-brought in', '` + web + `', 'question', 600, 'answered'`, `'msg-did not fit', '` + web + `', 'question', 600, 'answered'`} {
		q = append(q, `INSERT INTO inbox_progress (msg_id, receiver, kind, last_at, result) VALUES (`+r+`)`)
	}
	execRaw(t, lay, q...)
	convertData(t, newSwitching(lay))
	db := openRaw(t, lay.DB())
	want := []string{
		"busy | unread |  | 0 | broken_off studio/web/2 1803996607000 |  | 0",
		"over | unread |  | 0 | broken_off studio/docs/1 1803996607000 |  | 0",
		"unknown | unread |  | 0 | broken_off cse_gone 1803996607000 |  | 0",
		"later | unread |  | 0 | put_off studio/api/1 500 |  | 0",
		"later, marked unread since | unread |  | 0 |   0 |  | 0",
		"a box stands | unread |  | 0 |   0 |  | 0",
		"brought in | read | studio/web/1 | 700 |   0 |  | 0",
		"did not fit | unread |  | 0 |   0 |  | 0",
		"looked at | read | studio/web/1 | 1803996607000 |   0 | " +
			`[{"session":"` + idle + `","at":"1970-01-01T00:00:00.3Z"}] | 0`,
		"read, marked unread, done | read |  | 300 |   0 | " + `[{"session":"` + web + `","at":"1970-01-01T00:00:00.3Z"}] | 0`,
		"skipped unread | read | studio/web/1 | 300 |   0 |  | 0",
		"what does not read | read |  | 1803996607000 |   0 |  | 0",
		"to by hand | unread |  | 0 |   0 |  | 0",
		"address not known then | unread |  | 0 |   0 |  | 0",
	}
	if got := queryAll(t, db, inboxStatus+`WHERE m.created_at = 100 ORDER BY m.rowid`); !slices.Equal(got, want) {
		t.Errorf("the states are\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	for q, want := range map[string][]string{
		`SELECT target_type || ' ' || target_address || ' ' || target_folder || ' ' || target_session FROM inbox_messages WHERE body = 'to by hand'`: {"folder studio/infra infra "},
		`SELECT source_type || ' ' || source_id FROM inbox_messages WHERE body = 'address not known then'`:                                           {"session " + web},
		`SELECT target_removed FROM inbox_history WHERE msg_id = 'msg-looked at'`:                                                                    {"1"},
		`SELECT msg_id || ' ' || last_at || ' ' || result FROM inbox_progress WHERE kind = 'question' ORDER BY rowid`: {
			"msg-later 400 answered", "msg-later 500 answered", "msg-later, marked unread since 400 answered", "msg-a box stands 400 shown",
			"msg-brought in 600 answered", "msg-did not fit 600 answered"},
	} {
		if got := queryAll(t, db, q); !slices.Equal(got, want) {
			t.Errorf("%s\n got  %q\n want %q", q, got, want)
		}
	}
	// A question and a delivery of one message stand beside each other, and go with it.
	execRaw(t, lay, `INSERT INTO inbox_progress (msg_id, receiver, kind) VALUES ('msg-a box stands', '`+web+`', 'delivery')`,
		`DELETE FROM inbox_messages WHERE body = 'a box stands'`)
	if got := queryAll(t, db, `SELECT count(*) FROM inbox_progress WHERE msg_id = 'msg-a box stands'`); got[0] != "0" {
		t.Errorf("%s rows of a message that is gone", got[0])
	}
}

// 0.4.1 told an extension of a message of its own that was marked done or skipped, or expired,
// and never of one that a session had only read or claimed. That ends here with the
// conversion: the extension is still to be told, and of nothing twice.
func TestWhatAnExtensionWasToldOfByAReleaseIsKnown(t *testing.T) {
	t.Parallel()
	lay := releaseLocation(t, "0.4.1")
	idle := queryAll(t, openRaw(t, lay.DB()), `SELECT id FROM sessions WHERE address = 'studio/api/1'`)[0]
	step := func(state string) string { return `{"what":"state","by":"` + idle + `","state":"` + state + `"}` }
	for name, x := range map[string][3]string{
		"waits":                 {"unread", "", `{"what":"written","state":"unread"}`},
		"read":                  {"read", "", step("read")},
		"claimed":               {"in_progress", idle, step("read") + "," + step("in_progress")},
		"claimed, session gone": {"in_progress", "cse_gone", step("in_progress")},
		"done":                  {"done", "", step("read") + "," + step("done")},
		"skipped":               {"skipped", "", step("skipped")},
		"expired":               {"expired", "", step("expired")},
	} {
		execRaw(t, lay, `INSERT INTO inbox_messages (id, schema, kind, body, created_at, source_type, source_id, source_address, source_folder, target_type, target_address, target_folder, target_session)
			VALUES ('msg-`+name+`', 1, 'message', '`+name+`', 100, 'extension', 'relay', 'extension:relay', '', 'folder', 'studio/web', 'web', '')`,
			`INSERT INTO inbox_history (msg_id, state, state_changed_at, unread_since, claimed_by, read_by, target_removed, steps) VALUES ('msg-`+name+`', '`+x[0]+`', 200, 100, '`+x[1]+`', '', 0, '[`+x[2]+`]')`)
	}
	convertData(t, newSwitching(lay))
	migrated(t, lay)
	want := []string{"claimed | read | unread", "claimed, session gone | unread | unread", "done | read | read", "expired | expired | expired", "read | read | unread", "skipped | read | read", "waits | unread | unread"}
	if got := queryAll(t, openRaw(t, lay.DB()), `SELECT m.body || ' | ' || h.state || ' | ' || h.told FROM inbox_messages m JOIN inbox_history h ON h.msg_id = m.id WHERE m.created_at = 100 ORDER BY m.body`); !slices.Equal(got, want) {
		t.Errorf("message, state, told:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// What waited when the data was converted goes by the converted lists from the first start
// on: an item that names its session says when it comes in there, and what falls to one
// that names none, as every list made from the first form has at its end, waits in the
// inbox and says why.
func TestWhatWaitedGoesByTheConvertedLists(t *testing.T) {
	t.Parallel()
	lay := releaseLocation(t, "0.4.1")
	session := func(address string) string {
		return queryAll(t, openRaw(t, lay.DB()), `SELECT id FROM sessions WHERE address = '`+address+`'`)[0]
	}
	docs := session("studio/docs/1")
	execRaw(t, lay, `INSERT INTO inbox_messages (id, schema, kind, body, created_at, source_type, source_id, source_address, source_folder,
		target_type, target_address, target_folder, target_session) VALUES ('msg-for-web', 1, 'message', 'for web', 1798387195000, 'session', '`+docs+`', 'studio/docs/1', 'docs',
		'folder', 'studio/web', 'web', '')`,
		`INSERT INTO inbox_history (msg_id, state, state_changed_at, unread_since) VALUES ('msg-for-web', 'unread', 1798387195000, 1798387195000)`)
	convertData(t, newSwitching(lay))
	s := &sweeper{}
	h := coretest.New(t, coretest.Options{At: &lay, Host: "studio", Version: "0.5.0", Start: switchTime.Add(time.Hour)}, append(offlineModules(), s)...)
	turn := func(address string) string {
		folder, _, _ := strings.Cut(strings.TrimPrefix(address, "studio/"), "/")
		h.Signal(folder, session(address), decl.HookSessionStart, nil) // it is open again
		h.Signal(folder, session(address), decl.HookUserPromptSubmit, map[string]string{"prompt": "go on"})
		return s.c.Text(hooktext.Request{Event: decl.HookUserPromptSubmit, Folder: folder, Session: session(address), Login: true}).Context
	}
	// The list of web has the messages of docs for its session web/1.
	if text := turn("studio/web/2"); strings.Contains(text, "for web") {
		t.Errorf("another session of the folder is brought it: %q", text)
	}
	if text := turn("studio/web/1"); !strings.Contains(text, "for web") {
		t.Errorf("the session that the item names is brought %q", text)
	}
	for body, address := range map[string]string{"The nightly run is over.": "studio/notes/1", "The weekly disk check passed.": "studio/infra/1"} {
		if text := turn(address); strings.Contains(text, body) {
			t.Errorf("%s is brought %q", address, text)
		}
		var row inbox.Row
		h.Decode(h.Call(coretest.Terminal(), true, inbox.OpRead,
			inbox.IDArgs{ID: queryAll(t, openRaw(t, lay.DB()), `SELECT id FROM inbox_messages WHERE body = '`+body+`'`)[0]}), &row)
		if row.State != "unclaimed" || row.Unclaimed == nil || row.Unclaimed.Reason != "needs_session" {
			t.Errorf("%q is %s, %+v", body, row.State, row.Unclaimed)
		}
	}
}

// sweeper sends the sweep's notification.
type sweeper struct{ c core.Core }

func (*sweeper) Name() string              { return "sweeper" }
func (*sweeper) Declare(*decl.Decl)        {}
func (s *sweeper) Start(c core.Core) error { s.c = c; return nil }

// The first sweeps after the conversion, weeks after the messages ended, delete what
// the version before would have deleted, and nothing that it kept for good, until
// its time from the conversion on is over.
//
//gate:slow it starts three wardens on it
func TestTheFirstSweepAfterAConversionDeletesNothingThatWasKeptForGood(t *testing.T) {
	t.Parallel()
	lay, _ := convertedRelease(t)
	left := func(after time.Duration) []string {
		t.Helper()
		s, clk := &sweeper{}, clocktest.New(switchTime.Add(after))
		w := startedWarden(t, lay, clk, s)
		w.RunPending()
		s.c.Notify(core.NotifySweep, core.Sweep{At: clk.Now()})
		quiet(t, w)
		w.Close()
		return queryAll(t, openRaw(t, lay.DB()), `SELECT substr(body, 1, 11) FROM inbox_messages WHERE kind != 'state' ORDER BY rowid`)
	}
	// The one for the extension expired before the conversion and is found so after it.
	unread := []string{"The weekly ", "The nightly", "retry"}
	kept := []string{"The weekly ", "Please chec", "The build i", "Which branc", "The nightly", "retry"}
	if got := left(time.Minute); !slices.Equal(got, kept) {
		t.Errorf("after the first sweep: %q, want %q", got, kept)
	}
	if got := left(30*24*time.Hour - time.Minute); !slices.Equal(got, kept) {
		t.Errorf("a minute before their time is over: %q, want %q", got, kept)
	}
	if got := left(30*24*time.Hour + time.Minute); !slices.Equal(got, unread) {
		t.Errorf("after it: %q, want %q", got, unread)
	}
}

func startedWarden(t *testing.T, lay layout.Layout, clk *clocktest.Fake, more ...core.Module) *core.Warden {
	t.Helper()
	w, err := core.New(core.Options{Layout: lay, Version: "0.5.0", Reader: readerVersion, Host: "studio", Clock: clk}, append(offlineModules(), more...)...)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	return w
}

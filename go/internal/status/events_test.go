package status_test

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/core/records"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/status"
	"nestbox/internal/store"
)

func eventOf(folder string) events.Occurrence {
	return events.Occurrence{Folder: folder, What: "The folder has been down for 10 minutes.",
		ToDo: "Look at its log with nestbox logs."}
}

func listed(t *testing.T, h *coretest.Harness, all bool) []status.EventItem {
	t.Helper()
	var r status.EventsReply
	h.Decode(h.Call(coretest.Terminal(), false, status.OpEvents, status.EventsArgs{All: all}), &r)
	return r.Events
}

func TestAnEventIsListedOnceWhileOpenAndOnceMoreAfterItsCauseClearsAndReturns(t *testing.T) {
	h, ev := start(t, coretest.Options{Folders: []string{"web"}})
	for i := 0; i < 3; i++ { // the same matter does not repeat
		ev.c.Emit(codeDown, eventOf("web"))
		h.Advance(time.Minute)
	}
	got := listed(t, h, false)
	if len(got) != 1 || got[0].Code != "folder_down" {
		t.Fatalf("open events %+v", got)
	}
	// It states the host, the folder, what happened, that the user must
	// act and what to do.
	e := got[0]
	if e.Host != "box" || e.Folder != "web" || e.What == "" || e.ToDo == "" || e.Kind != "action" ||
		!e.Known || e.State != "open" || e.Ended != nil {
		t.Fatalf("event %+v", e)
	}
	ev.c.Resolve(codeDown, "web", "")
	h.Settle()
	if open := listed(t, h, false); len(open) != 0 {
		t.Fatalf("still open: %+v", open)
	}
	ev.c.Emit(codeDown, eventOf("web"))
	h.Settle()
	all := listed(t, h, true)
	if len(all) != 2 || all[0].State != "open" || all[1].State != "closed" {
		t.Fatalf("all events %+v", all)
	}
}

func TestOnlyActionEventsAreInTheStatusAndRecordsAreOnQueryAsRecords(t *testing.T) {
	h, ev := start(t, coretest.Options{Folders: []string{"web"}})
	ev.c.Emit(codeDown, eventOf("web"))
	ev.c.Emit(codeDone, events.Occurrence{What: "Setup is complete."})
	ev.c.Emit(codeNote, events.Occurrence{What: "A note."})
	h.Settle()
	d := getStatus(t, h)
	var codes []string
	for _, e := range d.Events {
		codes = append(codes, e.Code)
	}
	if !slices.Equal(codes, []string{"folder_down"}) {
		t.Fatalf("status events %v", codes)
	}
	var all []string
	for _, e := range listed(t, h, true) {
		all = append(all, e.Code)
		if e.Kind == "record" && e.State != "record" {
			t.Errorf("a record has a state or needs the user: %+v", e)
		}
	}
	if !slices.Contains(all, "note_taken") || !slices.Contains(all, "setup_done") {
		t.Fatalf("the records are not on query: %v", all)
	}
	if open := listed(t, h, false); len(open) != 1 {
		t.Fatalf("open events: %+v", open)
	}
	text := status.Text(d, time.UTC, 0)
	if !strings.Contains(text, "\nID  CODE  FOLDER  STATE  CREATED  MESSAGE\n") ||
		!strings.Contains(text, "\nevt-1  folder_down  web  open  2026-12-01 09:00  The folder has been down") ||
		strings.Contains(text, "setup_done") {
		t.Fatalf("text:\n%s", text)
	}
}

func TestTheEventsOfAllAreNewestFirstAndRecordsShowNoClosingMark(t *testing.T) {
	h, ev := start(t, coretest.Options{Folders: []string{"web"}})
	ev.c.Emit(codeDone, events.Occurrence{What: "Setup is complete."})
	h.Advance(time.Minute)
	ev.c.Emit(codeDown, eventOf("web"))
	h.Advance(time.Minute)
	ev.c.Emit(codeNote, events.Occurrence{What: "A note."})
	h.Settle()
	all := listed(t, h, true)
	if len(all) != 3 || all[0].Code != "note_taken" || all[2].Code != "setup_done" {
		t.Fatalf("order: %+v", all)
	}
	text := toolText(t, h, "events_list", map[string]bool{"all": true})
	if strings.Contains(text, "[ ") || strings.Contains(text, "closed") {
		t.Errorf("a record carries a state mark:\n%s", text)
	}
}

func TestAnOpenEventIsMarkedHandledByTheTerminalOrByASessionAndWhoIsRecorded(t *testing.T) {
	h, ev := start(t, coretest.Options{Folders: []string{"web"}})
	ev.c.Emit(codeDown, eventOf("web"))
	ev.c.Emit(codeDown, events.Occurrence{Folder: "api", What: "api is down.", ToDo: "Look."})
	h.Settle()
	var ack status.AckReply
	h.Decode(h.Call(coretest.Terminal(), true, status.OpEventAck, status.AckArgs{ID: 1}), &ack)
	if ack.ID != 1 || ack.MarkedBy != "terminal" {
		t.Fatalf("ack %+v", ack)
	}
	h.Decode(h.Tool("web", "abc", status.ToolEventAck, status.AckArgs{ID: 2}), &ack)
	if ack.MarkedBy != "session abc in web" {
		t.Fatalf("ack %+v", ack)
	}
	if open := listed(t, h, false); len(open) != 0 {
		t.Fatalf("open %+v", open)
	}
	byID := map[status.EventID]status.EventItem{}
	for _, e := range listed(t, h, true) {
		byID[e.ID] = e
	}
	if byID[1].State != "acknowledged" || byID[1].MarkedBy != "terminal" || byID[1].Ended == nil ||
		byID[2].MarkedBy != "session abc in web" {
		t.Fatalf("events %+v", byID)
	}
	// The matter is held until its cause clears: no repeated event.
	ev.c.Emit(codeDown, eventOf("web"))
	h.Settle()
	if open := listed(t, h, false); len(open) != 0 {
		t.Fatalf("the same matter opened again: %+v", open)
	}
	// A closed or unknown event cannot be marked.
	for _, id := range []int64{1, 99} {
		r := h.Call(coretest.Terminal(), true, status.OpEventAck, status.AckArgs{ID: status.EventID(id)})
		if r.OK || r.Error.Code != "event_not_open" {
			t.Errorf("event %d: %+v", id, r)
		}
	}
	if r := h.Call(coretest.Terminal(), false, status.OpEventAck, status.AckArgs{ID: 2}); r.OK ||
		r.Error.Code != api.CodeNotAllowed {
		t.Errorf("without a real terminal: %+v", r)
	}
}

func TestTheEventsToolListsOpenEventsAsText(t *testing.T) {
	h, ev := start(t, coretest.Options{Folders: []string{"web"}})
	if got := toolText(t, h, status.ToolEvents, nil); got != "No open events.\n" {
		t.Fatalf("%q", got)
	}
	ev.c.Emit(codeDown, eventOf("web"))
	h.Settle()
	got := toolText(t, h, status.ToolEvents, map[string]bool{"all": true})
	if !strings.HasSuffix(got, "\n\nWhen done: events_ack with id evt-1\n") {
		t.Fatalf("the list does not end with how to acknowledge: %q", got)
	}
	if !strings.HasPrefix(got, "ID  CODE  FOLDER  STATE  CREATED\nevt-1  folder_down  web  open  ") || !strings.Contains(got, "10 minutes: look at its log") {
		t.Fatalf("%q", got)
	}
}

func TestAnEventOfACodeANewerVersionStoredIsShownGenerically(t *testing.T) {
	h, ev := start(t, coretest.Options{Folders: []string{"web"}})
	err := ev.c.Tx(func(tx *store.Tx) error {
		_, err := tx.Exec(`INSERT INTO events (code, kind, host, folder, what, todo, state, dedupe_key,
			content_key, fields, started_at, updated_at) VALUES ('future_thing', 'action', 'box', 'web',
			'Something new happened.', 'Look at it.', 'open', '["future_thing","box","web",""]', '', '', ?, ?)`,
			coretest.Start.UnixMilli(), coretest.Start.UnixMilli())
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	got := listed(t, h, false)
	if len(got) != 1 || got[0].Known || got[0].Code != "future_thing" || got[0].What != "Something new happened." {
		t.Fatalf("events %+v", got)
	}
	text := status.Text(getStatus(t, h), time.UTC, 0)
	if !strings.Contains(text, "\nevt-1  future_thing  web  open  2026-12-01 09:00  Something new happened: look at it.\n") {
		t.Fatalf("status text:\n%s", text)
	}
	// It can be marked handled like any other.
	if r := h.Call(coretest.Terminal(), true, status.OpEventAck, status.AckArgs{ID: 1}); !r.OK {
		t.Fatalf("%+v", r)
	}
}

func TestMarkingAnEventHandledTellsTheModulesWhichEventItWas(t *testing.T) {
	var got []core.EventAcknowledged
	listener := &feature{name: "listener", begin: func(c core.Core) {
		c.On(core.OnNotify(core.NotifyEventAcknowledged, core.Observe, func(d any) {
			got = append(got, d.(core.EventAcknowledged))
		}))
	}}
	h, ev := start(t, coretest.Options{Folders: []string{"web"}}, listener)
	ev.c.Emit(codeDown, eventOf("web"))
	h.Settle()
	h.Call(coretest.Terminal(), true, status.OpEventAck, status.AckArgs{ID: 1})
	h.Settle()
	if len(got) != 1 || got[0].ID != 1 || got[0].Code != "folder_down" || got[0].Folder != "web" {
		t.Fatalf("notifications %+v", got)
	}
}

func TestTheEventsToolWithAllShowsFiftyRowsUnlessALimitSaysOtherwise(t *testing.T) {
	h, ev := start(t, coretest.Options{Folders: []string{"web"}})
	for i := 0; i < 55; i++ {
		o := eventOf("web")
		o.Key = fmt.Sprint("k", i)
		ev.c.Emit(codeDown, o)
	}
	h.Settle()
	got := toolText(t, h, status.ToolEvents, map[string]any{"all": true})
	if n := strings.Count(got, "  folder_down  "); n != 50 || !strings.Contains(got, "5 more") {
		t.Fatalf("%d rows:\n%s", n, got)
	}
	got = toolText(t, h, status.ToolEvents, map[string]any{"all": true, "limit": 53})
	if n := strings.Count(got, "  folder_down  "); n != 53 {
		t.Fatalf("limit 53 gave %d rows", n)
	}
	got = toolText(t, h, status.ToolEvents, map[string]any{"all": true, "limit": 100})
	if n := strings.Count(got, "  folder_down  "); n != 55 {
		t.Fatalf("limit 100 gave %d rows", n)
	}
	for _, bad := range []int{0, -3} {
		if r := h.Tool("web", "session1", status.ToolEvents, map[string]any{"all": true, "limit": bad}); r.OK {
			t.Fatalf("the tool took a limit of %d", bad)
		}
	}
	zero := 0
	if r := h.Call(coretest.Terminal(), false, status.OpEvents, status.EventsArgs{All: true, Limit: &zero}); !r.OK {
		t.Fatal("the command's limit 0 was refused")
	}
}

func TestAnEventIsAckedByItsEvtNameOrItsNumberAndTheListEndsWithTheAckLineOnlyForAnOpenActionEvent(t *testing.T) {
	h, ev := start(t, coretest.Options{Folders: []string{"web"}})
	ev.c.Emit(codeDown, eventOf("web"))
	h.Settle()
	if got := toolText(t, h, status.ToolEvents, nil); !strings.Contains(got, "evt-1 ") || !strings.HasSuffix(got, "\nWhen done: events_ack with id evt-1\n") {
		t.Fatalf("open: %q", got)
	}
	for _, id := range []string{"evt-1", "1"} {
		var args status.AckArgs
		if err := json.Unmarshal([]byte(`{"id":"`+id+`"}`), &args); err != nil || args.ID != 1 {
			t.Fatalf("%s: %+v %v", id, args, err)
		}
	}
	if r := h.Call(coretest.Terminal(), true, status.OpEventAck, status.AckArgs{ID: 1}); !r.OK {
		t.Fatalf("ack: %+v", r)
	}
	if got := toolText(t, h, status.ToolEvents, map[string]bool{"all": true}); strings.Contains(got, "When done") {
		t.Errorf("nothing is open, yet: %q", got)
	}
	r := h.Call(coretest.Terminal(), true, status.OpEventAck, status.AckArgs{ID: 99})
	if r.OK || !strings.Contains(r.Error.Message, "evt-99") || !strings.Contains(r.Error.Message, "nestbox events") {
		t.Errorf("unknown: %+v", r)
	}
}

func TestTheStatusToolGivesTheDefaultTextWithNoLineNamingTheFullStatus(t *testing.T) {
	h, _ := start(t, coretest.Options{Folders: []string{"web"}})
	got := toolText(t, h, status.ToolStatus, nil)
	if strings.Contains(got, "more") || strings.Contains(got, "verbose") || strings.Contains(got, "status -v") {
		t.Fatalf("%q", got)
	}
}

func TestTheOpenEventsAreNewestFirstAsWithAll(t *testing.T) {
	h, ev := start(t, coretest.Options{Folders: []string{"web", "docs"}})
	ev.c.Emit(codeDown, eventOf("web"))
	h.Advance(time.Minute)
	ev.c.Emit(codeDown, eventOf("docs"))
	h.Settle()
	open := listed(t, h, false)
	if len(open) != 2 || open[0].Folder != "docs" || open[1].Folder != "web" {
		t.Fatalf("order: %+v", open)
	}
}

func TestTheStatusDocumentListsItsOpenEventsNewestFirst(t *testing.T) {
	h, ev := start(t, coretest.Options{Folders: []string{"web", "docs"}})
	ev.c.Emit(codeDown, eventOf("web"))
	h.Advance(time.Minute)
	ev.c.Emit(codeDown, eventOf("docs"))
	h.Settle()
	doc := status.Build(ev.c)
	if len(doc.Events) != 2 || doc.Events[0].Folder != "docs" || doc.Events[1].Folder != "web" {
		t.Fatalf("order: %+v", doc.Events)
	}
}

func TestAnEventMarkedHandledByASessionNamesItByItsAddress(t *testing.T) {
	sessions := &feature{name: "sessions", begin: func(c core.Core) {
		c.Contribute(core.SessionReader(func(*store.Tx) ([]records.SessionRecord, error) {
			return []records.SessionRecord{{ID: "abc", Address: "box/web/1", Folder: "web"}}, nil
		}))
	}}
	h, ev := start(t, coretest.Options{Folders: []string{"web"}}, sessions)
	ev.c.Emit(codeDown, eventOf("web"))
	h.Settle()
	h.Tool("web", "abc", status.ToolEventAck, status.AckArgs{ID: 1})
	all := listed(t, h, true)
	if len(all) != 1 || all[0].MarkedBy != "session abc in web" || all[0].MarkedByAddress != "box/web/1" {
		t.Fatalf("events %+v", all)
	}
	var got struct {
		Rows []struct {
			MarkedBy string `json:"marked_by"`
		}
	}
	if err := json.Unmarshal(h.Public(status.OpEvents, status.EventsArgs{All: true}, false), &got); err != nil || got.Rows[0].MarkedBy != "box/web/1" {
		t.Errorf("%v %+v", err, got)
	}
}

// The inbox is told which session of a service was given the list, for its notice of events.
func TestASessionThatListsTheEventsIsNamed(t *testing.T) {
	var got []any
	seen := &listener{on: func(v any) { got = append(got, v) }}
	h := coretest.New(t, coretest.Options{Folders: []string{"web"}}, status.New(), seen)
	h.Settle()
	h.Call(coretest.Terminal(), false, status.OpEvents, status.EventsArgs{})
	toolText(t, h, "events_list", map[string]bool{})
	command := coretest.Terminal()
	command.RunFolder, command.RunSession = "web", "cse_2"
	h.Call(command, false, status.OpEvents, status.EventsArgs{})
	h.Settle()
	if len(got) != 2 || got[0] == "" || got[1] != "cse_2" {
		t.Errorf("%q", got)
	}
}

type listener struct{ on func(any) }

func (*listener) Name() string       { return "listener" }
func (*listener) Declare(*decl.Decl) {}
func (l *listener) Start(c core.Core) error {
	c.On(core.OnNotify(core.NotifyEventsListed, core.Observe, l.on))
	return nil
}

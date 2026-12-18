package events_test

import (
	"strings"
	"testing"

	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/settings"
)

func TestTheShortWordsAndTablesOfASubscriptionListAreRead(t *testing.T) {
	subs, err := events.ParseSubscriptions([]any{"direct", "messages", "events",
		map[string]any{"kind": "event", "code": []any{"folder_down", "disk_low"}, "when": "start"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(subs) != 4 {
		t.Fatalf("read %d items", len(subs))
	}
	if ev := subs[2]; len(ev.Kinds) != 1 || ev.Kinds[0] != events.KindEvent || ev.When != events.WhenStart || ev.Do != events.DoNotice {
		t.Errorf("the word events: %+v", ev)
	}
	if tb := subs[3]; len(tb.Codes) != 2 || tb.Do != events.DoDeliver || tb.When != events.WhenStart {
		t.Errorf("the table: %+v", tb)
	}
}

func TestAnItemThatIsNotInTheFormIsRefusedWithItsNumberAndReason(t *testing.T) {
	for _, tc := range []struct {
		item any
		want string
	}{
		{"everything", "direct, messages, events"},
		{3, "word or a table"},
		{map[string]any{"colour": "red"}, `no field "colour"`},
		{map[string]any{"kind": "news"}, `kind "news"`},
		{map[string]any{"when": "tomorrow"}, `when "tomorrow"`},
		{map[string]any{"when": "schedule"}, `when "schedule" is reserved`},
		{map[string]any{"when": "now"}, `when "now" is reserved`},
		{map[string]any{"when": "wake"}, `when "wake" is reserved`},
		{map[string]any{"when": "new_session"}, `when "new_session" is reserved`},
		{map[string]any{"when": map[string]any{"on": "folder_down"}}, "a table for when is reserved"},
		{map[string]any{"do": "run"}, "reserved"},
		{map[string]any{"to": "host"}, "reserved"},
		{map[string]any{"code": []any{1}}, "list of texts"},
	} {
		_, err := events.ParseSubscriptions([]any{"events", tc.item})
		if err == nil || !strings.Contains(err.Error(), "item 2") || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%v: %v, want an error naming item 2 and %q", tc.item, err, tc.want)
		}
	}
}

func openAction(code string) events.Event {
	return events.Event{ID: 1, Code: code, Kind: events.Action, State: events.Open}
}

func TestOnlyOpenActionEventsOfTheNamedCodesAreBroughtInAtAStart(t *testing.T) {
	subs, _ := events.ParseSubscriptions([]any{map[string]any{"kind": "event", "code": "disk_low", "when": "start", "do": "deliver"}})
	down, disk := openAction("folder_down"), openAction("disk_low")
	got := events.EventsAtStart(subs, []events.Event{down, disk})
	if len(got.Full) != 1 || got.Full[0].Code != "disk_low" || len(got.Notice) != 0 {
		t.Errorf("at a start: %+v", got)
	}
	closed := disk
	closed.State = events.Acknowledged
	record := events.Event{Code: "disk_low", Kind: events.Record}
	if got := events.EventsAtStart(subs, []events.Event{closed, record}); len(got.Full)+len(got.Notice) != 0 {
		t.Errorf("a closed event or a record was brought in: %+v", got)
	}
}

func TestTheWordEventsNoticesEveryOpenActionEventAndAnEventMatchedTwiceComesOnce(t *testing.T) {
	subs, _ := events.ParseSubscriptions([]any{"events", map[string]any{"kind": "event", "code": "folder_down", "when": "start"}})
	got := events.EventsAtStart(subs, []events.Event{openAction("folder_down"), openAction("disk_low")})
	if len(got.Full) != 1 || got.Full[0].Code != "folder_down" || len(got.Notice) != 1 || got.Notice[0].Code != "disk_low" {
		t.Errorf("at a start: %+v", got)
	}
}

func TestMessageItemsAndItemsForATurnBringNoEventInAtAStart(t *testing.T) {
	subs, _ := events.ParseSubscriptions([]any{"direct", "messages",
		map[string]any{"kind": "event"},                                                  // acts at a turn, which events do not use yet
		map[string]any{"kind": "message", "when": "start"},                               // a message class
		map[string]any{"label": "build", "when": "start"},                                // events have no label
		map[string]any{"from": "web", "kind": "event", "when": "start"},                  // events have no sender
		map[string]any{"from": []any{"web", "nestbox"}, "when": "start", "do": "notice"}, // nor is nestbox one
	})
	if got := events.EventsAtStart(subs, []events.Event{openAction("folder_down")}); len(got.Full)+len(got.Notice) != 0 {
		t.Errorf("brought in: %+v", got)
	}
	subs, _ = events.ParseSubscriptions([]any{map[string]any{"when": "start", "do": "notice"}})
	if got := events.EventsAtStart(subs, []events.Event{openAction("folder_down")}); len(got.Notice) != 1 {
		t.Errorf("an item with no kind and no sender: %+v", got)
	}
}

func TestAFolderTheFileDoesNotListHasTheHostDefault(t *testing.T) {
	reg, err := settings.NewRegistry(events.KeyDefaults, events.KeyEntry, events.KeyFolder)
	if err != nil {
		t.Fatal(err)
	}
	set, rep := reg.Parse(map[settings.File][]byte{
		settings.HostFile:    []byte(string(settings.NewFile(settings.HostFile)) + "defaults.subscribe = [\"events\"]\n"),
		settings.FoldersFile: settings.NewFile(settings.FoldersFile),
	})
	if set == nil {
		t.Fatalf("settings: %v", rep.Problems)
	}
	items, subs, err := events.EffectiveSubscriptions(set, "ghost", "entry")
	if err != nil || len(items) != 1 || len(subs) != 1 {
		t.Errorf("a folder that is not listed: %v %v %v", items, subs, err)
	}
	if items, _, _ := events.EffectiveSubscriptions(set, "entry", "entry"); len(items) != 1 {
		t.Errorf("the entry: %v", items)
	}
}

func TestSubscriptionKeysAreAppliedAtOnce(t *testing.T) {
	for _, k := range []interface{ Confirm() decl.Confirm }{events.KeyDefaults, events.KeyEntry, events.KeyFolder} {
		if k.Confirm() != decl.AtOnce {
			t.Errorf("a subscription key needs confirmation: %v", k.Confirm())
		}
	}
}

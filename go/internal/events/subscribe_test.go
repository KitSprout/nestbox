package events_test

import (
	"strings"
	"testing"
	"time"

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
		{map[string]any{"when": "tomorrow"}, "when is turn, start, auto or ask"},
		{map[string]any{"when": "schedule"}, "when is turn, start, auto or ask; for a time of day use at"},
		{map[string]any{"when": "wake"}, "when is turn, start, auto or ask; for a time of day use at"},
		{map[string]any{"when": map[string]any{"on": "folder_down"}}, "when is turn, start, auto or ask; for a time of day use at"},
		{map[string]any{"when": 3}, "when is turn, start, auto or ask; for a time of day use at"},
		{map[string]any{"every": "30m"}, "every goes with when auto or ask"},
		{map[string]any{"when": "turn", "every": "1h"}, "every goes with when auto or ask"},
		{map[string]any{"when": "auto", "every": "20m"}, "every is 15m, 30m or 1h"},
		{map[string]any{"when": "ask", "every": 30}, "every is 15m, 30m or 1h"},
		{map[string]any{"do": "run"}, "do is deliver or notice"},
		{map[string]any{"do": 3}, "do is deliver or notice"},
		{map[string]any{"at": "9:00"}, `at "9:00" is no time of day; write it as "09:00"`},
		{map[string]any{"at": "24:00"}, `at "24:00" is no time of day; write it as HH:MM, such as "09:00"`},
		{map[string]any{"at": []any{"09:00", "noon"}}, `at "noon" is no time of day`},
		{map[string]any{"at": 9}, "at must be text or a list of texts"},
		{map[string]any{"at": []any{}}, "at names no time of day"},
		{map[string]any{"to": "host"}, "reserved"},
		{map[string]any{"code": []any{1}}, "list of texts"},
	} {
		_, err := events.ParseSubscriptions([]any{"events", tc.item})
		if err == nil || !strings.Contains(err.Error(), "item 2") || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%v: %v, want an error naming item 2 and %q", tc.item, err, tc.want)
		}
	}
}

func TestTheAnswerToAWrongValueNamesNothingThatIsNotBuilt(t *testing.T) {
	for _, item := range []map[string]any{{"when": "wake"}, {"when": "new_session"}, {"when": map[string]any{"on": "x"}}, {"do": "run"}} {
		_, err := events.ParseSubscriptions([]any{item})
		for _, word := range []string{"reserved", "supported", "wake", "new_session", "run", "rule"} {
			if err == nil || strings.Contains(err.Error(), word) {
				t.Errorf("%v: %v names %q", item, err, word)
			}
		}
	}
}

// at is a moment of a day in the tests' zone, which keeps no summer time.
func at(day int, clock string) time.Time {
	t, err := time.ParseInLocation("15:04:05", clock, zone)
	if err != nil {
		panic(err)
	}
	return time.Date(2026, 12, day, t.Hour(), t.Minute(), t.Second(), 0, zone)
}

var zone = time.FixedZone("here", 8*3600)

func TestATimeOfDayHoldsWhatArrivedUntilTheNextOfTheTimes(t *testing.T) {
	morning := map[string]any{"from": "nightly", "at": "09:00"}
	for _, c := range []struct {
		name    string
		items   []any
		arrival time.Time
		want    time.Time
	}{
		{"after the time: the next day's", []any{morning}, at(1, "10:15:00"), at(2, "09:00:00")},
		{"before it: the same day's", []any{morning}, at(1, "08:30:00"), at(1, "09:00:00")},
		{"in its minute: the next day's", []any{morning}, at(1, "09:00:20"), at(2, "09:00:00")},
		{"as its minute begins: the next day's", []any{morning}, at(1, "09:00:00"), at(2, "09:00:00")},
		{"several times: the next of them", []any{map[string]any{"at": []any{"18:00", "09:00"}}}, at(1, "10:00:00"), at(1, "18:00:00")},
		{"several, after the last", []any{map[string]any{"at": []any{"18:00", "09:00"}}}, at(1, "19:00:00"), at(2, "09:00:00")},
		{"beside an item without a time", []any{"messages", morning}, at(1, "10:15:00"), at(2, "09:00:00")},
		{"two items with times: the latest", []any{morning, map[string]any{"at": "18:00"}}, at(1, "10:00:00"), at(2, "09:00:00")},
		{"no time named", []any{"messages"}, at(1, "10:00:00"), time.Time{}},
	} {
		subs, err := events.ParseSubscriptions(c.items)
		if err != nil {
			t.Fatal(err)
		}
		all := func(events.Subscription) bool { return true }
		if got := events.HeldUntil(subs, all, c.arrival.UTC(), zone); !got.Equal(c.want) {
			t.Errorf("%s: %v, want %v", c.name, got.In(zone), c.want)
		}
	}
	subs, _ := events.ParseSubscriptions([]any{"messages", morning})
	none := func(s events.Subscription) bool { return len(s.At) == 0 }
	if got := events.HeldUntil(subs, none, at(1, "10:15:00"), zone); !got.IsZero() {
		t.Errorf("an item that does not match holds it: %v", got)
	}
}

func TestAnEventHeldToATimeOfDayComesIntoTheFirstSessionStartedAfterIt(t *testing.T) {
	subs, err := events.ParseSubscriptions([]any{map[string]any{"kind": "event", "when": "start", "at": "09:00"}})
	if err != nil {
		t.Fatal(err)
	}
	e := openAction("disk_low")
	e.Started = at(1, "10:15:00")
	if got := events.EventsAtStart(subs, []events.Event{e}, at(1, "15:00:00"), zone); len(got.Full) != 0 {
		t.Errorf("before its time: %+v", got)
	}
	if got := events.EventsAtStart(subs, []events.Event{e}, at(2, "09:00:00"), zone); len(got.Full) != 1 {
		t.Errorf("from its time on: %+v", got)
	}
}

func openAction(code string) events.Event {
	return events.Event{ID: 1, Code: code, Kind: events.Action, State: events.Open}
}

func TestOnlyOpenActionEventsOfTheNamedCodesAreBroughtInAtAStart(t *testing.T) {
	subs, _ := events.ParseSubscriptions([]any{map[string]any{"kind": "event", "code": "disk_low", "when": "start", "do": "deliver"}})
	down, disk := openAction("folder_down"), openAction("disk_low")
	got := events.EventsAtStart(subs, []events.Event{down, disk}, at(1, "12:00:00"), zone)
	if len(got.Full) != 1 || got.Full[0].Code != "disk_low" || len(got.Notice) != 0 {
		t.Errorf("at a start: %+v", got)
	}
	closed := disk
	closed.State = events.Acknowledged
	record := events.Event{Code: "disk_low", Kind: events.Record}
	if got := events.EventsAtStart(subs, []events.Event{closed, record}, at(1, "12:00:00"), zone); len(got.Full)+len(got.Notice) != 0 {
		t.Errorf("a closed event or a record was brought in: %+v", got)
	}
}

func TestTheWordEventsNoticesEveryOpenActionEventAndAnEventMatchedTwiceComesOnce(t *testing.T) {
	subs, _ := events.ParseSubscriptions([]any{"events", map[string]any{"kind": "event", "code": "folder_down", "when": "start"}})
	got := events.EventsAtStart(subs, []events.Event{openAction("folder_down"), openAction("disk_low")}, at(1, "12:00:00"), zone)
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
	if got := events.EventsAtStart(subs, []events.Event{openAction("folder_down")}, at(1, "12:00:00"), zone); len(got.Full)+len(got.Notice) != 0 {
		t.Errorf("brought in: %+v", got)
	}
	subs, _ = events.ParseSubscriptions([]any{map[string]any{"when": "start", "do": "notice"}})
	if got := events.EventsAtStart(subs, []events.Event{openAction("folder_down")}, at(1, "12:00:00"), zone); len(got.Notice) != 1 {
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

func TestATimeThatSummerTimeSkipsHoldsUntilTheClockHasPassedIt(t *testing.T) {
	for _, c := range []struct{ zone, at, arrival, want string }{
		{"America/New_York", "02:30", "2026-03-08T01:45:00-05:00", "2026-03-08T03:30:00-04:00"},
		{"America/Santiago", "00:00", "2026-09-05T22:30:00-04:00", "2026-09-06T01:00:00-03:00"},
		{"Europe/Berlin", "02:30", "2026-03-29T01:45:00+01:00", "2026-03-29T03:30:00+02:00"},
	} {
		zone, err := time.LoadLocation(c.zone)
		if err != nil {
			t.Fatal(err)
		}
		arrival, _ := time.Parse(time.RFC3339, c.arrival)
		want, _ := time.Parse(time.RFC3339, c.want)
		subs, err := events.ParseSubscriptions([]any{map[string]any{"at": c.at}})
		if err != nil {
			t.Fatal(err)
		}
		if got := events.HeldUntil(subs, func(events.Subscription) bool { return true }, arrival, zone); !got.Equal(want) {
			t.Errorf("%s at %s: %v, want %v", c.zone, c.at, got, want.In(zone))
		}
	}
}

func TestAnEventIsHeldAtAStartByAnItemForATurnToo(t *testing.T) {
	subs, err := events.ParseSubscriptions([]any{"events", map[string]any{"kind": "event", "at": "09:00"}})
	if err != nil {
		t.Fatal(err)
	}
	e := openAction("folder_down")
	e.Started = at(1, "10:15:00")
	if got := events.EventsAtStart(subs, []events.Event{e}, at(1, "15:00:00"), zone); len(got.Notice) != 0 {
		t.Errorf("told before the time: %+v", got)
	}
	if got := events.EventsAtStart(subs, []events.Event{e}, at(2, "09:00:00"), zone); len(got.Notice) != 1 {
		t.Errorf("not told after it: %+v", got)
	}
}

func TestTwoItemsMeetWhereTheyCanMatchTheSame(t *testing.T) {
	for _, c := range []struct {
		a, b any
		want bool
	}{
		{"messages", map[string]any{"from": "docs"}, true},
		{"messages", "direct", true},
		{"messages", "events", false},
		{map[string]any{"from": "docs"}, "events", false},
		{map[string]any{"label": "x"}, "events", false},
		{map[string]any{"when": "turn"}, "events", true},
		{map[string]any{"code": "disk_low"}, "messages", false},
		{map[string]any{"code": "disk_low"}, map[string]any{"code": "folder_down"}, false},
		{map[string]any{"code": "disk_low"}, "events", true},
		{map[string]any{"kind": "reply"}, map[string]any{"kind": "message"}, false},
		{map[string]any{"kind": "reply"}, "messages", true},
		{map[string]any{"from": "docs"}, map[string]any{"from": "web"}, false},
		{map[string]any{"from": "docs"}, map[string]any{"from": []any{"web", "docs"}}, true},
	} {
		subs, err := events.ParseSubscriptions([]any{c.a, c.b})
		if err != nil {
			t.Fatal(err)
		}
		if subs[0].Meets(subs[1]) != c.want || subs[1].Meets(subs[0]) != c.want {
			t.Errorf("%v and %v: want %v", c.a, c.b, c.want)
		}
	}
}

func TestAutoAndAskBringInAtATurnTooAndEveryGathersFromLocalMidnight(t *testing.T) {
	subs, err := events.ParseSubscriptions([]any{
		map[string]any{"from": "extension:pigeon", "when": "auto", "every": "30m"},
		map[string]any{"when": "ask"}, map[string]any{"when": "turn"}, map[string]any{"when": "start"}})
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []bool{true, true, true, false} {
		if subs[i].AtTurn() != want {
			t.Errorf("item %d: at a turn %v", i+1, !want)
		}
	}
	zone := time.FixedZone("here", 8*3600)
	at := func(h, m int) time.Time { return time.Date(2026, 12, 26, h, m, 0, 0, zone) }
	for _, c := range []struct{ arrival, want time.Time }{
		{at(14, 5), at(14, 30)}, {at(14, 20), at(14, 30)}, {at(14, 30), at(14, 30)}, {at(23, 50), at(24, 0)},
	} {
		if got := subs[0].Moment(c.arrival, zone); !got.Equal(c.want) {
			t.Errorf("%v: %v, want %v", c.arrival, got, c.want)
		}
	}
	if got := subs[1].Moment(at(14, 5), zone); !got.Equal(at(14, 5)) {
		t.Errorf("without every: %v", got)
	}
	if subs[0].Every != 30*time.Minute || subs[1].Every != 0 {
		t.Errorf("every: %v, %v", subs[0].Every, subs[1].Every)
	}
}

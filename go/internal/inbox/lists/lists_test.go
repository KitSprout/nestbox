package lists

import (
	"strings"
	"testing"
	"time"

	"nestbox/internal/core/reach"
	"nestbox/internal/inbox/items"
	"nestbox/internal/settings"
)

type table = map[string]any

func set(t *testing.T, host, folders string) *settings.Set {
	t.Helper()
	reg, err := settings.NewRegistry(Keys()...)
	if err != nil {
		t.Fatal(err)
	}
	s, rep := reg.Parse(map[settings.File][]byte{settings.HostFile: []byte("schema = 2\n" + host), settings.FoldersFile: []byte("schema = 2\n" + folders)})
	if s == nil {
		t.Fatal(rep.Problems)
	}
	return s
}

const turn = `{way = "next_turn"}`

func TestAFolderWithoutAListOfItsOwnTakesTheHostsWhole(t *testing.T) {
	t.Parallel()
	s := set(t, "defaults.deliver = ["+turn+"]\n", "[[folder]]\nshort = \"git\"\ndeliver = []\n[[folder]]\nshort = \"docs\"\n")
	for folder, want := range map[string]int{"git": 0, "docs": 1, "entry": 1, "": 1, "gone": 1} {
		if got := Effective(s, folder); len(got) != want || got == nil {
			t.Errorf("%q: %v", folder, got)
		}
	}
	h := Host{Set: s, Since: func(list, item string) time.Time { return time.Unix(int64(len(list)+len(item)), 0) }}
	own, host := h.All()
	if len(own) != 1 || own["git"].Folder != "git" || len(host.Items) != 1 || host.Folder != "" || !host.Since[0].Equal(time.Unix(int64(len(`{"way":"next_turn"}`)), 0)) {
		t.Errorf("%+v, %+v", own, host)
	}
}

// A list holds whatever another version or a hand wrote into it, and one such item
// takes nothing from the others.
func TestAnItemOfAnotherVersionRefusesNoFileAndEmptiesNoList(t *testing.T) {
	t.Parallel()
	s := set(t, `defaults.deliver = [{way = "sometimes"}, {way = "automatic", colour = "red", session = "git/1"}, `+turn+`, "messages"]`+"\n", "")
	l := Host{Set: s, Known: items.Known{Folders: []string{"git"}, Sessions: []string{"git/1"}}, Since: func(string, string) time.Time { return time.Time{} }}.Read("")
	if len(l.Items) != 4 || l.Items[0].Held == "" || l.Items[1].Held == "" || l.Items[2].Way != items.NextTurn || l.Items[3].Held == "" {
		t.Fatalf("%+v", l.Items)
	}
	if is, _ := Turns(s, "git", nil); is {
		t.Error("an item that is held begins turns")
	}
	for way, want := range map[string]bool{`"next_turn"`: false, `"manual"`: false, `"automatic"`: true, `"ask_first"`: true, `"scheduled", timing = {every = "1h"}`: true} {
		if got, _ := Turns(set(t, "defaults.deliver = [{way = "+way+"}]\n", ""), "git", nil); got != want {
			t.Errorf("%s: %v", way, got)
		}
	}
}

// An item that names a session has nestbox begin turns in that session's folder alone,
// whichever list the folder's own messages go by.
func TestAnItemWithASessionBeginsTurnsInItsFolderAlone(t *testing.T) {
	t.Parallel()
	const own = "[[folder]]\nshort = \"git\"\npath = \"/g\"\ndeliver = [{way = \"manual\"}]\n[[folder]]\nshort = \"docs\"\npath = \"/d\"\n"
	for session, want := range map[string]string{"git/1": "git", "studio/git/1": "git", "attic/git/1": "git", "docs/1": "docs", "git/new": "git", "new": "docs entry", "": "docs entry"} {
		item := `{way = "automatic"}`
		if session != "" {
			item = `{way = "automatic", session = "` + session + `"}`
		}
		s := set(t, "defaults.deliver = ["+item+"]\n", own)
		var got []string
		for _, f := range []string{"docs", "entry", "git"} {
			is, newOnly := Turns(s, f, []string{"studio", "attic"})
			if newOnly != (is && strings.HasSuffix(session, "new")) {
				t.Errorf("session %q: for new sessions alone in %s: %v", session, f, newOnly)
			}
			if is {
				got = append(got, f)
			}
		}
		if strings.Join(got, " ") != want {
			t.Errorf("session %q: in %v, want %s", session, got, want)
		}
	}
}

func TestOnlyWhatIsNewInAListIsCheckedAgainstTheHost(t *testing.T) {
	t.Parallel()
	k := items.Known{Folders: []string{"git"}, Sessions: []string{"git/1"}}
	const odd = `{way = "sometimes"}`
	for _, c := range []struct{ was, now, refused string }{
		{"[]", "[" + turn + "]", ""},
		{"[" + odd + "]", "[" + turn + ", " + odd + "]", ""},
		{"[]", "[" + turn + ", " + odd + "]", `item 2: way "sometimes" is not known: it is one of manual, next_turn, automatic, scheduled, ask_first`},
		{"[]", `[{way = "run"}]`, `item 1: way "run" is not known: it is one of manual, next_turn, automatic, scheduled, ask_first`},
		{"[]", `[{way = "next_turn", timing = {every = "1h"}}]`, "item 1: timing goes with way scheduled, not with next_turn"},
		{"[]", `[{way = "automatic", session = "git/99"}]`, "item 1: there is no session git/99; it is one of git/1"},
		{`[{way = "automatic", session = "git/99"}]`, `[{way = "automatic", session = "git/99"}, ` + turn + `]`, ""},
		{`[{way = "automatic", session = "git/99"}]`, `[{way = "automatic", session = "git/98"}]`, "item 1: there is no session git/98; it is one of git/1"},
		{"[]", `[{way = "automatic", session = "git/new"}]`, `item 1: the Claude Code in use opens no new session for messages`},
		{"[]", `["messages"]`, "item 1: an item is a table"},
	} {
		err := Refuse("git", c.was, c.now, k)
		if got := map[bool]string{true: "", false: "x"}[err == nil]; got != "" {
			got = err.Error()
			if got != c.refused {
				t.Errorf("%s -> %s: %q", c.was, c.now, got)
			}
		} else if c.refused != "" {
			t.Errorf("%s -> %s is not refused", c.was, c.now)
		}
	}
}

func TestAChangedListSaysWhatItsItemsDo(t *testing.T) {
	t.Parallel()
	auto := func(kv ...any) table {
		m := table{"way": "automatic"}
		for i := 0; i < len(kv); i += 2 {
			m[kv[i].(string)] = kv[i+1]
		}
		return m
	}
	noon := time.Date(2026, 12, 20, 9, 12, 0, 0, time.UTC)
	const (
		archived = "Once git/3 is archived, its messages wait in the inbox until an item names another session."
		newUsage = "Each new session that item 1 opens spends usage, about 48,000 tokens or more in its first turn."
		usage    = "Each turn that item 1 begins spends usage and reads the whole context of git/3."
	)
	for name, c := range map[string]struct {
		now, was, host []any
		waiting        map[int]Waiting
		mode           string
		want           []string
	}{
		"nothing":            {nil, []any{auto()}, nil, nil, "", nil},
		"manual":             {[]any{table{"way": "manual"}}, nil, nil, nil, "", nil},
		"no session":         {[]any{table{"way": "next_turn"}}, nil, nil, nil, "", []string{"Item 1 names no session: a message that was sent to none waits in the inbox."}},
		"replies have one":   {[]any{table{"way": "next_turn", "kind": "reply"}}, nil, nil, nil, "", nil},
		"never decides":      {[]any{table{"way": "next_turn", "kind": "reply"}, table{"way": "next_turn", "kind": "reply", "from": "docs"}}, nil, nil, nil, "", []string{"Item 2 never decides: item 1 takes all it matches."}},
		"matches nothing":    {[]any{table{"way": "next_turn", "kind": "webhook"}}, nil, nil, nil, "", []string{"Item 1 matches no message."}},
		"held":               {[]any{table{"way": "sometimes", "kind": "reply"}}, nil, nil, nil, "", []string{`Item 1 keeps its messages in the inbox: way "sometimes" is not known: it is one of manual, next_turn, automatic, scheduled, ask_first.`}},
		"a turn of its own":  {[]any{auto("session", "git/3")}, nil, nil, nil, "", []string{usage, archived}},
		"a new session":      {[]any{auto("session", "git/new")}, []any{auto("session", "git/1")}, nil, nil, "", []string{"What item 1 matches came into git/1 until now.", newUsage}},
		"its messages' own":  {[]any{auto("session", "new")}, nil, nil, nil, "default", []string{newUsage, "A new session in git asks before it runs commands, so its turn can wait there for your answer."}},
		"in default":         {[]any{auto("session", "git/3")}, nil, nil, nil, "default", []string{usage, "git/3 asks before it runs commands, so a turn can wait there for your answer.", archived}},
		"no turn in default": {[]any{table{"way": "next_turn", "session": "git/3"}}, nil, nil, nil, "default", []string{archived}},
		"dontAsk": {[]any{table{"way": "ask_first", "session": "git/3"}}, nil, nil, nil, "dontAsk",
			[]string{"git/3 is in the mode dontAsk, which denies the question: its messages come in when you next speak there.", archived}},
		"some wait": {[]any{table{"way": "next_turn", "session": "git/3"}}, nil, nil, map[int]Waiting{0: {14, noon}}, "",
			[]string{"14 messages are waiting and come in by item 1, the oldest from 2026-12-20 09:12.", archived}},
		"one waits": {[]any{table{"way": "next_turn", "session": "git/3"}}, nil, nil, map[int]Waiting{0: {1, noon}}, "",
			[]string{"1 message is waiting and comes in by item 1, the oldest from 2026-12-20 09:12.", archived}},
		"another session's": {[]any{table{"way": "next_turn", "from": "docs", "session": "git/3"}}, []any{table{"way": "manual", "from": "web", "session": "git/2"}, table{"way": "next_turn", "session": "git/1"}}, nil, nil, "",
			[]string{"What item 1 matches came into git/1 until now.", archived}},
		"the same session's": {[]any{table{"way": "next_turn", "from": "docs", "session": "git/3"}}, []any{table{"way": "next_turn", "session": "git/3"}}, nil, nil, "", []string{archived}},
		"an extension's": {[]any{auto("from", "extension:relay", "session", "git/3")}, nil, []any{table{"way": "next_turn"}}, nil, "",
			[]string{usage, "Claude tells you about the messages of relay and does not act on them; 'nestbox extensions set relay' changes that.",
				"Messages of relay for no folder go by defaults.deliver alone, where no item for them names a session.", archived}},
		"an extension's, told in one line": {[]any{auto("from", "extension:relay", "session", "git/3", "content", "one_line")}, nil, []any{auto("session", "git/3")}, nil, "", []string{usage, archived}},
		"an extension's, as requests":      {[]any{auto("from", "extension:ci", "session", "git/3")}, nil, []any{auto("session", "git/3")}, nil, "", []string{usage, archived}},
	} {
		got := Changed{Now: items.Read("git", c.now, nil), Was: items.Read("git", c.was, nil), Host: items.Read("", c.host, nil), Waiting: c.waiting,
			Data: func(x string) bool { return x == "relay" }, Mode: func(string) reach.Mode {
				return reach.Mode{Word: c.mode, Stops: c.mode == "default", Denies: c.mode == "dontAsk"}
			},
			SendersOnly: func(string) bool { return false }}.Says(time.UTC)
		if want := strings.Join(c.want, " "); got != want {
			t.Errorf("%s:\n%s\nwant\n%s", name, got, want)
		}
	}
	got := Changed{Now: items.Read("", []any{auto("session", "new")}, nil), Mode: func(string) reach.Mode { return reach.Mode{} }}.Says(time.UTC)
	if want := "Item 1 opens a new session in each message's own folder: a message of no folder waits in the inbox. " + newUsage; got != want {
		t.Errorf("in the host's list: %q", got)
	}
}

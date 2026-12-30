package app

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"nestbox/internal/changes"
	"nestbox/internal/core/change"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/coretest"
)

// An undoing loses no edit by hand that nestbox has not taken up yet: it takes back what
// its change did to the list, and the whole list only where that is as the change left it.
func TestAnUndoingLeavesAnEditByHandOfTheSameList(t *testing.T) {
	const flags = "settings set blacklist.flags "
	for name, c := range map[string]struct {
		before   []typedSetting
		change   string
		several  string // the change as one of several settings, in the place of change
		folder   bool   // the list is the folder's
		from, to string // the edit by hand
		want     string
	}{
		"a dropped item": {before: []typedSetting{{command: flags + "--add --a --add --b", answer: "y\n"}}, change: flags + "--drop --a",
			from: `["--b"]`, to: `["--b", "--mine"]`, want: `flags = ["--a", "--b", "--mine"]`},
		"a folder's list that followed the host's": {before: []typedSetting{{command: "settings set defaults.deliver --add '" + ofDocs + "'"}},
			change: "settings set folder.deliver --add '" + replies + "' --folder journal", folder: true,
			from: ofDocs + ", " + replies, to: ofDocs + ", " + replies + ", " + others, want: "deliver = [" + ofDocs + ", " + others + "]"},
		"items added among several settings": {several: `{"changes":[{"key":"blacklist.flags","add":["--a"]},{"key":"usage.interval","value":"20m"}]}`,
			from: `["--a"]`, to: `["--a", "--mine"]`, want: `flags = ["--mine"]`},
		"items dropped among several settings": {before: []typedSetting{{command: flags + "--add --a --add --b", answer: "y\n"}},
			several: `{"changes":[{"key":"blacklist.flags","drop":["--a"]},{"key":"usage.interval","value":"20m"}]}`,
			from:    `["--b"]`, to: `["--b", "--mine"]`, want: `flags = ["--a", "--b", "--mine"]`},
	} {
		t.Run(name, func(t *testing.T) {
			m := newMenuHost(t)
			m.all(t, c.before)
			if c.several != "" {
				if r := m.Call(coretest.Terminal(), true, changes.KindMany, json.RawMessage(c.several)); !r.OK {
					t.Fatalf("%+v", r)
				}
				m.all(t, []typedSetting{{command: "changes confirm " + m.records(t)[0].ID, answer: "y\n"}})
			} else {
				m.all(t, []typedSetting{{command: c.change, answer: "y\n"}})
			}
			file := m.Layout.HostSettings()
			if c.folder {
				file = m.Layout.FolderSettings()
			}
			s := m.file(t, file)
			if !strings.Contains(s, c.from) {
				t.Fatalf("no %s in\n%s", c.from, s)
			}
			if err := os.WriteFile(file, []byte(strings.Replace(s, c.from, c.to, 1)), 0o600); err != nil {
				t.Fatal(err)
			}
			m.all(t, []typedSetting{{command: "changes revert " + m.records(t)[0].ID, answer: "y\n"}})
			if s := m.file(t, file); !strings.Contains(s, c.want) {
				t.Errorf("want %s in\n%s", c.want, s)
			}
		})
	}
}

// Undoing an item of a delivery list, whose items are tables, leaves the others.
func TestUndoingAnItemOfADeliveryListLeavesTheOthers(t *testing.T) {
	m := newMenuHost(t)
	m.all(t, []typedSetting{{command: "settings set defaults.deliver --add '" + ofDocs + "'"}})
	first := m.records(t)[0].ID
	m.all(t, []typedSetting{{command: "settings set defaults.deliver --add '" + replies + "'"},
		{command: "changes revert " + first, last: "defaults.deliver is [" + replies + "]."},
		{command: "settings set defaults.deliver --drop '" + replies + "'", last: "defaults.deliver is []."}})
	drop := m.records(t)[0].ID
	m.all(t, []typedSetting{{command: "settings set defaults.deliver --add '" + others + "'"},
		{command: "changes revert " + drop, last: "defaults.deliver is [" + others + ", " + replies + "]."}})
}

// Undoing an undoing takes back what that did, and leaves what came in since; so among
// several settings, and where an item stands in the list twice.
func TestUndoingAnUndoingLeavesWhatCameInSince(t *testing.T) {
	const exclude = "settings set env.exclude "
	last := func(m *menuHost) string { return m.records(t)[0].ID }
	undo := func(m *menuHost, id, want string) {
		t.Helper()
		m.all(t, []typedSetting{{command: "changes revert " + id, answer: "y\n"}})
		if s := m.file(t, m.Layout.HostSettings()); !strings.Contains(s, want) {
			t.Errorf("want %s in\n%s", want, s)
		}
	}
	m := newMenuHost(t)
	m.all(t, []typedSetting{{command: exclude + "--add A --add B"}, {command: exclude + "--drop A"}})
	undo(m, last(m), `exclude = ["A", "B"]`)
	undoing := last(m)
	m.all(t, []typedSetting{{command: exclude + "--add C"}})
	undo(m, undoing, `exclude = ["B", "C"]`)

	m = newMenuHost(t)
	if r := m.Call(coretest.Terminal(), true, changes.KindMany, json.RawMessage(`{"changes":[{"key":"env.exclude","add":["A"]},{"key":"usage.interval","value":"20m"}]}`)); !r.OK {
		t.Fatalf("%+v", r)
	}
	undo(m, last(m), `host_name = "studio"`)
	undoing = last(m)
	m.all(t, []typedSetting{{command: exclude + "--add C"}})
	undo(m, undoing, `exclude = ["C", "A"]`)

	m = newMenuHost(t)
	m.all(t, []typedSetting{{command: exclude + `'["A", "A"]'`}, {command: exclude + "--drop A"}})
	drop := last(m)
	m.all(t, []typedSetting{{command: exclude + "--add B"}, {command: "changes revert " + drop, code: 2, says: []string{"there is nothing to undo"}}})
	if s := m.file(t, m.Layout.HostSettings()); !strings.Contains(s, `exclude = ["A", "B"]`) {
		t.Errorf("the item that came in since is gone:\n%s", s)
	}
}

// An item that comes back takes the place it had, since the first item of a delivery list
// that takes a message decides: before the nearest that followed it and is still there,
// else behind the nearest that stood before it, else at the end.
func TestAnItemThatComesBackTakesThePlaceItHad(t *testing.T) {
	const exclude = "settings set env.exclude "
	for name, c := range map[string]struct {
		was, drop, since, want string
	}{
		"before the one that followed it":        {`["A", "B", "C"]`, "--drop B", "--add D", `["A", "B", "C", "D"]`},
		"the first one":                          {`["A", "B"]`, "--drop A", "--add D", `["A", "B", "D"]`},
		"behind the one that stood before it":    {`["A", "B", "C"]`, "--drop B", "--drop C", `["A", "B"]`},
		"behind that, before what came since":    {`["A", "B"]`, "--drop B", "--add D", `["A", "B", "D"]`},
		"the one that followed it is gone":       {`["A", "B", "ALL"]`, "--drop A", "--drop B", `["A", "ALL"]`},
		"the one before it is gone":              {`["A", "B", "C"]`, "--drop C", `'["A", "D"]'`, `["A", "C", "D"]`},
		"neither is there":                       {`["A", "B", "C"]`, "--drop B", `'["D"]'`, `["D", "B"]`},
		"two that stood beside one another":      {`["A", "B", "C", "D"]`, "--drop C --drop B", "--add E", `["A", "B", "C", "D", "E"]`},
		"two apart":                              {`["A", "B", "C", "D"]`, "--drop A --drop D", "--add E", `["A", "B", "C", "D", "E"]`},
		"two at the end, before what came since": {`["A", "B", "C"]`, "--drop B --drop C", "--add E", `["A", "B", "C", "E"]`},
	} {
		m := newMenuHost(t)
		m.all(t, []typedSetting{{command: exclude + "'" + c.was + "'"}, {command: exclude + c.drop}})
		drop := m.records(t)[0].ID
		m.all(t, []typedSetting{{command: exclude + c.since}, {command: "changes revert " + drop}})
		if s := m.file(t, m.Layout.HostSettings()); !strings.Contains(s, "exclude = "+c.want+"\n") {
			t.Errorf("%s: want %s in\n%s", name, c.want, s)
		}
	}
	m := newMenuHost(t)
	m.all(t, []typedSetting{{command: "settings set defaults.deliver --add '" + ofDocs + "' --add '" + replies + "'"}, {command: "settings set defaults.deliver --drop '" + ofDocs + "'"}})
	drop := m.records(t)[0].ID
	m.all(t, []typedSetting{{command: "settings set defaults.deliver --add '" + others + "'"},
		{command: "changes revert " + drop, last: "defaults.deliver is [" + ofDocs + ", " + replies + ", " + others + "]."}})
}

// The undoing of a value writes over no edit by hand of the same setting that waits: it is
// refused and names it, alone and among several settings, also where the edit comes
// between the question and the yes. An edit of another setting is not in the way.
func TestUndoingAValueIsRefusedWhileAnEditByHandOfItWaits(t *testing.T) {
	hand := func(m *menuHost, from, to string) {
		t.Helper()
		s := m.file(t, m.Layout.HostSettings())
		if !strings.Contains(s, from) {
			t.Fatalf("no %s in\n%s", from, s)
		}
		if err := os.WriteFile(m.Layout.HostSettings(), []byte(strings.Replace(s, from, to, 1)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	still := func(m *menuHost, want string) {
		t.Helper()
		if s := m.file(t, m.Layout.HostSettings()); !strings.Contains(s, want) {
			t.Errorf("no %s in\n%s", want, s)
		}
	}
	m := newMenuHost(t)
	m.all(t, []typedSetting{{command: "settings set backup.destination ~/copies", answer: "y\n"}})
	id := m.records(t)[0].ID
	hand(m, `"~/copies"`, `"~/mine"`)
	m.all(t, []typedSetting{{command: "changes revert " + id, code: 1, says: []string{"backup.destination was edited by hand in host.toml, and that is not confirmed yet; nestbox changes lists it once it is taken up"}}})
	still(m, `"~/mine"`)
	m.Advance(time.Minute) // taken up, it waits for its yes
	m.all(t, []typedSetting{{command: "changes revert " + id, code: 1, says: []string{"it waits as " + m.records(t)[0].ID}}})
	still(m, `"~/mine"`)

	m = newMenuHost(t)
	m.all(t, []typedSetting{{command: "settings set backup.destination ~/copies", answer: "y\n"}})
	id = m.records(t)[0].ID
	if r := m.Call(coretest.Terminal(), true, coredecl.OpRevert, change.IDArgs{ID: id}); !r.OK {
		t.Fatalf("%+v", r)
	}
	hand(m, `"~/copies"`, `"~/mine"`)
	m.all(t, []typedSetting{{command: "changes confirm " + m.records(t)[0].ID, answer: "y\n", code: 1, says: []string{"backup.destination was edited by hand"}}})
	still(m, `"~/mine"`)

	m = newMenuHost(t)
	m.all(t, []typedSetting{{command: "settings set usage.interval 20m"}})
	id = m.records(t)[0].ID
	hand(m, "20m", "30m")
	m.all(t, []typedSetting{{command: "changes revert " + id, code: 1, says: []string{"usage.interval was edited by hand"}}})
	still(m, "30m")

	m = newMenuHost(t)
	if r := m.Call(coretest.Terminal(), true, changes.KindMany, json.RawMessage(`{"changes":[{"key":"usage.interval","value":"20m"},{"key":"usage.record","value":"true"}]}`)); !r.OK {
		t.Fatalf("%+v", r)
	}
	id = m.records(t)[0].ID
	hand(m, "20m", "30m")
	m.all(t, []typedSetting{{command: "changes revert " + id, code: 1, says: []string{"usage.interval was edited by hand"}}})
	still(m, "30m")

	// The undoing of an edit by hand itself, with a later one of the same setting waiting.
	m = newMenuHost(t)
	m.all(t, []typedSetting{{command: "settings set usage.interval 15m"}})
	hand(m, "15m", "20m")
	m.Advance(time.Minute)
	id = m.records(t)[0].ID
	hand(m, "20m", "30m")
	m.all(t, []typedSetting{{command: "changes revert " + id, answer: "y\n", code: 1, says: []string{"usage.interval was edited by hand"}}})
	still(m, "30m")
	hand(m, "30m", "20m")
	m.all(t, []typedSetting{{command: "changes revert " + id, answer: "y\n"}})
	still(m, "15m")

	m = newMenuHost(t)
	m.all(t, []typedSetting{{command: "settings set usage.interval 20m"}})
	id = m.records(t)[0].ID
	hand(m, "schema = 2\n", "schema = 2 # mine\n")
	m.all(t, []typedSetting{{command: "changes revert " + id, last: "usage.interval is 10m."}})
	still(m, "# mine")
}

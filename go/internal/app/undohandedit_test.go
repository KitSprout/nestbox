package app

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"nestbox/internal/changes"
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
			from: `["--b"]`, to: `["--b", "--mine"]`, want: `flags = ["--b", "--mine", "--a"]`},
		"a folder's list that followed the host's": {before: []typedSetting{{command: "settings set defaults.deliver --add '" + ofDocs + "'"}},
			change: "settings set folder.deliver --add '" + replies + "' --folder journal", folder: true,
			from: ofDocs + ", " + replies, to: ofDocs + ", " + replies + ", " + others, want: "deliver = [" + ofDocs + ", " + others + "]"},
		"items added among several settings": {several: `{"changes":[{"key":"blacklist.flags","add":["--a"]},{"key":"usage.interval","value":"20m"}]}`,
			from: `["--a"]`, to: `["--a", "--mine"]`, want: `flags = ["--mine"]`},
		"items dropped among several settings": {before: []typedSetting{{command: flags + "--add --a --add --b", answer: "y\n"}},
			several: `{"changes":[{"key":"blacklist.flags","drop":["--a"]},{"key":"usage.interval","value":"20m"}]}`,
			from:    `["--b"]`, to: `["--b", "--mine"]`, want: `flags = ["--b", "--mine", "--a"]`},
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

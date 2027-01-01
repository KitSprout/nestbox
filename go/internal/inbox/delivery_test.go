package inbox_test

import (
	"reflect"
	"testing"

	"nestbox/internal/core"
	"nestbox/internal/core/records"
)

func TestTheOtherModulesAreToldWhatIsSetToComeIntoAFolder(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{settings: "defaults.deliver = [{way = \"next_turn\"}]\nentry.deliver = [{kind = \"message\", way = \"ask_first\"}]\n",
		folders: "[[folder]]\nshort = \"notes\"\npath = \"/srv/notes\"\n[[folder]]\nshort = \"web\"\npath = \"/srv/web\"\ndeliver = []\n" +
			"[[folder]]\nshort = \"docs\"\npath = \"/srv/docs\"\ndeliver = [{way = \"next_turn\"}, {from = \"web\", way = \"automatic\"}]\n"})
	turn := map[string]any{"way": "next_turn"}
	for folder, want := range map[string]records.Delivery{
		"notes":          {Items: []any{turn}, Brings: true}, // the host's
		"web":            {Items: []any{}},                   // one of its own that is empty
		"docs":           {Items: []any{turn, map[string]any{"from": "web", "way": "automatic"}}, Turns: true, Brings: true},
		core.EntryFolder: {Items: []any{map[string]any{"kind": "message", "way": "ask_first"}}, Turns: true, Brings: true},
		"ghost":          {Items: []any{turn}, Brings: true},
	} {
		if got := records.DeliveryOf(w.c, folder); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %+v, want %+v", folder, got, want)
		}
	}
}

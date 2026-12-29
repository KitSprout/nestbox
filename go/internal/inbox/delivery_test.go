package inbox_test

import (
	"reflect"
	"testing"

	"nestbox/internal/core"
)

func TestTheOtherModulesAreToldWhatIsSetToComeIntoAFolder(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{settings: "defaults.subscribe = [\"messages\"]\nentry.subscribe = [{kind = \"message\", when = \"ask\"}]\n",
		folders: "[[folder]]\nshort = \"notes\"\npath = \"/srv/notes\"\n[[folder]]\nshort = \"web\"\npath = \"/srv/web\"\nsubscribe = []\n" +
			"[[folder]]\nshort = \"docs\"\npath = \"/srv/docs\"\nsubscribe = [\"direct\", {from = \"web\", when = \"auto\"}]\n"})
	for folder, want := range map[string]core.Delivery{
		"notes":          {Items: []any{"messages"}}, // the host's
		"web":            {Items: []any{}},           // one of its own that is empty
		"docs":           {Items: []any{"direct", map[string]any{"from": "web", "when": "auto"}}, Turns: true},
		core.EntryFolder: {Items: []any{map[string]any{"kind": "message", "when": "ask"}}, Turns: true},
	} {
		if got := core.DeliveryOf(w.c, folder); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %+v, want %+v", folder, got, want)
		}
	}
	if got := core.DeliveryOf(w.c, "ghost"); !reflect.DeepEqual(got.Items, []any{"messages"}) {
		t.Errorf("a folder that is not listed: %+v", got)
	}
}

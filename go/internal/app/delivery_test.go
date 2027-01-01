package app

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nestbox/internal/changes"
	"nestbox/internal/folders"
	"nestbox/internal/layout"
)

// What the inbox says of a folder's list reaches the modules that ask it, in the
// program as it is put together.
func TestTheFolderListOfTheProgramShowsWhatComesIntoAFolder(t *testing.T) {
	t.Parallel()
	lay := layout.Layout{Data: filepath.Join(t.TempDir(), "nestbox")}
	putFile(t, lay.HostSettings(), "schema = 2\n[defaults]\ndeliver = [{way = \"next_turn\"}]\n")
	w := startCoreAt(t, lay, soonAfter)
	var got folders.ListReply
	if r := asked(t, w, folders.OpList, nil); !r.OK || json.Unmarshal(r.Data, &got) != nil || len(got.Folders) == 0 {
		t.Fatalf("%+v", r)
	}
	if list := got.Folders[0].Deliver; len(list) != 1 || fmt.Sprint(list[0]) != "map[way:next_turn]" {
		t.Errorf("the entry has %v", list)
	}
	quiet(t, w)
}

// A delivery list is checked where it is set, by whatever way: an item that nestbox
// cannot do is refused in words that do not offer it, and the lists stay.
func TestAnItemThatNestboxCannotDoIsRefusedWhereItIsSet(t *testing.T) {
	t.Parallel()
	lay := layout.Layout{Data: filepath.Join(t.TempDir(), "nestbox")}
	const text = "schema = 2\n[defaults]\ndeliver = [{way = \"next_turn\"}]\n"
	putFile(t, lay.HostSettings(), text)
	w := startCoreAt(t, lay, soonAfter)
	for value, want := range map[string]string{
		`[{way = "new"}]`: "item 1: ",
		`[{way = "next_turn", session = "entry/new"}]`:   "item 1: a new session goes with way automatic or scheduled",
		`[{way = "automatic", session = "gone/new"}]`:    "item 1: session names the folder \"gone\", which is not listed",
		`[{way = "automatic", session = "entry/7"}]`:     "item 1: there is no session entry/7",
		`[{way = "next_turn", timing = {every = "1h"}}]`: "item 1: timing goes with way scheduled",
	} {
		for kind, content := range map[string]any{
			changes.KindSetting: setting{Key: "defaults.deliver", Value: value},
			changes.KindMany:    map[string]any{"changes": []setting{{Key: "defaults.deliver", Value: value}}},
		} {
			r := asked(t, w, kind, content)
			if r.OK || !strings.Contains(r.Error.Message, want) {
				t.Errorf("%s by %s: %+v", value, kind, r.Error)
			}
		}
	}
	quiet(t, w)
	if b, _ := os.ReadFile(lay.HostSettings()); string(b) != text {
		t.Errorf("the file is\n%s", b)
	}
}

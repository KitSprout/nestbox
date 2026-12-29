package app

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"nestbox/internal/folders"
	"nestbox/internal/layout"
)

// What the inbox says of a folder's list reaches the modules that ask it, in the
// program as it is put together.
func TestTheFolderListOfTheProgramShowsWhatComesIntoAFolder(t *testing.T) {
	t.Parallel()
	lay := layout.Layout{Data: filepath.Join(t.TempDir(), "nestbox")}
	putFile(t, lay.HostSettings(), "schema = 2\n[defaults]\nsubscribe = [\"messages\"]\n")
	w := startCoreAt(t, lay, soonAfter)
	var got folders.ListReply
	if r := asked(t, w, folders.OpList, nil); !r.OK || json.Unmarshal(r.Data, &got) != nil || len(got.Folders) == 0 {
		t.Fatalf("%+v", r)
	}
	if list := got.Folders[0].Subscribe; len(list) != 1 || list[0] != "messages" {
		t.Errorf("the entry has %v", list)
	}
	quiet(t, w)
}

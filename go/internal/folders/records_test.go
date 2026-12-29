package folders_test

import (
	"testing"

	"nestbox/internal/core/records"
	"nestbox/internal/folders"
	"nestbox/internal/store"
)

func TestOtherModulesReadTheFoldersNamesAndTheHostNamesThroughTheCore(t *testing.T) {
	w := newWorld(t)
	web := w.dir("web")
	p, r := w.propose(folders.KindAdd, folders.AddContent{Path: web})
	if !r.OK {
		t.Fatalf("proposal %+v", r)
	}
	w.confirm(p)
	var got records.FolderRecords
	if err := w.c.Tx(func(tx *store.Tx) (err error) { got, err = records.Folders(w.c, tx); return }); err != nil {
		t.Fatal(err)
	}
	if len(got.Known) != 1 || got.Known[0] != (records.KnownFolder{Short: "web", Path: web}) {
		t.Fatalf("known folders: %+v", got.Known)
	}
	if len(got.HostNames) != 1 || got.HostNames[0] != w.c.Host() {
		t.Fatalf("host names: %v", got.HostNames)
	}
}

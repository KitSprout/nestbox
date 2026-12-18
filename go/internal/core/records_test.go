package core_test

import (
	"testing"

	"nestbox/internal/core"
	"nestbox/internal/coretest"
	"nestbox/internal/store"
)

func TestRecordsAreReadThroughTheReadersTheOwningModulesContribute(t *testing.T) {
	var reader core.Core
	owner := &testModule{name: "owner", start: func(c core.Core) error {
		c.Contribute(core.SessionReader(func(*store.Tx) ([]core.SessionRecord, error) {
			return []core.SessionRecord{{ID: "c1", Active: true}}, nil
		}))
		c.Contribute(core.FolderReader(func(*store.Tx) (core.FolderRecords, error) {
			return core.FolderRecords{Known: []core.KnownFolder{{Short: "web", Path: "/w"}}, HostNames: []string{"box"}}, nil
		}))
		return nil
	}}
	user := &testModule{name: "user", start: func(c core.Core) error { reader = c; return nil }}
	coretest.New(t, coretest.Options{NoKeeper: true}, owner, user)
	err := reader.Tx(func(tx *store.Tx) error {
		cs, err := core.Sessions(reader, tx)
		if err != nil || len(cs) != 1 || cs[0].ID != "c1" || !cs[0].Active {
			t.Errorf("sessions: %+v %v", cs, err)
		}
		fs, err := core.Folders(reader, tx)
		if err != nil || len(fs.Known) != 1 || fs.HostNames[0] != "box" {
			t.Errorf("folders: %+v %v", fs, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestRecordsWithoutAReaderAreAnError(t *testing.T) {
	var reader core.Core
	user := &testModule{name: "user", start: func(c core.Core) error { reader = c; return nil }}
	coretest.New(t, coretest.Options{NoKeeper: true}, user)
	_ = reader.Tx(func(tx *store.Tx) error {
		if _, err := core.Sessions(reader, tx); err == nil {
			t.Error("sessions read without a reader")
		}
		if _, err := core.Folders(reader, tx); err == nil {
			t.Error("folders read without a reader")
		}
		return nil
	})
}

func TestASessionIsNamedByItsAddressAndByItsIdOnlyWhenItHasNone(t *testing.T) {
	var reader core.Core
	owner := &testModule{name: "owner", start: func(c core.Core) error {
		c.Contribute(core.SessionReader(func(*store.Tx) ([]core.SessionRecord, error) {
			return []core.SessionRecord{{ID: "cse_a", LocalID: "loc-a", Address: "box/entry/1"}, {ID: "cse_b"}}, nil
		}))
		return nil
	}}
	user := &testModule{name: "user", start: func(c core.Core) error { reader = c; return nil }}
	coretest.New(t, coretest.Options{NoKeeper: true}, owner, user)
	var names map[string]string
	_ = reader.Tx(func(tx *store.Tx) error { names = core.SessionAddresses(reader, tx); return nil })
	for _, c := range []struct{ id, folder, want string }{
		{"cse_a", "entry", "box/entry/1"},
		{"loc-a", "", "box/entry/1"},
		{"cse_b", "web", "session cse_b in web"},
		{"cse_c", "", "session cse_c"},
	} {
		if got := core.SessionName(names, c.id, c.folder); got != c.want {
			t.Errorf("%s: %q, want %q", c.id, got, c.want)
		}
	}
}

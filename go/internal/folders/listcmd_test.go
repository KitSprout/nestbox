package folders_test

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/folders"
	"nestbox/internal/settings"
)

func commandNamed(t *testing.T, name string) decl.Command {
	t.Helper()
	d := decl.New(folders.Name)
	folders.New().Declare(d)
	for _, c := range d.Commands() {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("no command %q", name)
	return decl.Command{}
}

func TestTheFolderListShowsTheEntryFirstThenEachFolderWithPathStateAndExpiry(t *testing.T) {
	w := newWorld(t)
	web, api := w.dir("web"), w.dir("api")
	a := w.add(web, "")
	b := w.do(folders.KindAdd, folders.AddContent{Path: api, Expires: &folders.ExpiryContent{At: "48h", Action: "remove"}})
	bShort := w.shortOf(b.ID)
	w.do(folders.KindState, folders.StateContent{Folder: a, State: "disabled", Now: true})

	r := w.h.Call(coretest.Terminal(), false, folders.OpList, nil)
	if !r.OK {
		t.Fatalf("list: %+v", r.Error)
	}
	var got folders.ListReply
	w.h.Decode(r, &got)
	if got.Schema != 1 || got.Host == "" {
		t.Fatalf("header %+v", got)
	}
	if len(got.Folders) != 3 || got.Folders[0].Short != core.EntryFolder ||
		got.Folders[0].Path != w.h.Layout.Entry || got.Folders[0].State != "enabled" || got.Folders[0].Expires != nil {
		t.Fatalf("folders %+v", got.Folders)
	}
	byShort := map[string]folders.ListedFolder{}
	for _, f := range got.Folders {
		byShort[f.Short] = f
	}
	if f := byShort[a]; f.Path != web || f.State != "disabled" || f.Expires != nil {
		t.Fatalf("%s: %+v", a, f)
	}
	f := byShort[bShort]
	if f.Path != api || f.State != "enabled" || f.Expires == nil || f.Expires.Action != "remove" ||
		!f.Expires.At.Equal(coretest.Start.Add(48*time.Hour)) {
		t.Fatalf("%s: %+v", bShort, f)
	}
}

func TestTheFolderListCommandDeclaresItsColumnsAndKey(t *testing.T) {
	c := commandNamed(t, "folders")
	if c.List == nil || c.List.Rows != "folders" || c.List.Key != "folder" || c.List.Limit != 0 {
		t.Fatalf("list %+v", c.List)
	}
	var heads []string
	for _, col := range c.List.Columns {
		heads = append(heads, col.Head)
	}
	if got := strings.Join(heads, " | "); got != "FOLDER | PATH | STATE | EXPIRES | ON EXPIRY | SUBSCRIBE" {
		t.Fatalf("columns %s", got)
	}
}

func TestTheFolderListIsAQueryAndIsNeverCut(t *testing.T) {
	d := decl.New(folders.Name)
	folders.New().Declare(d)
	for _, op := range d.Ops() {
		if op.Name == folders.OpList && op.Kind != decl.Query {
			t.Fatalf("%s is not a query", op.Name)
		}
	}
	c := commandNamed(t, "folders")
	if c.Kind != decl.CommandQuery || c.Op != folders.OpList {
		t.Fatalf("command %+v", c)
	}
	for _, f := range c.Flags {
		if f.Name == "limit" {
			t.Fatal("the folder list takes no limit")
		}
	}
}

func TestTheFolderListShowsEachFoldersSubscriptionInEffect(t *testing.T) {
	w := newWorld(t)
	web, api := w.add(w.dir("web"), ""), w.add(w.dir("api"), "")
	set := func(file settings.File, short, path, value string) {
		t.Helper()
		if _, err := w.c.SettingsFiles().Edit(file, func(src []byte) ([]byte, error) {
			return settings.SetText(src, file, short, path, value)
		}); err != nil {
			t.Fatal(err)
		}
	}
	set(settings.HostFile, "", "defaults.subscribe", `["direct"]`)
	set(settings.FoldersFile, web, "subscribe", `["events", { kind = "event", code = "disk_low", when = "start" }]`)
	set(settings.HostFile, "", "entry.subscribe", `["messages"]`)

	var got folders.ListReply
	w.h.Decode(w.h.Call(coretest.Terminal(), false, folders.OpList, nil), &got)
	want := map[string][]any{
		core.EntryFolder: {"messages"},
		web:              {"events", map[string]any{"kind": "event", "code": "disk_low", "when": "start"}},
		api:              {"direct"}, // the host default
	}
	for _, f := range got.Folders {
		if !reflect.DeepEqual(f.Subscribe, want[f.Short]) {
			t.Errorf("%s subscribes %v, want %v", f.Short, f.Subscribe, want[f.Short])
		}
	}
}

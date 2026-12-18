package resources_test

import (
	"strings"
	"testing"

	"nestbox/internal/decl"
	"nestbox/internal/resources"
)

func declared(t *testing.T) *decl.Decl {
	t.Helper()
	d := decl.New(resources.Name)
	resources.New().Declare(d)
	return d
}

func TestTheDiagnosticCommandsAreDeclared(t *testing.T) {
	got := map[string]decl.Command{}
	for _, c := range declared(t).Commands() {
		got[c.Name] = c
	}
	for _, name := range []string{"logs", "diag perf", "diag bundle", "settings keys"} {
		c, ok := got[name]
		if !ok || c.Kind != decl.CommandQuery || c.Help == "" {
			t.Errorf("command %q: %+v", name, c)
		}
	}
	if got["logs"].Op != resources.OpLogs {
		t.Errorf("logs calls %q", got["logs"].Op)
	}
	for _, f := range []string{"comp", "folder", "level", "since", "cid", "debug", "for"} {
		found := false
		for _, fl := range got["logs"].Flags {
			found = found || fl.Name == f
		}
		if !found {
			t.Errorf("logs has no --%s", f)
		}
	}
}

func TestTheKeyListIsATableOfEachKeyWithItsDefaultAndMeaning(t *testing.T) {
	var keys decl.Command
	for _, c := range declared(t).Commands() {
		if c.Name == "settings keys" {
			keys = c
		}
	}
	if keys.List == nil || keys.Op != "" || keys.Render != nil || len(keys.Flags) != 0 {
		t.Fatalf("the key list: %+v", keys)
	}
	var fields []string
	for _, c := range keys.List.Columns {
		fields = append(fields, c.Field)
	}
	want := []string{"name", "default", "scope", "confirmation", "effect", "description"}
	if strings.Join(fields, ",") != strings.Join(want, ",") || keys.List.Key != "name" {
		t.Errorf("columns %v, -q key %q", fields, keys.List.Key)
	}
	// A reserved key says so in its meaning, not in a column of its own
	// that is empty in nearly every row; a default is never cut.
	if m := keys.List.Columns[5]; m.Note != "reserved" || m.NoteLabel == "" || !keys.List.Columns[1].Key {
		t.Errorf("the meaning column %+v, the default column %+v", m, keys.List.Columns[1])
	}
}

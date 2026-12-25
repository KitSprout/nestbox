package values

import (
	"reflect"
	"strings"

	"nestbox/internal/core"
	"nestbox/internal/decl"
	"nestbox/internal/settings"
)

// KeyNamed finds a declared settings key by its name among every module's
// declarations.
func KeyNamed(c core.Core, name string) (decl.Key, bool) {
	for _, d := range c.Declarations() {
		for _, k := range d.Keys() {
			if k.Name() == name {
				return k, true
			}
		}
	}
	return nil, false
}

// Text is a key's value in set as TOML text, for a folder key of the
// folder short; "" for an unset value. Keys are typed; the value is read
// through the key's own For or Get.
func Text(k decl.Key, set *settings.Set, short string) string {
	v := reflect.ValueOf(k)
	var got []reflect.Value
	if k.Scope() == decl.Folder {
		f := v.MethodByName("For")
		if !f.IsValid() {
			return ""
		}
		got = f.Call([]reflect.Value{reflect.ValueOf(set), reflect.ValueOf(short)})
	} else {
		f := v.MethodByName("Get")
		if !f.IsValid() {
			return ""
		}
		got = f.Call([]reflect.Value{reflect.ValueOf(set)})
	}
	t := v.MethodByName("Text")
	if len(got) != 1 || !t.IsValid() {
		return ""
	}
	out := t.Call(got)
	s, _ := out[0].Interface().(string)
	return s
}

// FolderPath is a listed folder's path, or the entry's working folder.
func FolderPath(c core.Core, short string) (string, bool) {
	if short == core.EntryFolder {
		return c.Layout().Entry, true
	}
	set := c.Settings()
	if !set.HasFolder(short) {
		return "", false
	}
	k, ok := KeyNamed(c, "folder.path")
	if !ok {
		return "", false
	}
	if kk, ok := k.(*settings.Key[string]); ok {
		return kk.For(set, short), true
	}
	return "", false
}

// StartMode is the start mode of the folder short, or of the entry, in set:
// "" when it has none.
func StartMode(c core.Core, set *settings.Set, short string) string {
	name := "folder.permission_mode"
	if short == core.EntryFolder {
		name = "entry.permission_mode"
	}
	k, ok := KeyNamed(c, name)
	if !ok {
		return ""
	}
	return strings.Trim(Text(k, set, short), `"`)
}

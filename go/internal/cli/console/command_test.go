package console

import (
	"reflect"
	"testing"

	"nestbox/internal/decl"
)

// help all writes each command's form without its options, an alternative
// that is an option included, and an argument's name in words as the
// command's help and usage line write it.
func TestHelpAllWritesAFormWithoutItsOptionsAndArgumentsInWords(t *testing.T) {
	for syn, want := range map[string]string{
		"nestbox backup restore <address-or-id> | --folder <name> [--to <path>]": "backup restore <address-or-id>",
		"nestbox settings put <key_path> [<value>] [--user | --entry]":           "settings put <key path> [<value>]",
		"nestbox settings set [<key> [<value>]] [--remove | --add <item>]":       "settings set [<key> [<value>]]",
		"nestbox expire <name> [<time> <action>] [--cancel]":                     "expire <name> [<time> <action>]",
	} {
		if got := ShortForm(Command{Command: decl.Command{Synopsis: syn}}); got != want {
			t.Errorf("%s: %q, want %q", syn, got, want)
		}
	}
	if got := ShownForm("nestbox settings put <key_path> [<value>]"); got != "nestbox settings put <key path> [<value>]" {
		t.Errorf("the usage form %q", got)
	}
}

func TestArgumentsInTheSameBracketsComeTogether(t *testing.T) {
	for syn, want := range map[string][]Positional{
		"nestbox put [<key> [<value>]] [--folder <name>]": {{Name: "key", Optional: true}, {Name: "value", Optional: true}},
		"nestbox put [<key> <value>] [--folder <name>]":   {{Name: "key", Optional: true}, {Name: "value", Optional: true, With: true}},
		"nestbox put <key> [<value>]":                     {{Name: "key"}, {Name: "value", Optional: true}},
		"nestbox put [<key>] [<value>]":                   {{Name: "key", Optional: true}, {Name: "value", Optional: true}},
	} {
		c := decl.Command{Name: "put", Synopsis: syn, Flags: []decl.Flag{{Name: "folder", Value: "name"}}}
		if got := Positionals(c); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %+v", syn, got)
		}
	}
}

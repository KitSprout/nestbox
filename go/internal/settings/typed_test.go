package settings_test

import (
	"reflect"
	"testing"

	"nestbox/internal/decl"
	"nestbox/internal/settings"
)

func TestAKeySaysWhatItsOwnPlaceHoldsAndWhatCountsWithoutIt(t *testing.T) {
	s := parse(t, files(hostTOML, foldersTOML, rulesTOML))
	for _, c := range []struct {
		key           settings.Placed
		folder        string
		own, under    string
		fromTheHostIs bool
	}{
		{updateClaude, "", `"off"`, `"auto"`, false},
		{usageInterval, "", "", `"10m"`, false},
		{folderCapacity, "work", "16", "8", true},
		{folderCapacity, "notes", "", "8", true},
		{entryCapacity, "", "4", "8", true},
		{defaultsCapacity, "", "8", "", false},
		{untargeted, "", `"work"`, `""`, false},
		{extraFlags, "work", `["--verbose"]`, "[]", false},
	} {
		if got := c.key.Own(s, c.folder); got != c.own {
			t.Errorf("own of %v for %q: %s, not %s", c.key.(decl.Key).Name(), c.folder, got, c.own)
		}
		if got, host := c.key.Under(s); got != c.under || host != c.fromTheHostIs {
			t.Errorf("under %v: %s, from the host %v", c.key.(decl.Key).Name(), got, host)
		}
	}
}

func TestAKeySaysHowItsValueIsGiven(t *testing.T) {
	page := decl.ListPage{Op: "items_page", Label: "The items"}
	items := settings.Items("defaults.items", []any{}, decl.Host, settings.OnPage(page))
	folders := settings.Inherit("folder.items", decl.Folder, items)
	for _, c := range []struct {
		key     settings.Placed
		form    settings.Form
		choices []string
	}{
		{protectFiles, settings.FormSwitch, nil},
		{updateClaude, settings.FormChoice, []string{"auto", "off"}},
		{usageInterval, settings.FormText, nil},
		{logRetention, settings.FormText, nil},
		{folderCapacity, settings.FormText, nil},
		{extraFlags, settings.FormList, nil},
		{remindDays, settings.FormList, nil},
		{dispatch, settings.FormTable, nil},
		{folderExpires, settings.FormTable, nil},
		{items, settings.FormItems, nil},
		{folders, settings.FormItems, nil},
	} {
		if form, choices := c.key.Form(); form != c.form || !reflect.DeepEqual(choices, c.choices) {
			t.Errorf("%v: %v %v", c.key.(decl.Key).Name(), form, choices)
		}
	}
	if folders.Page() != page || dispatch.Page() != (decl.ListPage{}) {
		t.Errorf("the pages: %v, %v", folders.Page(), dispatch.Page())
	}
}

func TestAValueIsShownAsItIsTypedAndReadBack(t *testing.T) {
	for _, c := range []struct {
		key         decl.Key
		toml, typed string
	}{
		{usageInterval, `"1440m"`, "1d"},
		{updateClaude, `"off"`, "off"},
		{defaultsCapacity, "8", "8"},
		{defaultsCapacity, "", ""},
		{untargeted, `""`, ""},
		{extraFlags, `["--verbose", "--add-dir=/a b"]`, "--verbose, --add-dir=/a b"},
		{extraFlags, `["--tools=a,b"]`, `["--tools=a,b"]`},
		{extraFlags, "[]", ""},
		{remindDays, "[7, 3, 1]", "7, 3, 1"},
	} {
		if got := settings.Typed(c.toml); got != c.typed {
			t.Errorf("%s is shown as %q, not %q", c.toml, got, c.typed)
			continue
		}
		if c.typed == "" {
			continue
		}
		got, err := settings.ParseTyped(c.key, c.typed)
		want, _ := settings.ParseText(c.key, c.toml)
		if err != nil || got != want {
			t.Errorf("%q is read as %s, not %s (%v)", c.typed, got, want, err)
		}
	}
	for key, typed := range map[decl.Key]string{usageInterval: "often", remindDays: "7, soon", updateClaude: "maybe"} {
		if got, err := settings.ParseTyped(key, typed); err == nil {
			t.Errorf("%s: %q was taken as %s", key.Name(), typed, got)
		}
	}
	if got, err := settings.ParseTyped(extraFlags, " --a ,, --b,"); err != nil || got != `["--a", "--b"]` {
		t.Errorf("%s %v", got, err)
	}
}

// What a list holds that this version does not know is written as it was read, a date or a
// time without a zone too.
func TestAnItemIsWrittenAsItWasRead(t *testing.T) {
	const text = `[{ a = 2026-12-01, b = 2026-12-01T08:30:00, c = 08:30:00.5, d = 2026-12-01T08:30:00+08:00, e = 3, f = 3.0, g = [1, "x"], h = { i = true } }]`
	items := settings.Items("defaults.items", []any{}, decl.Host)
	list, err := items.Read(text)
	if err != nil || items.Text(list) != text {
		t.Errorf("%v\n%s\nwant\n%s", err, items.Text(list), text)
	}
	if list, err := items.Read(""); err != nil || len(list) != 0 {
		t.Errorf("none: %v %v", list, err)
	}
}

package settings_test

import (
	"strings"
	"testing"

	"nestbox/internal/settings"
)

func changeTexts(cs []settings.Change) []string {
	var out []string
	for _, c := range cs {
		out = append(out, c.String())
	}
	return out
}

func TestTheDifferenceIsListedKeyByKey(t *testing.T) {
	old := parse(t, files(hostTOML, foldersTOML, rulesTOML))
	host := strings.Replace(hostTOML, `claude = "off"`, `claude = "auto"   # back on`, 1)
	host = strings.Replace(host, "# this host\n", "", 1)
	host = strings.Replace(host, "capacity = 8\n", "", 1)
	host += "\n[future]\nthing = 1\n"
	folders := strings.Replace(foldersTOML, `state = "disabled"`, `state = "enabled"`, 1)
	folders += "\n[[folder]]\nshort = \"new\"\npath = \"/new\"\n"
	cs := registry(t).Diff(old, parse(t, files(host, folders, rulesTOML)))
	got := changeTexts(cs)
	want := []string{
		`host.toml: defaults.capacity: 8 -> (absent)`,
		`host.toml: future.thing: (absent) -> 1`,
		`host.toml: update.claude: "off" -> "auto"`,
		`folders.toml: folder notes: state: "disabled" -> "enabled"`,
		`folders.toml: folder new: path: (absent) -> "/new"`,
		`folders.toml: folder new: short: (absent) -> "new"`,
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("changes:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if cs[1].Key != nil || cs[2].Key != updateClaude || cs[3].Key != folderState || cs[3].Folder != "notes" {
		t.Error("the changes do not carry their keys")
	}
}

func TestWhetherADifferenceNeedsConfirmation(t *testing.T) {
	base := parse(t, files(hostTOML, foldersTOML, rulesTOML))
	r := registry(t)
	cases := []struct {
		name    string
		host    string
		folders string
		needs   bool
	}{
		{"only comments and layout", "# a note\n" + strings.ReplaceAll(hostTOML, " = ", "="), foldersTOML, false},
		{"a key applied at once", strings.Replace(hostTOML, `"12h"`, `"6h"`, 1), foldersTOML, false},
		{"an unknown key", hostTOML + "\nmystery = 1\n", foldersTOML, false},
		{"a confirmed key", strings.Replace(hostTOML, "capacity = 8", "capacity = 9", 1), foldersTOML, true},
		{"a folder removed", hostTOML, foldersTOML[:strings.Index(foldersTOML, "[[folder]]\nshort = \"notes\"")], true},
		{"both kinds", strings.Replace(strings.Replace(hostTOML, `"12h"`, `"6h"`, 1), "capacity = 8", "capacity = 9", 1),
			foldersTOML, true},
	}
	for _, c := range cases {
		cs := r.Diff(base, parse(t, files(c.host, c.folders, rulesTOML)))
		if settings.NeedsConfirmation(cs) != c.needs {
			t.Errorf("%s: needs confirmation %v, changes %q", c.name, !c.needs, changeTexts(cs))
		}
	}
	if cs := r.Diff(base, base); len(cs) != 0 {
		t.Errorf("a set differs from itself: %q", changeTexts(cs))
	}
}

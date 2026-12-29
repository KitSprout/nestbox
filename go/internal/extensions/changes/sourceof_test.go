package changes

import (
	"testing"

	"nestbox/internal/extform"
)

func TestAnAddressIsShownWithoutWhatItSignsInWith(t *testing.T) {
	for address, want := range map[string]string{
		"https://tok@example.com/you/nestbox-x":        "https://example.com/you/nestbox-x",
		"https://you:pw@example.com/you/nestbox-x.git": "https://example.com/you/nestbox-x.git",
		"https://example.com/you/nestbox-x":            "https://example.com/you/nestbox-x",
		"git@example.com:you/nestbox-x.git":            "git@example.com:you/nestbox-x.git",
		"ssh://git@example.com/you/nestbox-x":          "ssh://git@example.com/you/nestbox-x",
		"https://to%zz@example.com/you/nestbox-x":      "https://example.com/you/nestbox-x",
		"https://example.com/x?private_token=hush":     "https://example.com/x",
		"https://you:p?w@example.com/x#hush":           "https://example.com/x",
		"ftp://you:pw@example.com/x":                   "ftp://example.com/x",
		"HTTPS://you:pw@example.com/x":                 "https://example.com/x",
		"ssh://git:pw@example.com/x":                   "ssh://git@example.com/x",
	} {
		src, _ := SourceOf(address, "/Users/you", "/Users/you")
		if got := src.Shown(); got != want {
			t.Errorf("%s: %s", address, got)
		}
	}
}

func TestANameAloneIsLookedUpInTheList(t *testing.T) {
	defer extform.SetAvailable(extform.Available{Extensions: []extform.Offered{{Name: "alpha", Repository: "https://example.com/you/nestbox-alpha"}}})()
	if src, ok := SourceOf("alpha", "/Users/you", "/Users/you"); !ok || src.Kind != extform.FromGit || src.Address != "https://example.com/you/nestbox-alpha" {
		t.Errorf("alpha: %+v %v", src, ok)
	}
	if _, ok := SourceOf("beta", "/Users/you", "/Users/you"); ok {
		t.Error("beta is not listed")
	}
	if src, ok := SourceOf("./alpha", "/Users/you", "/Users/you"); !ok || src.Kind != extform.FromFolder || src.Address != "/Users/you/alpha" {
		t.Errorf("./alpha: %+v %v", src, ok)
	}
}

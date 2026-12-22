package extension

import (
	"strings"
	"testing"
)

func TestTheListOfExtensionsIsRight(t *testing.T) {
	a, err := ParseAvailable(availableFile)
	if err != nil {
		t.Fatalf("available.json: %v", err)
	}
	for _, e := range a.Extensions {
		if want := "/nestbox-" + e.Name; !strings.HasSuffix(e.Repository, want) && strings.HasPrefix(e.Repository, "https://github.com/KitSprout/") {
			t.Errorf("%s: a repository of KitSprout's is named nestbox-<name>, so that an older nestbox adds it by the same name: %s", e.Name, e.Repository)
		}
	}
}

func TestAListOfExtensionsIsReadAndChecked(t *testing.T) {
	a, err := ParseAvailable([]byte(`{"format": 1, "later": true, "extensions": [
		{"name": "alpha", "repository": "https://example.com/you/nestbox-alpha", "brief": "The first.", "later": 1},
		{"name": "beta", "repository": "https://example.com/you/beta", "homepage": "https://beta.example.com/@you", "brief": "The second."}]}`))
	if err != nil || len(a.Extensions) != 2 || strings.Join(a.Names(), " ") != "alpha beta" {
		t.Fatalf("%+v %v", a, err)
	}
	if e, ok := a.Find("beta"); !ok || e.Repository != "https://example.com/you/beta" || e.Homepage != "https://beta.example.com/@you" || e.Description != "The second." {
		t.Errorf("beta: %+v %v", e, ok)
	}
	if _, ok := a.Find("gamma"); ok {
		t.Error("gamma is not listed")
	}
	for text, want := range map[string]string{
		`{"format": 2, "extensions": []}`: "format 2 is not known",
		`{"format": 1, "extensions": [{"name": "Bad", "repository": "https://example.com/x", "brief": "b"}]}`:                                                                       "is not a name for an extension",
		`{"format": 1, "extensions": [{"name": "one", "repository": "git@example.com:you/x", "brief": "b"}]}`:                                                                       "repository is the https address",
		`{"format": 1, "extensions": [{"name": "one", "repository": "https://tok@example.com/x", "brief": "b"}]}`:                                                                   "repository is the https address",
		`{"format": 1, "extensions": [{"name": "one", "repository": "https://example.com/x", "homepage": "http://example.com", "brief": "b"}]}`:                                     "homepage is an https address",
		`{"format": 1, "extensions": [{"name": "one", "repository": "https://example.com/x", "homepage": "https://a:b@example.com", "brief": "b"}]}`:                                "homepage is an https address",
		`{"format": 1, "extensions": [{"name": "one", "repository": "https://example.com/x", "brief": ""}]}`:                                                                        "brief is one line",
		`{"format": 1, "extensions": [{"name": "one", "repository": "https://example.com/x", "brief": "b"}, {"name": "one", "repository": "https://example.com/x", "brief": "b"}]}`: "in the order of their names",
		`{"format": 1, "extensions": [{"name": "two", "repository": "https://example.com/x", "brief": "b"}, {"name": "one", "repository": "https://example.com/x", "brief": "b"}]}`: "in the order of their names",
	} {
		if _, err := ParseAvailable([]byte(text)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", text, err)
		}
	}
}

func TestANameAloneIsLookedUpInTheList(t *testing.T) {
	defer SetAvailable(Available{Extensions: []Offered{{Name: "alpha", Repository: "https://example.com/you/nestbox-alpha"}}})()
	if src, ok := SourceOf("alpha", "/Users/you", "/Users/you"); !ok || src.Kind != FromGit || src.Address != "https://example.com/you/nestbox-alpha" {
		t.Errorf("alpha: %+v %v", src, ok)
	}
	if _, ok := SourceOf("beta", "/Users/you", "/Users/you"); ok {
		t.Error("beta is not listed")
	}
	if src, ok := SourceOf("./alpha", "/Users/you", "/Users/you"); !ok || src.Kind != FromFolder || src.Address != "/Users/you/alpha" {
		t.Errorf("./alpha: %+v %v", src, ok)
	}
}

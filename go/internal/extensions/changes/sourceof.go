package changes

import (
	"regexp"
	"strings"

	"nestbox/internal/extform"
	"nestbox/internal/manifest"
)

var scpForm = regexp.MustCompile(`^[A-Za-z0-9_.-]+@[A-Za-z0-9.-]+:.`)

// SourceOf reads what the user names to add: an address with a scheme or as
// user@host:path, a local folder (it holds a slash or starts with . or ~),
// or a name on the list of extensions (available.json); ok is false for a
// name that is not on it.
func SourceOf(text, home, dir string) (src extform.Source, ok bool) {
	switch {
	case extform.HasScheme(text):
		scheme, rest, _ := strings.Cut(text, "://")
		return extform.Source{Kind: extform.FromGit, Address: strings.ToLower(scheme) + "://" + rest}, true
	case scpForm.MatchString(text):
		return extform.Source{Kind: extform.FromGit, Address: text}, true
	case strings.Contains(text, "/"), strings.HasPrefix(text, "."), strings.HasPrefix(text, "~"):
		return extform.Source{Kind: extform.FromFolder, Address: manifest.FullPath(text, home, dir)}, true
	}
	e, ok := extform.ListAvailable().Find(text)
	return extform.Source{Kind: extform.FromGit, Address: e.Repository}, ok
}

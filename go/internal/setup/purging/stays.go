package purging

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"nestbox/internal/setup/entryplace"
	"nestbox/internal/textfmt"
)

// Says is a line for each place that says that it stays; home is the home folder.
func Says(places []Place, home string) string {
	var out strings.Builder
	for _, p := range places {
		at, link := textfmt.HomePath(p.To, home), textfmt.HomePath(p.Link, home)
		if p.Settings {
			fmt.Fprintf(&out, "Stays: %s; %s is a link to it.\n", at, link)
			continue
		}
		fmt.Fprintf(&out, "Stays: nestbox's data at %s, saved logins and secrets included; %s is a link to it. Delete what you do not need there yourself.\n", at, link)
	}
	return out.String()
}

// Changed is an error that names the first link that is not, now, what was said of
// it; nil where all are.
func Changed(said, now []Place, home string) error {
	for _, p := range append(slices.Clone(now), said...) {
		at, link := textfmt.HomePath(p.To, home), textfmt.HomePath(p.Link, home)
		switch is, was := slices.Contains(now, p), slices.Contains(said, p); {
		case is && !was:
			return fmt.Errorf("%s leads to %s now, which was not so when you were asked", link, at)
		case was && !is:
			return fmt.Errorf("%s led to %s when you were asked and does not now", link, at)
		}
	}
	return nil
}

// Entry is what a purge may delete of the entry's folder e: nothing where that lies
// in one of the places, which stay whole; where one lies in it, only the files of
// nestbox's own that lie in none. why says then why the folder stays.
func Entry(places []Place, e entryplace.Place, own func([]byte) bool, home string) (left entryplace.Place, why string) {
	for _, p := range places {
		if lies(p.To, truePath(filepath.Dir(e.Path))) || lies(p.To, truePath(e.Path)) {
			e.Created, e.ClaudeMD, e.HadSettings = false, entryplace.ClaudeMDKept, true
			return e, "it lies in " + textfmt.HomePath(p.To, home) + ", which stays"
		}
	}
	for _, p := range places {
		if e.Created && lies(e.Path, p.To) {
			e, why = e.Shared(own), textfmt.HomePath(p.To, home)+" in it stays"
		}
		if lies(p.To, truePath(filepath.Join(e.Path, entryplace.ClaudeMDFile))) {
			e.ClaudeMD = entryplace.ClaudeMDKept
		}
		e.HadSettings = e.HadSettings || lies(p.To, truePath(filepath.Join(e.Path, entryplace.SettingsFile)))
	}
	return e, why
}

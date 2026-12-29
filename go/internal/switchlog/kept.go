package switchlog

import (
	"errors"
	"strings"

	"nestbox/internal/layout"
)

// Kept are the versions that a switch under way and the kept backup sets name.
// They stay on the disk: the switch, or the way back from it, needs them.
type Kept struct {
	Nestbox    map[string]bool
	ClaudeCode map[string]bool
	Extensions map[string]map[string]bool // by the extension's name
	// Unread is why the list of a set could not be read. The version the set
	// was made beside is known by its name; the others are not.
	Unread error
}

// Of are those of one kind of version, as its rows name it; name is the extension's.
func (k Kept) Of(kind, name string) map[string]bool {
	switch kind {
	case "nestbox":
		return k.Nestbox
	case "claude":
		return k.ClaudeCode
	case "extension":
		return k.Extensions[name]
	}
	return nil
}

// KeptVersions reads them from the journal and the sets as they are on the disk
// now. With an error nothing may be deleted: it is not known what is named.
func KeptVersions(lay layout.Layout) (Kept, error) {
	k := Kept{Nestbox: map[string]bool{}, ClaudeCode: map[string]bool{}, Extensions: map[string]map[string]bool{}}
	add := func(m map[string]bool, versions ...string) {
		for _, v := range versions {
			if v != "" {
				m[v] = true
			}
		}
	}
	j, err := Read(lay.SwitchJournal())
	if err != nil {
		return k, err
	}
	if j != nil && j.Result == nil {
		add(k.Nestbox, j.From, j.To)
		add(k.Nestbox, j.ByWay...)
		if j.Claude != nil {
			add(k.ClaudeCode, j.Claude.From, j.Claude.To)
		}
	}
	names, err := setNames(lay)
	if err != nil {
		return k, err
	}
	for _, n := range names {
		switch l, err := ReadList(lay.BackupSet(n)); {
		case err != nil:
			k.Unread = errors.Join(k.Unread, err)
			add(k.Nestbox, versionOfSet(n))
		case l != nil:
			add(k.Nestbox, l.Versions.Nestbox)
			add(k.ClaudeCode, l.Versions.ClaudeCode)
			for x, v := range l.Versions.Extensions {
				if k.Extensions[x] == nil {
					k.Extensions[x] = map[string]bool{}
				}
				add(k.Extensions[x], v)
			}
		}
	}
	return k, nil
}

// versionOfSet is the version in the name of a set (NewSet).
func versionOfSet(name string) string {
	_, version, _ := strings.Cut(strings.TrimPrefix(name, setPrefix), "-")
	return version
}

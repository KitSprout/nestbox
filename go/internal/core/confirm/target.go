package confirm

import (
	"cmp"
	"encoding/json"
	"slices"
	"strings"
)

// Target is one thing that a change writes: what holds it and where in that. Two
// changes with one target are about the same thing, so a newer one that waits for
// its yes takes the place of the older one. Two that only write the same file
// both stand, and are applied one after the other.
type Target struct {
	// File is what is written: a settings file by its name or its path, or what
	// else holds the thing, as "inbox/<id>" for a message.
	File string `json:"file"`
	// Folder is the folder whose part of the file it is, by its short name; "" for
	// what is the host's.
	Folder string `json:"folder,omitempty"`
	// Key is the place of the value in it; "" for the whole of it.
	Key string `json:"key,omitempty"`
}

// String is the target as a person knows it: "usage.interval",
// "folder.capacity of web", "model in ~/.claude/settings.json".
func (t Target) String() string {
	toml := strings.HasSuffix(t.File, ".toml")
	switch {
	case t.Folder != "" && t.Key != "":
		return "folder." + t.Key + " of " + t.Folder
	case t.Folder != "":
		return "folder " + t.Folder
	case toml && t.Key != "":
		return t.Key
	case t.Key != "":
		return t.Key + " in " + t.File
	}
	return t.File
}

// targetsJSON and targetsOf write and read the list as its column holds it. A
// text that is no list stands for one thing of that name.
func targetsJSON(ts []Target) string {
	if ts == nil {
		ts = []Target{}
	}
	b, _ := json.Marshal(ts)
	return string(b)
}

func targetsOf(text string) []Target {
	var ts []Target
	if json.Unmarshal([]byte(text), &ts) != nil {
		return []Target{{File: text}}
	}
	return ts
}

// SharesTarget says whether two changes are about the same thing.
func (r Record) SharesTarget(o Record) bool {
	return slices.ContainsFunc(r.Targets, func(t Target) bool { return slices.Contains(o.Targets, t) })
}

// SharesFile says whether two changes write the same file.
func (r Record) SharesFile(o Record) bool {
	return slices.ContainsFunc(r.Targets, func(t Target) bool {
		return slices.ContainsFunc(o.Targets, func(u Target) bool { return t.File == u.File })
	})
}

// Replaced are the pending changes that a new pending change r takes the place of:
// every one that shares a target with it, in the order they were made.
func Replaced(pending []Record, r Record) []Record {
	var out []Record
	for _, o := range pending {
		if o.State == Pending && o.ID != r.ID && r.SharesTarget(o) {
			out = append(out, o)
		}
	}
	slices.SortStableFunc(out, func(a, b Record) int { return cmp.Or(a.Created.Compare(b.Created), cmp.Compare(a.ID, b.ID)) })
	return out
}

// ReplacesText is the row which says that a new change r takes the place of o, and
// what o was going to change beside it, which then does not happen.
func ReplacesText(r, o Record) string {
	text := "Replaces: " + o.ID
	var also []string
	for _, t := range o.Targets {
		if name := t.String(); !slices.Contains(r.Targets, t) && !slices.Contains(also, name) {
			also = append(also, name)
		}
	}
	if len(also) > 0 {
		text += ", which also changes " + strings.Join(also, ", ")
	}
	return text
}

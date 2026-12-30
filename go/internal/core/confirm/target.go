package confirm

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// Target is one thing that a change writes: what holds it and where in that. Two
// changes with one target are about the same thing, so a newer one that waits for
// its yes takes the place of the older one. Two that only write the same file, or
// different items of one list, both stand, and are applied one after the other.
type Target struct {
	// File is what is written: a settings file by its name or its path, or what
	// else holds the thing, as "inbox/<id>" for a message.
	File string `json:"file"`
	// Folder is the folder whose part of the file it is, by its short name; "" for
	// what is the host's.
	Folder string `json:"folder,omitempty"`
	// Key is the place of the value in it; "" for the whole of it.
	Key string `json:"key,omitempty"`
	// Item is the one item of the list there that is added or taken out, as JSON; ""
	// for the value as a whole.
	Item string `json:"item,omitempty"`
	// By is the session that asked, where what one session asks for of the thing never
	// takes the place of what another one, or anybody else, asked for.
	By string `json:"by,omitempty"`
}

// shares says whether two targets are about the same thing: one value, or one inside
// the other; of a list the same item, or the whole of it.
func (t Target) shares(o Target) bool { return t.covers(o) || o.covers(t) }

// covers says whether o is t or a part of it.
func (t Target) covers(o Target) bool {
	if t.File != o.File || t.Folder != o.Folder || t.By != o.By {
		return false
	}
	return t.Key == o.Key && (t.Item == "" || t.Item == o.Item) || t.Item == "" && inside(o.Key, t.Key)
}

// inside says whether a key is below another one. A path, which names a folder, has
// none below it.
func inside(key, above string) bool {
	return above != "" && !strings.HasPrefix(above, "/") && strings.HasPrefix(key, above+".")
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
	return slices.ContainsFunc(r.Targets, func(t Target) bool { return slices.ContainsFunc(o.Targets, t.shares) })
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
// what o was going to change beside it, which then does not happen. home writes a path
// as a person reads it.
func ReplacesText(r, o Record, home func(string) string) string {
	text := "Replaces: " + o.ID
	var also []string
	items := map[Target]int{} // by their list: an item can hold what the new change's reader is not shown
	for _, t := range o.Targets {
		if t.Item != "" && !slices.ContainsFunc(r.Targets, func(x Target) bool { return x.covers(t) }) {
			t.Item = ""
			items[t]++
		}
	}
	for _, t := range o.Targets {
		covered := slices.ContainsFunc(r.Targets, func(x Target) bool { return x.covers(t) })
		shown := t
		if shown.File = home(t.File); strings.HasPrefix(t.Key, "/") {
			shown.Key = home(t.Key)
		}
		name := shown.String()
		if t.Item != "" {
			t.Item = ""
			name = fmt.Sprintf("%d other %s of %s", items[t], map[bool]string{true: "item", false: "items"}[items[t] == 1], shown)
		}
		if !covered && !slices.Contains(also, name) {
			also = append(also, name)
		}
	}
	if len(also) > 0 {
		text += ", which also changes " + strings.Join(also, ", ")
	}
	return text
}

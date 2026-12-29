package change

import (
	"encoding/json"

	"nestbox/internal/decl"
)

// KindSettings is the kind of a change of several settings, and of the lists that a
// session asks to change.
const KindSettings = "settings"

// Lists is what the module does that owns settings whose value is a list in which the
// order counts: where an item goes, and what a change of the lists is in words. A list is
// a TOML text, and an item JSON.
type Lists struct {
	// Owns says whether the setting is one of them.
	Owns func(key string) bool
	// Place is the list as it is once the change was made of it.
	Place func(now string, p Placing) (next string, err error)
	// Asked is the text by which a session's change of lists is confirmed, sentences
	// that are each true alone, the first a summary; none where there is nothing to say
	// of it, as where only the order changes. Done is what is true once it was made, a
	// paragraph each, and
	// More what it does to the lists, made says whether it was made.
	Asked, Done func(lists []ListChange) []string
	More        func(lists []ListChange, made bool) []string
	// Undo is the change that takes back what another one made of a list.
	Undo func(c ListChange) Placing
}

// ListChange is a list that a change makes another one of: its setting, the folder ("entry"
// for the entry, "" for the host), and the list that counts there before and after.
type ListChange struct {
	Key    string `json:"key"`
	Folder string `json:"folder,omitempty"`
	Was    string `json:"was"`
	Now    string `json:"now"`
	// Leaves says that the folder had no list of its own, so that the host's counted.
	Leaves bool `json:"leaves,omitempty"`
	// Returns says that the folder's own list goes, so that the host's counts again.
	Returns bool `json:"returns,omitempty"`
}

// Placing is a change of a list by its items, each put where the list's module has it
// stand: In are put in, and Out taken out, those that one of In replaces among them. It
// is made of the list as it is then; an item to take out that is no longer there refuses
// it, but for an Undo, which leaves out what is gone or back already and touches no
// other item.
type Placing struct {
	In   decl.Items `json:"in,omitempty"`
	Out  decl.Items `json:"out,omitempty"`
	Undo bool       `json:"undo,omitempty"`
	// IfOwn: it counts only where the folder has a list of its own when it is made.
	IfOwn bool `json:"if_own,omitempty"`
	// Was, for an Undo, is the list before, by which what comes back finds its place.
	Was decl.Items `json:"was,omitempty"`
}

// ListEdit is one list to change so.
type ListEdit struct {
	Key    string  `json:"key"`
	Folder string  `json:"folder,omitempty"`
	Place  Placing `json:"place"`
}

// OfLists is the content of a change of the kind KindSettings that makes the edits.
func OfLists(edits []ListEdit) json.RawMessage {
	b, _ := json.Marshal(struct {
		Changes []ListEdit `json:"changes"`
	}{edits})
	return b
}

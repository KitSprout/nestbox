package stored

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"nestbox/internal/ccsettings"
	"nestbox/internal/changes/values"
	"nestbox/internal/core/change"
	"nestbox/internal/core/confirm"
	"nestbox/internal/settings"
)

// ItemTargets are the items of the list at t, a target each; t itself without any.
func ItemTargets(t confirm.Target, items []json.RawMessage) []confirm.Target {
	if len(items) == 0 {
		return []confirm.Target{t}
	}
	out := make([]confirm.Target, len(items))
	for i, it := range items {
		var v any
		_ = json.Unmarshal(it, &v)
		b, _ := json.Marshal(v) // in one form, however it was written
		out[i], out[i].Item = t, string(b)
	}
	return out
}

// Direct is the content of a direct edit change: the file and its
// whole new content, and for a revert the content to put back.
type Direct struct {
	File    string `json:"file" set:"nestbox"`
	Content string `json:"content" set:"nestbox"`
	Hash    string `json:"hash" set:"nestbox"`
	// Revert is set for the revert of a direct edit: the keys to put back
	// and the folders to remove or add again. It undoes only what the edit
	// changed; the rest of the file stays as it is.
	Revert *Revert `json:"revert,omitempty" set:"nestbox"`
}

// Revert is what the revert of a direct edit puts back: each key the
// edit changed with its value before (Old) and the value the edit set (New),
// and the inverse of the edit's folder list changes.
type Revert struct {
	Keys []KeyChange `json:"keys"`
	List ListChanges `json:"list"`
}

// KeyChange is one key a direct edit changed, as TOML text.
type KeyChange struct {
	Folder string `json:"folder,omitempty"`
	Path   string `json:"path"`
	Name   string `json:"name,omitempty"` // the declared key's name; "" for a key this version does not know
	Old    string `json:"old"`
	New    string `json:"new"`
}

func HashOf(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:8])
}

// RevertTargets are what the revert of a direct edit of f writes: each key it puts
// back and each folder it takes out or adds again.
func RevertTargets(of string, f settings.File, rv *Revert) []confirm.Target {
	var out []confirm.Target
	for _, k := range rv.Keys {
		out = append(out, confirm.Target{File: f.Name(), Folder: k.Folder, Key: k.Path})
	}
	for _, r := range rv.List.Removes {
		out = append(out, confirm.Target{File: f.Name(), Folder: r.Short})
	}
	for _, a := range rv.List.Adds {
		out = append(out, confirm.Target{File: f.Name(), Key: a.Path})
	}
	if len(out) == 0 { // an edit of comments alone
		out = []confirm.Target{{File: f.Name(), Key: "edit " + of}}
	}
	return out
}

// DirectDetails is recorded with a direct edit: its differences in words and
// the folders it adds and removes.
type DirectDetails struct {
	Changes []string    `json:"changes"`
	Keys    []KeyChange `json:"keys"`
	List    ListChanges `json:"list"`
	Unshown []string    `json:"unshown,omitempty"` // as that of ManyDetails
}

type FolderRef struct {
	Short string `json:"short"`
	Path  string `json:"path"`
}

type ListChanges struct {
	Adds    []FolderRef `json:"adds,omitempty"`
	Removes []FolderRef `json:"removes,omitempty"`
}

// The folders module's kinds that carry out an add and a removal.
const (
	KindFolderAdd    = "folder_add"
	KindFolderRemove = "folder_remove"
)

// Row is one setting a change of several settings changes: its value in
// effect before and after (Claude Code's: the one of the file it writes), and
// when that counts.
type Row struct {
	Folder string `json:"folder,omitempty" doc:"the folder it is for; absent for the host"`
	Key    string `json:"key" doc:"the key"`
	Old    string `json:"old" doc:"the value before"`
	New    string `json:"new" doc:"the value after"`
	When   string `json:"when" doc:"when it takes effect"`
	// Items says what a change of items does to the list.
	Items string `json:"items,omitempty" doc:"the items that it adds or takes out"`
	// says is the setting in the summary, where its name alone does not do: it is
	// never counted away there. since says that somebody changed it meanwhile.
	Says  string `json:"-"`
	Since bool   `json:"-"`
}

// Text is the row in the text that is asked about.
func (r Row) Text() string {
	word := func(v string) string {
		if v == "-" {
			return "unset"
		}
		return values.Plain(v)
	}
	if r.Items != "" {
		return fmt.Sprintf("%s: %s, %s", SettingOf(r.Key, r.Folder), r.Items, r.When)
	}
	return fmt.Sprintf("%s: from %s to %s, %s", SettingOf(r.Key, r.Folder), word(r.Old), word(r.New), r.When)
}

func (r Row) String() string {
	of := ""
	if r.Folder != "" {
		of = r.Folder + ": "
	}
	if r.Items != "" {
		return fmt.Sprintf("%s%s: %s, %s", of, r.Key, r.Items, r.When)
	}
	return fmt.Sprintf("%s%s: %s -> %s, %s", of, r.Key, r.Old, r.New, r.When)
}

// ManyDetails is recorded with a change of several settings.
type ManyDetails struct {
	Keys     []KeyChange   `json:"keys"`
	Claude   []ClaudeWrite `json:"claude,omitempty"`
	Rows     []Row         `json:"rows"`
	Restarts []string      `json:"restarts,omitempty"` // the services that restart for it
	Hand     *HandDetails  `json:"hand,omitempty"`
	// Lists are those of its settings that are lists of a module which has words of its own
	// for a change of them.
	Lists []change.ListChange `json:"lists,omitempty"`
	// Answer is what was told once it was applied (change.Applying.Answer).
	Answer string `json:"answer,omitempty"`
	// Unshown are the folders into whose sessions messages come since the change that the
	// user was not shown there without a restart, when it was applied.
	Unshown []string `json:"unshown,omitempty"`
}

// HandDetails is what a change of plugin.by_hand found in Claude Code's user settings.
type HandDetails struct {
	Before ccsettings.HandPlugin `json:"before"`
	// Begun says that its commands may have run: Before is what was there before them.
	Begun bool `json:"begun,omitempty"`
	// Old and New are the values, as TOML text, of one among several.
	Old string `json:"old,omitempty"`
	New string `json:"new,omitempty"`
}

// ClaudeWrite is the record of one Claude Code setting written for a folder.
type ClaudeWrite struct {
	Folder string            `json:"folder"`
	Target string            `json:"target,omitempty"` // "" for the entry's own file or a folder's local one
	Record ccsettings.Record `json:"record"`
}

func SettingOf(key, folder string) string {
	if folder == "" {
		return key
	}
	return key + " of " + folder
}

// CallbackApplied is the waiting action of a start-option change: it runs
// when the folder is idle, just before the folder's new spec is sent.
const CallbackApplied = "applied"

// Applied is handed to the waiting action of a start-option change.
type Applied struct {
	Change   string            `json:"change"`
	Previous map[string]string `json:"previous"` // key -> TOML text that last worked ("" unset)
}

// SettingDetails is what a change of one nestbox setting found.
type SettingDetails struct {
	// Own is what the setting's own place held, "" for nothing: what counts can come
	// from the host or be the default, and an undoing gives the place back as it was.
	Own string `json:"own"`
	// Leaves is the host's key whose list counted for the folder, or the entry, until the
	// change gave it a list of its own.
	Leaves string `json:"leaves,omitempty"`
	// Left are the items that the change left out, as a text names them.
	Left []string `json:"left,omitempty"`
	// Hand is set for plugin.by_hand.
	Hand *HandDetails `json:"hand,omitempty"`
	// List is set for a list as those of ManyDetails.
	List *change.ListChange `json:"list,omitempty"`
	// Answer is as that of ManyDetails.
	Answer string `json:"answer,omitempty"`
	// Unshown is as that of ManyDetails.
	Unshown []string `json:"unshown,omitempty"`
}

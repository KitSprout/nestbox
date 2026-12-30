package stored

import (
	"cmp"
	"encoding/json"
	"fmt"
	"nestbox/internal/api"
	"nestbox/internal/ccsettings"
	"nestbox/internal/changes/values"
	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/decl"
	"nestbox/internal/settings"
	"slices"
)

// Claude is the content of a change of one Claude Code setting: the target
// file, the key path and one operation. A revert carries the record of the
// write it undoes.
type Claude struct {
	Target string             `json:"target,omitempty" doc:"the file it is written into, local where a folder is named alone" is:"user, entry, local or shared"`
	Folder string             `json:"folder,omitempty" doc:"the folder of a local or shared file, by its short name"`
	Path   string             `json:"key_path" doc:"the setting, its parts separated by dots, a part with a dot of its own in double quotes"`
	Value  json.RawMessage    `json:"value,omitempty" doc:"the new value, as JSON"`
	Remove bool               `json:"remove,omitempty" doc:"take the setting out of the file"`
	Add    decl.Items         `json:"add,omitempty" doc:"what to add to a list, as JSON" is:"an item, or a list of several"`
	Drop   decl.Items         `json:"drop,omitempty" doc:"what to take out of a list, as JSON" is:"an item, or a list of several"`
	Revert *ccsettings.Record `json:"revert,omitempty" set:"nestbox"`
}

// Normal is the content in its one form: a folder named alone means its local file.
func (cc Claude) Normal() Claude {
	switch {
	case cc.Folder == core.EntryFolder && cc.Target == "entry":
		cc.Folder = ""
	case cc.Target == "" && cc.Folder != "":
		cc.Target = "local"
	}
	return cc
}

// Check refuses a content without one place and one operation, in the words of a
// person at a terminal or of a session.
func (cc Claude) Check(terminal bool) error {
	said := func(typed, proposed string) error {
		if terminal {
			return Usage(typed)
		}
		return Usage(proposed)
	}
	inFolder := cc.Target == "local" || cc.Target == "shared"
	switch {
	case !slices.Contains([]string{"", "user", "entry", "local", "shared", "managed"}, cc.Target):
		return said("--claude takes user, entry, local or shared, not "+cc.Target+".", "The target is user, entry, local or shared, not "+cc.Target+".")
	case cc.Target != "" && cc.Target != "managed" && !inFolder && cc.Folder != "":
		return said("--claude "+cc.Target+" goes without --folder.", "The target "+cc.Target+" goes without a folder.")
	case cc.Target == "":
		return said("Name one target: --claude user, entry, local or shared.", "Name one target: user, entry, or local or shared with a folder.")
	case inFolder && cc.Folder == "":
		return said("--claude "+cc.Target+" goes with --folder <name>.", "The target "+cc.Target+" goes with a folder.")
	}
	if n := len(cc.Ops()); n != 1 {
		return said("Give exactly one operation: a value, --remove, --add <item> or --drop <item>.", "Give one of value, remove, add and drop.")
	}
	return noListItem(cc.Path, append(slices.Clip(cc.Add), cc.Drop...))
}

// Ops are the operations it names; there is to be one.
func (cc Claude) Ops() []ccsettings.Change {
	var out []ccsettings.Change
	if len(cc.Value) > 0 {
		out = append(out, ccsettings.Change{Op: ccsettings.OpSet, Value: cc.Value})
	}
	if cc.Remove {
		out = append(out, ccsettings.Change{Op: ccsettings.OpRemove})
	}
	if len(cc.Add) > 0 {
		out = append(out, ccsettings.Change{Op: ccsettings.OpAddItem, Items: cc.Add})
	}
	if len(cc.Drop) > 0 {
		out = append(out, ccsettings.Change{Op: ccsettings.OpRemoveItem, Items: cc.Drop})
	}
	return out
}

// Of is the folder whose file it is, the entry, or "" for the user settings.
func (cc Claude) Of() string {
	if cc.Target == "entry" {
		return core.EntryFolder
	}
	return cc.Folder
}

func AsJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// Many is the content of several settings changed as one change: nestbox's
// own and Claude Code's of the entry and of folders.
type Many struct {
	Changes []Part `json:"changes" doc:"the settings: each with the fields of setting but now, or with those of claude_setting"`
}

// Part is one setting among them, with the fields of its kind: Key names one of
// nestbox's own, Path one of Claude Code's.
type Part struct {
	Key    string          `json:"key,omitempty" doc:"a nestbox setting"`
	Target string          `json:"target,omitempty" doc:"the file of a Claude Code setting" is:"user, entry, local or shared"`
	Folder string          `json:"folder,omitempty" doc:"the folder whose setting it is"`
	Path   string          `json:"key_path,omitempty" doc:"a Claude Code setting"`
	Value  json.RawMessage `json:"value,omitempty" doc:"the new value: of a nestbox setting a text, of Claude Code's JSON"`
	Remove bool            `json:"remove,omitempty" doc:"take the value out"`
	Add    decl.Items      `json:"add,omitempty" doc:"what to add to a list" is:"an item, or a list of several"`
	Drop   decl.Items      `json:"drop,omitempty" doc:"what to take out of a list" is:"an item, or a list of several"`
	// Old is what the setting's own place holds for whoever asks: what the user saw, as
	// the menu gives it, else what was there when the change was proposed. Of nestbox's
	// own it is a text as its file writes it, "" for nothing, of Claude Code's the value,
	// null for nothing. The change is refused when the place holds something else.
	Old json.RawMessage `json:"old,omitempty" set:"command"`
	// Any is set for the revert of a Claude Code setting, and for one whose write an earlier
	// try began; Set, for a revert, is what the
	// change undone set.
	Any bool            `json:"any,omitempty" set:"nestbox"`
	Set json.RawMessage `json:"set,omitempty" set:"nestbox"`
	// Back, Stood and Undoes are as those of Setting.
	Back   *ccsettings.HandPlugin `json:"back,omitempty" set:"nestbox"`
	Stood  *string                `json:"stood,omitempty" set:"nestbox"`
	Undoes *Undoes                `json:"undoes,omitempty" set:"nestbox"`
	// Place, for a list in which the order counts, is a change of its items, whose places
	// the module says that owns the list.
	Place *change.Placing `json:"place,omitempty" set:"nestbox"`
}

// TextIn is the text that a JSON value holds, or the value as it is written where
// it is no text; nil for none.
func TextIn(raw json.RawMessage) *string {
	if len(raw) == 0 {
		return nil
	}
	s := string(raw)
	_ = json.Unmarshal(raw, &s)
	return &s
}

func InJSON(text string) json.RawMessage {
	b, _ := json.Marshal(text)
	return b
}

// Setting is the part as a change of one nestbox setting.
func (p Part) Setting() Setting {
	return Setting{Key: p.Key, Folder: p.Folder, Value: TextIn(p.Value), Remove: p.Remove, Add: p.Add, Drop: p.Drop, Back: p.Back, Stood: p.Stood, Undoes: p.Undoes}
}

// Claude is the part as a change of one Claude Code setting. Among several the
// entry named as a folder means its own file, as in the menu.
func (p Part) Claude() Claude {
	if p.Target == "" && p.Folder == core.EntryFolder {
		p.Target = "entry"
	}
	return Claude{Target: p.Target, Folder: p.Folder, Path: p.Path, Value: p.Value, Remove: p.Remove, Add: p.Add, Drop: p.Drop}.Normal()
}

// Check refuses a part that names no setting, or one of both sorts.
func (p Part) Check() error {
	switch {
	case (p.Key == "") == (p.Path == ""):
		return Usage("Each of the changes names one setting, by key or by key_path.")
	case p.Key != "" && p.Place != nil:
		return nil
	case p.Key != "" && p.Target != "":
		return Usage(p.Key + " is a nestbox setting, which has no target.")
	case p.Key != "":
		return p.Setting().Check(false)
	}
	return p.Claude().Check(false)
}

// Setting is the content of a change of one nestbox setting. A value is as
// typed: TOML text, or plain text as a string.
type Setting struct {
	Key    string     `json:"key" doc:"the setting, as nestbox settings keys lists it"`
	Folder string     `json:"folder,omitempty" doc:"the folder whose setting it is, by its short name" is:"for a folder's setting; entry for the entry"`
	Value  *string    `json:"value,omitempty" doc:"the new value, as the settings file writes it; text needs no quotes"`
	Remove bool       `json:"remove,omitempty" doc:"take the value out, so that the default counts"`
	Add    decl.Items `json:"add,omitempty" doc:"what to add to a list" is:"an item, or a list of several"`
	Drop   decl.Items `json:"drop,omitempty" doc:"what to take out of a list" is:"an item, or a list of several"`
	Now    bool       `json:"now,omitempty" doc:"restart the service at once for a start option, not when it is idle"`
	// Unset is set for the revert of items added to a list that was not set: what
	// counted then. The key goes out once the list holds that alone again.
	Unset *string `json:"unset,omitempty" set:"nestbox"`
	// Stood is set for the revert of items taken out of a list: what it held then, by
	// which they come back to their places.
	Stood *string `json:"stood,omitempty" set:"nestbox"`
	// Undoes is set for the revert of items that puts back the whole list.
	Undoes *Undoes `json:"undoes,omitempty" set:"nestbox"`
	// Back is set for the revert of a change of plugin.by_hand: what Claude Code's user
	// settings held.
	Back *ccsettings.HandPlugin `json:"back,omitempty" set:"nestbox"`
}

// UnmarshalJSON takes a number and true or false as the value for their text, as a
// session writes them.
func (sc *Setting) UnmarshalJSON(b []byte) error {
	type plain Setting
	v := struct {
		*plain
		Value json.RawMessage `json:"value"`
	}{plain: (*plain)(sc)}
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	sc.Value = nil
	switch raw := string(v.Value); {
	case raw == "" || raw == "null":
	case raw[0] == '[' || raw[0] == '{':
		return Usage(fmt.Sprintf("The value of %s is a text as the settings file writes it, such as %q, %q or, for a list, %q; %s was given.",
			cmp.Or(sc.Key, "a setting"), "4", "true", `["a", "b"]`, map[bool]string{true: "a list", false: "an object"}[raw[0] == '[']))
	default:
		sc.Value = TextIn(v.Value)
	}
	return nil
}

// Undoes is what a revert undoes that puts back the whole of a list, as it stood before
// the change of its items: only where the list is Left still, as that change left it.
// In any other, as after an edit by hand, the items alone are taken back.
type Undoes struct {
	Left string     `json:"left"`
	Add  decl.Items `json:"add,omitempty"`
	Drop decl.Items `json:"drop,omitempty"`
	// Stood is as that of Setting.
	Stood *string `json:"stood,omitempty"`
}

// AsItems is the change as one of the items that it adds or takes out, also where it puts
// back a whole list; false for any other.
func (sc Setting) AsItems() (Setting, bool) {
	if u := sc.Undoes; u != nil {
		sc = Setting{Key: sc.Key, Folder: sc.Folder, Add: u.Add, Drop: u.Drop, Stood: u.Stood}
	}
	return sc, sc.ByItems()
}

// PutBack is the change of a setting to the TOML text it had, "" for none.
func PutBack(key, folder, text string) Setting {
	if text == "" {
		return Setting{Key: key, Folder: folder, Remove: true}
	}
	return Setting{Key: key, Folder: folder, Value: &text}
}

// Check refuses a content without its one operation, in the words of a person at a
// terminal or of a session.
func (sc Setting) Check(terminal bool) error {
	n := 0
	for _, given := range []bool{sc.Value != nil, sc.Remove, len(sc.Add) > 0, len(sc.Drop) > 0} {
		if given {
			n++
		}
	}
	if n != 1 && terminal {
		return Usage("Give exactly one operation for " + sc.Key + ": a value, --remove, --add <item> or --drop <item>.")
	}
	if n != 1 {
		return Usage("Give one of value, remove, add and drop for " + sc.Key + ".")
	}
	return noListItem(sc.Key, append(slices.Clip(sc.Add), sc.Drop...))
}

// noListItem refuses an item that is a list itself: several items were meant, or a
// list that no setting of a list takes.
func noListItem(key string, items decl.Items) error {
	l := items.List()
	if l == nil {
		return nil
	}
	return Usage(fmt.Sprintf("%s takes items, and %s is a list itself; give its items one beside the other: as one list in add or drop, or each with an --add or --drop of its own.",
		key, values.Shown(l)))
}

// typed are items as a person types them.
func typed(items decl.Items) []string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = *TextIn(it)
	}
	return out
}

// ByItems says that it adds or drops items of a list.
func (sc Setting) ByItems() bool { return len(sc.Add)+len(sc.Drop) > 0 }

// Done are the items that a change adds to a list or takes out of it, and those
// that it leaves out, since they are there already or are not there, as a text names
// them.
type Done struct {
	Did, Left []string
	Items     decl.Items // those of did, as they were given
}

// TextOf is what the key's place is to hold, as TOML text, "" for nothing; now is
// the value in effect, which a list is changed from.
func (sc Setting) TextOf(k decl.Key, now string) (text string, done Done, err error) {
	switch {
	case sc.Remove:
		return "", done, nil
	case sc.ByItems():
		if sc.Stood != nil && len(sc.Add) > 0 {
			text, done.Did, done.Left, err = settings.WithItemsBack(k, now, typed(sc.Add), *sc.Stood)
		} else {
			text, done.Did, done.Left, err = settings.WithItems(k, now, typed(append(slices.Clip(sc.Add), sc.Drop...)), len(sc.Add) > 0)
		}
		for _, it := range done.Did {
			done.Items = append(done.Items, InJSON(it))
		}
		for _, names := range [][]string{done.Did, done.Left} {
			for i, it := range names {
				names[i] = values.ShownText(it)
			}
		}
		if err == nil && sc.Unset != nil && (text == *sc.Unset || text == "[]" && *sc.Unset == "") {
			text = ""
		}
	default:
		text, err = settings.ParseText(k, *sc.Value)
	}
	return text, done, err
}

// Refused is the error of a value that the key does not take. An empty one was meant to
// take the setting out, which is an operation of its own.
func (sc Setting) Refused(err error, terminal bool) error {
	if sc.Value == nil || *sc.Value != "" {
		return Usage(err.Error())
	}
	if terminal {
		return Usage(sc.Key + " takes no empty value; --remove takes the setting out, so that its default counts.")
	}
	return Usage(sc.Key + " takes no empty value; remove takes the setting out, so that its default counts.")
}

// Only is the content with these items alone: what it leaves out now is not added or
// dropped later either, since the text says that it is left out.
func (sc Setting) Only(items decl.Items) Setting {
	if len(sc.Add) > 0 {
		sc.Add = items
	} else {
		sc.Drop = items
	}
	return sc
}

// Usage is the error of arguments that cannot be carried out as given.
func Usage(msg string) error {
	return &api.Error{Code: api.CodeBadArgs, Exit: api.ExitUsage, Message: msg}
}

package changes_test

import (
	"encoding/json"
	"nestbox/internal/changes/stored"
)

// setArgs is a change of one nestbox setting as the command asks for it.
type setArgs struct {
	Key    string `json:"key"`
	Value  string `json:"value"`
	Folder string `json:"folder,omitempty"`
	Now    bool   `json:"now,omitempty"`
}

// edits are several settings as the menu asks for them: a value "" takes the key
// out; Old is what its place held, nil where nobody looked at one of nestbox's
// own, and nothing at one of Claude Code's.
type edits struct {
	Keys   []keyEdit
	Claude []claudeEdit
}

type keyEdit struct {
	Key, Folder, Value string
	Old                *string
}

type claudeEdit struct {
	Folder, Path string
	Value, Old   json.RawMessage
}

func (a edits) content() stored.Many {
	text := func(s string) json.RawMessage { b, _ := json.Marshal(s); return b }
	var out stored.Many
	for _, k := range a.Keys {
		p := stored.Part{Key: k.Key, Folder: k.Folder, Value: text(k.Value)}
		if k.Value == "" { // as the menu asks for it
			p.Value, p.Remove = nil, true
		}
		if k.Old != nil {
			p.Old = text(*k.Old)
		}
		out.Changes = append(out.Changes, p)
	}
	for _, c := range a.Claude {
		p := stored.Part{Folder: c.Folder, Path: c.Path, Value: c.Value, Remove: len(c.Value) == 0, Old: c.Old}
		if p.Old == nil {
			p.Old = json.RawMessage("null")
		}
		out.Changes = append(out.Changes, p)
	}
	return out
}

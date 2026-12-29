package decl

import (
	"bytes"
	"encoding/json"
)

// Items are what a change adds to a list or takes out of it: one item or several.
// In JSON one item stands as it is, several as a list. An item that is a list itself
// is written in a list of its own, since else it would read as several.
type Items []json.RawMessage

// UnmarshalJSON reads one item or a list of them.
func (it *Items) UnmarshalJSON(b []byte) error {
	*it = nil
	switch b = bytes.TrimSpace(b); {
	case bytes.Equal(b, []byte("null")):
		return nil
	case bytes.HasPrefix(b, []byte("[")):
		return json.Unmarshal(b, (*[]json.RawMessage)(it))
	}
	*it = Items{bytes.Clone(b)}
	return nil
}

// MarshalJSON writes them as UnmarshalJSON reads them.
func (it Items) MarshalJSON() ([]byte, error) {
	if len(it) == 1 && !IsList(it[0]) {
		return it[0], nil
	}
	return json.Marshal([]json.RawMessage(it))
}

// List is an item that is a list itself; nil for none.
func (it Items) List() json.RawMessage {
	for _, x := range it {
		if IsList(x) {
			return x
		}
	}
	return nil
}

// IsList says whether a JSON value is a list.
func IsList(raw json.RawMessage) bool { return bytes.HasPrefix(bytes.TrimSpace(raw), []byte("[")) }

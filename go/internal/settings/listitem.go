package settings

import (
	"fmt"
	"slices"

	"nestbox/internal/decl"
)

// WithItem is the list now, a value of k as TOML text, with the item typed added
// at its end or taken out. It is an error for a key that holds no list, for an
// item that the list has already and for one that it does not have.
func WithItem(k decl.Key, now, typed string, add bool) (string, error) {
	s, ok := k.(setting)
	if !ok {
		return "", fmt.Errorf("settings key %s is not declared through the settings package", k.Name())
	}
	if _, err := s.canonical([]any{}); err != nil {
		return "", fmt.Errorf("%s is no list, so no item can be added or dropped", k.Name())
	}
	var items []any
	if now != "" {
		raw, err := parseValue(now)
		if items, ok = raw.([]any); err != nil || !ok {
			return "", fmt.Errorf("%s does not read as a list", k.Name())
		}
	}
	item, text, err := itemOf(s, typed)
	if err != nil {
		return "", fmt.Errorf("%s: %w", k.Name(), err)
	}
	at := slices.IndexFunc(items, func(have any) bool {
		other, err := s.canonical([]any{have})
		return err == nil && other == text
	})
	switch {
	case add && at >= 0:
		return "", fmt.Errorf("%s has %s already", k.Name(), typed)
	case add:
		items = append(items, item)
	case at < 0:
		return "", fmt.Errorf("%s does not have %s", k.Name(), typed)
	default:
		items = slices.Delete(items, at, at+1)
	}
	if items == nil {
		items = []any{}
	}
	out, err := s.canonical(items)
	if err != nil {
		return "", fmt.Errorf("%s: %w", k.Name(), err)
	}
	return out, nil
}

// itemOf reads an item of a list as a person types it: a text without quotes, or a
// table; and gives the list of it alone as TOML text.
func itemOf(s setting, typed string) (item any, alone string, err error) {
	tries := []any{typed}
	if raw, perr := parseValue(typed); perr == nil {
		switch raw.(type) {
		case string, map[string]any:
			tries = []any{raw, typed}
		default: // what reads as a number or a time may be meant as text
			tries = []any{typed, raw}
		}
	}
	for _, x := range tries {
		text, cerr := s.canonical([]any{x})
		if cerr == nil {
			return x, text, nil
		}
		if err == nil {
			err = cerr
		}
	}
	return nil, "", err
}

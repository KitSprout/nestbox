package settings

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"nestbox/internal/decl"
)

// ItemText is an item typed of k's list in one form, however it was typed; the text
// itself where the key does not take it.
func ItemText(k decl.Key, typed string) string {
	if s, ok := k.(setting); ok {
		if _, alone, err := itemOf(s, typed); err == nil {
			return strings.TrimSuffix(strings.TrimPrefix(alone, "["), "]")
		}
	}
	return typed
}

// ItemTexts are the items of text, a value of k's list as TOML text, each as ItemText
// gives it; false where it does not read as a list.
func ItemTexts(k decl.Key, text string) ([]string, bool) {
	s, ok := k.(setting)
	raw, err := parseValue(text)
	list, isList := raw.([]any)
	if !ok || err != nil || !isList {
		return nil, false
	}
	out := make([]string, len(list))
	for i, it := range list {
		alone, err := s.canonical([]any{it})
		if err != nil {
			return nil, false
		}
		out[i] = strings.TrimSuffix(strings.TrimPrefix(alone, "["), "]")
	}
	return out, true
}

// ErrNoItem: every item is in the list already, or none is.
var ErrNoItem = errors.New("nothing to add or drop")

// WithItems is the list now, a value of k as TOML text, with the items typed added
// at its end or taken out. An item that the list has already, or does not have, is
// left out; the items that do something and those that do not are given too. It is
// an error for a key that holds no list, and ErrNoItem where every item is left out.
func WithItems(k decl.Key, now string, typed []string, add bool) (text string, did, left []string, err error) {
	for _, one := range typed {
		next, err := withItem(k, now, one, add)
		switch {
		case errors.Is(err, ErrNoItem):
			if !slices.Contains(did, one) {
				left = append(left, one)
			}
			continue
		case err != nil:
			return "", nil, nil, err
		}
		now, did = next, append(did, one)
	}
	if len(did) == 0 {
		has := "does not have"
		if add {
			has = "has"
		}
		text := k.Name() + " " + has + " " + strings.Join(left, ", ")
		if add {
			text += " already"
		}
		return "", nil, left, &noItem{text}
	}
	return now, did, left, nil
}

// WithItemsBack is WithItems for items that come back to a list, of which was is what it
// held as they stood there. Those that stood beside one another come back together: before
// the nearest of the items that followed them which is still there, else behind the nearest
// of those before them, else at the end.
func WithItemsBack(k decl.Key, now string, typed []string, was string) (text string, did, left []string, err error) {
	text, did, left, err = WithItems(k, now, typed, true)
	if err != nil {
		return text, did, left, err
	}
	here, ok := ItemTexts(k, now)
	stood, okWas := ItemTexts(k, was)
	if !okWas || !ok && now != "" {
		return text, did, left, nil
	}
	back := make([]string, len(did))
	for i, d := range did {
		back[i] = ItemText(k, d)
	}
	isThere := func(x string) bool { return slices.Contains(here, x) }
	for i := 0; i < len(stood); {
		n := i
		for n < len(stood) && slices.Contains(back, stood[n]) {
			n++
		}
		if n == i {
			i++
			continue
		}
		at := len(here)
		if before := slices.IndexFunc(stood[n:], isThere); before >= 0 {
			at = slices.Index(here, stood[n+before])
		} else {
			for _, x := range slices.Backward(stood[:i]) {
				if isThere(x) {
					at = slices.Index(here, x) + 1
					break
				}
			}
		}
		here = slices.Insert(here, at, stood[i:n]...)
		back = slices.DeleteFunc(back, func(b string) bool { return slices.Contains(stood[i:n], b) })
		i = n
	}
	here = append(here, back...) // which did not stand there
	placed, err := ParseText(k, "["+strings.Join(here, ", ")+"]")
	if err != nil {
		return "", nil, nil, err
	}
	return placed, did, left, nil
}

// noItem is ErrNoItem in words.
type noItem struct{ text string }

func (e *noItem) Error() string { return e.text }
func (e *noItem) Unwrap() error { return ErrNoItem }

func withItem(k decl.Key, now, typed string, add bool) (string, error) {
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
	case add && at >= 0, !add && at < 0:
		return "", ErrNoItem
	case add:
		items = append(items, item)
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
// table, which a session writes as JSON; and gives the list of it alone as TOML text.
func itemOf(s setting, typed string) (item any, alone string, err error) {
	tries := []any{typed}
	if table := map[string]any(nil); json.Unmarshal([]byte(typed), &table) == nil && table != nil {
		tries = []any{table, typed}
	} else if raw, perr := parseValue(typed); perr == nil {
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

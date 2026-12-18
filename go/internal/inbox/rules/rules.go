// Package rules reads the inbox's dispatch rules: the [[dispatch]] entries of
// the rules file that give a message sent with no target its folder.
package rules

import (
	"fmt"
	"slices"
)

// Rule is one [[dispatch]] rule: from and label narrow, each a list of which
// one must match where given; To is the folder.
type Rule struct {
	From, Label []string
	To          string
}

// Parse reads the dispatch rules.
func Parse(items []any) ([]Rule, error) {
	out := make([]Rule, 0, len(items))
	for i, it := range items {
		t, ok := it.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("rule %d must be a table with from, label and to", i+1)
		}
		var r Rule
		for k, v := range t {
			switch k {
			case "to":
				s, ok := v.(string)
				if !ok || s == "" {
					return nil, fmt.Errorf("rule %d: to must be a folder's short name", i+1)
				}
				r.To = s
			case "from", "label":
				l, err := textList(v)
				if err != nil {
					return nil, fmt.Errorf("rule %d: %s %v", i+1, k, err)
				}
				if k == "from" {
					r.From = l
				} else {
					r.Label = l
				}
			default:
				return nil, fmt.Errorf("rule %d: no field %q (the fields are from, label, to)", i+1, k)
			}
		}
		if r.To == "" {
			return nil, fmt.Errorf("rule %d needs to, a folder's short name", i+1)
		}
		out = append(out, r)
	}
	return out, nil
}

func textList(v any) ([]string, error) {
	switch x := v.(type) {
	case string:
		return []string{x}, nil
	case []string:
		return x, nil
	case []any:
		out := make([]string, 0, len(x))
		for _, e := range x {
			s, ok := e.(string)
			if !ok {
				return nil, fmt.Errorf("must be text or a list of texts")
			}
			out = append(out, s)
		}
		return out, nil
	}
	return nil, fmt.Errorf("must be text or a list of texts")
}

// Matches reports whether the rule applies to a message with labels from the
// folder and address given, or from nestbox itself: from names the source's
// folder, its address or "nestbox", and one label is among the message's,
// each where given.
func (r Rule) Matches(folder, address string, nestbox bool, labels []string) bool {
	if len(r.From) > 0 && !slices.ContainsFunc(r.From, func(f string) bool {
		return f == folder && f != "" || f == address && f != "" || nestbox && f == "nestbox"
	}) {
		return false
	}
	if len(r.Label) > 0 && !slices.ContainsFunc(r.Label, func(l string) bool { return slices.Contains(labels, l) }) {
		return false
	}
	return true
}

package settings

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"nestbox/internal/schedule"
)

// What the first form took in a list of what comes into the sessions. A file with
// anything else was not in force.

var wasFields = map[string][]string{ // each with the words it took; nil: any
	"kind": {"message", "reply", "event"}, "from": nil, "label": nil, "code": nil, "at": nil,
	"when": {"turn", "start", "auto", "ask"}, "every": {"15m", "30m", "1h"}, "do": {"deliver", "notice"},
}

// Refused says why the first form did not take a list in the content of a settings
// file; "" where it took them all.
func (w Former) Refused(f File, content []byte) string {
	doc, err := decodeDoc(string(content))
	if err != nil || w.Form != 1 {
		return ""
	}
	for _, name := range []string{wasDefaultList, wasEntryList, wasFolderList} {
		file, path := PathOf(name)
		if file != f {
			continue
		}
		for _, m := range scopes(doc, f) {
			raw, there := lookupPath(m, path)
			if !there {
				continue
			}
			list, err := itemList(raw)
			if err != nil {
				return name + ": " + err.Error()
			}
			for i, item := range list {
				if why := refusedItem(item); why != "" {
					return fmt.Sprintf("%s: item %d: %s", name, i+1, why)
				}
			}
		}
	}
	return ""
}

func refusedItem(item any) string {
	t, ok := item.(map[string]any)
	if !ok {
		if item == "direct" || item == "messages" || item == "events" {
			return ""
		}
		return fmt.Sprintf("%v is not one of direct, messages, events", item)
	}
	for _, k := range slices.Sorted(maps.Keys(t)) {
		words, known := wasFields[k]
		if !known {
			return fmt.Sprintf("no field %q", k)
		}
		given := textsOf(t[k])
		one := k == "when" || k == "every" || k == "do"
		if _, isText := t[k].(string); given == nil || one && !isText || k == "at" && len(given) == 0 {
			return fmt.Sprintf("%s is %v", k, t[k])
		}
		for _, v := range given {
			if words != nil && !slices.Contains(words, v) {
				return fmt.Sprintf("%s %q is not one of %s", k, v, strings.Join(words, ", "))
			}
			if _, err := schedule.ReadTime(v); k == "at" && err != nil {
				return "at " + err.Error()
			}
		}
	}
	return ""
}

package coretest

import (
	"slices"

	"nestbox/internal/decl"
	"nestbox/internal/extension"
	"nestbox/internal/inbox/items"
)

// Delivery stands in for the inbox where the menu of an extension asks how its messages
// come in: what is shown, with one field picked, and the rows of that.
func Delivery(shown extension.DeliveryShown, do *decl.ListDo, sessions ...string) (extension.DeliveryReply, error) {
	if shown.Way == "" && len(shown.Differs) == 0 {
		shown.Way = items.Manual
	}
	t := map[string]any{}
	if shown.Way != "" {
		t["way"] = shown.Way
	}
	if len(shown.Timing) > 0 {
		t["timing"] = shown.Timing
	}
	if shown.Session != "" {
		t["session"] = shown.Session
	}
	var err error
	if do != nil {
		if t, err = items.With(t, do.Field, do.Values, nil); err != nil {
			return extension.DeliveryReply{Shown: shown, Refused: err.Error()}, nil
		}
		shown.Picked = append(slices.Clone(shown.Picked), do.Field)
		shown.Differs = slices.DeleteFunc(slices.Clone(shown.Differs), func(f string) bool { return f == do.Field })
		shown.Way, _ = t["way"].(string)
		shown.Timing, _ = t["timing"].(map[string]any)
		shown.Session, _ = t["session"].(string)
	}
	var o items.Offer
	for _, s := range sessions {
		o.Sessions = append(o.Sessions, decl.ListChoice{Value: s, Label: s})
	}
	out := extension.DeliveryReply{Shown: shown, Edits: []extension.DeliveryEdit{}}
	it := items.Read("", []any{t}, nil).Items[0]
	for _, r := range it.Rows(o) {
		switch {
		case !slices.Contains([]string{"way", "timing", "session"}, r.Field):
			continue
		case slices.Contains(shown.Differs, r.Field):
			r.Value, r.Chosen = "differs by folder", nil
		}
		out.Rows = append(out.Rows, r)
	}
	return out, nil
}

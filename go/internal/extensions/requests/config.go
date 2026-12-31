package requests

import (
	"encoding/json"

	"nestbox/internal/extform"
	"nestbox/internal/manifest"
	"nestbox/internal/manifest/envelope"
	"nestbox/internal/settings"
)

// deliverOf is how its messages come in. A timing that an item by hand has and that does not
// read as one, which holds nothing up there, is left out.
func deliverOf(ways map[string]extform.Way) map[string]envelope.Deliver {
	var out map[string]envelope.Deliver
	for list, w := range ways {
		d := envelope.Deliver{Way: w.Way}
		if w.Session != nil {
			d.Session = *w.Session
		}
		if b, err := json.Marshal(w.Timing); err == nil && len(w.Timing) > 0 {
			var t envelope.Timing
			if json.Unmarshal(b, &t) == nil {
				d.Timing = &t
			}
		}
		if out == nil {
			out = map[string]envelope.Deliver{}
		}
		out[list] = d
	}
	return out
}

// ConfigOf is what an extension is told of itself: what the user chose, but for which
// sessions may run its actions, and the targets that it registered last. A part that its
// manifest does not ask for is left out, and so is a setting without a value.
func ConfigOf(name string, m *manifest.Manifest, chosen *extform.Choices, targets []extform.Target) (*envelope.Config, error) {
	out := &envelope.Config{Name: name, Version: m.Version, Skipped: m.Skipped}
	c := &out.Choices
	for key, v := range chosen.Settings {
		if v == nil {
			continue
		}
		b, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		if c.Settings == nil {
			c.Settings = map[string]json.RawMessage{}
		}
		c.Settings[key] = b
	}
	if s := chosen.Messages; s != nil {
		c.Messages = &envelope.MessageChoices{Events: s.Events}
		if m.Messages != nil && m.Messages.Send != "" {
			c.Messages.Folders, c.Messages.Handling, c.Messages.Task = s.Folders, s.Handling, s.Task
			c.Messages.Deliver = deliverOf(s.Deliver)
		}
		if s.Senders != nil {
			c.Messages.Senders = &envelope.Senders{All: s.Senders.All, Folders: s.Senders.Folders}
		}
	}
	if m.Service != nil {
		c.Service.Given = true
		if chosen.Service != nil {
			c.Service.Value = &envelope.Switch{On: chosen.Service.On}
		}
	}
	if h := chosen.Health; h != nil {
		c.Health = &envelope.HealthChoice{Every: h.Every}
	}
	if f := chosen.Fetch; f != nil {
		every, err := settings.ParseDuration(f.Timing.Every)
		if err != nil {
			return nil, err
		}
		c.Fetch = &envelope.FetchChoice{On: f.On, Timing: envelope.Interval{Every: envelope.Duration(every)}}
	}
	if r := chosen.Report; r != nil {
		c.Report = &envelope.ReportChoice{On: r.On, Every: r.Every}
	}
	for _, t := range targets {
		scheme, ok := m.Inbox.Scheme(t.Scheme)
		if !ok {
			continue // of a manifest before
		}
		if !scheme.Folders {
			t.Folders = nil
		}
		if out.Targets == nil {
			out.Targets = map[string][]envelope.Target{}
		}
		out.Targets[t.Scheme] = append(out.Targets[t.Scheme], envelope.Target{Name: t.Name, Title: t.Title, Folders: t.Folders})
	}
	return out, nil
}

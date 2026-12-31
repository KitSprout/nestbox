package manifest

import (
	"encoding/json"
	"time"

	"nestbox/internal/releases"
)

// TakenUp reads of the text of a manifest, as it was when the user last agreed to it,
// what the extension takes from the inbox and what an inbox extension carries. That
// counts until the user agrees to another, also while the file is broken or gone. It is
// lenient: what does not read is not there. number is that of the interface it is written
// for.
func TakenUp(text string) (takes []Take, in *Inbox, number int) {
	var top struct {
		Interface int
		Messages  json.RawMessage
		Inbox     json.RawMessage
	}
	if json.Unmarshal([]byte(text), &top) != nil || top.Interface > Interface || len(top.Messages) == 0 {
		return nil, nil, top.Interface
	}
	if top.Interface > 1 {
		m := takenUp2(text)
		if m.Messages == nil {
			return nil, nil, top.Interface
		}
		return m.Messages.Subscribe, m.Inbox, top.Interface
	}
	p := &parser{number: 1}
	m := &Manifest{Messages: p.messages(top.Messages)}
	if m.Messages == nil {
		return nil, nil, 1
	}
	if len(top.Inbox) == 0 {
		return m.Messages.Subscribe, nil, 1
	}
	return m.Messages.Subscribe, p.inbox(top.Inbox, m), 1
}

// takenUp2 reads the capabilities of a text of interface 2, as far as they read, without
// those that the extension can do without and this nestbox passes over.
func takenUp2(text string) *Manifest {
	var fields map[string]json.RawMessage
	_ = json.Unmarshal([]byte(text), &fields) // an object: it was read before
	m, p := &Manifest{Interface: Interface}, &parser{number: Interface}
	p.optional(m, fields, nil)
	p.interface2(m, fields)
	return m
}

// Said reads of the text of a manifest its version and what the extension is for, whatever
// else is wrong with it or not known here; "" for one that does not read.
func Said(text []byte) (version, brief string) {
	var top struct{ Version, Brief json.RawMessage }
	if json.Unmarshal(text, &top) != nil {
		return "", ""
	}
	p := &parser{}
	if version = p.text(top.Version, "version"); !releases.ValidVersion(version) {
		version = ""
	}
	return version, p.text(top.Brief, "brief")
}

// TakenText is a text that TakenUp reads as takes and in, for an extension of which
// nothing else of its manifest is known.
func TakenText(takes []Take, in *Inbox) string {
	type entry struct {
		Kind    string   `json:"kind"`
		From    []string `json:"from,omitempty"`
		Label   []string `json:"label,omitempty"`
		Run     []string `json:"run"`
		Timeout string   `json:"timeout,omitempty"`
	}
	list := []entry{}
	for _, t := range takes {
		e := entry{Kind: t.Kind, From: t.From, Label: t.Label, Run: t.Run}
		if t.Timeout > 0 {
			e.Timeout = t.Timeout.Round(time.Millisecond).String()
		}
		list = append(list, e)
	}
	b, _ := json.Marshal(struct {
		Interface int            `json:"interface"`
		Messages  map[string]any `json:"messages"`
		Inbox     *Inbox         `json:"inbox,omitempty"`
	}{1, map[string]any{"subscribe": list}, in})
	return string(b)
}

package manifest

import (
	"encoding/json"
	"nestbox/internal/releases"
	"time"
)

// TakenUp reads of the text of a manifest, as it was when the user last agreed to it,
// what the extension takes from the inbox and what an inbox extension carries. That
// counts until the user agrees to another, also while the file is broken or gone. It is
// lenient: what does not read is not there.
func TakenUp(text string) ([]Take, *Inbox) {
	var top struct {
		Interface int
		Messages  json.RawMessage
		Inbox     json.RawMessage
	}
	if json.Unmarshal([]byte(text), &top) != nil || top.Interface > 1 || len(top.Messages) == 0 {
		return nil, nil // of interface 2 nothing is handed over yet
	}
	p := &parser{number: 1}
	m := &Manifest{Messages: p.messages(top.Messages)}
	if m.Messages == nil {
		return nil, nil
	}
	if len(top.Inbox) == 0 {
		return m.Messages.Subscribe, nil
	}
	return m.Messages.Subscribe, p.inbox(top.Inbox, m)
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

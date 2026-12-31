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
// for. What this nestbox does not run is there too, whether it passes over it or serves no
// such number: what is written to the extension waits for one that does.
func TakenUp(text string) (takes []Take, in *Inbox, number int) {
	var top struct {
		Interface int
		Messages  json.RawMessage
		Inbox     json.RawMessage
	}
	if json.Unmarshal([]byte(text), &top) != nil || len(top.Messages) == 0 {
		return nil, nil, top.Interface
	}
	if top.Interface > 1 {
		m := takenUp2(top.Messages, top.Inbox)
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

// TakenUpSends says whether the manifest of the text has the extension send messages of its
// own accord.
func TakenUpSends(text string) bool {
	var top struct {
		Messages struct{ Send json.RawMessage }
	}
	return json.Unmarshal([]byte(text), &top) == nil && (&parser{}).text(top.Messages.Send, "messages.send") != ""
}

// takenUp2 reads the two capabilities by the form of interface 2, as far as they read.
func takenUp2(messages, inbox json.RawMessage) *Manifest {
	m, p := &Manifest{Interface: Interface}, &parser{number: Interface}
	p.capability(MessagesCapability.Name, messages, m)
	if len(inbox) > 0 {
		p.capability(InboxCapability.Name, inbox, m)
	}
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

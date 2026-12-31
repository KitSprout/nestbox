package manifest

import (
	"encoding/json"
	"slices"
	"time"
)

// Interface 1 is served no more. What is read of it here is what the user agreed to for an
// extension that is written for it: what is sent to that one waits until it was updated, and
// the update asks about nothing that was chosen before.

// formerStatus is the kind of entry that interface 1 had for how a message of the
// extension's own ended: that it was read, or that it expired.
const formerStatus = "status"

// formerTakes are the entries of messages.subscribe in a manifest of interface 1, as the
// contract has them.
func formerTakes(subscribe json.RawMessage) []Take {
	var out []Take
	p := &parser{}
	for _, raw := range p.list(subscribe, "messages.subscribe") {
		f, _ := p.object(raw, "entry")
		t := Take{Kind: p.text(f["kind"], "kind"), From: p.oneOrMore(f["from"], "from"), Label: p.oneOrMore(f["label"], "label")}
		if t.Run, t.Timeout = p.program(f, "entry"); t.Kind == formerStatus {
			t.Kind, t.State = TakesState, []string{StateRead, StateExpired}
		}
		if slices.Contains([]string{TakesMessage, TakesReply, TakesState}, t.Kind) {
			out = append(out, t)
		}
	}
	return out
}

// Former is what the text of a manifest that is written for an interface which is served no
// more says of the commands, the messages and the report; nil for any other text.
func Former(text string) *Manifest {
	var top struct {
		Interface int
		Commands  json.RawMessage
		Messages  *struct{ Send, Subscribe json.RawMessage }
		Report    json.RawMessage
	}
	if json.Unmarshal([]byte(text), &top) != nil || top.Interface < 1 || top.Interface >= lowestInterface {
		return nil
	}
	p, m := &parser{}, &Manifest{Interface: top.Interface}
	for i, raw := range p.list(top.Commands, "commands") {
		m.Commands = append(m.Commands, p.command(raw, i))
	}
	if top.Messages != nil {
		m.Messages = &Messages{Send: p.text(top.Messages.Send, "messages.send"), Subscribe: formerTakes(top.Messages.Subscribe)}
	}
	if len(top.Report) > 0 {
		p.capability(ReportCapability.Name, top.Report, m)
	}
	return m
}

// FormerText is a text of interface 1 that TakenUp reads as these entries, which a record
// has in the words of that interface, for an extension of which nothing else of its manifest
// is known.
func FormerText(takes []Take) string {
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
	}{1, map[string]any{"subscribe": list}})
	return string(b)
}

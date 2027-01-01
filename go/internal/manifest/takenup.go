package manifest

import (
	"encoding/json"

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
	if json.Unmarshal(unmarked([]byte(text)), &top) != nil || len(top.Messages) == 0 {
		return nil, nil, top.Interface
	}
	if top.Interface < lowestInterface {
		var of struct{ Subscribe json.RawMessage }
		_ = json.Unmarshal(top.Messages, &of)
		return formerTakes(of.Subscribe), nil, top.Interface
	}
	m, p := &Manifest{Interface: Interface}, &parser{}
	p.capability(MessagesCapability.Name, top.Messages, m)
	if len(top.Inbox) > 0 {
		p.capability(InboxCapability.Name, top.Inbox, m)
	}
	if m.Messages == nil {
		return nil, nil, top.Interface
	}
	return m.Messages.Subscribe, m.Inbox, top.Interface
}

// TakenUpSends says whether the manifest of the text has the extension send messages of its
// own accord.
func TakenUpSends(text string) bool {
	var top struct {
		Messages struct{ Send json.RawMessage }
	}
	return json.Unmarshal(unmarked([]byte(text)), &top) == nil && (&parser{}).text(top.Messages.Send, "messages.send") != ""
}

// Said reads of the text of a manifest its version and what the extension is for, whatever
// else is wrong with it or not known here; "" for one that does not read.
func Said(text []byte) (version, brief string) {
	var top struct{ Version, Brief json.RawMessage }
	if json.Unmarshal(unmarked(text), &top) != nil {
		return "", ""
	}
	p := &parser{}
	if version = p.text(top.Version, "version"); !releases.ValidVersion(version) {
		version = ""
	}
	return version, p.text(top.Brief, "brief")
}

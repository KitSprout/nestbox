package manifest

import (
	"encoding/json"
)

// Service is an extension's background service: nestbox's keeper runs Run
// all the time, and starts it again when it ends.
type Service struct {
	Run []string `json:"run"`
	// Channel, Window and Without are there since interface 2.
	//
	// Channel is ChannelStdio where it exchanges envelopes on its standard
	// input and output, "" where it does not; Window is how many items it may
	// have at once then.
	Channel string `json:"channel,omitempty"`
	Window  int    `json:"window,omitempty"`
	// Without is what does not work while it is off, in one line.
	Without string `json:"without,omitempty"`
}

// service reads the manifest's service.
func (p *parser) service(raw json.RawMessage) *Service {
	const at = "service"
	f, unknown := p.object(raw, at, "run")
	if f == nil {
		return nil
	}
	for _, k := range unknown {
		p.unknown("the field %q of %s", k, at)
	}
	var c Command
	if x := p.run(&c, f["run"], at); x != "" {
		p.unknown("%s of %s", x, at)
	}
	return &Service{Run: c.Run}
}

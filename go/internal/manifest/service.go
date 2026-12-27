package manifest

import (
	"encoding/json"
	"fmt"
)

// Service is an extension's background service: nestbox's keeper runs Run
// all the time, and starts it again when it ends.
type Service struct {
	Run []string `json:"run"`
}

// service reads the manifest's service.
func (p *parser) service(raw json.RawMessage) *Service {
	const at = "service"
	f, unknown := p.object(raw, at, "run")
	if f == nil {
		return nil
	}
	for _, k := range unknown {
		p.bad("%s", notKnown(fmt.Sprintf("the field %q of %s", k, at)))
	}
	var c Command
	if x := p.run(&c, f["run"], at); x != "" {
		p.bad("%s", notKnown(x+" of "+at))
	}
	return &Service{Run: c.Run}
}

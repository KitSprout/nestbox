package inbox

// The test build's way to write messages before any sending tool exists: a
// folder the module looks into every second; see package drop. Each
// request is written through the write path as the session or as
// nestbox. A release never sets the folder.

import "nestbox/internal/inbox/drop"

// WithDrop makes the module write the messages dropped into dir.
func WithDrop(dir string) Option { return func(m *Module) { m.drop = dir } }

// droppedResult is the answer written beside a request.
type droppedResult struct {
	WriteReply
	Refused string `json:"refused,omitempty"`
	Error   string `json:"error,omitempty"`
}

func (m *Module) startDrop() {
	if m.drop != "" {
		drop.Start(m.c, m.drop, m.writeDropped)
	}
}

func (m *Module) writeDropped(d drop.Request) any {
	src := Source{Type: SourceSession, ID: d.Session, Folder: d.Folder}
	if d.Nestbox {
		src = Source{Type: SourceNestbox}
	} else if cv, ok := m.c.Facts().Session(d.Session); ok {
		src.Address, src.Folder = cv.Address, cv.Folder
	}
	reply, err := m.Write(Draft{Kind: d.Kind, Source: src, To: d.To, Title: d.Title, Body: d.Body, Labels: d.Labels, SourceMsgID: d.SourceMsgID})
	res := droppedResult{WriteReply: reply}
	if rf, ok := err.(*Refusal); ok {
		res.Refused = rf.Reason
	} else if err != nil {
		res.Error = err.Error()
	}
	return res
}

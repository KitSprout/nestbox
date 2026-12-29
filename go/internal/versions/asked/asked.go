// Package asked is the request for an update: what each program answers to it, and who
// asks, as it is kept with the update and with the switch that comes of it.
package asked

import (
	"errors"

	"nestbox/internal/core"
	"nestbox/internal/core/records"
	"nestbox/internal/decl"
	"nestbox/internal/store"
	"nestbox/internal/switchlog"
)

// OpUpdate is the action by which an update of both programs is asked for, and ToolUpdate the
// tool that does the same.
const (
	OpUpdate   = "update_run"
	ToolUpdate = "update_run"
)

// Program is what one program answers.
type Program struct {
	// Text says that it is checked, or why not.
	Text string `json:"-"`
	// Checking: a check runs, or the one that this began.
	Checking bool `json:"checking"`
	// Reason is why it is not checked, "" where it is, or is being updated already.
	Reason string `json:"reason"`
	// Mine: who asks now is told the result, and not someone who asked for it before.
	Mine bool `json:"-"`
}

// Same says whether two requests came from the same place.
func Same(a, b *switchlog.Asker) bool {
	return a != nil && b != nil && a.Type == b.Type && a.Folder == b.Folder && a.Session == b.Session && a.Address == b.Address
}

// Reply is the answer to the action. Text says all of it to who asked.
type Reply struct {
	Text       string  `json:"text"`
	Nestbox    Program `json:"nestbox"`
	ClaudeCode Program `json:"claude_code"`
}

// By is who sends the request, as a switch's journal names them.
func By(c core.Core, call *core.Call) switchlog.Asker {
	from := call.Caller
	switch {
	case call.Unattended:
		return switchlog.Asker{Type: switchlog.AskedByProgram}
	case from.Class != decl.ToolProcess:
		return switchlog.Asker{Type: switchlog.AskedByTerminal}
	}
	by := switchlog.Asker{Type: switchlog.AskedBySession, Folder: from.Folder, Session: from.Session}
	if s, ok := c.Facts().Session(from.Session); ok {
		by.Address = s.Address
	}
	err := c.Tx(func(tx *store.Tx) error {
		all, err := records.Sessions(c, tx)
		for _, s := range all {
			if s.ID != from.Session {
				continue
			}
			if s.LocalID != "" {
				by.Session = s.LocalID
			}
			if by.Address == "" {
				by.Address = s.Address
			}
		}
		return err
	})
	if err != nil && !errors.Is(err, records.ErrNoReader) {
		c.Log().WarnErr("versions.asked", err, "the session that asked for an update could not be looked up")
	}
	return by
}

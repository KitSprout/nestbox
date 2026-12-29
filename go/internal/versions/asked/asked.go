// Package asked says who asks for an update, as it is kept with the update and
// with the switch that comes of it.
package asked

import (
	"errors"

	"nestbox/internal/core"
	"nestbox/internal/core/records"
	"nestbox/internal/decl"
	"nestbox/internal/store"
	"nestbox/internal/switchlog"
)

// By is who sends the request, as a switch's journal names them.
func By(c core.Core, r *core.UpdateRequest) switchlog.Asker {
	from := r.Caller
	switch {
	case r.Unattended:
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

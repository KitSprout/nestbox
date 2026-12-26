package console

import (
	"errors"

	"nestbox/internal/api"
	"nestbox/internal/layout"
	"nestbox/internal/switchlog"
)

// Updating is the error of a command that finds no warden because the host goes
// to another version of nestbox, as the journal of the switch says; nil when it
// does not. The journal is read as it is now: no process answers meanwhile.
func Updating(lay layout.Layout) *api.Error {
	j, err := switchlog.Read(lay.SwitchJournal())
	if err != nil || !j.UnderWay() {
		return nil
	}
	return &api.Error{Code: CodeWardenDown, Exit: api.ExitWardenDown, Message: api.Updating(j.To, j.Stage) + "."}
}

// away replaces the error of a request that found no warden by that of a
// switch under way.
func (r *Run) away(err error) error {
	var e *api.Error
	if errors.As(err, &e) && e.Code == CodeWardenDown {
		if u := Updating(r.Env.Layout); u != nil {
			return u
		}
	}
	return err
}

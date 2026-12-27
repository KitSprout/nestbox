package console

import (
	"errors"

	"nestbox/internal/api"
	"nestbox/internal/switchlog"
)

// Updating is the error of a command that finds no warden, or may not write
// what nestbox stores, because of the switch of versions j.
func Updating(j *switchlog.Journal) *api.Error {
	return &api.Error{Code: CodeWardenDown, Exit: api.ExitWardenDown, Message: api.Updating(j.To, j.Stage) + "."}
}

// away is err, or what the journal of the last switch tells of why the request
// found no warden; updating says that a switch is under way.
func (r *Run) away(err error) (why error, updating bool) {
	var e *api.Error
	if errors.As(err, &e) && e.Code == CodeWardenDown {
		path := r.Env.Layout.SwitchJournal()
		if why := switchlog.Away(path); why != "" {
			return &api.Error{Code: CodeWardenDown, Exit: api.ExitWardenDown, Message: why + "."}, switchlog.Current(path) != nil
		}
	}
	return err, false
}

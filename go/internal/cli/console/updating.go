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

// away is err, or the error of a switch under way where the request found no
// warden because of one (updating).
func (r *Run) away(err error) (why error, updating bool) {
	var e *api.Error
	if errors.As(err, &e) && e.Code == CodeWardenDown {
		if j := switchlog.Current(r.Env.Layout.SwitchJournal()); j != nil {
			return Updating(j), true
		}
	}
	return err, false
}

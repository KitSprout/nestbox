package core

import (
	"nestbox/internal/core/launchspec"
	"nestbox/internal/ipc"
	"nestbox/internal/settings"
)

// Reach gives, for each of the settings in with, the services that start otherwise
// with them than with those in without. It is the one answer to which services a
// change of settings reaches: each launch spec, with the service's settings file, is
// built with both and compared. Nothing is written or started for it. A folder that
// is on one of the two lists only is left out: it is added or removed. While no
// settings are in force nothing can be told of any service.
func (s Services) Reach(without *settings.Set, with ...*settings.Set) [][]launchspec.Reached {
	w := s.h.w
	out := make([][]launchspec.Reached, len(with))
	draft := func(of ipc.Service, from *settings.Set) *SpecDraft {
		if short, folder := of.Folder(); folder && short != EntryFolder && !from.HasFolder(short) {
			return nil
		}
		d := w.draftOf(of, from)
		d.Comparing = true
		return w.fill(d)
	}
	for _, of := range w.services() {
		was := draft(of, without)
		if was == nil {
			continue
		}
		for i, set := range with {
			d := draft(of, set)
			if d == nil {
				continue
			}
			differs, unsure := launchspec.Differ(was, d)
			if w.unread && !d.Keep {
				unsure = noSettings
			}
			if !differs && unsure == "" {
				continue
			}
			r := launchspec.Reached{Service: of, Unsure: unsure, Enabled: true}
			if short, folder := of.Folder(); folder {
				r.Enabled, _ = w.facts.Enabled(short)
			}
			running, has := w.facts.Spec(of)
			r.Runs = d.Ready() && has && d.SpecID == running.SpecID
			r.Restarts = r.Enabled && !r.Runs && (has || !w.keeper.helloSeen) && (len(w.holds[of]) == 0 || w.serviceRuns(of))
			out[i] = append(out[i], r)
		}
	}
	return out
}

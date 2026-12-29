package change

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"nestbox/internal/api"
	"nestbox/internal/core/confirm"
	"nestbox/internal/decl"
)

// KindRevert is what is asked for to undo a change. The change that it makes is
// recorded with the kind of the one it undoes, whose id it holds, so none is recorded
// with this kind.
const KindRevert = "change_revert"

// RevertContent is the content of a revert.
type RevertContent struct {
	ID string `json:"id" doc:"the change to undo" is:"the id that its proposal gave; nestbox changes --all lists every change"`
}

// OfNoRecord is the Revert of KindRevert: that kind is undone by a revert of its own,
// which is one of the kind that its change was recorded with.
func OfNoRecord(r confirm.Record) (json.RawMessage, error) {
	return nil, fmt.Errorf("%s is recorded as a revert, which no change is", r.ID)
}

// modeDenies is the permission mode in which Claude Code denies the question of
// changes_confirm.
const modeDenies = "dontAsk"

// unreadable refuses a change of a settings file of nestbox's that does not read as it
// stands: nothing can be written into it, and what was confirmed stays in force.
func (s *Service) unreadable(targets []confirm.Target) error {
	for _, t := range targets {
		if why := s.h.Unreadable(t.File); why != "" {
			return Refuse("config_invalid", "Nothing was changed: "+why+". Put the file right, then ask again.")
		}
	}
	return nil
}

// stillReads is unreadable for a change that waits, when it is to be answered: it goes
// on waiting.
func (s *Service) stillReads(r confirm.Record) error {
	var rf *refused
	if errors.As(s.unreadable(r.Targets), &rf) {
		return &api.Error{Code: rf.reason, Exit: api.ExitError, Message: rf.msg}
	}
	return nil
}

// reverting is the proposal that undoes the change which a proposal of KindRevert
// names.
func (s *Service) reverting(p Proposal) (Proposal, error) {
	var c RevertContent
	if err := json.Unmarshal(p.Content, &c); err != nil || c.ID == "" {
		return p, &api.Error{Code: api.CodeBadArgs, Exit: api.ExitUsage, Message: "A revert needs the id of the change to undo."}
	}
	r, err := s.lookup(c.ID)
	if err != nil {
		return p, err
	}
	if why := s.notRevertible(r, p.Caller); why != "" {
		return p, &api.Error{Code: "not_revertible", Exit: api.ExitError, Message: why}
	}
	content, err := s.kinds[r.Kind].Revert(r)
	if err != nil {
		return p, err
	}
	p.Kind, p.Content, p.RevertOf = r.Kind, content, r.ID
	return p, nil
}

// notRevertible says why a change cannot be undone and what to do instead; "" when it
// can.
func (s *Service) notRevertible(r confirm.Record, by Caller) string {
	reject := "'nestbox changes reject " + r.ID + "'"
	if by.Class == decl.ToolProcess {
		reject = "changes_reject with this id"
	}
	switch k, known := s.kinds[r.Kind]; {
	case r.State == confirm.Pending:
		text := fmt.Sprintf("%s still waits for a yes and is not in force; %s ends it.", r.ID, reject)
		if k.Revert != nil && k.Instead != nil {
			text += " " + k.Instead(r)
		}
		return text
	case r.State == confirm.Applying && stalled(r):
		return fmt.Sprintf("%s is not applied yet: it failed %s; %s ends it.", r.ID, timesText(r.Failures), reject)
	case r.State == confirm.Applying && (!known || k.Revert != nil): // of the others, what to do instead
		text := r.ID + " is confirmed and still being applied; undo it once it is applied."
		if o, waits := s.waitsFor(r); waits {
			return text + " It " + s.waitText(o) + "."
		}
		if k.Waiting != nil {
			if why := k.Waiting(r); why != "" {
				return strings.TrimSuffix(text, ".") + ": " + why
			}
		}
		return text + " 'nestbox changes show " + r.ID + "' tells its state."
	case r.Reason == reasonStoppedApply || r.State == confirm.Failed && r.Progress != "":
		return fmt.Sprintf("%s was ended before it was applied whole, and nestbox does not undo a part; steps already made: %s. Change back what is not wanted.",
			r.ID, cmp.Or(r.Progress, "none"))
	case r.State.Ended() && r.State != confirm.Applied:
		became := map[confirm.State]string{confirm.Rejected: "was rejected", confirm.Expired: "expired without a yes",
			confirm.Superseded: "was withdrawn", confirm.Failed: "could not be applied"}[r.State]
		if strings.HasPrefix(r.Reason, "replaced by ") {
			became = "was " + r.Reason
		}
		return fmt.Sprintf("%s %s and changed nothing, so there is nothing to undo.", r.ID, became)
	case !known:
		return fmt.Sprintf("%s is a change of kind %s, which this version of nestbox cannot undo.", r.ID, r.Kind)
	case k.Revert == nil:
		return r.ID + " cannot be undone by a revert. " + s.instead(k, r)
	}
	if recs, err := s.Records(); err == nil {
		if by := undoneBy(recs, r.ID); by != "" {
			return fmt.Sprintf("%s was undone already, by %s; undoing %s brings it back.", r.ID, by, by)
		}
	}
	return ""
}

// instead is what to do about a change of a kind without a revert.
func (s *Service) instead(k Kind, r confirm.Record) string {
	if k.Instead != nil {
		if text := k.Instead(r); text != "" {
			return text
		}
	}
	d, _ := s.h.Kind(r.Kind)
	if d.Instead == "" {
		return ""
	}
	return strings.ReplaceAll(confirm.Capital(d.Instead), "`", "'") + "."
}

// undoneBy is the revert by which a change is undone now; "" where none is, or where
// that revert was undone itself.
func undoneBy(recs []confirm.Record, id string) string {
	undone := revertedBy(recs)
	by := undone[id]
	for by != "" && undone[by] != "" {
		by = undone[undone[by]]
	}
	return by
}

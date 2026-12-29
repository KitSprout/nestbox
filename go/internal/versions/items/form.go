package items

import (
	"time"

	"nestbox/internal/api"
	"nestbox/internal/switchlog"
)

// Stamp is a time as the answers have it, "" for none.
func Stamp(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// Form is a kept switch as the answers have it; nil for none.
func (s *Switch) Form() *api.LastSwitch {
	if s == nil {
		return nil
	}
	return &api.LastSwitch{From: s.From, To: s.To, At: Stamp(s.At), Outcome: s.Outcome, Stage: s.Stage, Code: s.Code, Detail: s.Detail, AskedBy: s.By.Form(), Notes: []string{}}
}

// After says whether s is an update that ended after the switch of the journal j, whose end
// had been taken note of by then.
func (s *Switch) After(j *switchlog.Journal) bool {
	return s != nil && s.ID == j.ID && !s.At.Equal(j.Result.At.Time)
}

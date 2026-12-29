package items

import (
	"time"

	"nestbox/internal/api"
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
	return &api.LastSwitch{From: s.From, To: s.To, At: Stamp(s.At), Outcome: s.Outcome, Stage: s.Stage, Code: s.Code, AskedBy: s.By.Form(), Notes: []string{}}
}

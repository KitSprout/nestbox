package switchlog

import (
	"strings"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/layout"
)

// Form is a switch under way as the answers have it.
func (j *Journal) Form() *api.SwitchUnderWay {
	u := &api.SwitchUnderWay{To: j.To, Stage: j.Stage, Folders: []string{}, Unsettled: strings.TrimPrefix(j.ToSettle(), ", ")}
	if at := j.Since[j.Stage]; !at.IsZero() {
		u.Since = at.Format(time.RFC3339)
	}
	if t := j.Trial; t != nil && t.EndsAt != nil {
		u.EndsAt = t.EndsAt.Format(time.RFC3339)
	}
	if w := j.WaitingFor; w != nil {
		u.WaitingFor, u.Folders = w.What, append(u.Folders, w.Folders...)
	}
	return u
}

// EndedForm is how an ended switch went as the answers have it, with what the user is to
// know of its conversion; nil for one that has not ended.
func (j *Journal) EndedForm(lay layout.Layout) *api.LastSwitch {
	r := j.Result
	if r == nil {
		return nil
	}
	l := &api.LastSwitch{From: j.From, To: j.To, At: r.At.Format(time.RFC3339), Outcome: r.Outcome, Code: r.Code, Detail: r.Detail, AskedBy: j.AskedBy.Form(), Notes: []string{}}
	if r.Outcome != OutcomeDone {
		l.Stage = r.Stage
	}
	if r.Outcome == OutcomeReturned { // and the data with it
		return l
	}
	l.Notes = Notes(lay, j.ID)
	return l
}

// Notes are what the user is to know of the conversions of the switch id, by their record;
// none where that cannot be read.
func Notes(lay layout.Layout, id string) []string {
	out := []string{}
	lines, _ := ReadRecord(lay, id)
	for _, x := range Told(lines) {
		out = append(out, x.Text)
	}
	return out
}

// Form is who asked as the answers have it.
func (a *Asker) Form() *api.SwitchedBy {
	if a == nil || a.Type == "" {
		return nil
	}
	return &api.SwitchedBy{Type: a.Type, Session: a.Address}
}

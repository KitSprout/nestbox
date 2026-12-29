package claude

import (
	"encoding/json"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/logx"
	"nestbox/internal/proc"
	"nestbox/internal/switchlog"
	"nestbox/internal/versions/claude/rollout"
	"nestbox/internal/versions/items"
)

// The record of a switch of Claude Code alone, in the journal of the switches: who asked
// for it, how far it is, how its first folder did and how it ended. This warden writes it,
// each stage and the end before what follows from them is done; the keeper passes it
// over. Nothing depends on it: what goes on after a restart of the warden is in the rows
// (rollout.State), so one that cannot be written holds nothing up. A switch of nestbox
// takes its place, and a rollout that begins beside one has none.

// beginRecord writes that the rollout begins, unless a switch of nestbox stands in the
// journal, or has ended there without this warden having taken note of it.
func (m *Part) beginRecord() {
	m.rec = nil
	now, err := switchlog.Read(m.c.Layout().SwitchJournal())
	if err != nil {
		m.noteRecord(err, "the record of a switch of Claude Code cannot be begun, since the journal of the last switch cannot be read")
		return
	}
	if now != nil && now.Kind != switchlog.KindClaude {
		if known := m.c.Facts().Switch(); now.Result == nil || known == nil || known.ID != now.ID || known.Result == nil {
			return
		}
	}
	at := m.c.Now()
	m.ro.ID = switchlog.NewID(at, m.ro.Version)
	j := &switchlog.Journal{ID: m.ro.ID, Kind: switchlog.KindClaude, OnFailure: switchlog.OnFailureReturn,
		Claude: &switchlog.Claude{From: m.ro.Previous, To: m.ro.Version}}
	j.Begin(string(m.ro.Stage), at)
	m.fill(j)
	if m.putRecord(j) {
		m.noteRecord(switchlog.NoteStage(m.c.Layout(), m.c.Clock(), j), noLine)
	}
}

const noLine = "a line could not be added to the log of the switches"

// record brings the record in step with the rollout.
func (m *Part) record() {
	if m.rec == nil || !m.ro.Over() && m.ro.ID != m.rec.ID {
		return
	}
	j, at := m.rec.Clone(), m.c.Now()
	staged, ended := false, false
	ends := func(s *items.Switch) {
		if ended = j.Result == nil; ended {
			j.End(s.Outcome, s.Code, s.Detail, at)
		}
	}
	switch {
	case m.ro.Over():
		if m.last == nil || m.last.ID != j.ID {
			return
		}
		ends(m.last)
	default:
		if m.ro.Stage != rollout.Stage(j.Stage) || j.Result != nil && !m.ro.Done {
			j.Result, staged = nil, true
			j.Begin(string(m.ro.Stage), at)
		}
		m.fill(j)
		if m.ro.Done && m.ro.Stage != rollout.Back {
			ends(switchOf(m.ro, at))
		}
	}
	if same(j, m.rec) || !m.putRecord(j) {
		return
	}
	if staged {
		m.noteRecord(switchlog.NoteStage(m.c.Layout(), m.c.Clock(), j), noLine)
	}
	if ended {
		m.noteRecord(switchlog.NoteEnd(m.c.Layout(), m.c.Clock(), j), noLine)
	}
}

// fill has j say who asked and drives, and how the first folder did.
func (m *Part) fill(j *switchlog.Journal) {
	j.Caller, j.AskedBy = switchlog.CallerAutomatic, m.ro.By
	if m.ro.By != nil {
		j.Caller = switchlog.CallerUpdate
	}
	if j.Result == nil {
		self := switchlog.Self(proc.System())
		j.Driver = &self
	}
	if m.ro.First != "" && j.Canary == nil {
		ok := m.ro.Stage != rollout.Back
		j.Canary = &switchlog.Canary{Folder: m.ro.First, OK: ok, ClaudeOK: &ok, Reason: m.ro.Reason}
	}
}

// recordLacks ends the record of a rollout that ended before any service was switched,
// since the version lacks what the settings have come to need.
func (m *Part) recordLacks(version string) {
	if m.rec == nil || m.rec.Result != nil {
		return
	}
	j := m.rec.Clone()
	j.End(switchlog.OutcomeFailed, reasonCapability, m.lacks(version), m.c.Now())
	if m.putRecord(j) {
		m.noteRecord(switchlog.NoteEnd(m.c.Layout(), m.c.Clock(), j), noLine)
	}
}

// putRecord has the record be j, and writes it where the journal holds it: not once a
// switch of nestbox has taken its place. It says whether it was written.
func (m *Part) putRecord(j *switchlog.Journal) bool {
	first := m.rec == nil
	m.rec = j
	path := m.c.Layout().SwitchJournal()
	if !first {
		if now, err := switchlog.Read(path); err != nil || now == nil || now.ID != j.ID {
			return false
		}
	}
	if err := switchlog.Write(path, j); err != nil {
		m.noteRecord(err, "how far a switch of Claude Code is could not be written into the journal; it is tried again")
		m.c.At(m.c.Now().Add(recordAgain), core.Act, "claude.journal", func() {
			if m.rec == j {
				m.putRecord(j)
			}
		})
		return false
	}
	m.c.Services().ReadSwitch()
	return true
}

// recordAgain is how long after a record could not be written that is tried again.
const recordAgain = time.Minute

// recordBack follows the journal: an update of nestbox that ended before it had begun
// puts back what stood there before it, which may be behind by now.
func (m *Part) recordBack() {
	if j := m.c.Facts().Switch(); m.rec != nil && j != nil && j.ID == m.rec.ID && !same(j, m.rec) {
		m.putRecord(m.rec)
	}
}

// resumeRecord takes up, at the warden's start, the record that a warden before has left
// in the journal. One whose rollout is over by the rows gets its end.
func (m *Part) resumeRecord() {
	m.rec = nil
	j, err := switchlog.Read(m.c.Layout().SwitchJournal())
	if err != nil || j == nil || j.Kind != switchlog.KindClaude {
		return // whoever may set an unreadable one aside says so
	}
	m.rec = j
	if m.ro.Over() || m.ro.ID != j.ID {
		if j.Result != nil {
			return
		}
		j = j.Clone()
		if l := m.last; l != nil && l.ID == j.ID {
			j.End(l.Outcome, l.Code, l.Detail, l.At)
		} else {
			j.End(switchlog.OutcomeFailed, switchlog.CodeCutOff, "", m.c.Now())
		}
		m.putRecord(j)
		return
	}
	m.record()
}

func (m *Part) noteRecord(err error, what string) {
	if err != nil {
		m.c.Log().WarnErr("claude.journal", logx.Code(err, switchlog.CodeNotRecorded), what)
	}
}

func same(a, b *switchlog.Journal) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

// Judging says whether a service was switched and is to have its verdict soon: another
// switch, which would restart it once more, waits for that.
func (m *Part) Judging() bool { return !m.ro.Over() && rollout.Judging(m.ro, m.observe()) }

// WhenJudged has then called in the loop each time no service is being judged any more.
func (m *Part) WhenJudged(then func()) { m.judged = then }

func (m *Part) tellJudged() {
	is := m.Judging()
	if m.judgedTold == is {
		return
	}
	if m.judgedTold = is; !is && m.judged != nil {
		m.c.At(m.c.Now(), core.Act, "claude.judged", m.judged)
	}
}

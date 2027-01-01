package claudeway

import (
	"context"
	"errors"

	"nestbox/internal/claudecheck"
	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/question"
	"nestbox/internal/core/reach"
	"nestbox/internal/core/records"
)

// errNoHook: the hook that waited in the session is gone.
var errNoHook = errors.New("no hook waits in the session any more")

// Begin gives a line of nestbox's to a session, by the hook that waits there or by its socket.
func (m *Module) Begin(b reach.Begin, done func(error)) bool {
	s := m.record(b.Session)
	if !b.First && !m.try(m.version(s), b) {
		return false
	}
	var text string
	switch b.Kind {
	case reach.Question:
		text = question.Line(b.Messages, b.ID)
	case reach.Notice:
		text = question.NoticeLine(b.ID)
	default:
		text = question.DeliveryLine(b.Messages, b.ID)
	}
	wake := func() error {
		if !m.waiters.Wake(b.Session, question.ForWake(text)) {
			return errNoHook
		}
		return nil
	}
	if b.First && b.Unseen { // it is idle: it had no turn yet
		done(wake())
		return true
	}
	core.Go(m.c, "claudeway.line", coredecl.DeliveryAckWait, s.LocalID, func(ctx context.Context, id string) (struct{}, error) {
		atWork := b.Kind == reach.Delivery && !b.First
		if b.Unseen {
			return struct{}{}, m.host.Ready(id, atWork)
		}
		return struct{}{}, m.host.Write(ctx, id, text, atWork)
	}, func(_ struct{}, err error) {
		if err == nil && b.Unseen {
			err = wake()
		}
		done(err)
	})
	return true
}

// try takes the one try a day of what the version counts as without; false where it was
// taken already.
func (m *Module) try(version string, b reach.Begin) bool {
	names := []string{capLine}
	if b.Unseen {
		names[0] = capWake
	}
	if b.Kind == reach.Question {
		names = append(names, capQuestion)
	}
	for _, name := range names {
		if f, _ := records.Capability(m.c, version, name); f.Result == claudecheck.No && f.Try != nil && !f.Try() {
			return false
		}
	}
	return true
}

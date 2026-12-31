package requests

import (
	"slices"
	"time"

	"nestbox/internal/core/installed"
	"nestbox/internal/extform"
	"nestbox/internal/logx"
	"nestbox/internal/manifest"
	"nestbox/internal/manifest/envelope"
	"nestbox/internal/proc"
)

// asksItself says whether the extension has entries whose items its own program asks for,
// and can be given them now.
func asksItself(x *extform.Installed) bool {
	return x != nil && x.Problem == "" && x.Manifest != nil && x.Manifest.Interface > 1 && x.Manifest.Messages != nil && !x.HasChannel() &&
		slices.ContainsFunc(x.Manifest.Messages.Subscribe, func(t manifest.Take) bool { return len(t.Run) == 0 })
}

// noPoll is why the extension is given nothing that it asks for.
func noPoll(x *extform.Installed) envelope.Answer {
	why := "no entry of its messages.subscribe is without a run"
	switch {
	case x.Problem != "":
		return envelope.Answer{Error: envelope.Refuse(envelope.NotAllowed, "%s cannot be used now: %s", x.Name, x.Problem)}
	case x.Manifest.Messages == nil:
		why = "its manifest has no messages"
	case x.HasChannel():
		why = "the channel of its background service takes its items"
	}
	return envelope.Answer{Error: envelope.Refuse(envelope.NotAllowed, "%s has nothing to ask for: %s", x.Name, why)}
}

// poll answers with the items that wait for the extension, or once there are some.
func (s *Service) poll(name string, a *envelope.Poll, began time.Time, gone func() bool, answer func(envelope.Answer)) {
	asks := installed.Poll{Limit: 1, Began: began, Gone: gone}
	if a.Limit != nil {
		asks.Limit = *a.Limit
	}
	if a.Wait != nil {
		asks.Wait = time.Duration(*a.Wait)
	}
	s.x.Polled(name, asks, func(items []envelope.Envelope, err error) {
		if err != nil {
			s.c.Log().WarnErr("extensions.poll", logx.Code(err, "db_read"), "what an extension asks for could not be read", "extension", name)
			answer(envelope.Answer{Error: envelope.Refuse(envelope.Internal, "what waits for %s could not be read", name)})
			return
		}
		answer(envelope.Answer{Of: &envelope.Polled{Items: append([]envelope.Envelope{}, items...)}})
	})
}

// goneOf says whether the process pid, which is there now, has ended; nil where nothing can
// be said of it.
func goneOf(pid int) func() bool {
	was, err := proc.System().Get(pid)
	if err != nil || was.Ended {
		return nil
	}
	return func() bool {
		now, err := proc.System().Get(pid)
		return err != nil || now.Ended || !proc.SameStart(now.Start, was.Start)
	}
}

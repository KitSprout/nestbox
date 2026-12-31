package handover

import (
	"context"
	"time"

	"nestbox/internal/extform"
	"nestbox/internal/inbox/messaging"
	"nestbox/internal/inbox/outgoing"
	"nestbox/internal/inbox/plan"
	"nestbox/internal/logx"
	"nestbox/internal/manifest"
)

// Task is an item for an extension, as it is handed over.
type Task struct {
	ID, Extension string
	State         string // the message's
	Item          outgoing.Item
}

func (t Task) at() plan.Item { return plan.Item{Extension: t.Extension, Message: t.ID} }

// entry is what the extension runs for the item.
func (t Task) entry(m *manifest.Manifest) (run []string, limit time.Duration, refused string) {
	if is := t.Item.Thing(m.Interface); m.Messages != nil && is.Kind != "" {
		if take, ok := manifest.TakeFor(m.Messages.Subscribe, is); ok {
			return take.Run, take.Limit(), ""
		}
	}
	return nil, 0, messaging.NoLongerTaken
}

// Runner hands one item to its extension's program. It runs in a worker.
type Runner func(ctx context.Context, t Task, environ []string) extform.Outcome

// Check says whether the extension can be run for an item now. It runs in a worker.
type Check func(t Task, environ []string) bool

// Hand hands something to an extension once, its program run with environ.
type Hand func(ctx context.Context, h extform.Handing, environ []string) extform.Outcome

func (t Task) handing() extform.Handing {
	return extform.Handing{Extension: t.Extension, Needs: manifest.MessagesCapability.Name, Entry: t.entry, Form: t.Item.Input, Item: t.Item.Variables}
}

// Programs is the Runner that starts the extensions' programs.
func Programs(hand Hand, log *logx.Logger) Runner {
	return func(ctx context.Context, t Task, environ []string) extform.Outcome {
		h := t.handing()
		h.Log = log
		return hand(ctx, h, environ)
	}
}

// Checks is the Check of the extensions' files.
func Checks(ready func(h extform.Handing, environ []string) bool) Check {
	return func(t Task, environ []string) bool { return ready(t.handing(), environ) }
}

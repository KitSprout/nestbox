package outgoing

import (
	"fmt"
	"slices"
	"time"

	"nestbox/internal/core/installed"
	"nestbox/internal/extform"
	"nestbox/internal/inbox/form"
	"nestbox/internal/inbox/messaging"
	"nestbox/internal/inbox/parties"
	"nestbox/internal/inbox/stored"
	"nestbox/internal/inbox/tables"
	"nestbox/internal/logx"
	"nestbox/internal/manifest"
	"nestbox/internal/store"
)

// wordsMax is how many characters of a message stand in the text of an item that tells of
// it, which the user sees in the list.
const wordsMax = 60

// about is the item that tells the extension what became of its message r, for the inbox.
func about(now time.Time, r stored.Record, extension string, e form.Ended, how string) stored.Record {
	whose := "to " + form.ToText(r.Message)
	if r.Source.Type == parties.SourcePerson {
		whose = "from " + form.FromText(r.Message)
	}
	it := stored.Record{Message: form.Message{Schema: 1, ID: "msg-" + logx.NewCID(now), Kind: manifest.TakesState, Source: form.Source{Type: parties.SourceNestbox},
		Target: form.Target{Type: parties.TargetExtension, Address: extform.Address(extension)}, CreatedAt: now, ReplyTo: r.ID, Ended: &e, Organization: r.Organization,
		Body:      fmt.Sprintf("The message %s %s: %s", whose, how, form.FirstWords(r.Body, wordsMax)),
		ExpiresAt: LastDay(nil, now)}}
	it.State, it.StateChangedAt, it.UnreadSince = form.StateUnread, now, now
	it.Step(form.Step{At: now, What: form.StepWritten, By: "nestbox", State: form.StateUnread})
	return it
}

// asks is the extension of the name, where it is told of its messages by the contract's
// second interface; known is false while nothing can be said of it, so that it is told
// later.
func asks(x installed.Known, name string) (s extform.Sending, told, known bool) {
	if x.Gone(name) {
		return s, false, true
	}
	s, known = x.Sending(name)
	known = known && s.Interface <= manifest.Interface
	return s, known && s.Interface > 1, known
}

// Untold are the messages of extensions that wait, and those that ended since they were told
// of last: a few, whatever the inbox holds.
const Untold = `m.id IN (SELECT msg_id FROM inbox_history WHERE state = 'unread'
	UNION SELECT msg_id FROM inbox_history WHERE told != state) AND m.source_type IN (?, ?)`

// Any says whether there may be something to tell: an extension's message is among those
// that wait, or one ended since. It is asked at every plan, and costs next to nothing.
func Any(tx *store.Tx, waiting map[string]stored.Record) (any bool, err error) {
	for _, r := range waiting {
		if Writer(r) != "" {
			return true, nil
		}
	}
	err = tx.QueryRow(`SELECT EXISTS (SELECT 1 FROM inbox_history WHERE told != state)`).Scan(&any)
	return any, err
}

// Tell writes for each extension what is new of the messages that it sent or brought in, and
// gives how many items that made. The state that it was told of last is kept with the
// message, also where the extension does not ask for it: one that asks later is told of what
// changes from then on, and a restart tells nothing twice. shown is a message as the lists
// show it now; false for one of which nothing can be said for the moment.
func Tell(tx *store.Tx, now time.Time, x installed.Known, shown func(stored.Record) (stored.Record, bool)) (written int, err error) {
	list, err := stored.Query(tx, Untold, parties.SourceExtension, parties.SourcePerson)
	if err != nil {
		return 0, err
	}
	for _, r := range list {
		is, ok := shown(r)
		if !ok {
			continue
		}
		state, e := is.State, form.Ended{State: is.State, SourceMsgID: r.SourceMsgID}
		how := "is " + state
		if u := is.Unclaimed; u != nil {
			e.State, e.Reason = manifest.StateUnclaimed, u.Reason
			state, how = e.State+" "+e.Reason, "is unclaimed, "+messaging.Reasons[u.Reason].Word
		}
		if state == r.Told || r.Told == "" && state == form.StateUnread { // which its sender knows
			continue
		}
		s, told, known := asks(x, Writer(r))
		if !known {
			continue
		}
		if told && takes(s, e.State) {
			if err := stored.Insert(tx, about(now, r, Writer(r), e, how)); err != nil {
				return written, err
			}
			written++
		}
		if err := tables.SetToldState(tx, r.ID, state); err != nil {
			return written, err
		}
	}
	return written, nil
}

func takes(s extform.Sending, state string) bool {
	_, ok := manifest.TakeFor(s.Subscribe, manifest.Thing{Kind: manifest.TakesState, State: state})
	return ok && slices.Contains(manifest.MessageStates, state)
}

// Deleted tells the extension that its message, which the user deleted, is gone.
func Deleted(tx *store.Tx, now time.Time, x installed.Known, r stored.Record) error {
	s, told, _ := asks(x, Writer(r))
	if Writer(r) == "" || !told {
		return HandBack(tx, now, x, r, manifest.StateDeleted)
	}
	if !takes(s, manifest.StateDeleted) {
		return nil
	}
	return stored.Insert(tx, about(now, r, Writer(r), form.Ended{State: manifest.StateDeleted, SourceMsgID: r.SourceMsgID}, "is deleted"))
}

// ByItself notes the state of a message as told where the extension that brought it to that
// state is the one that wrote it.
func ByItself(tx *store.Tx, r stored.Record, extension string) error {
	if extension == "" || Writer(r) != extension {
		return nil
	}
	return tables.SetToldState(tx, r.ID, r.State)
}

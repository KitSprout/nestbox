package core

// NotifyEventAcknowledged is sent, with an EventAcknowledged, once someone
// has marked an open event handled, so the module that emitted it can act
// on the acknowledgement at once.
const NotifyEventAcknowledged = "event_acknowledged"

// EventAcknowledged is the data of NotifyEventAcknowledged.
type EventAcknowledged struct {
	ID     int64
	Code   string
	Folder string
	Key    string
}

// NotifyEventsListed is sent, with its id, once a session of a service was given a list of
// the events, by its tool or by a command that it runs.
const NotifyEventsListed = "events_listed"

// NotifyEventOpened is sent, without data, once an event that needs the user was recorded,
// also where the same matter was open already.
const NotifyEventOpened = "event_opened"

// NotifyEventsDue is sent, without data, once an event that opened, or whose cause has cleared,
// is recorded: there is something of it to hand out (events.Store.Due).
const NotifyEventsDue = "events_due"

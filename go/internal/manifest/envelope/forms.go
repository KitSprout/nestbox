package envelope

import "encoding/json"

// The forms of the envelopes. The tags of a field are what the reader holds it
// to and what the documents say of it (decl.ProtocolType).

// Hello opens a channel. The extension's own has none of these.
type Hello struct {
	Nestbox string  `json:"nestbox,omitempty" doc:"from Nestbox, which always has it: its version"`
	Host    *Host   `json:"host,omitempty" doc:"from Nestbox, which always has it: the computer"`
	Window  int     `json:"window,omitempty" doc:"from Nestbox, which always has it: how many items the extension may have at once" min:"1"`
	Config  *Config `json:"config,omitempty" doc:"from Nestbox, which always has it: what the user chose for the extension, as the request config gives it"`
}

// Host is the computer.
type Host struct {
	Name string `json:"name" doc:"its name, the first part of a folder's address" need:"yes"`
}

// Config is what the user chose for an extension and what nestbox keeps of it.
type Config struct {
	Name    string              `json:"name" doc:"the name it is installed under" need:"yes"`
	Version string              `json:"version" doc:"its version" need:"yes"`
	Choices Choices             `json:"choices" doc:"what the user chose; a part the manifest does not ask for is left out" need:"yes"`
	Targets map[string][]Target `json:"targets,omitempty" doc:"the targets it last registered, by their scheme"`
	Skipped []string            `json:"skipped,omitempty" doc:"the capabilities that the manifest names in optional and this Nestbox does not have"`
}

// Choices are the user's choices for an extension, but for which sessions may run
// its actions.
type Choices struct {
	Settings map[string]json.RawMessage `json:"settings,omitempty" doc:"by key, the value of each setting that has one; of a secret one {\"set\": true} or {\"set\": false}, its value being in the file that NESTBOX_EXT_SECRET_<KEY> names"`
	Messages *MessageChoices            `json:"messages,omitempty" doc:"for messages"`
	Service  OrNull[Switch]             `json:"service,omitzero" doc:"for a background service; null while the user has not been asked about it"`
	Health   *HealthChoice              `json:"health,omitempty" doc:"for a health check"`
	Fetch    *FetchChoice               `json:"fetch,omitempty" doc:"for a program that looks for messages"`
	Report   *ReportChoice              `json:"report,omitempty" doc:"for the report of the computer"`
}

// MessageChoices are the choices for an extension's messages.
type MessageChoices struct {
	Folders  []string           `json:"folders,omitempty" doc:"the folders it may send to"`
	Deliver  map[string]Deliver `json:"deliver,omitempty" doc:"how its messages come into a folder's conversations, by the folder's name; under \"\" for its messages of no folder"`
	Handling string             `json:"handling,omitempty" doc:"how a session takes them" one:"data task request"`
	Task     string             `json:"task,omitempty" doc:"with task: the user's words for it"`
	Senders  *Senders           `json:"senders,omitempty" doc:"whose sessions may send it messages"`
	Events   map[string]bool    `json:"events,omitempty" doc:"by event code, whether it is given the event"`
}

// Deliver is how messages come in.
type Deliver struct {
	Way     string  `json:"way" doc:"manual, next_turn, automatic, scheduled or ask_first" need:"yes"`
	Timing  *Timing `json:"timing,omitempty" doc:"when, for scheduled"`
	Session string  `json:"session,omitempty" doc:"the session they come into, where the user named one: its address, new for a new session, or docs/new for a new one in that folder"`
}

// Timing is a schedule.
type Timing struct {
	At      json.RawMessage `json:"at,omitempty" doc:"a time of day as \"09:00\", or a list of them, in the computer's time zone"`
	Days    []string        `json:"days,omitempty" doc:"with at: only on these days, of mon, tue, wed, thu, fri, sat and sun"`
	Every   *Duration       `json:"every,omitempty" doc:"an interval"`
	CatchUp *bool           `json:"catch_up,omitempty" doc:"whether one that was missed is made up for once; true without it"`
}

// Senders are the folders whose sessions may do something.
type Senders struct {
	All     bool     `json:"all" doc:"whether those of every folder may" need:"yes"`
	Folders []string `json:"folders,omitempty" doc:"else the folders whose sessions may"`
}

// Switch is on or off.
type Switch struct {
	On bool `json:"on" doc:"whether it is on" need:"yes"`
}

// HealthChoice is when the health check is run.
type HealthChoice struct {
	Every string `json:"every" doc:"look, when somebody looks at the extension, or an interval as 10m" need:"yes"`
}

// FetchChoice is when the extension looks for messages.
type FetchChoice struct {
	On     bool     `json:"on" doc:"whether it does" need:"yes"`
	Timing Interval `json:"timing" doc:"when" need:"yes"`
}

// Interval is a schedule that has an interval alone.
type Interval struct {
	Every Duration `json:"every" doc:"the interval" need:"yes"`
}

// ReportChoice is how often the extension gets the report.
type ReportChoice struct {
	On    bool   `json:"on" doc:"whether it does" need:"yes"`
	Every string `json:"every,omitempty" doc:"live, with each reading of the usage, or an interval as 1h"`
}

// Item is something for the extension.
type Item struct {
	Kind        string   `json:"kind" doc:"the kind of item" need:"yes"`
	CreatedAt   Time     `json:"created_at" doc:"when it was written" need:"yes"`
	Title       string   `json:"title,omitempty" doc:"the title that its sender gave it" line:"yes"`
	Text        string   `json:"text,omitempty" doc:"its text; of an event a sentence that stands on its own"`
	From        string   `json:"from,omitempty" doc:"who wrote it: a session's address as studio/web/1, or a folder's as studio/web. Left out for a message to a target and for a reply to a target's"`
	FromTitle   string   `json:"from_title,omitempty" doc:"the title of the session that wrote it"`
	To          string   `json:"to,omitempty" doc:"whom it is for: extension:<name>, or a target of its own as person:amy, or host:studio-2/docs with a folder"`
	Labels      []string `json:"labels,omitempty" doc:"its labels"`
	ExpiresAt   *Time    `json:"expires_at,omitempty" doc:"until when it is handed over; without it for 7 days"`
	ReplyTo     string   `json:"reply_to,omitempty" doc:"the message that it answers, or whose state it tells"`
	SourceMsgID string   `json:"source_msg_id,omitempty" doc:"the id that the extension gave that message"`
	State       string   `json:"state,omitempty" doc:"the new state of that message"`
	Reason      string   `json:"reason,omitempty" doc:"with unclaimed, why: needs_session, session_gone, open_failed, maybe_received, broken_off, put_off or waiting; take one that you do not know as unknown"`
	Event       *Event   `json:"event,omitempty" doc:"the event"`
}

// Event is an event of nestbox.
type Event struct {
	ID        string `json:"id" doc:"its id, the same at its opening and its end" need:"yes"`
	Code      string `json:"code" doc:"its event code" need:"yes"`
	Folder    string `json:"folder,omitempty" doc:"the folder it is about; left out for one of the computer"`
	State     string `json:"state" doc:"whether this item tells of its opening or of its end" need:"yes" one:"open closed"`
	CreatedAt Time   `json:"created_at" doc:"when it opened" need:"yes"`
	ClosedAt  *Time  `json:"closed_at,omitempty" doc:"when it ended"`
}

// Notice tells the extension something that asks for no answer.
type Notice struct {
	What   string  `json:"what" doc:"config_changed: the user's choices, or what Nestbox keeps for the extension, changed; stopping: the program is about to be stopped. Ignore one that you do not know" need:"yes"`
	Config *Config `json:"config,omitempty" doc:"with config_changed: the new one"`
}

// Ack says what became of an item or a report, whose id it carries.
type Ack struct {
	Outcome string `json:"outcome" doc:"done: it was taken; later: not now, hand it over again; failed: it cannot be done" need:"yes" one:"done later failed"`
	Reason  string `json:"reason,omitempty" doc:"why not, for the user: one line, cut at 300 characters"`
}

// Health says whether the extension works.
type Health struct {
	State   string `json:"state" doc:"whether it works" need:"yes" one:"ok problem"`
	Message string `json:"message" doc:"how it stands, in one line" need:"yes" line:"yes"`
}

// Page says where the extension's page is.
type Page struct {
	URL string `json:"url" doc:"its address" need:"yes" line:"yes"`
}

// Send writes a message into the inbox.
type Send struct {
	Title       string   `json:"title,omitempty" doc:"a few words by which the user knows it again, one line of at most 100 characters; any other is refused with size"`
	Text        string   `json:"text" doc:"the message" need:"yes"`
	To          string   `json:"to,omitempty" doc:"where it belongs: a folder that the user chose, by its short name, entry, or the address or the id of a session there. Without it and reply_to the message stays in the inbox and belongs to no folder"`
	ReplyTo     string   `json:"reply_to,omitempty" doc:"the message it answers; to is then left out, and the answer goes where that one came from"`
	SourceMsgID string   `json:"source_msg_id,omitempty" doc:"an id of the extension's own, one line of at most 1000 characters; a second send with the same one is taken once"`
	Labels      []string `json:"labels,omitempty" doc:"labels, by which the user can have messages come in differently; at most 50, each of at most 300 characters"`
	ExpiresAt   *Moment  `json:"expires_at,omitempty" doc:"the end of its validity; without it the message does not expire"`
	Handling    string   `json:"handling,omitempty" doc:"data: this one message is information only, whatever the user chose" one:"data"`
	From        string   `json:"from,omitempty" doc:"an inbox extension's only: whose message it brings in, a target's address as person:amy, registered or not"`
	Sender      *Sender  `json:"sender,omitempty" doc:"an inbox extension's only: more about who wrote it, each cut at 300 characters"`
	Group       string   `json:"group,omitempty" doc:"an inbox extension's only: the group it was sent to, where it was sent to one, a name of one line of at most 300 characters"`
}

// Sender is who wrote a message elsewhere.
type Sender struct {
	Title     string `json:"title,omitempty" doc:"the name as people read it" line:"yes"`
	AccountID string `json:"account_id,omitempty" doc:"the account's id on the other side" line:"yes"`
	Mail      string `json:"mail,omitempty" doc:"the e-mail address" line:"yes"`
	Device    string `json:"device,omitempty" doc:"the device it was written on" line:"yes"`
	Host      string `json:"host,omitempty" doc:"the computer it was written on" line:"yes"`
	SentAt    *Time  `json:"sent_at,omitempty" doc:"when it was sent there"`
}

// Next is the step planned for a message.
type Next struct {
	Action string `json:"action" doc:"next_turn, automatic, scheduled, ask, new_session, expires, retry, queued, other_account, needs_restart, your_answer, when_open, kept_out or manual; take one that you do not know as unknown" need:"yes"`
	At     *Time  `json:"at,omitempty" doc:"when, where a time is known"`
}

// Sent answers send.
type Sent struct {
	MessageID string `json:"message_id" doc:"the message's id" need:"yes"`
	Delivery  string `json:"delivery" doc:"subscribed: it comes into a session, or a session is told of it; waits: it waits in the inbox and comes in only when the user asks for it" need:"yes" one:"subscribed waits"`
	Next      *Next  `json:"next,omitempty" doc:"what Nestbox does next with it; left out for one that is unclaimed for another reason than waiting"`
	Duplicate bool   `json:"duplicate" doc:"whether another request had brought the same source_msg_id before; nothing was written then" need:"yes"`
}

// Targets registers the targets of one scheme, all of them.
type Targets struct {
	Scheme  string       `json:"scheme" doc:"one of the manifest's inbox.schemes" need:"yes"`
	Targets List[Target] `json:"targets" doc:"every target of the scheme; the list replaces the one before, and an empty one takes all of them out" need:"yes"`
}

// Target is whom or what a session can write to.
type Target struct {
	Name    string   `json:"name" doc:"its name in the address <scheme>:<name>: letters and digits of any script, ., _ and -, at most 64 characters" need:"yes"`
	Title   string   `json:"title,omitempty" doc:"its name as people read it, one line" line:"yes"`
	Folders []string `json:"folders,omitempty" doc:"its folders, for a scheme whose targets have folders"`
}

// Registered answers targets.
type Registered struct {
	LeftOut []LeftOut `json:"left_out,omitempty" doc:"the targets that were not registered; the others were"`
}

// LeftOut is a target that was not registered.
type LeftOut struct {
	Name   string `json:"name" doc:"its name" need:"yes"`
	Reason string `json:"reason" doc:"why, in words" need:"yes"`
}

// Progress says how far a message for a target has come on the other side.
type Progress struct {
	MessageID string `json:"message_id" doc:"the message, by the id of its item" need:"yes"`
	State     string `json:"state" doc:"how far it has come; in any order, the last one counts, and until the first it is held" need:"yes" one:"held delivered unclaimed read answered failed"`
	Note      string `json:"note,omitempty" doc:"more for the sender: one line, cut at 300 characters"`
}

// None is the form of a request without fields.
type None struct{}

// Poll asks for the items of an extension with neither a run nor a channel for
// them.
type Poll struct {
	Wait  *Duration `json:"wait,omitempty" doc:"how long to wait for an item when there is none, at most 2 minutes; without it not at all"`
	Limit *int      `json:"limit,omitempty" doc:"how many items at most, 1 without it and 32 at the most" min:"1"`
}

// Polled answers poll.
type Polled struct {
	Items List[Envelope] `json:"items" doc:"the items, each a whole envelope of the type item, in order; empty when there is none" need:"yes"`
}

// StatusOf asks how a message of the extension stands, by one of the two.
type StatusOf struct {
	MessageID   string `json:"message_id,omitempty" doc:"the message, by its id"`
	SourceMsgID string `json:"source_msg_id,omitempty" doc:"or by the id that the extension gave it; one of the two is given"`
}

// Status answers status_of.
type Status struct {
	MessageID      string `json:"message_id" doc:"the message's id" need:"yes"`
	SourceMsgID    string `json:"source_msg_id,omitempty" doc:"the id that the extension gave it"`
	State          string `json:"state" doc:"its state" need:"yes" one:"unread unclaimed read expired failed"`
	StateChangedAt Time   `json:"state_changed_at" doc:"since when" need:"yes"`
	Reason         string `json:"reason,omitempty" doc:"with unclaimed, why, as in an item of the kind state"`
	Next           *Next  `json:"next,omitempty" doc:"what Nestbox does next with it; left out for one that is unclaimed for another reason than waiting, and for one that has ended"`
	ReplyID        string `json:"reply_id,omitempty" doc:"the answer to it, where it was answered"`
}

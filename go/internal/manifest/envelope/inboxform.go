package envelope

// The inbox's operations, on the messages the extension is the receiver of. They
// are the session tools of the same names; the message that a tool calls id is
// message_id here, since id is the envelope's own.

// InboxList asks for the messages.
type InboxList struct {
	State string `json:"state,omitempty" doc:"only those in this state; without it the unread and the failed ones" one:"unread read answered expired failed"`
	From  string `json:"from,omitempty" doc:"only those of this sender, a folder's short name or a session's address"`
	All   bool   `json:"all,omitempty" doc:"the ended ones too"`
	Since *Ago   `json:"since,omitempty" doc:"only those from then on"`
	Until *Ago   `json:"until,omitempty" doc:"only those up to then"`
	Limit *int   `json:"limit,omitempty" doc:"how many at most, the newest; 0 for all" min:"0"`
}

// InboxListed answers inbox_list.
type InboxListed struct {
	Total     int       `json:"total" doc:"how many match, those left out included" need:"yes"`
	Truncated bool      `json:"truncated" doc:"whether some were left out at the limit" need:"yes"`
	Rows      List[Row] `json:"rows" doc:"the messages" need:"yes"`
}

// About is what a message has beside its text.
type About struct {
	ID             string   `json:"id" doc:"its id, which the requests take as message_id" need:"yes"`
	Kind           string   `json:"kind" doc:"its kind, as an item's" need:"yes"`
	State          string   `json:"state" doc:"unread, read, answered, expired or failed" need:"yes"`
	StateChangedAt Time     `json:"state_changed_at" doc:"since when" need:"yes"`
	CreatedAt      Time     `json:"created_at" doc:"when it was written" need:"yes"`
	From           string   `json:"from,omitempty" doc:"who wrote it, as in an item; left out for a message to a target"`
	FromTitle      string   `json:"from_title,omitempty" doc:"the title of the session that wrote it"`
	Title          string   `json:"title,omitempty" doc:"the title that its sender gave it" line:"yes"`
	To             string   `json:"to,omitempty" doc:"whom it is for: extension:<name>, or a target of its own"`
	Labels         []string `json:"labels,omitempty" doc:"its labels"`
	ExpiresAt      *Time    `json:"expires_at,omitempty" doc:"the end of its validity"`
	ReplyTo        string   `json:"reply_to,omitempty" doc:"the message that it answers"`
	SourceMsgID    string   `json:"source_msg_id,omitempty" doc:"the id that the extension gave that message"`
	Next           *Next    `json:"next,omitempty" doc:"what Nestbox does next with it"`
}

// Row is a message in a list.
type Row struct {
	About
	Excerpt string `json:"excerpt,omitempty" doc:"the beginning of its text"`
}

// Message is a whole message.
type Message struct {
	About
	Text    string        `json:"text,omitempty" doc:"its whole text"`
	Event   *Event        `json:"event,omitempty" doc:"of one of the kind event: the event"`
	Replies List[ReplyID] `json:"replies" doc:"the answers to it" need:"yes"`
}

// ReplyID names an answer.
type ReplyID struct {
	ID string `json:"id" doc:"the answer's id" need:"yes"`
}

// InboxOne asks for one message: to read it, or to claim it.
type InboxOne struct {
	MessageID string `json:"message_id" doc:"the message, by its id" need:"yes"`
}

// InboxMessage answers inbox_read and inbox_claim.
type InboxMessage struct {
	Message Message `json:"message" doc:"the message, whole" need:"yes"`
}

// InboxMark sets a message's state.
type InboxMark struct {
	MessageID string `json:"message_id" doc:"the message, by its id" need:"yes"`
	State     string `json:"state" doc:"read: it is not handed over; unread: it is handed over again" need:"yes" one:"read unread"`
}

// InboxMarked answers inbox_mark.
type InboxMarked struct {
	MessageID string `json:"message_id" doc:"the message" need:"yes"`
	State     string `json:"state" doc:"its state now" need:"yes"`
}

// InboxReassign gives a message to another receiver.
type InboxReassign struct {
	MessageID string `json:"message_id" doc:"the message, by its id" need:"yes"`
	To        string `json:"to" doc:"the new receiver, one that the extension may send to" need:"yes"`
}

// InboxReply answers a message.
type InboxReply struct {
	MessageID string `json:"message_id" doc:"the message it answers, by its id" need:"yes"`
	Title     string `json:"title,omitempty" doc:"as in send"`
	Text      string `json:"text" doc:"the answer" need:"yes"`
}

// InboxSent answers inbox_reassign and inbox_reply.
type InboxSent struct {
	MessageID string `json:"message_id" doc:"the message reassigned, or the answer written" need:"yes"`
	Delivery  string `json:"delivery" doc:"as in the answer to send" need:"yes" one:"subscribed waits"`
	Next      *Next  `json:"next,omitempty" doc:"as in the answer to send"`
}

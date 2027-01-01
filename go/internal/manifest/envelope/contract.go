package envelope

import (
	"nestbox/internal/decl"
	"nestbox/internal/manifest"
)

const typeAnswer = "answer"

// The types of envelope. What asks something of nestbox is a request, answered by
// an answer that has error and the fields of the request's Answer.
var (
	TypeHello = decl.ProtocolType{Name: "hello", From: decl.ByBoth, AnsweredBy: "hello", Form: Hello{},
		Doc: "It opens a service's channel: Nestbox writes it first, and the program answers with one of its own that has the same id."}
	TypeItem = decl.ProtocolType{Name: "item", From: decl.ByNestbox, AnsweredBy: "ack", Form: Item{},
		Doc: "Something for the extension, such as a message; its id is the same each time it is handed over."}
	TypeReport = decl.ProtocolType{Name: "report", From: decl.ByNestbox, AnsweredBy: "ack", Form: Report{},
		Doc: "The report of the computer."}
	TypeNotice = decl.ProtocolType{Name: "notice", From: decl.ByNestbox, Form: Notice{},
		Doc: "Something the extension is told, which it does not answer."}
	TypeAnswer = decl.ProtocolType{Name: typeAnswer, From: decl.ByNestbox, Form: struct {
		Error *Error `json:"error" doc:"null when the request was done, else why it was not" need:"yes"`
	}{},
		Doc: "The answer to a request, with the request's id and, beside error, the fields that the request names; to a line that is no envelope, without an id."}
	TypeAck = decl.ProtocolType{Name: "ack", From: decl.ByExtension, Form: Ack{},
		Doc: "What became of an item or a report, with its id; on the command line it is answered by an answer."}
	TypeHealth = decl.ProtocolType{Name: "health", From: decl.ByExtension, Form: Health{},
		Doc: "How the extension stands, written on a channel whenever that changes."}
	TypePage = decl.ProtocolType{Name: "page", From: decl.ByExtension, Form: Page{},
		Doc: "Where the extension's page is, written on a channel; the last one counts."}

	TypeSend = decl.ProtocolType{Name: "send", From: decl.ByExtension, AnsweredBy: typeAnswer, Form: Send{}, Answer: Sent{},
		Doc: "It writes a message into the inbox."}
	TypeTargets = decl.ProtocolType{Name: "targets", From: decl.ByExtension, AnsweredBy: typeAnswer, Form: Targets{}, Answer: Registered{},
		Doc: "It registers whom or what sessions can write to through the extension."}
	TypeProgress = decl.ProtocolType{Name: "progress", From: decl.ByExtension, AnsweredBy: typeAnswer, Form: Progress{},
		Doc: "It says how far a message for a target has come."}
	TypeConfig = decl.ProtocolType{Name: "config", From: decl.ByExtension, AnsweredBy: typeAnswer, Form: None{}, Answer: Config{},
		Doc: "It asks what the user chose for the extension."}
	TypePoll = decl.ProtocolType{Name: "poll", From: decl.ByExtension, AnsweredBy: typeAnswer, Form: Poll{}, Answer: Polled{},
		Doc: "It asks for the items of the entries that have no program and no channel; each is acknowledged with an ack."}
	TypeStatusOf = decl.ProtocolType{Name: "status_of", From: decl.ByExtension, AnsweredBy: typeAnswer, Form: StatusOf{}, Answer: Status{},
		Doc: "It asks how a message stands that the extension wrote."}

	TypeInboxList = decl.ProtocolType{Name: "inbox_list", From: decl.ByExtension, AnsweredBy: typeAnswer, Form: InboxList{}, Answer: InboxListed{},
		Doc: "It lists the messages that are for the extension."}
	TypeInboxRead = decl.ProtocolType{Name: "inbox_read", From: decl.ByExtension, AnsweredBy: typeAnswer, Form: InboxOne{}, Answer: InboxMessage{},
		Doc: "It asks for one message, whole."}
	TypeInboxClaim = decl.ProtocolType{Name: "inbox_claim", From: decl.ByExtension, AnsweredBy: typeAnswer, Form: InboxOne{}, Answer: InboxMessage{},
		Doc: "It takes a message, which is then not handed over as an item, and gives it whole."}
	TypeInboxMark = decl.ProtocolType{Name: "inbox_mark", From: decl.ByExtension, AnsweredBy: typeAnswer, Form: InboxMark{}, Answer: InboxMarked{},
		Doc: "It marks a message as read or unread."}
	TypeInboxReassign = decl.ProtocolType{Name: "inbox_reassign", From: decl.ByExtension, AnsweredBy: typeAnswer, Form: InboxReassign{}, Answer: InboxSent{},
		Doc: "It gives a message to another receiver."}
	TypeInboxReply = decl.ProtocolType{Name: "inbox_reply", From: decl.ByExtension, AnsweredBy: typeAnswer, Form: InboxReply{}, Answer: InboxSent{},
		Doc: "It answers a message."}
)

// Types are all of them, in the order in which the documents tell of them.
var Types = []decl.ProtocolType{TypeHello, TypeItem, TypeReport, TypeNotice, TypeAnswer, TypeAck, TypeHealth, TypePage,
	TypeSend, TypeTargets, TypeProgress, TypeConfig, TypePoll, TypeStatusOf,
	TypeInboxList, TypeInboxRead, TypeInboxClaim, TypeInboxMark, TypeInboxReassign, TypeInboxReply}

func typeOf(name string) decl.ProtocolType {
	for _, t := range Types {
		if t.Name == name {
			return t
		}
	}
	return decl.ProtocolType{}
}

// The kinds of item.
var (
	KindMessage = decl.ItemKind{Name: manifest.TakesMessage,
		Doc:    "A message to the extension, or to a target that it registered.",
		Fields: []string{"text", "title", "from", "from_title", "to", "labels", "expires_at"}, Needs: []string{"text", "to"}}
	KindReply = decl.ItemKind{Name: manifest.TakesReply,
		Doc:    "An answer to a message that the extension wrote.",
		Fields: []string{"text", "title", "from", "from_title", "to", "labels", "expires_at", "reply_to", "source_msg_id"}, Needs: []string{"text", "to", "reply_to"}}
	KindState = decl.ItemKind{Name: manifest.TakesState,
		Doc:    "A new state of a message that the extension wrote.",
		Fields: []string{"reply_to", "source_msg_id", "state", "reason"}, Needs: []string{"reply_to", "state"}, States: manifest.MessageStates}
	KindEvent = decl.ItemKind{Name: manifest.TakesEvent,
		Doc:    "An event of Nestbox that opened or ended.",
		Fields: []string{"text", "event"}, Needs: []string{"text", "event"}}
)

// Kinds are all of them.
var Kinds = []decl.ItemKind{KindMessage, KindReply, KindState, KindEvent}

func kindOf(name string) decl.ItemKind {
	for _, k := range Kinds {
		if k.Name == name {
			return k
		}
	}
	return decl.ItemKind{}
}

// The codes of a refusal.
const (
	BadArguments     = "bad_arguments"
	UnknownOperation = "unknown_operation"
	NotAllowed       = "not_allowed"
	NotFound         = "not_found"
	TargetUnknown    = "target_unknown"
	TargetAmbiguous  = "target_ambiguous"
	TooLarge         = "size"
	TooMany          = "rate"
	Full             = "capacity"
	Internal         = "internal"
)

var (
	ErrBadArguments     = decl.ProtocolError{Name: BadArguments, Doc: "A field is missing or wrong, or the line is no envelope; the message says which and why."}
	ErrUnknownOperation = decl.ProtocolError{Name: UnknownOperation, Doc: "This Nestbox has no envelope of the type."}
	ErrNotAllowed       = decl.ProtocolError{Name: NotAllowed, Doc: "The credential is not known, the manifest lacks the capability, or the user did not allow it."}
	ErrNotFound         = decl.ProtocolError{Name: NotFound, Doc: "There is no such message, or it is not the extension's."}
	ErrTargetUnknown    = decl.ProtocolError{Name: TargetUnknown, Doc: "There is no such folder, session or target."}
	ErrTargetAmbiguous  = decl.ProtocolError{Name: TargetAmbiguous, Doc: "Two extensions registered a target of this name."}
	ErrTooLarge         = decl.ProtocolError{Name: TooLarge, Doc: "The text is larger than the computer's `messaging.max_body_kb`, or the title is no line of at most 100 characters."}
	ErrTooMany          = decl.ProtocolError{Name: TooMany, Doc: "The extension sent more messages in a minute than `messaging.rate_per_minute`.", Retry: true}
	ErrFull             = decl.ProtocolError{Name: Full, Doc: "The inbox is full.", Retry: true}
	ErrInternal         = decl.ProtocolError{Name: Internal, Doc: "Nestbox failed; its log says how.", Retry: true}
)

// Errors are all of them.
var Errors = []decl.ProtocolError{ErrBadArguments, ErrUnknownOperation, ErrNotAllowed, ErrNotFound, ErrTargetUnknown, ErrTargetAmbiguous,
	ErrTooLarge, ErrTooMany, ErrFull, ErrInternal}

func errorOf(code string) decl.ProtocolError {
	for _, e := range Errors {
		if e.Name == code {
			return e
		}
	}
	return decl.ProtocolError{}
}

// Exit is an exit code and what it says.
type Exit struct {
	Code  int
	Means string
}

// The exit codes of nestbox api, by which a script goes.
const (
	ExitTaken   = 0
	ExitUsage   = 2
	ExitRefused = 3
	ExitLater   = 7
)

// CommandExits are the exit codes of nestbox api.
var CommandExits = []Exit{
	{ExitTaken, "taken"},
	{ExitUsage, "refused with `bad_arguments` or `unknown_operation`"},
	{ExitLater, "refused with an error whose `retry` is true, or Nestbox did not answer for a minute: try again later"},
	{ExitRefused, "refused with any other error"},
}

// Exit is the exit code of nestbox api for an answer's error, nil when there is
// none.
func (e *Error) Exit() int {
	switch {
	case e == nil:
		return ExitTaken
	case e.Code == BadArguments || e.Code == UnknownOperation:
		return ExitUsage
	case e.Retry:
		return ExitLater
	}
	return ExitRefused
}

// The outcomes of an item or a report.
const (
	OutcomeDone   = "done"
	OutcomeLater  = "later"
	OutcomeFailed = "failed"
)

// What a notice tells.
const (
	NoticeConfigChanged = "config_changed"
	NoticeStopping      = "stopping"
)

// The states of an extension as it says them itself.
const (
	HealthOK      = "ok"
	HealthProblem = "problem"
)

// OutcomeOf is what the exit code of a program run for an item or a report says.
func OutcomeOf(exit int) string {
	switch exit {
	case 0:
		return OutcomeDone
	case 6, 7:
		return OutcomeLater
	}
	return OutcomeFailed
}

// ProgramExits are the exit codes of such a program.
var ProgramExits = []Exit{
	{0, "`done`"},
	{6, "`later`: it cannot reach the outside"},
	{7, "`later`: try again"},
	{1, "`failed`, as is any other code, an end by a signal, and the end of its time"},
}

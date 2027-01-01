package claudeway

import (
	"nestbox/internal/core"
	"nestbox/internal/core/reach"
	"nestbox/internal/decl"
)

const (
	// OpDelivered is the hook's report that its text reached Claude Code.
	OpDelivered = "hook_delivered"
	// OpNotice asks for what the user is shown at a text of Claude's or at the end of a turn.
	OpNotice = "hook_notice"
)

// DeliveredArgs name the hook's event and its request.
type DeliveredArgs struct {
	Event string `json:"event"`
	ID    string `json:"id,omitempty"`
}

// NoticeArgs name the hook's event and its request.
type NoticeArgs struct {
	Event string `json:"event"`
	ID    string `json:"id,omitempty"`
	// Piece says which part of a text of Claude's it is, where that comes in pieces: what
	// came in stands above the first, a notice below the last. "" is the last one, as a
	// program of before asks.
	Piece string `json:"piece,omitempty"`
}

// The pieces of a text.
const (
	First = "first"
	Only  = "only" // the first and the last one
)

// NoticeReply is what the user is shown; "" for nothing.
type NoticeReply struct {
	Text string `json:"text"`
	// Messages are those that came in and that the user was not shown yet, each as text,
	// and More a line for those left out.
	Messages []string `json:"messages,omitempty"`
	More     string   `json:"more,omitempty"`
}

func declareOps(d *decl.Decl) {
	d.Op(
		decl.Op{Name: OpDelivered, Kind: decl.HookRequest, Args: DeliveredArgs{}, Reply: struct{}{},
			Doc: "The hook program's report that the text it was given reached Claude Code: the messages it carried are read, or what a notice told of was told."},
		decl.Op{Name: OpNotice, Kind: decl.HookRequest, Args: NoticeArgs{}, Reply: NoticeReply{},
			Doc: "Give what the user is shown in a turn: the messages that came in, above Claude's next text, and the notices of unclaimed messages and of open events, below the first one or at the end of a turn that the user began. Claude is not given it."},
	)
}

// delivered passes the hook's report on: Claude has its text, or the user was shown it.
func (m *Module) delivered(call *core.Call) {
	var a DeliveredArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	inbox := core.Inbox(m.c)
	if a.Event == decl.HookStop || a.Event == decl.HookMessageDisplay {
		inbox.Seen(call.Caller.Session, a.ID)
		call.Reply(struct{}{})
		return
	}
	m.c.Notify(core.NotifyTextArrived, a.ID)
	inbox.Arrived(call.Caller.Session, a.ID)
	call.Reply(struct{}{})
	inbox.Look()
}

// noticeOp gives the hook what the user is shown now.
func (m *Module) noticeOp(call *core.Call) {
	var a NoticeArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	p := reach.Place{Session: call.Caller.Session, Folder: call.Caller.Folder, ID: a.ID, End: a.Event == decl.HookStop,
		EndOnly: call.Caller.Background} // the app does not take from a hook what is shown at a text of a session that nestbox opened
	if a.Event == decl.HookMessageDisplay && !p.EndOnly {
		p.Above, p.Below = a.Piece == First || a.Piece == Only, a.Piece != First
	}
	s := core.Inbox(m.c).Show(p)
	call.Reply(NoticeReply{Text: s.Notice, Messages: s.Messages, More: s.More})
}

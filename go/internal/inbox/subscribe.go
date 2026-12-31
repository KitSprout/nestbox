package inbox

// What a session asks for that says which messages come into it: inbox_subscribe and
// inbox_unsubscribe make one change of the settings, which waits for the user's yes. Where
// an item goes and what the user reads the package subscribe says, what that goes by the
// package listdesk.

import (
	"encoding/json"
	"errors"
	"strconv"

	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/core/records"
	"nestbox/internal/decl"
	"nestbox/internal/inbox/items"
	"nestbox/internal/inbox/lists"
	"nestbox/internal/inbox/parties"
	"nestbox/internal/inbox/subscribe"
	"nestbox/internal/logx"
	"nestbox/internal/store"
)

// SubscribeReply is the change that waits for the user's yes, or in Nothing why there is
// none.
type SubscribeReply struct {
	change.Proposed
	Nothing string `json:"nothing,omitempty"`
}

func renderSubscribe(reply json.RawMessage, out decl.Out) error {
	var r SubscribeReply
	if err := json.Unmarshal(reply, &r); err != nil || r.Nothing == "" {
		return errors.Join(err, change.RenderProposed(reply, out))
	}
	out.Verbatim(r.Nothing)
	return nil
}

// subscribeOp asks for the change that has messages come into the calling session, or no
// longer. The login is read first, since what waits is said of the account in use.
func (m *Module) subscribeOp(call *core.Call, in bool) {
	var a SubscribeArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	if in && len(a.Items) == 0 {
		badArgs(call, "Name in items which messages are to come in, such as {\"items\": [{\"from\": \"docs\", \"way\": \"next_turn\"}]}.")
		return
	}
	records.WithLogin(m.c, call, func() { m.subscribe(call, a.Items, in) })
}

func (m *Module) subscribe(call *core.Call, given []any, in bool) {
	var known items.Known
	stand := subscribe.Stand{Folder: call.Caller.Folder}
	err := m.c.Tx(func(tx *store.Tx) error {
		w, err := parties.Look(m.c, tx)
		known = parties.Known(m.c, w)
		for _, s := range w.Sessions {
			if s.ID == call.Caller.Session && !s.Gone {
				stand.Session = parties.WithoutHost(s.Address)
			}
		}
		return err
	})
	if err != nil {
		call.FailErr(logx.Code(err, "db_read"))
		return
	}
	if stand.Session == "" {
		call.Fail(refusedErr("nestbox does not know this session's address yet, which an item has to name; try again in a moment."))
		return
	}
	set := m.c.Settings()
	stand.Own, stand.HasOwn = lists.Own(set, stand.Folder)
	stand.Host, _ = lists.Own(set, "")
	host := m.lists.Host()
	var edits []change.ListEdit
	nothing := "Nothing was asked for: no item names " + stand.Session + ", so nothing comes in here by one."
	if in {
		if given, err = stand.Named(given, host); err == nil {
			for i, it := range given {
				if e := items.Check("", it, known); e != nil && err == nil {
					err = &itemError{i + 1, e}
				}
			}
		}
		if err == nil {
			edits, err = stand.Subscribe(given, host)
			nothing = "Nothing was asked for: the messages come into " + stand.Session + " in that way already."
		}
	} else {
		edits, err = stand.Unsubscribe(given, host)
	}
	if err != nil {
		badArgs(call, "Nothing was asked for: %s.", err)
		return
	}
	if len(edits) == 0 {
		call.Reply(SubscribeReply{Nothing: nothing})
		return
	}
	p, err := m.c.Changes().Propose(change.Proposal{Kind: change.KindSettings, Content: change.OfLists(edits), Caller: call.Caller, Made: true})
	if err != nil {
		call.FailErr(err)
		return
	}
	call.Reply(SubscribeReply{Proposed: p})
}

type itemError struct {
	n   int
	err error
}

func (e *itemError) Error() string { return "item " + strconv.Itoa(e.n) + ": " + e.err.Error() }

package status

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/core/confirm"
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/store"
	"nestbox/internal/textfmt"
)

// Name is the module's name.
const Name = "status"

// writeInterval is how often run/status.json is rewritten.
//
//nestbox:fixed status_write_interval
const writeInterval = 30 * time.Second

// writeTimeout bounds one write of the file, which a worker makes.
const writeTimeout = 10 * time.Second

// Operation and tool names.
const (
	OpStatus     = "status_show"
	OpEvents     = "events_list"
	OpEventAck   = "events_ack"
	ToolStatus   = "status_show"
	ToolEvents   = "events_list"
	ToolEventAck = "events_ack"
	markedByTerm = "terminal"
	codeNotOpen  = "event_not_open"
	statusGroup  = "status"
	eventsGroup  = "events"
)

// StatusArgs are the arguments of the status operation. Folder names the one
// folder to show (the command line gives it as its <name>, in Short); Verbose
// asks for the full status.
type StatusArgs struct {
	Folder  string `json:"folder"`
	Short   string `json:"short"`
	Verbose bool   `json:"verbose"`
}

// StatusReply is the status: the document, which holds everything the full
// status shows, and, for the default view, the text made from it.
type StatusReply struct {
	Doc
	Text string `json:"text,omitempty"`
	// PendingChanges is, in the full status of the host, the number of
	// changes waiting for the user.
	PendingChanges int `json:"pending_changes,omitempty"`
	// Changes is that number for the JSON, of the host for one folder too;
	// nil when it could not be read. Zone is the zone of the default text.
	Changes *int   `json:"changes,omitempty"`
	Zone    string `json:"zone,omitempty"`
	// View is the default text as its parts, for a terminal to lay out.
	View *DefaultView `json:"view,omitempty"`
}

// EventsArgs are the arguments of the events listing; All adds the closed
// events and the records.
type EventsArgs struct {
	All bool `json:"all"`
	// Limit cuts the listing with All to that many rows, newest first;
	// eventsCut without it, 0 for no cut.
	Limit *int `json:"limit,omitempty"`
}

// codeNoFolder is the answer to a folder the status does not know.
const codeNoFolder = "folder_not_found"

// eventsCut is how many rows `nestbox events --all` shows unless --limit says
// otherwise: the list of every event keeps growing.
const eventsCut = 30

// EventsReply is the events listing.
type EventsReply struct {
	Events []EventItem `json:"events" as:"rows" doc:"the events, newest first"`
}

// AckArgs name the open event to mark handled.
type AckArgs struct {
	ID EventID `json:"id"`
}

// AckReply is the event marked handled and who marked it.
type AckReply struct {
	ID       EventID `json:"id"`
	MarkedBy string  `json:"marked_by"`
}

// Module is the status module.
type Module struct{}

// New returns the module.
func New() *Module { return &Module{} }

// Name is the module's name.
func (*Module) Name() string { return Name }

// limitNoNotification is the stated limit that nestbox notifies the user
// through no channel of its own.
var limitNoNotification = decl.Limit{Name: "no_active_notification",
	Text: "nestbox has no channel of its own, such as push or mail, that notifies you; you learn by status, " +
		"events, the inbox and new sessions, and a session may still notify through Claude Code's own push."}

// Declare lists the module's operations, tools, commands and limit.
func (*Module) Declare(d *decl.Decl) {
	d.Noun("status", "The host, its folders and the events that need you.")
	d.Noun("events", "Open events and the record of earlier ones.")
	d.Limit(limitNoNotification)
	d.Op(
		decl.Op{Name: OpStatus, Kind: decl.Query, Args: StatusArgs{}, Reply: StatusReply{},
			Doc: "Make the status: the host, each folder, the open events, each value with its source and time. Without verbose the reply also carries the default text, a short form of the same data; a session's tool call gets that text, or with verbose the full text."},
		decl.Op{Name: OpEvents, Kind: decl.Query, Args: EventsArgs{}, Reply: EventsReply{},
			Doc: "List the open events, or with all every event. A session's tool call gets them as text."},
		decl.Op{Name: OpEventAck, Kind: decl.Action, Args: AckArgs{}, Reply: AckReply{},
			Doc: "Acknowledge an open event; who acknowledged it is recorded."},
	)
	d.Tool(
		decl.Tool{Name: ToolStatus, Op: OpStatus, Command: "status", Confirm: decl.NoConfirm, Group: statusGroup,
			Description: "Show the status of this host at a glance: each folder's state and sessions, and the open events that need the user; with verbose, the full status; with folder, one folder.",
			Schema: json.RawMessage(`{"type":"object","properties":{"folder":{"type":"string","description":"A folder's short name."},` +
				`"verbose":{"type":"boolean","description":"The full status, with each value's source and time."}}}`)},
		decl.Tool{Name: ToolEvents, Op: OpEvents, Command: "events", Confirm: decl.NoConfirm, Group: eventsGroup,
			Description: "List the open events of this host, or with all every event, with their ids.",
			Schema:      json.RawMessage(`{"type":"object","properties":{"all":{"type":"boolean"},"limit":{"type":"integer","description":"With all: the most rows to show, from 1; 30 without it."}}}`)},
		decl.Tool{Name: ToolEventAck, Op: OpEventAck, Command: "events ack", Confirm: decl.NoConfirm, Group: eventsGroup,
			Description: "Mark an open event handled by its id; it closes and your session is recorded as who marked it.",
			Schema:      json.RawMessage(`{"type":"object","properties":{"id":{"type":["integer","string"],"description":"An event's id, as listed: evt-5."}},"required":["id"]}`)},
	)
	d.Command(
		decl.Command{Name: "status", JSON: jsonForm{}, Schema: 2, Answer: answer, TextOfReply: true, Verbose: verboseFields, Loose: []string{"", "folders"},
			JSONNote: "With `--verbose` it is the whole status, and holds more parts of the host and of a folder than are listed here; those may change.", Brief: "show the host, its folders and what needs attention",
			Examples: []decl.Example{
				{Line: "nestbox status", Doc: "See at a glance which folders are online and what needs you.", Output: "status"},
				{Line: "nestbox status journal -v", Doc: "See the full status of one folder."},
			},
			Details: "STATE is online, starting, down, disabled, missing (the path does not exist), needs_action (a cause " +
				"only you can clear) or unknown (the state could not be read). REASON gives the cause in a few words, and EVENTS counts the folder's open events; " +
				"`nestbox events` says what to do about them.",
			Synopsis: "nestbox status [<name>] [-v]", ArgFields: map[string]string{"name": "short"}, Kind: decl.CommandQuery, Op: OpStatus,
			Group: statusGroup, Render: renderStatus, JSONArg: "verbose",
			Help:  "Show the host, each folder and the open events that need you; -v the full status: every value, those at their normal state counted and not shown (--json gives a short form too, and with --verbose all, with where and when each was read); <name> shows one folder.",
			Flags: []decl.Flag{{Name: "v", Short: true, Field: "verbose", Doc: "the full status"}}},
		decl.Command{Name: "events", JSON: EventsReply{}, Schema: 2, Answer: answerEvents, TextOfReply: true, Verbose: []string{"rows.brief"}, Brief: "list open events",
			Examples: []decl.Example{
				{Line: "nestbox events", Doc: "List what needs you now.", Output: "events"},
				{Line: "nestbox events --all --limit 100", Doc: "List the last 100 events, closed ones and records included."},
			},
			Details: "An open event says what is wrong and what to do. Many close by themselves once the cause is gone; close " +
				"the others with `nestbox events ack`. A record only tells what happened and needs nothing.",
			Synopsis: "nestbox events [--all]", Kind: decl.CommandQuery, Op: OpEvents,
			Group: eventsGroup,
			Help:  "List the open events with their ids, newest first; --all adds the closed ones and the records.",
			Flags: []decl.Flag{{Name: "all", Doc: "include closed events and records"}},
			List: &decl.List{Rows: "events", Limit: eventsCut, CutWith: []string{"all"}, Key: "id",
				Empty: "No open events.", Footer: "When done: nestbox events ack <id>", FooterWhen: map[string]string{"kind": "action", "state": "open"},
				Columns: []decl.Column{{Head: "ID", Field: "id"}, {Head: "CODE", Field: "code"}, {Head: "FOLDER", Field: "folder", Key: true},
					{Head: "STATE", Field: "state", Words: map[string]string{"resolved": "closed", "": "record"}},
					{Head: "CREATED", Field: "started_at", Time: true}, {Head: "MESSAGE", Field: "text", Sentence: true}}}},
		decl.Command{Name: "events ack", Brief: "acknowledge an event",
			Examples: []decl.Example{
				{Line: "nestbox events ack evt-1", Doc: "Close an event you have dealt with."},
			},
			Details: "For some events the acknowledgement is the answer: for `account_changed` it accepts the new account, " +
				"and for `usage_read_spent` it lets the usage readings go on.",
			Synopsis: "nestbox events ack <id>", Kind: decl.CommandAction,
			Op: OpEventAck, Group: eventsGroup, Render: renderAck,
			Help: "Acknowledge an open event; it closes and the terminal is recorded as who acknowledged it."},
	)
}

// renderStatus prints the default text the reply carries, or, for the full
// status, the document with each value's source and time.
func renderStatus(reply json.RawMessage, out decl.Out) error {
	var r StatusReply
	if err := json.Unmarshal(reply, &r); err != nil {
		return err
	}
	if r.View != nil {
		r.View.Write(out)
		return nil
	}
	WriteText(out, r.Doc, time.Local, r.PendingChanges)
	return nil
}

func renderAck(reply json.RawMessage, out decl.Out) error {
	var r AckReply
	if err := json.Unmarshal(reply, &r); err != nil {
		return err
	}
	out.Line(0, 2, fmt.Sprintf("%s is acknowledged.", EventName(int64(r.ID))))
	return nil
}

// Start registers the handlers and starts rewriting run/status.json.
func (*Module) Start(c core.Core) error {
	c.Handle(OpStatus, func(call *core.Call) { replyStatus(c, call) })
	c.Handle(OpEvents, func(call *core.Call) { listEvents(c, call) })
	c.Handle(OpEventAck, func(call *core.Call) { ackEvent(c, call) })
	w := &writer{c: c, form: decl.PublicForms(c.Declarations())[OpStatus], last: map[string]string{}}
	c.At(c.Now(), core.Report, "status.write", w.run)
	return nil
}

// replyStatus answers the status. A session's tool call gets text, which
// it shows as it is: the default text, or with verbose the full one. The
// terminal gets the document, and for the default view the text made from it
// beside it. A folder that is named limits the document and the text to it.
func replyStatus(c core.Core, call *core.Call) {
	var a StatusArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	folder := a.Folder
	if folder == "" {
		folder = a.Short
	}
	doc := Build(c)
	if folder != "" && !hasFolder(doc, folder) {
		call.Fail(&api.Error{Code: codeNoFolder, Exit: api.ExitError,
			Message: api.NoFolder(folder)})
		return
	}
	shown := onlyFolder(doc, folder)
	whole := wholeStatus(c, shown)
	waiting := 0
	if whole.Changes != nil {
		waiting = *whole.Changes
	}
	if folder != "" {
		whole.PendingChanges = 0
	}
	switch {
	case call.Tool != "" && a.Verbose:
		call.Reply(Text(shown, time.Local, whole.PendingChanges))
	case call.Tool != "":
		call.Reply(BuildDefault(doc, time.Local, folder, waiting).Text())
	case a.Verbose:
		call.Reply(whole)
	default:
		v := BuildDefault(doc, time.Local, folder, waiting)
		call.Reply(StatusReply{Doc: shown, Text: v.Text(), View: &v})
	}
}

// wholeStatus is the full status with what stands beside the document.
func wholeStatus(c core.Core, doc Doc) StatusReply {
	r := StatusReply{Doc: doc, Zone: textfmt.Zone(c.Now(), time.Local)}
	waiting, err := pendingChanges(c)
	if err != nil {
		c.Log().WarnErr("status.changes", err, "the pending changes could not be read for the status")
		return r
	}
	r.PendingChanges, r.Changes = waiting, &waiting
	return r
}

// pendingChanges counts the changes waiting for the user's confirmation.
func pendingChanges(c core.Core) (int, error) {
	var recs []confirm.Record
	err := c.Tx(func(tx *store.Tx) (err error) { recs, err = confirm.Active(tx.Tx); return })
	if err != nil {
		return 0, err
	}
	n := 0
	for _, r := range recs {
		if r.State == confirm.Pending && r.NeedsConfirm {
			n++
		}
	}
	return n, nil
}

// listEvents answers the events: the open ones, or with all every one, newest
// first; as text to a session's tool call.
func listEvents(c core.Core, call *core.Call) {
	var a EventsArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	if call.Tool != "" && a.Limit != nil && *a.Limit < 1 {
		call.FailErr(logx.Code(fmt.Errorf("limit: must be at least 1"), api.CodeBadArgs))
		return
	}
	evs, err := c.Events().List(context.Background(), a.All)
	if err != nil {
		call.FailErr(err)
		return
	}
	// Newest first, with or without the closed ones and the records.
	items := itemsNewestFirst(evs)
	_ = c.Tx(func(tx *store.Tx) error { withAddresses(items, core.SessionAddresses(c, tx)); return nil })
	if call.Tool != "" {
		text, more := EventsText(items, time.Local)+ackLine(items), 0
		if a.All {
			limit := eventsCut
			if a.Limit != nil {
				limit = *a.Limit
			}
			if limit > 0 && len(items) > limit {
				more = len(items) - limit
				text = EventsText(items[:limit], time.Local) + ackLine(items[:limit])
			}
		}
		if more > 0 {
			text += fmt.Sprintf("... %d more (a larger limit shows more)\n", more)
		}
		call.Reply(text)
		return
	}
	call.Reply(EventsReply{Events: items})
}

// markedBy is who an acknowledgement is recorded for: the terminal, or the
// session that called the tool.
func markedBy(call *core.Call) string {
	if call.Caller.Class == decl.ToolProcess {
		return fmt.Sprintf("session %s in %s", call.Caller.Session, call.Caller.Folder)
	}
	return markedByTerm
}

func ackEvent(c core.Core, call *core.Call) {
	var a AckArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	by := markedBy(call)
	var acked core.EventAcknowledged
	if open, err := c.Events().Open(context.Background()); err == nil {
		for _, e := range open {
			if e.ID == int64(a.ID) {
				acked = core.EventAcknowledged{ID: e.ID, Code: e.Code, Folder: e.Folder, Key: e.Key}
			}
		}
	}
	if err := c.Events().Ack(context.Background(), int64(a.ID), by); err != nil {
		if errors.Is(err, events.ErrNotOpen) {
			call.Fail(&api.Error{Code: codeNotOpen, Exit: api.ExitError,
				Message: fmt.Sprintf("No open event %s; run 'nestbox events' to list open events.", EventName(int64(a.ID)))})
			return
		}
		call.FailErr(err)
		return
	}
	call.Log().Info("status.ack", "An event was marked handled.", "event", int64(a.ID), "by", by)
	if acked.ID != 0 {
		c.Notify(core.NotifyEventAcknowledged, acked)
	}
	call.Reply(AckReply{ID: a.ID, MarkedBy: by})
}

// writer rewrites run/status.json and records the changes of the states.
type writer struct {
	c    core.Core
	form decl.Command      // of nestbox status
	last map[string]string // "host" and each folder: the state last recorded
}

func (w *writer) run() {
	c := w.c
	doc := Build(c)
	w.record(doc)
	reply, err := json.Marshal(wholeStatus(c, doc))
	if err != nil {
		c.Log().WarnErr("status.write", err, "the status could not be encoded")
	} else {
		core.Go(c, "status.write", writeTimeout, writeJob{path: c.Layout().StatusJSON(), form: w.form, host: c.Host(), reply: reply},
			func(ctx context.Context, j writeJob) (struct{}, error) { return struct{}{}, j.write() },
			func(_ struct{}, err error) {
				if err != nil {
					c.Log().WarnErr("status.write", err, "run/status.json could not be written")
				}
			})
	}
	c.At(c.Now().Add(writeInterval), core.Report, "status.write", w.run)
}

type writeJob struct {
	path  string
	form  decl.Command // of nestbox status
	host  string
	reply json.RawMessage
}

// write puts the answer of nestbox status --json --verbose in the file.
func (j writeJob) write() error {
	answer, err := j.form.Public(j.reply, j.host, decl.Pick{Verbose: true}, 0)
	if err != nil {
		return err
	}
	var data bytes.Buffer
	if err := json.Indent(&data, answer, "", "  "); err != nil {
		return err
	}
	data.WriteByte('\n')
	if err := os.MkdirAll(filepath.Dir(j.path), layout.DirMode); err != nil {
		return err
	}
	return fsx.WriteFile(j.path, data.Bytes(), layout.FileMode)
}

// record logs each change of the host's summary and of a folder's state as
// an info record of the operational log.
func (w *writer) record(d Doc) {
	note := func(key, folder, state string, kv ...any) {
		if old, seen := w.last[key]; seen && old == state {
			return
		} else if seen {
			kv = append(kv, "was", old)
		}
		w.last[key] = state
		log := w.c.Log()
		if folder != "" {
			log = log.WithFolder(folder)
		}
		log.Info("status.change", "A status value changed.", append(kv, "state", state)...)
	}
	note("host", "", str(d.Host["summary"]), "scope", "host")
	for _, f := range d.Folders {
		short := str(f["short"])
		note("folder "+short, short, str(f["state"]), "scope", "folder")
	}
}

// ackLine ends a list of events for a session with how to acknowledge
// one; a list with no open action event has none.
func ackLine(items []EventItem) string {
	open := false
	for _, e := range items {
		open = open || e.Kind == "action" && e.State == "open"
	}
	if !open {
		return ""
	}
	return "Acknowledge an event with the tool " + ToolEventAck + " and its id.\n"
}

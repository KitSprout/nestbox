// Package requests brings a request to the handler of its operation: who may ask for what,
// the refusals, the calls of a session's tools, and the call as its handler sees it.
package requests

import (
	"cmp"
	"encoding/json"
	"fmt"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/socket"
	"nestbox/internal/core/tooltext"
	"nestbox/internal/decl"
	"nestbox/internal/logx"
)

// slowRequest: a socket request slower than this logs a debug record.
// Its time is mostly waiting for work outside the loop (Claude Code's
// /usage takes seconds, an add waits for the folder to come online),
// which is no fault; a handler holding the loop warns on its own, and
// diag perf gives every request's timing.
//
//nestbox:fixed slow_request_debug
const slowRequest = 1 * time.Second

// EntryFolder is the short name of the host entry, whose sessions are
// the only ones that may ask for nestbox changes.
const EntryFolder = "entry"

// Handler answers one operation. It runs in the loop and must not block:
// slow work goes to a worker (core.Go), and the call is answered from the
// worker's result after Later.
type Handler func(c *Call)

// Call is one operation call as a handler sees it.
type Call struct {
	Op     string
	Tool   string // the session tool it came through, if any
	Caller socket.Caller
	CID    string
	TTY    bool // the caller has a real terminal: a terminal command whose input and output are terminals
	// Unattended: a program on the host without a real terminal, allowed by
	// actions.unattended.
	Unattended bool
	args       json.RawMessage
	text       *tooltext.Text // a tool's answer is the text of its command
	log        *logx.Logger
	reply      func(api.Response)
	start      time.Time
	r          *Router
	done       bool
	later      bool
	held       bool // its time is not nestbox's
	broken     bool // answered with an error that is not a refusal: timed as a failure
}

// Args decodes the call's arguments into v.
func (c *Call) Args(v any) error {
	if len(c.args) == 0 {
		return nil
	}
	if err := json.Unmarshal(c.args, v); err != nil {
		return logx.Code(fmt.Errorf("arguments of %s: %w", c.Op, err), api.CodeBadArgs)
	}
	return nil
}

// Decode reads the arguments into v, answering the call with the error when
// they cannot be read.
func (c *Call) Decode(v any) bool {
	if err := c.Args(v); err != nil {
		c.FailErr(err)
		return false
	}
	return true
}

// Content is the call's arguments as they came.
func (c *Call) Content() json.RawMessage { return c.args }

// Result answers with data, or with err when it is not nil.
func (c *Call) Result(data any, err error) {
	if err != nil {
		c.FailErr(err)
		return
	}
	c.Reply(data)
}

// Log is a logger carrying the call's correlation id.
func (c *Call) Log() *logx.Logger { return c.log }

// Hold is Later for a request that is kept open until something changes: how
// long that takes says nothing of nestbox, so it is not timed.
func (c *Call) Hold() { c.later, c.held = true, true }

// Place is where the session that asks runs, by a plugin request or by a command
// it runs, by the folder it is in now; the folder is "" outside the listed ones.
func (c *Call) Place() (folder string, p decl.Place) {
	folder = cmp.Or(c.Caller.Folder, c.Caller.RunFolder)
	hand := c.Caller.Hand || c.Caller.RunHand != ""
	if hand && folder == "" {
		if _, service := c.r.w.HandSession(cmp.Or(c.Caller.Session, c.Caller.RunHand)); !service {
			folder = c.r.w.FolderAt(c.Caller.Dir)
		}
	}
	return folder, decl.Place{Listed: folder != "", Entry: folder == EntryFolder, Hand: hand}
}

// Unplaced answers that the service of the session that asks is not known yet.
func (c *Call) Unplaced() {
	c.Fail(&api.Error{Code: api.CodeStarting, Exit: api.ExitError,
		Message: "nestbox does not know this session's service yet: nestbox or the service has just started; try again in a moment."})
}

// Refuse answers with the refusal e and logs it, by the check that failed.
func (c *Call) Refuse(check string, e *api.Error) { c.r.refuse(c, c.r.ops[c.Op], check, e) }

// Later says the answer comes later, from a worker's result or another
// message; the handler keeps c and calls Reply or Fail then.
func (c *Call) Later() { c.later = true }

// Reply answers with data.
func (c *Call) Reply(data any) {
	var from any
	if _, said := data.(string); c.text != nil && !said {
		text, err := c.text.Of(data)
		if err != nil {
			c.Fail(&api.Error{Code: api.CodeInternal, Message: "The answer could not be laid out: " + err.Error() + ".", Exit: api.ExitError})
			return
		}
		data, from = text, data
	}
	r, err := api.Reply(data)
	if err != nil {
		c.Fail(&api.Error{Code: api.CodeInternal, Message: "The answer could not be encoded.", Exit: api.ExitError})
		return
	}
	r.Reply = from
	c.answer(r)
}

// Wait answers that nothing was done while job runs, which may not be cut
// short: the request is to be sent again.
func (c *Call) Wait(job string) { c.answer(api.Response{V: api.Version, OK: true, WaitingFor: job}) }

// Fail answers with an error.
func (c *Call) Fail(e *api.Error) { c.answer(api.Fail(e)) }

// FailErr answers with err: an *api.Error as it is, any other as an error
// with the reason code of its chain.
func (c *Call) FailErr(err error) {
	if e, ok := err.(*api.Error); ok {
		c.Fail(e)
		return
	}
	c.broken = true
	code := logx.CodeOf(err)
	if code == "" {
		code = api.CodeInternal
	}
	c.Fail(&api.Error{Code: code, Message: err.Error(), Exit: api.ExitError})
}

func (c *Call) answer(r api.Response) {
	if c.done {
		return
	}
	c.done = true
	r.Host, r.HostWas = c.r.o.Host, c.r.hostWas()
	d := c.r.w.Now().Sub(c.start)
	var err error
	if r.Error != nil && (c.broken || r.Error.Code == api.CodeInternal) {
		err = logx.Code(fmt.Errorf("%s", r.Error.Message), r.Error.Code)
	}
	if !c.held {
		c.log.Span("core.request", d, err, "op", c.Op, "caller", c.Caller.Class.String())
	}
	if d > slowRequest && !c.held {
		c.log.Debug("core.request", "a request was slow", "op", c.Op, "ms", d.Milliseconds())
	}
	c.reply(r)
}

// Signal is one hook signal: the event from the hook's own command line, the
// session the caller check found, and the payload as Claude Code gave
// it (never logged).
type Signal struct {
	Event   string
	ID      string // the hook's own id for the signal, the same in the spool; "" when it sent none
	Folder  string
	Session string
	// Background: the session is one that nestbox opened in Claude Code's
	// background, so the signal tells nothing of the folder's service.
	Background bool
	CID        string
	At         time.Time
	Payload    json.RawMessage
}

// UpdateRequest is the update request that spans modules: each subscriber
// says what it reports (r.Now false) or what it started (r.Now true), once,
// maybe later.
type UpdateRequest struct {
	Now bool
	// Caller is who asks, Unattended that it is a program without a terminal
	// (Call.Unattended).
	Caller     socket.Caller
	Unattended bool
	// Args are the options of update now.
	Args    coredecl.UpdateArgs
	pending int
	parts   []coredecl.UpdatePart
	done    func([]coredecl.UpdatePart)
}

// NewUpdate is a request to the subscribers, as many as asked says; done gets their
// parts once each gave its own.
func NewUpdate(r UpdateRequest, asked int, done func([]coredecl.UpdatePart)) *UpdateRequest {
	r.pending, r.done = asked, done
	return &r
}

// Answer gives the module's part; the request is answered when every
// subscriber has given its part.
func (r *UpdateRequest) Answer(module, text string) {
	r.answer(coredecl.UpdatePart{Module: module, Text: text})
}

// AnswerState is Answer with the part's fields, which the JSON form gives
// under key instead of the text.
func (r *UpdateRequest) AnswerState(module, key, text string, state any) {
	r.answer(coredecl.UpdatePart{Module: module, Text: text, Key: key, State: state})
}

// AnswerRow is AnswerState with the part's row of the update table.
func (r *UpdateRequest) AnswerRow(module, key, text string, state any, row coredecl.UpdateRow) {
	r.answer(coredecl.UpdatePart{Module: module, Text: text, Key: key, State: state, Row: &row})
}

func (r *UpdateRequest) answer(p coredecl.UpdatePart) {
	if r.pending == 0 {
		return
	}
	r.parts = append(r.parts, p)
	r.pending--
	if r.pending == 0 {
		r.done(r.parts)
	}
}

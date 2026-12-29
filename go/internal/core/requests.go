package core

import (
	"context"
	"encoding/json"
	"fmt"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/fsx"
	"path/filepath"
	"slices"
	"sort"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/core/change"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/socket"
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/ipc"
	"nestbox/internal/logx"
)

const (
	// slowRequest: a socket request slower than this logs a debug record.
	// Its time is mostly waiting for work outside the loop (Claude Code's
	// /usage takes seconds, an add waits for the folder to come online),
	// which is no fault; a handler holding the loop warns on its own, and
	// diag perf gives every request's timing.
	//
	//nestbox:fixed slow_request_debug
	slowRequest = 1 * time.Second
	// refusalLogInterval: a refused plugin request is logged at most once
	// per operation and reason per this.
	//
	//nestbox:fixed refusal_log_interval
	refusalLogInterval = 1 * time.Hour
)

// Call is one operation call as a handler sees it.
type Call struct {
	Op     string
	Tool   string // the session tool it came through, if any
	Caller Caller
	CID    string
	TTY    bool // the caller has a real terminal: a terminal command whose input and output are terminals
	// Unattended: a program on the host without a real terminal, allowed by
	// actions.unattended.
	Unattended bool
	args       json.RawMessage
	text       *toolText // a tool's answer is the text of its command
	log        *logx.Logger
	reply      func(api.Response)
	start      time.Time
	w          *Warden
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

// decode reads the arguments into v, answering the call with the error when
// they cannot be read.
func (c *Call) decode(v any) bool {
	if err := c.Args(v); err != nil {
		c.FailErr(err)
		return false
	}
	return true
}

// result answers with data, or with err when it is not nil.
func (c *Call) result(data any, err error) {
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

// Place is where the session of a plugin request runs, by the folder it is in
// now; the folder is "" outside the listed ones.
func (c *Call) Place() (folder string, p decl.Place) {
	folder = c.Caller.Folder
	if c.Caller.Hand && folder == "" {
		if _, service := c.w.handSession(c.Caller.Session); !service {
			folder = FolderAt(c.w.handleFor(ModuleName), c.Caller.Dir)
		}
	}
	return folder, decl.Place{Listed: folder != "", Entry: folder == EntryFolder, Hand: c.Caller.Hand}
}

// Later says the answer comes later, from a worker's result or another
// message; the handler keeps c and calls Reply or Fail then.
func (c *Call) Later() { c.later = true }

// Reply answers with data.
func (c *Call) Reply(data any) {
	var from any
	if _, said := data.(string); c.text != nil && !said {
		text, err := c.text.of(data)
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

// JobSwitch is the name of a switch of versions, or of a new version on trial,
// among the jobs that may not be cut short (Call.Wait).
const JobSwitch = "switch"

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
	r.Host = c.w.host
	d := c.w.clk.Now().Sub(c.start)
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
	CID     string
	At      time.Time
	Payload json.RawMessage
}

// UpdateRequest is the update request that spans modules: each subscriber
// says what it reports (r.Now false) or what it started (r.Now true), once,
// maybe later.
type UpdateRequest struct {
	Now bool
	// Caller is who asks, Unattended that it is a program without a terminal
	// (Call.Unattended).
	Caller     Caller
	Unattended bool
	// Args are the options of update now.
	Args    coredecl.UpdateArgs
	pending int
	parts   []coredecl.UpdatePart
	done    func([]coredecl.UpdatePart)
}

// Answer gives the module's part; the request is answered when every
// subscriber has given its part.
func (r *UpdateRequest) Answer(module, text string) {
	if r.pending == 0 {
		return
	}
	r.parts = append(r.parts, coredecl.UpdatePart{Module: module, Text: text})
	r.pending--
	if r.pending == 0 {
		r.done(r.parts)
	}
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

// Request takes one socket request with its caller; reply is called once,
// from the loop or, for a signal, when it is queued. Any goroutine may call
// it: the socket's connections do, and component tests call it with fake
// callers.
func (w *Warden) Request(c Caller, req api.Request, reply func(api.Response)) {
	if e := api.CheckVersion(req.V); e != nil {
		reply(api.Fail(e))
		return
	}
	if req.Op == coredecl.OpSignal && (c.Class == decl.Hook || c.Hand) && !w.dbRefused() {
		// Acknowledged when queued: the hook needs no answer and must
		// not wait for the loop.
		reply(api.Response{V: api.Version, OK: true})
		reply = func(api.Response) {}
	}
	w.post(func() { w.dispatch(c, req, reply) })
}

// dispatch checks the caller and runs the operation's handler.
func (w *Warden) dispatch(caller Caller, req api.Request, reply func(api.Response)) {
	cid := req.CID
	if !logx.ValidCID(cid) {
		cid = logx.NewCID(w.clk.Now())
	}
	call := &Call{Op: req.Op, Caller: caller, CID: cid, TTY: req.TTY && caller.Class == decl.Terminal,
		args: req.Args, log: w.log.WithCID(cid), reply: reply, start: w.clk.Now(), w: w}
	if caller.Folder != "" {
		call.log = call.log.WithFolder(caller.Folder)
	}
	if caller.Session != "" {
		// A session's tool call or hook is logged with the session, so the
		// logs show which session asked for what.
		call.log = call.log.WithSession(caller.Session)
	}
	if w.newer != nil {
		call.Fail(w.newerError())
		return
	}
	if w.older != nil {
		call.Fail(w.olderError())
		return
	}
	op, ok := w.ops[req.Op]
	if e := w.checkPlugin(caller, req.PV); !ok && req.PV != 0 && e != nil {
		// A plugin of an older protocol asks for an operation by its former name.
		call.Fail(e)
		return
	}
	if !ok {
		call.Fail(&api.Error{Code: api.CodeUnknownOp, Message: fmt.Sprintf("nestbox has no operation %q.", req.Op),
			Exit: api.ExitUsage})
		return
	}
	if (op.Kind == decl.HookRequest || op.Kind == decl.ToolCall) && caller.Why == socket.WhyServicesUnknown {
		// Not a refusal: the warden cannot place the caller until the
		// keeper has said which services it holds, or until it has handled
		// the state of the service the keeper has just started.
		call.Fail(&api.Error{Code: api.CodeStarting, Exit: api.ExitError,
			Message: "nestbox does not know this session's service yet: nestbox or the service has just " +
				"started; try again in a moment."})
		return
	}
	if req.Op == coredecl.OpSignal && caller.Hand {
		w.signal(call)
		return
	}
	// The tool process of a session opened by hand is placed by toolCall.
	if !decl.MayCall(caller.Class, op.Kind, call.TTY) && !(caller.Hand && op.Kind == decl.ToolCall) &&
		!(decl.MayCallAsCommand(caller.Class, op) && !caller.Hand) {
		call.Unattended = decl.MayCallUnattended(caller.Class, op, coredecl.KeyUnattended.Get(w.set) && !caller.Partial)
		if !call.Unattended {
			e := w.callerError(op)
			if op.Unattended && caller.Class == decl.Terminal {
				e.Message = "N" + decl.NotOwnTerminal[1:] + "; run it in your own terminal on the host, or turn on " +
					coredecl.KeyUnattended.Name() + " to let programs on this host do it."
			}
			w.refuse(call, op, "caller", e)
			return
		}
	}
	if op.Kind == decl.HookRequest || op.Kind == decl.ToolCall {
		e := w.checkPlugin(caller, req.PV)
		if caller.Folder != "" {
			// A request of an older protocol the warden no longer serves
			// marks the folder as needing a restart; one that is served
			// clears the mark.
			w.changed(w.facts.SetOf(facts.FactPluginBehind, ipc.Folder(caller.Folder), e != nil && req.PV >= 1 && req.PV < w.plugin))
		}
		if e != nil {
			w.refuse(call, op, "plugin_protocol", e)
			return
		}
	}
	w.run(call, op)
}

// checkPlugin refuses a plugin request of a protocol that is not served.
func (w *Warden) checkPlugin(c Caller, pv int) *api.Error {
	e := api.CheckPluginAgainst(w.plugin, pv)
	if e != nil && c.Hand && pv >= 1 && pv < w.plugin { // no service's restart renews it
		e.Message = "This session was opened with an earlier version of nestbox, whose tools are no longer served."
		e.Where = "Open the session again to use nestbox in it."
	}
	return e
}

// run calls the operation's handler.
func (w *Warden) run(call *Call, op decl.Op) {
	h := w.routes[op.Name]
	if h == nil {
		call.Fail(&api.Error{Code: api.CodeUnknownOp, Exit: api.ExitError,
			Message: fmt.Sprintf("The operation %q is declared but not served by this warden.", op.Name)})
		return
	}
	w.handle("core.request", op.Name, func() { h(call) })
	if !call.done && !call.later {
		call.Fail(&api.Error{Code: api.CodeInternal, Message: "The operation gave no answer.", Exit: api.ExitError})
	}
}

// Public gives a successful answer the public form when the request asks for it
// and the operation has one. It touches nothing of the loop's: the socket calls
// it where it writes the answer.
func (w *Warden) Public(req api.Request, r api.Response) (made api.Response) {
	defer func() { // no answer's form may end the warden
		if p := recover(); p != nil {
			w.log.Error("core.answer", logx.Code(fmt.Errorf("panic: %v", p), "panic"), "making the public form of an answer failed", "op", req.Op)
			made = refusedIn(r.Host, &api.Error{Code: api.CodeInternal, Exit: api.ExitError, Message: "The answer could not be written in its form."})
		}
	}()
	made = PublicAnswer(w.forms, req, r)
	if r.OK && !made.OK {
		w.log.Warn("core.answer", made.Error.Code, "an answer could not be given its public form", "op", req.Op, "why", made.Error.Message)
	}
	return made
}

// PublicAnswer is the answer r to req as the warden writes it to the socket;
// forms are decl.PublicForms of the program.
func PublicAnswer(forms map[string]decl.Command, req api.Request, r api.Response) api.Response {
	c, ok := forms[req.Op]
	if req.Want == nil || !ok || !r.OK || r.WaitingFor != "" {
		return r
	}
	pick, err := c.Pick(req.Want.Fields, req.Want.Verbose)
	if err != nil {
		return refusedIn(r.Host, &api.Error{Code: api.CodeBadArgs, Exit: api.ExitUsage, Message: err.Error()})
	}
	r.Public = true
	if r.Data, err = c.Public(r.Data, r.Host, pick, req.Want.Limit); err != nil {
		return refusedIn(r.Host, &api.Error{Code: api.CodeInternal, Exit: api.ExitError, Message: "The answer could not be written in its form: " + err.Error() + "."})
	}
	return r
}

// refusedIn is the answer with an error e of this host.
func refusedIn(host string, e *api.Error) api.Response {
	r := api.Fail(e)
	r.Host = host
	return r
}

// callerError says why the caller may not make the call and where it can.
func (w *Warden) callerError(op decl.Op) *api.Error {
	text := "Only the hook program and the tool process of a session nestbox started send this."
	if op.Kind != decl.HookRequest && op.Kind != decl.ToolCall {
		text = Refusal(w.decls, op)
	}
	return &api.Error{Code: api.CodeNotAllowed, Exit: api.ExitNotAllowed, Message: text}
}

// Refusal is what a command refused outside a terminal of the user's own
// answers: that it can be run there, and which tool does the same in a
// session.
func Refusal(decls []*decl.Decl, op decl.Op) string {
	name := op.Name
	if alias, ok := commandOpOf[name]; ok {
		name = alias
	}
	text := "N" + decl.NotOwnTerminal[1:] + "; run it in your own terminal on the host"
	for _, d := range decls {
		for _, t := range d.Tools() {
			switch {
			case t.Op == name && (t.EntryOnly || op.Kind == decl.Change):
				return text + ". In an entry session the tool " + t.Name + " does it."
			case t.Op == name:
				return text + ". In a session nestbox started the tool " + t.Name + " does it."
			case t.Proposes && slices.ContainsFunc(decl.ProposedKinds(decls), func(k decl.ChangeKind) bool { return k.Name == name }):
				return text + ", or ask in an entry session, where the tool " + t.Name + " does it."
			}
		}
	}
	return text + "."
}

// refuse answers a refusal: one log line naming the failed check (for plugin
// requests at most once per operation and reason per refusalLogInterval),
// and for a change request a change_refused record.
func (w *Warden) refuse(call *Call, op decl.Op, check string, e *api.Error) {
	key := op.Name + "|" + check
	if last, ok := w.refusals[key]; op.Kind != decl.HookRequest && op.Kind != decl.ToolCall || !ok || w.clk.Now().Sub(last) >= refusalLogInterval {
		w.refusals[key] = w.clk.Now()
		call.log.Warn("core.refuse", "refused_"+check, "a request was refused", "op", op.Name,
			"caller", call.Caller.String(), "why", call.Caller.Why)
	}
	if op.Kind == decl.Change || call.Tool != "" && w.isChangeTool(call.Tool) {
		form, fields := change.RefusedBy(call.Caller, check)
		fields["subject"], fields["op"], fields["tool"], fields["message"] = w.refusedSubject(op, call), op.Name, call.Tool, e.Message
		w.Emit(events.CodeChangeRefused, events.Occurrence{Folder: call.Caller.Folder, Form: form, Fields: fields})
	}
	if op.Kind == decl.Read && call.Tool == "" {
		w.notify(NotifyReadRefused, ReadRefused{Op: op.Name, Caller: call.Caller, Args: call.args})
	}
	call.Fail(e)
}

// commandOpOf names, for an operation a command calls before its own, the
// command's operation: the confirm command first asks for the change's
// display and its code.
var commandOpOf = map[string]string{coredecl.OpDisplay: coredecl.OpConfirm}

// refusedSubject names a refused change in words: the command or tool a
// person knows it by.
func (w *Warden) refusedSubject(op decl.Op, call *Call) string {
	name := op.Name
	if alias, ok := commandOpOf[name]; ok {
		name = alias
	}
	if call.Tool != "" {
		return "The tool " + call.Tool
	}
	for _, d := range w.decls {
		for _, c := range d.Commands() {
			if c.Op == name && (call.Op != name || c.Makes(name, call.args)) {
				return "nestbox " + c.Name
			}
		}
	}
	return "A change request"
}

func (w *Warden) isChangeTool(name string) bool {
	return name == coredecl.ToolPropose || name == coredecl.ToolConfirm || name == coredecl.ToolReject
}

// codeNewer is the code of the answer to every request while the database is
// for a newer reader; store.OlderError has that of data of an earlier form.
const codeNewer = "database_newer"

// newerError is the answer of every request while the database is for a
// newer reader: the versions and the ways out.
func (w *Warden) newerError() *api.Error {
	n := w.newer
	return &api.Error{Code: codeNewer, Exit: api.ExitError,
		Message: fmt.Sprintf("The database was written by nestbox %s for readers of version %d or newer; this "+
			"nestbox %s reads version %d, so it manages nothing. Run 'nestbox update run' to update it, or the install command "+
			"of a newer version, or move %s away to start with an empty database.",
			n.WrittenBy, n.MinReader, w.o.Version, n.Reader, w.o.Layout.DB())}
}

// olderError is the answer of every request while the stored data is of an
// earlier form: who wrote it, which version runs and what to do. Nothing is
// converted at a start; data that no release converts stays as it is.
func (w *Warden) olderError() *api.Error {
	o := w.older
	e := &api.Error{Code: o.Code(), Exit: api.ExitError,
		Message: fmt.Sprintf("The database was written by nestbox %s in form %d; this nestbox %s uses form %d, so it manages nothing.",
			o.WrittenBy, o.Form, w.o.Version, o.Reader), Where: "Run 'nestbox install' to convert it."}
	if o.Copies != "" {
		e.Message = fmt.Sprintf("The database is missing or damaged, and its copies in %s cannot be read, so this nestbox %s "+
			"manages nothing and begins nothing anew.", o.Copies, w.o.Version)
		e.Where = "To go on, " + o.AllowCopies() + "; nestbox then goes on by itself within a minute."
	} else if o.Form < 1 {
		e.Message = fmt.Sprintf("The data location was written by nestbox %s, which used other names; no release converts this data, so this "+
			"nestbox %s manages nothing and leaves it as it is.", o.WrittenBy, w.o.Version)
		e.Where = fmt.Sprintf("To begin anew, move %s away and run 'nestbox install'.", o.Data)
	}
	return e
}

// registerOwn registers the core's own handlers.
func (w *Warden) registerOwn() {
	h := w.handleFor(ModuleName)
	h.Handle(coredecl.OpToolCall, w.toolCall)
	h.Handle(coredecl.OpSignal, w.signal)
	h.Handle(coredecl.OpUpdate, func(c *Call) { w.update(c, false) })
	h.Handle(coredecl.OpUpdateNw, func(c *Call) { w.update(c, true) })
	w.trackHeld(h)
	w.registerChanges(h)
}

// toolCall carries out a session tool's call: the tool's declaration
// decides who may call it; a tool of a change operation, or one declared for
// the entry only, is served only to the entry's sessions.
func (w *Warden) toolCall(call *Call) {
	var a coredecl.ToolCallArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	t, ok := w.tools[a.Name]
	if !ok {
		call.Fail(&api.Error{Code: api.CodeUnknownOp, Message: fmt.Sprintf("nestbox has no tool %q.", a.Name),
			Exit: api.ExitUsage})
		return
	}
	op := w.ops[t.Op]
	call.Tool, call.Op, call.args = t.Name, t.Op, a.Args
	if call.Caller.Hand && !w.placeHand(call, t, op) {
		return
	}
	if call.Caller.Class != decl.ToolProcess && !call.Caller.Hand {
		w.refuse(call, op, "caller", w.callerError(w.ops[coredecl.OpToolCall]))
		return
	}
	// A change is asked for only from the entry, whatever the tool's
	// declaration says: the rule belongs to change operations.
	if (t.EntryOnly || op.Kind == decl.Change) && call.Caller.Folder != EntryFolder {
		w.refuse(call, op, "not_entry", change.NotFromHere())
		return
	}
	if t.Render != nil {
		call.text = &toolText{w: w}
		call.text.command.Name, call.text.command.Render = t.Name, t.Render
	} else if c, ok := decl.CommandNamed(w.decls, t.Command); ok {
		text, args, err := w.asCommand(c, a.Args)
		if err != nil {
			call.FailErr(logx.Code(err, api.CodeBadArgs))
			return
		}
		text.before = t.Before
		call.text, call.args = text, args
	}
	w.run(call, op)
}

// placeHand places the tool call of a session opened by hand: in a listed
// folder it is that folder's session, for all but what needs a service's
// session or changes settings; outside every listed folder it may ask only.
// Anything else is refused as out of scope. False: refused.
func (w *Warden) placeHand(call *Call, t decl.Tool, op decl.Op) bool {
	id, service := w.handSession(call.Caller.Session)
	if service { // a service's session left without its service: as before
		w.refuse(call, op, "caller", w.callerError(w.ops[coredecl.OpToolCall]))
		return false
	}
	w.notify(NotifyHandPlaced, call.Caller)
	folder, p := call.Place()
	if p.Listed {
		call.Caller.Class, call.Caller.Folder, call.Caller.Session = decl.ToolProcess, folder, id
		call.log = call.log.WithFolder(folder)
	}
	e := &api.Error{Code: CodeScope, Exit: api.ExitNotAllowed,
		Message: "This session was opened outside the folders nestbox lists, so it can only ask, not act.",
		Where:   "Open it in a listed folder, or list this folder with 'nestbox add <path>'."}
	switch {
	case p.Offers(t, op.Kind):
		return true
	case (t.EntryOnly || op.Kind == decl.Change) && p.Listed && !p.Entry:
		return true // refused as in any session of the folder, below
	case p.Listed:
		e.Message = "This session was opened by hand, and that needs a session of nestbox's service."
		e.Where = "Do it in a session of the folder in the Claude app, or run nestbox in a terminal on the host."
	case call.Caller.Dir == "":
		e.Message = "nestbox could not read which folder this session runs in, so it can only ask, not act."
		e.Where = "Try again, or open the session again in a listed folder."
	}
	w.refuse(call, op, "scope", e)
	return false
}

// handSession is the id a session opened by hand is recorded under, its own
// where there is no record, and whether it is a service's session after all.
func (w *Warden) handSession(session string) (id string, service bool) {
	if w.handReader == nil {
		return session, false
	}
	return w.handReader(session)
}

// CodeScope is the code of a call refused for where its session is: one
// opened by hand outside the listed folders that does more than read.
const CodeScope = "scope"

// signal hands a hook signal to the event's subscribers. The event is the
// hook's own, from its command line, whatever the arguments say.
func (w *Warden) signal(call *Call) {
	var a coredecl.SignalArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	ev := call.Caller.Event
	if ev == "" {
		ev = a.Event
	}
	call.Reply(struct{}{})
	if !w.signalIDs.Take(a.ID) {
		call.log.Info("core.signal_repeated", "a hook signal whose id was already taken is dropped", "event", ev,
			"id", a.ID)
		return
	}
	s := Signal{Event: ev, ID: a.ID, Folder: call.Caller.Folder, Session: call.Caller.Session, CID: call.CID,
		At: w.clk.Now(), Payload: a.Payload}
	subs := w.signalSubs[ev]
	if call.Caller.Hand {
		subs = w.handSubs[ev]
	}
	for _, sub := range subs {
		w.handle("core.signal", sub.module, func() { sub.fn(s) })
	}
}

// signalIDsKept is how many hook signal ids the warden remembers to drop a
// signal it gets twice: once sent and once from the spool. The spool holds
// at most as many signals.
const signalIDsKept = 4096

// update asks every subscriber for its part and answers when all have.
func (w *Warden) update(call *Call, now bool) {
	var args coredecl.UpdateArgs
	if now && !call.decode(&args) {
		return
	}
	r := &UpdateRequest{Now: now, Caller: call.Caller, Unattended: call.Unattended, Args: args, pending: len(w.updateSubs), done: func(p []coredecl.UpdatePart) {
		sort.SliceStable(p, func(i, j int) bool { return p[i].Module < p[j].Module })
		call.Reply(coredecl.UpdateReply{Parts: p})
	}}
	if r.pending == 0 {
		call.Reply(coredecl.UpdateReply{Parts: []coredecl.UpdatePart{}})
		return
	}
	call.Later()
	for _, s := range w.updateSubs {
		w.handle("core.update", s.module, func() { s.fn(r) })
	}
}

// serveSocket opens the local socket. The caller check reads which services
// are held from the copy the loop keeps current (trackHeld).
func (w *Warden) serveSocket() error {
	if err := fsx.EnsureDir(filepath.Dir(w.o.Layout.Socket())); err != nil {
		return err
	}
	srv, err := socket.Listen(w.o.Layout.Socket(), socket.Options{Proc: w.o.Proc, UID: w.o.UID,
		Data: w.o.Layout.Data, Log: w.log, Clock: w.clk, Ready: func() bool { return w.o.KeeperLink == nil || w.servicesKnown.Load() },
		Held: w.heldFolder, Public: w.Public, Holder: w.servers.Parent})
	if err != nil {
		return err
	}
	w.sock = srv
	ctx, cancel := context.WithCancel(context.Background())
	w.sockCancel = cancel
	go srv.Serve(ctx, w.Request)
	return nil
}

type heldService struct {
	folder string
	start  time.Time
}

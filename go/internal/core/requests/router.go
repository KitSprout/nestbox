package requests

import (
	"encoding/json"
	"fmt"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/core/change"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/refusal"
	"nestbox/internal/core/socket"
	"nestbox/internal/core/tooltext"
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/logx"
)

// refusalLogInterval: a refused plugin request is logged at most once
// per operation and reason per this.
//
//nestbox:fixed refusal_log_interval
const refusalLogInterval = 1 * time.Hour

// Warden is what the router needs of the warden.
type Warden interface {
	Now() time.Time
	Log() *logx.Logger
	// Run runs the handler of the operation.
	Run(op string, f func())
	// Refuses is why every request is refused, as the stored data cannot be read; nil
	// for none.
	Refuses() *api.Error
	// Unattended reports whether a program without a terminal may do what the setting
	// for it allows.
	Unattended() bool
	// Hosts are the names that the host has and had, and whether they could be read.
	Hosts() (names []string, read bool)
	// PluginBehind notes whether the folder's service has a plugin that is not served.
	PluginBehind(folder string, behind bool)
	// FolderAt is the listed folder of the directory, "" for none.
	FolderAt(dir string) string
	// HandSession is the id a session opened by hand is recorded under, its own where
	// there is no record, and whether it is a service's session after all.
	HandSession(session string) (id string, service bool)
	// MayAnswer reports whether the caller asked for the change itself.
	MayAnswer(c socket.Caller, id string) bool
	// Signal takes a hook signal of a session opened by hand.
	Signal(c *Call)
	// HandPlaced tells of a call of a session opened by hand, ReadRefused of a read
	// that was refused, ChangeRefused of a change.
	HandPlaced(c socket.Caller)
	ReadRefused(op string, c socket.Caller, args json.RawMessage)
	ChangeRefused(o events.Occurrence)
}

// Options are what a Router is built with.
type Options struct {
	Decls  []*decl.Decl
	Host   string // the host's name
	Home   string // the user's home folder
	Plugin int    // the plugin protocol that is served
}

// Router brings each request to the handler of its operation, once its caller may ask
// for that.
type Router struct {
	o        Options
	w        Warden
	ops      map[string]decl.Op
	tools    map[string]decl.Tool
	routes   map[string]Handler
	refusals map[string]time.Time // op|reason -> last logged
	was      []string             // the host's earlier names, once they were read
	wasRead  bool
}

// hostWas are the earlier names of the host. They stay the same while the warden runs,
// so they are read once.
func (r *Router) hostWas() []string {
	if !r.wasRead {
		var names []string
		if names, r.wasRead = r.w.Hosts(); len(names) > 1 {
			r.was = names[1:]
		}
	}
	return r.was
}

// New is a router that knows every declared operation and serves none yet.
func New(o Options, w Warden) *Router {
	r := &Router{o: o, w: w, ops: map[string]decl.Op{}, tools: map[string]decl.Tool{}, routes: map[string]Handler{}, refusals: map[string]time.Time{}}
	for _, d := range o.Decls {
		for _, op := range d.Ops() {
			r.ops[op.Name] = op
		}
		for _, t := range d.Tools() {
			r.tools[t.Name] = t
		}
	}
	return r
}

// Declared reports whether a module declares the operation.
func (r *Router) Declared(op string) bool {
	_, ok := r.ops[op]
	return ok
}

// Serve registers the module's handler of the operation.
func (r *Router) Serve(module, op string, fn Handler) {
	if !r.Declared(op) {
		panic(fmt.Sprintf("module %s handles operation %q, which no module declares", module, op))
	}
	if _, dup := r.routes[op]; dup {
		panic(fmt.Sprintf("operation %q has two handlers", op))
	}
	r.routes[op] = fn
}

// Dispatch checks the caller and runs the operation's handler.
func (r *Router) Dispatch(caller socket.Caller, req api.Request, reply func(api.Response)) {
	cid := req.CID
	if !logx.ValidCID(cid) {
		cid = logx.NewCID(r.w.Now())
	}
	call := &Call{Op: req.Op, Caller: caller, CID: cid, TTY: req.TTY && caller.Class == decl.Terminal,
		args: req.Args, log: r.w.Log().WithCID(cid), reply: reply, start: r.w.Now(), r: r}
	if caller.Folder != "" {
		call.log = call.log.WithFolder(caller.Folder)
	}
	if caller.Session != "" {
		// A session's tool call or hook is logged with the session, so the
		// logs show which session asked for what.
		call.log = call.log.WithSession(caller.Session)
	}
	if e := r.w.Refuses(); e != nil {
		call.Fail(e)
		return
	}
	op, ok := r.ops[req.Op]
	if e := r.checkPlugin(caller, req.PV); !ok && req.PV != 0 && e != nil {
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
		call.Unplaced()
		return
	}
	if req.Op == coredecl.OpSignal && caller.Hand {
		r.w.Signal(call)
		return
	}
	// The tool process of a session opened by hand is placed by ToolCall.
	if !decl.MayCall(caller.Class, op.Kind, call.TTY) && !(caller.Hand && op.Kind == decl.ToolCall) &&
		!(decl.MayCallAsCommand(caller.Class, op) && !caller.Hand) {
		call.Unattended = decl.MayCallUnattended(caller.Class, op, r.w.Unattended() && !caller.Partial)
		if !call.Unattended {
			e := r.callerError(op)
			if op.Unattended && caller.Class == decl.Terminal {
				e.Message = "N" + decl.NotOwnTerminal[1:] + "; run it in your own terminal on the host, or turn on " +
					coredecl.KeyUnattended.Name() + " to let programs on this host do it."
			}
			r.refuse(call, op, "caller", e)
			return
		}
	}
	if caller.Class == decl.Hook || caller.Class == decl.ToolProcess || caller.Hand {
		e := r.checkPlugin(caller, req.PV)
		if caller.Folder != "" && !caller.Background {
			// A request of an older protocol the warden no longer serves
			// marks the folder as needing a restart; one that is served
			// clears the mark.
			r.w.PluginBehind(caller.Folder, e != nil && req.PV >= 1 && req.PV < r.o.Plugin)
		}
		if e != nil {
			r.refuse(call, op, "plugin_protocol", e)
			return
		}
	}
	r.run(call, op)
}

// checkPlugin refuses a plugin request of a protocol that is not served.
func (r *Router) checkPlugin(c socket.Caller, pv int) *api.Error {
	e := api.CheckPluginAgainst(r.o.Plugin, pv)
	if e != nil && (c.Hand || c.Background) && pv >= 1 && pv < r.o.Plugin { // no service's restart renews it
		e.Message = "This session was opened with an earlier version of nestbox, whose tools are no longer served."
		e.Where = "Open the session again to use nestbox in it."
	}
	return e
}

// run calls the operation's handler.
func (r *Router) run(call *Call, op decl.Op) {
	h := r.routes[op.Name]
	if h == nil {
		call.Fail(&api.Error{Code: api.CodeUnknownOp, Exit: api.ExitError,
			Message: fmt.Sprintf("The operation %q is declared but not served by this warden.", op.Name)})
		return
	}
	r.w.Run(op.Name, func() { h(call) })
	if !call.done && !call.later {
		call.Fail(&api.Error{Code: api.CodeInternal, Message: "The operation gave no answer.", Exit: api.ExitError})
	}
}

// callerError says why the caller may not make the call and where it can.
func (r *Router) callerError(op decl.Op) *api.Error {
	text := "Only the hook program and the tool process of a session nestbox started send this."
	if op.Kind != decl.HookRequest && op.Kind != decl.ToolCall {
		text = refusal.Text(r.o.Decls, op)
	}
	return &api.Error{Code: api.CodeNotAllowed, Exit: api.ExitNotAllowed, Message: text}
}

// toolTexts lays out the answers of the session tools.
func (r *Router) toolTexts() tooltext.Texts {
	return tooltext.Texts{Host: r.o.Host, HostWas: r.hostWas(), Home: r.o.Home, Decls: r.o.Decls, Now: r.w.Now}
}

// refuse answers a refusal: one log line naming the failed check (for plugin
// requests at most once per operation and reason per refusalLogInterval),
// and for a change request a change_refused record.
func (r *Router) refuse(call *Call, op decl.Op, check string, e *api.Error) {
	key := op.Name + "|" + check
	if last, ok := r.refusals[key]; op.Kind != decl.HookRequest && op.Kind != decl.ToolCall || !ok || r.w.Now().Sub(last) >= refusalLogInterval {
		r.refusals[key] = r.w.Now()
		call.log.Warn("core.refuse", "refused_"+check, "a request was refused", "op", op.Name,
			"caller", call.Caller.String(), "why", call.Caller.Why)
	}
	if op.Kind == decl.Change || call.Tool != "" && refusal.OfChangeTool(call.Tool) {
		form, fields := change.RefusedBy(call.Caller, check)
		fields["subject"], fields["op"], fields["tool"], fields["message"] = refusal.Subject(r.o.Decls, op, call.Op, call.Tool, call.args), op.Name, call.Tool, e.Message
		r.w.ChangeRefused(events.Occurrence{Folder: call.Caller.Folder, Form: form, Fields: fields})
	}
	if op.Kind == decl.Read && call.Tool == "" {
		r.w.ReadRefused(op.Name, call.Caller, call.args)
	}
	call.Fail(e)
}

// ToolCall carries out a session tool's call: the tool's declaration
// decides who may call it; a tool of a change operation, or one declared for
// the entry only, is served only to the entry's sessions.
func (r *Router) ToolCall(call *Call) {
	var a coredecl.ToolCallArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	t, ok := r.tools[a.Name]
	if !ok {
		call.Fail(&api.Error{Code: api.CodeUnknownOp, Message: fmt.Sprintf("nestbox has no tool %q.", a.Name),
			Exit: api.ExitUsage})
		return
	}
	op := r.ops[t.Op]
	call.Tool, call.Op, call.args = t.Name, t.Op, a.Args
	if call.Caller.Hand && !r.placeHand(call, t, op) {
		return
	}
	if call.Caller.Class != decl.ToolProcess && !call.Caller.Hand {
		r.refuse(call, op, "caller", r.callerError(r.ops[coredecl.OpToolCall]))
		return
	}
	// A change is asked for only from the entry, whatever the tool's
	// declaration says: the rule belongs to change operations. What a session asked
	// for itself it answers in any folder.
	if t.OwnOnly {
		var c change.IDArgs
		if _ = json.Unmarshal(a.Args, &c); !r.w.MayAnswer(call.Caller, c.ID) {
			r.refuse(call, op, "not_own", change.NotYours())
			return
		}
	} else if (t.EntryOnly || op.Kind == decl.Change) && call.Caller.Folder != EntryFolder {
		r.refuse(call, op, "not_entry", change.NotFromHere())
		return
	}
	if t.Render != nil {
		call.text = r.toolTexts().Rendered(t.Name, t.Render)
		call.text.After = t.After
	} else if c, ok := decl.CommandNamed(r.o.Decls, t.Command); ok {
		text, args, err := r.toolTexts().AsCommand(c, a.Args)
		if err != nil {
			call.FailErr(logx.Code(err, api.CodeBadArgs))
			return
		}
		text.Before, text.After = t.Before, t.After
		call.text, call.args = text, args
	}
	r.run(call, op)
}

// placeHand places the tool call of a session opened by hand: in a listed
// folder it is that folder's session, for all but what needs a service's
// session or changes settings; outside every listed folder it may ask only.
// Anything else is refused as out of scope. False: refused.
func (r *Router) placeHand(call *Call, t decl.Tool, op decl.Op) bool {
	id, service := r.w.HandSession(call.Caller.Session)
	if service { // a service's session left without its service: as before
		r.refuse(call, op, "caller", r.callerError(r.ops[coredecl.OpToolCall]))
		return false
	}
	r.w.HandPlaced(call.Caller)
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
	case (t.EntryOnly || op.Kind == decl.Change) && !t.OwnOnly && p.Listed && !p.Entry:
		return true // refused as in any session of the folder, below
	case p.Listed:
		e.Message = "This session was opened by hand, and that needs a session of nestbox's service."
		e.Where = "Do it in a session of the folder in the Claude app, or run nestbox in a terminal on the host."
	case call.Caller.Dir == "":
		e.Message = "nestbox could not read which folder this session runs in, so it can only ask, not act."
		e.Where = "Try again, or open the session again in a listed folder."
	}
	r.refuse(call, op, "scope", e)
	return false
}

// CodeScope is the code of a call refused for where its session is: one
// opened by hand outside the listed folders that does more than read.
const CodeScope = "scope"

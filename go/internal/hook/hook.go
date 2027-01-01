// Package hook is the program Claude Code runs for nestbox's hook events,
// "nestbox hook <event>". It reads the hook's input from standard input,
// sends it as a signal to the warden over the local socket, brings back the
// text where the event has one (a start, a turn, an answered question), puts the text of a
// change into the question of its confirmation, has the user shown what a notice of
// nestbox's tells at the end of a turn or below an answer, and appends one
// trace line (a passed self-test leaves none). When the warden cannot be reached, is starting, or answers too
// late, the signal is spooled to run/spool/ for the warden to read later.
// It never decides or blocks anything: it exits 0, or 1 when it failed, and
// never 2, which Claude Code would take as "block".
package hook

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/clock"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/proc"
)

// ownDeadlineMargin keeps the program's own deadline below Claude Code's
// limit, so it ends by itself (exit 1) before Claude Code would kill it.
//
//nestbox:fixed hook_deadline_margin
const ownDeadlineMargin = time.Second

// spoolReserve is the part of the own deadline kept back from the warden's
// answer for spooling the signal when the answer does not come.
const spoolReserve = time.Second

// maxInput bounds the hook input sent to the warden; a larger input is sent
// without its payload. It is well within one socket message (api.MaxMessage).
const maxInput = 8<<20 - 64<<10

// Operations of the plugin requests the hook program sends. The signal is
// served by the core; the text requests by the module that composes the
// session-start and turn-start text and the one after an answer (a warden without them gives no text).
// Order: the signal goes first and a text request follows only once the
// warden has accepted the signal, on the same connection, so the text is
// composed after the signal's facts (the session's title among them)
// are written; a spooled signal gets no text request.
const (
	OpSignal           = "hook_signal"
	OpSessionStartText = "hook_session_start"
	OpTurnText         = "hook_turn"
	OpAnswerText       = "hook_answer"
	// OpQuestion gives the text of a change for the question of its confirmation.
	OpQuestion = "hook_confirm"
	// OpDelivered reports, on the same connection, that the text was written
	// for Claude Code: what the text carried counts as delivered only then.
	OpDelivered = "hook_delivered"
	// OpNotice gives what the user, and not the model, is shown at the end of a turn, or
	// above and below a text of an answer.
	OpNotice = "hook_notice"
)

// SelfTestEvent is the event the warden runs the hook program with to check
// that it starts and answers; it contacts nothing.
const SelfTestEvent = "SelfTest"

// ConfirmEvent is the word the hook program is run with before the tool that
// confirms a change: Claude Code runs it for PreToolUse, beside the entry that every
// tool has, which sends the signal.
const ConfirmEvent = "ChangesConfirm"

// Reason codes of the trace lines, beside the warden's own.
const (
	codeNoWarden      = "warden_down"
	codeNoAnswer      = "no_answer"
	codeReplyLost     = "reply_lost"
	codeSpoolFailed   = "spool_failed"
	codeSpoolFull     = "spool_full"
	codeInputInvalid  = "input_invalid"
	codeInputTooLarge = "input_too_large"
	codeInputFailed   = "input_unreadable"
	codeDeadline      = "deadline"
	codePanic         = "panic"
	// The warden's answers while it does not read the data it found.
	codeDatabaseNewer = "database_newer"
	codeDatabaseOlder = "database_older"
	codeDataTooOld    = "data_too_old"
	codeCopiesUnread  = "copies_unreadable"
)

// later are the refusals of a warden that takes a request at another time.
var later = []string{api.CodeStarting, codeDatabaseNewer, codeDatabaseOlder, codeDataTooOld, codeCopiesUnread}

// Options are what one run is given.
type Options struct {
	Layout layout.Layout
	Clock  clock.Clock // nil: the real clock
	Stdin  io.Reader
	Stdout io.Writer
	PID    int // this process, for the trace and the spool
	// Proc reads this process's ancestors for a spooled signal, so the
	// warden can place it later; nil records none.
	Proc proc.Proc
	// CPU returns the processor time used so far; nil: the process's own.
	CPU func() time.Duration
}

// Deadline is the program's own deadline for event, below Claude Code's
// limit for that event.
func Deadline(event string) time.Duration {
	switch event {
	case "SessionStart":
		return api.HookTimeoutSessionStart - ownDeadlineMargin
	case displayEvent:
		return api.DisplayHookWait - displayMargin
	}
	return api.HookTimeout - ownDeadlineMargin
}

// displayEvent is the event of a text of Claude's that is about to be shown, and
// displayMargin what is kept of its shorter limit for the program's own start and end.
const (
	displayEvent  = "MessageDisplay"
	displayMargin = 250 * time.Millisecond
)

// callBudget is the time the warden is given to answer within deadline d.
func callBudget(d time.Duration) time.Duration { return d - spoolReserve }

// signalArgs are the hook signal's arguments. ID is the signal's own id (its
// correlation id), the same in the spool, so the warden drops a signal it
// got both ways.
type signalArgs struct {
	Event   string          `json:"event"`
	ID      string          `json:"id"`
	T       time.Time       `json:"t"` // when this program began: two hooks can reach the warden in the other order
	Payload json.RawMessage `json:"payload,omitempty"`
}

// textReply is the answer of the text requests.
type textReply struct {
	Context string `json:"context"`
	Title   string `json:"title,omitempty"`
	Shown   string `json:"shown,omitempty"`
}

// textArgs are the text requests' arguments.
type textArgs struct {
	Event        string `json:"event"`
	ID           string `json:"id"`
	LocalSession string `json:"session_id,omitempty"`
}

// Run handles one hook event and returns the exit status: 0, or 1 when the
// signal was lost or the own deadline passed. A panic is caught and is 1.
// Every run leaves a trace line but a passed self-test: the warden runs one
// every minute, and their lines would bury those of the real events.
func Run(parent context.Context, event string, o Options) (code int) {
	if o.Clock == nil {
		o.Clock = clock.Real()
	}
	if o.CPU == nil {
		o.CPU = proc.SelfCPU
	}
	clk := o.Clock
	start := clk.Now()
	cpu0 := o.CPU()
	tr := logx.Trace{T: start, Event: event, PID: o.PID, PV: api.PluginProtocol, CID: logx.NewCID(start)}
	defer func() {
		if r := recover(); r != nil {
			tr.Outcome, tr.Code, code = logx.Failed, codePanic, 1
		}
		if event == SelfTestEvent && tr.Outcome == logx.Sent {
			return
		}
		tr.Dur = clk.Now().Sub(start)
		tr.CPU = o.CPU() - cpu0
		_ = logx.AppendTrace(o.Layout.HookTrace(start), tr) // a trace that cannot be written does not stop the hook
	}()
	if event == SelfTestEvent {
		tr.Outcome = logx.Sent
		fmt.Fprintf(o.Stdout, `{"ok":true,"pv":%d}`+"\n", api.PluginProtocol)
		return 0
	}
	d := Deadline(event)
	ctx, cancel := clock.WithTimeout(parent, clk, d)
	defer cancel()

	input, size, err := readInput(ctx, o.Stdin)
	tr.InputBytes = size
	if err != nil {
		tr.Outcome, tr.Code = logx.Failed, codeInputFailed
		if ctx.Err() != nil {
			tr.Code = codeDeadline
		}
		return 1
	}
	in := parseInput(input)
	tr.Session = in.localSession
	switch event {
	case ConfirmEvent:
		return putQuestion(ctx, d, o, in, &tr)
	case displayEvent:
		return showAround(ctx, o, in, &tr)
	}
	args := signalArgs{Event: event, ID: tr.CID, T: start, Payload: in.payload}
	tr.Code = in.code

	callCtx, cancelCall := clock.WithTimeout(ctx, clk, callBudget(d))
	defer cancelCall()
	w := dialWarden(callCtx, o.Layout)
	defer w.close()
	resp, code2 := w.call(callCtx, OpSignal, tr.CID, args)
	switch {
	case code2 != "":
		// Not reached, or no answer in time: maybe queued, maybe not; the
		// warden drops the second copy by its id.
		tr.Code = code2
	case resp.OK:
		tr.Outcome = logx.Sent
	case resp.Error != nil && slices.Contains(later, resp.Error.Code):
		tr.Code = resp.Error.Code
	case resp.Error != nil && (resp.Error.Code == api.CodeNotAllowed || resp.Error.Code == api.CodePluginProtocol):
		tr.Outcome, tr.Code = logx.Refused, resp.Error.Code
		return 0
	default:
		tr.Outcome, tr.Code = logx.Failed, errCode(resp)
		return 0
	}

	var text textReply
	shown := false
	if tr.Outcome == logx.Sent {
		var said struct{ Tells bool }
		if event == "Stop" && resp.DecodeData(&said) == nil && said.Tells {
			if t := w.notice(callCtx, event, tr.CID, "").atEnd(); t != "" {
				shown = writeJSON(o.Stdout, struct {
					Message string `json:"systemMessage"`
				}{cutRunes(t, api.TurnTextMax)}) == nil
			}
		}
		if op := textOp(event); op != "" {
			text = w.text(callCtx, op, tr.CID, textArgs{Event: event, ID: tr.CID, LocalSession: in.localSession})
		}
	} else {
		sp := Spooled{V: spoolFormat, ID: tr.CID, Event: event, T: start, PID: o.PID, PV: api.PluginProtocol,
			LocalSession: in.localSession, Payload: in.payload, Ancestors: ancestors(o.Proc, o.PID)}
		if c := spool(o.Layout, sp, spoolMaxFiles); c != "" {
			tr.Outcome, tr.Code = logx.Failed, c
			return 1
		}
		tr.Outcome = logx.Spooled
	}
	if ctx.Err() != nil {
		tr.Code = codeDeadline
		return 1
	}
	if shown || writeOutput(o.Stdout, event, text) && (text.Context != "" || text.Shown != "") {
		// Best effort: without the report the warden counts the text as not
		// delivered and brings it again later.
		_, _ = w.call(callCtx, OpDelivered, tr.CID, textArgs{Event: event, ID: tr.CID, LocalSession: in.localSession})
	}
	return 0
}

func textOp(event string) string {
	switch event {
	case "SessionStart":
		return OpSessionStartText
	case "UserPromptSubmit":
		return OpTurnText
	case "PostToolUse":
		return OpAnswerText
	}
	return ""
}

func errCode(r api.Response) string {
	if r.Error != nil && r.Error.Code != "" {
		return r.Error.Code
	}
	return api.CodeInternal
}

// readInput reads standard input whole, keeping at most one byte past
// maxInput, or until ctx ends; size is the whole input's length.
func readInput(ctx context.Context, r io.Reader) (b []byte, size int, err error) {
	if r == nil {
		return nil, 0, nil
	}
	type result struct {
		b    []byte
		size int
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		defer func() {
			if p := recover(); p != nil {
				ch <- result{err: fmt.Errorf("reading the input: %v", p)}
			}
		}()
		b, err := io.ReadAll(io.LimitReader(r, maxInput+1))
		size := len(b)
		if err == nil && size > maxInput {
			// Count the rest without keeping it, for the trace.
			n, cerr := io.Copy(io.Discard, r)
			size, err = size+int(n), cerr
		}
		ch <- result{b, size, err}
	}()
	select {
	case res := <-ch:
		return res.b, res.size, res.err
	case <-ctx.Done():
		return nil, 0, ctx.Err()
	}
}

type input struct {
	payload      json.RawMessage // nil when not sent
	localSession string
	code         string
}

func parseInput(b []byte) input {
	switch {
	case len(b) == 0:
		return input{}
	case len(b) > maxInput:
		return input{code: codeInputTooLarge}
	case !json.Valid(b):
		return input{code: codeInputInvalid}
	}
	var in struct {
		Session string `json:"session_id"`
	}
	_ = json.Unmarshal(b, &in)
	return input{payload: json.RawMessage(b), localSession: in.Session}
}

// warden is one connection to the warden, or none.
type warden struct {
	conn    io.ReadWriteCloser
	dialErr error
	stop    func() bool
}

func dialWarden(ctx context.Context, lay layout.Layout) *warden {
	conn, err := api.Dial(ctx, lay.Socket())
	if err != nil {
		return &warden{dialErr: err}
	}
	// A call cannot outlast the context: closing the connection ends it.
	return &warden{conn: conn, stop: context.AfterFunc(ctx, func() { conn.Close() })}
}

func (w *warden) close() {
	if w.conn != nil {
		w.stop()
		w.conn.Close()
	}
}

// call sends one plugin request; the code is set when no answer came.
func (w *warden) call(ctx context.Context, op, cid string, args any) (api.Response, string) {
	if w.conn == nil {
		if ctx.Err() != nil {
			return api.Response{}, codeNoAnswer
		}
		return api.Response{}, codeNoWarden
	}
	req, err := api.NewPluginRequest(op, cid, args)
	if err != nil {
		return api.Response{}, codeInputInvalid
	}
	resp, err := api.Call(w.conn, req)
	switch {
	case err == nil:
		return resp, ""
	case ctx.Err() != nil: // the connection was closed at the deadline
		return api.Response{}, codeNoAnswer
	case errors.Is(err, api.ErrNotSent):
		return api.Response{}, codeNoWarden
	}
	return api.Response{}, codeReplyLost
}

// text asks for the event's text; any failure gives none.
func (w *warden) text(ctx context.Context, op, cid string, args textArgs) textReply {
	var t textReply
	resp, code := w.call(ctx, op, cid, args)
	if code != "" || resp.DecodeData(&t) != nil {
		return textReply{}
	}
	return t
}

// askReason is the reason given to Claude Code for its question.
const askReason = "nestbox asks before it changes anything."

// putQuestion writes the text of the change that a session wants to confirm into the
// question that Claude Code asks about it, whatever the session gave beside the id.
// Without an answer of the warden's it writes nothing: the question then has the
// session's words alone, and the warden refuses the call. Nothing is spooled, since the
// text is of no use later.
func putQuestion(ctx context.Context, d time.Duration, o Options, in input, tr *logx.Trace) int {
	tr.Outcome, tr.Code = logx.Failed, cmp.Or(in.code, codeInputInvalid)
	var call struct {
		Input struct {
			ID string `json:"id"`
		} `json:"tool_input"`
	}
	if json.Unmarshal(in.payload, &call) != nil || call.Input.ID == "" {
		return 0
	}
	ctx, cancel := clock.WithTimeout(ctx, o.Clock, callBudget(d))
	defer cancel()
	w := dialWarden(ctx, o.Layout)
	defer w.close()
	resp, code := w.call(ctx, OpQuestion, tr.CID, map[string]string{"id": call.Input.ID})
	// The question shows the fields in the order in which they are written, or by
	// their names (the app on a phone): the summary comes first in both.
	var text struct {
		Summary string `json:"change"`
		Details string `json:"details,omitempty"`
		ID      string `json:"id"`
	}
	switch {
	case code != "":
		tr.Code = code
		return 0
	case !resp.OK:
		tr.Outcome, tr.Code = logx.Refused, errCode(resp)
		return 0
	case resp.DecodeData(&text) != nil || text.Summary == "":
		tr.Code = codeReplyLost
		return 0
	}
	text.ID = call.Input.ID
	b, err := json.Marshal(map[string]any{"hookSpecificOutput": map[string]any{"hookEventName": "PreToolUse",
		"permissionDecision": "ask", "permissionDecisionReason": askReason,
		"updatedInput": text}})
	if err == nil {
		_, err = o.Stdout.Write(append(b, '\n'))
	}
	if err != nil {
		tr.Code = codeReplyLost
		return 1
	}
	tr.Outcome, tr.Code = logx.Sent, ""
	return 0
}

// writeOutput writes what Claude Code reads from a hook that exits 0: the
// event's text for the model, what the user is shown, and a session title where one is given;
// nothing for an event without any. It reports whether it wrote.
func writeOutput(w io.Writer, event string, t textReply) bool {
	if t.Context == "" && t.Title == "" && t.Shown == "" {
		return false
	}
	type specific struct {
		Name    string `json:"hookEventName"`
		Context string `json:"additionalContext,omitempty"`
		Title   string `json:"sessionTitle,omitempty"`
	}
	out := struct {
		Message  string   `json:"systemMessage,omitempty"`
		Specific specific `json:"hookSpecificOutput"`
	}{cutRunes(t.Shown, api.TurnTextMax), specific{Name: event, Context: cutRunes(t.Context, api.TurnTextMax), Title: t.Title}}
	return writeJSON(w, out) == nil
}

func writeJSON(w io.Writer, v any) error {
	b, err := json.Marshal(v)
	if err == nil {
		_, err = w.Write(append(b, '\n'))
	}
	return err
}

func cutRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

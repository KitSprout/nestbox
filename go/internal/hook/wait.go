package hook

import (
	"context"
	"fmt"
	"io"
	"slices"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/clock"
	"nestbox/internal/logx"
	"nestbox/internal/proc"
)

// WaitEvent is the word the hook program is run with to wait for something that is to
// begin a turn in its session. Claude Code runs it beside the session (asyncRewake) at its
// start and at each prompt; it sends no signal.
const WaitEvent = "Wait"

// OpWait is the request that it holds open. The warden answers it with the line that the
// session is to get, or without one where another waits there already.
const OpWait = "hook_wait"

// WaitReply is the answer.
type WaitReply struct {
	Line string `json:"line,omitempty"`
}

const (
	// wakeMargin is how long before Claude Code's limit (api.WakeTimeout) the program ends by itself, so that Claude
	// Code never logs it as one that timed out.
	//
	//nestbox:fixed wake_margin
	wakeMargin = time.Hour
	// wakeAskAgain is the longest wait before a warden that did not answer is asked again;
	// the first is wakeAskFirst.
	//
	//nestbox:fixed wake_ask_again
	wakeAskAgain = 20 * time.Second
	wakeAskFirst = time.Second
	// parentLook is how often it looks whether its session is still there.
	parentLook = 5 * time.Second
	dialWait   = 2 * time.Second
)

// Wakes is the exit status by which Claude Code gives the session what the program wrote to
// its standard error. It is returned in one place alone: every other end is 0 or 1.
const Wakes = 2

// Wait holds a request to the warden open until there is a line for the session, writes that
// to standard error and returns Wakes. It returns 0 where another one waits there already,
// where the session is gone, and at its own limit.
//
// parent is the process above it, Claude Code itself: one that is killed hard leaves the
// program behind, below another process.
func Wait(ctx context.Context, o Options, stderr io.Writer, parent func() int) (code int) {
	if o.Clock == nil {
		o.Clock = clock.Real()
	}
	if o.CPU == nil {
		o.CPU = proc.SelfCPU
	}
	start, above := o.Clock.Now(), parent()
	tr := logx.Trace{T: start, Event: WaitEvent, PID: o.PID, PV: api.PluginProtocol, CID: logx.NewCID(start), Outcome: logx.Sent}
	defer func() {
		if r := recover(); r != nil {
			tr.Outcome, tr.Code, code = logx.Failed, codePanic, 1
		}
		tr.Dur, tr.CPU = o.Clock.Now().Sub(start), o.CPU()
		_ = logx.AppendTrace(o.Layout.HookTrace(o.Clock.Now()), tr)
	}()
	ctx, cancel := clock.WithTimeout(ctx, o.Clock, api.WakeTimeout-wakeMargin)
	defer cancel()
	b, size, err := readInput(ctx, o.Stdin) // which ends at the latest with the session
	if tr.InputBytes = size; err != nil {
		tr.Outcome, tr.Code = logx.Failed, codeInputFailed
		return 1
	}
	in := parseInput(b)
	tr.Session = in.localSession
	for wait := wakeAskFirst; ; {
		reply, answered := ask(ctx, o, tr.CID, in.localSession, func() bool { return parent() == above })
		switch {
		case parent() != above:
			tr.Code = "session_gone"
			return 0
		case ctx.Err() != nil:
			tr.Code = codeDeadline
			return 0
		case answered.refused != "":
			tr.Outcome, tr.Code = logx.Refused, answered.refused
			return 0
		case !answered.any:
			if answered.held { // by a warden that is gone since, which another follows soon
				wait = wakeAskFirst
			}
			if clock.Sleep(ctx, o.Clock, wait) != nil {
				continue
			}
			wait = min(2*wait, wakeAskAgain)
		case reply.Line == "":
			tr.Code = "waits_already"
			return 0
		default:
			if _, err := fmt.Fprintln(stderr, reply.Line); err != nil {
				tr.Outcome, tr.Code = logx.Failed, codeReplyLost
				return 1
			}
			return Wakes
		}
	}
}

type waited struct {
	any  bool // there is an answer
	held bool // the warden kept the request for a while before it was gone
	// refused is why the warden gives this one nothing, now and later: it is of a session
	// that was gone as the program began, or the warden knows no such request.
	refused string
}

// ask asks the warden once and waits for as long as it holds the request, or until the
// session is gone.
func ask(ctx context.Context, o Options, cid, session string, there func() bool) (r WaitReply, w waited) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	tick := o.Clock.NewTicker(parentLook)
	defer tick.Stop()
	go func() {
		defer func() { _ = recover() }() // a panic would end the program with Wakes
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C():
				if !there() {
					cancel()
					return
				}
			}
		}
	}()
	dctx, cancelDial := clock.WithTimeout(ctx, o.Clock, dialWait)
	conn, err := api.Dial(dctx, o.Layout.Socket())
	cancelDial()
	if err != nil {
		return r, w
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	req, err := api.NewPluginRequest(OpWait, cid, textArgs{Event: WaitEvent, ID: cid, LocalSession: session})
	if err != nil {
		return r, w
	}
	from := o.Clock.Now()
	resp, err := api.Call(conn, req)
	w.held = o.Clock.Now().Sub(from) > wakeAskFirst
	w.any = err == nil && resp.OK && resp.DecodeData(&r) == nil
	if err == nil && !resp.OK && !slices.Contains(later, errCode(resp)) {
		w.refused = errCode(resp)
	}
	return r, w
}

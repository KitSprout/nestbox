package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/clock"
	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/switchlog"
)

// callTimeout bounds one relayed call: a restart waits for its service to stop
// and start again, and a login renewal waits for the person's code. A call
// that outlasts it is answered as lost.
const callTimeout = 10 * time.Minute

// dialTimeout bounds the connect to a socket that exists.
const dialTimeout = 5 * time.Second

// OpToolCall is the warden operation that carries a tool call.
const OpToolCall = "tool_call"

// Reason codes of a call that could not be relayed, beside the warden's own.
const (
	codeNoWarden   = "warden_down"
	codeNotInstall = "not_installed"
	codeOtherUser  = "other_user"
	codeLost       = "reply_lost"
	codeTimeout    = "no_answer"
	codeBadReply   = "bad_reply"
)

// callArgs are the arguments of the tool call operation.
type callArgs struct {
	Name string          `json:"name"`
	Args json.RawMessage `json:"args,omitempty"`
}

// result is what a call comes to: the text for the session, whether it
// is an error, and the reply's structured form when the tool has one.
type result struct {
	text       string
	isError    bool
	structured json.RawMessage
	code       string // the reason code, for the trace
}

func failed(code, text string) result { return result{text: text, isError: true, code: code} }

// relay sends tool calls to the warden, each on its own connection.
type relay struct {
	lay layout.Layout
	clk clock.Clock
}

// call relays one tool call and returns the tool's answer. Nothing fails the
// process: a warden that cannot be reached, is starting or refuses is an
// answer with the reason, in words that say what to do.
func (r relay) call(ctx context.Context, cid, name string, args json.RawMessage) result {
	return r.send(ctx, OpToolCall, cid, callArgs{Name: name, Args: args})
}

// ask sends one of the tool process's own requests and reads the answer into
// reply; a result that is an error says why there is none.
func (r relay) ask(ctx context.Context, op, cid string, args, reply any) result {
	res := r.send(ctx, op, cid, args)
	if !res.isError {
		if err := json.Unmarshal(res.structured, reply); err != nil {
			return failed(codeBadReply, "Could not understand nestbox's answer.")
		}
	}
	return res
}

// send sends one request. One that a job stands before is sent again until the
// job has ended.
func (r relay) send(ctx context.Context, op, cid string, args any) result {
	wctx, cancel := clock.WithTimeout(ctx, r.clk, callTimeout)
	defer cancel()
	for {
		res, job := r.try(ctx, op, cid, args)
		if job == "" {
			return res
		}
		if clock.Sleep(wctx, r.clk, api.AskAgain) != nil {
			return failed(codeTimeout, "This request was not begun: it waits for "+api.JobEnd(job)+". Try again when it has ended.")
		}
	}
}

// try sends the request once; job names what it has to wait for, and nothing was
// done then.
func (r relay) try(ctx context.Context, op, cid string, args any) (res result, job string) {
	dctx, cancel := clock.WithTimeout(ctx, r.clk, dialTimeout)
	conn, err := api.Dial(dctx, r.lay.Socket())
	cancel()
	if err != nil {
		return r.dialFailed(err), ""
	}
	defer conn.Close()
	cctx, cancelCall := clock.WithTimeout(ctx, r.clk, callTimeout)
	defer cancelCall()
	// The context's end closes the connection, which ends a call waiting for
	// the answer.
	stop := context.AfterFunc(cctx, func() { conn.Close() })
	defer stop()

	req, err := api.NewPluginRequest(op, cid, args)
	if err != nil {
		return failed(api.CodeBadArgs, "The arguments of this request could not be sent: "+err.Error()+"."), ""
	}
	resp, err := api.Call(conn, req)
	switch {
	case err == nil:
	case cctx.Err() != nil && ctx.Err() == nil:
		return failed(codeTimeout, "nestbox did not answer in time, and it is not certain whether this "+
			"request finished; check the result with a tool such as status_show first, then try again if needed."), ""
	case errors.Is(err, api.ErrNotSent):
		if why := r.notSent(); why != "" {
			return failed(codeNoWarden, why), ""
		}
		return failed(codeNoWarden, "nestbox's background process cannot be reached right now, so this request was not sent. "+
			"It is briefly unreachable while it restarts; try again in a moment."), ""
	default:
		text := "The connection to nestbox's background process broke during this request, and it is not " +
			"certain whether it finished; check the result with a tool such as status_show first, then try again if needed."
		if why := switchlog.Away(r.lay.SwitchJournal()); why != "" {
			text += " The reason: " + why + "."
		}
		return failed(codeLost, text), ""
	}
	if resp.OK && resp.WaitingFor != "" {
		return result{}, resp.WaitingFor
	}
	return answer(resp), ""
}

// answer turns the warden's response into a result.
func answer(resp api.Response) result {
	if !resp.OK {
		e := resp.Error
		if e == nil {
			return failed(api.CodeInternal, "nestbox refused this request and gave no reason.")
		}
		text := e.Message
		if e.Where != "" {
			text += " " + e.Where
		}
		if e.Code == api.CodeStarting {
			text = "nestbox cannot place this session yet: its background process or this session's service has " +
				"just started; try again in a moment."
		}
		return failed(e.Code, text)
	}
	if len(resp.Data) == 0 {
		return failed(api.CodePluginProtocol, fmt.Sprintf("nestbox did not answer this tool: the one that runs is older than "+
			"this plugin and does not know plugin protocol version %d; try again after the service restarts on the "+
			"new version.", api.PluginProtocol))
	}
	var pretty json.RawMessage = resp.Data
	var v any
	if err := json.Unmarshal(resp.Data, &v); err != nil {
		return failed(codeBadReply, "Could not understand nestbox's answer.")
	}
	res := result{text: string(resp.Data)}
	if s, ok := v.(string); ok {
		res.text = s
		return res
	}
	if b, err := json.MarshalIndent(v, "", "  "); err == nil {
		res.text = string(b)
	}
	if _, ok := v.(map[string]any); ok {
		res.structured = pretty
	}
	return res
}

// notSent says why no warden took the request, as far as the journal of the
// last switch of versions tells (switchlog.Away); "" when it does not.
func (r relay) notSent() string {
	path := r.lay.SwitchJournal()
	why, j := switchlog.Away(path), switchlog.Current(path)
	switch {
	case why == "":
		return ""
	case j != nil && j.Undriven():
		return why + ". This request was not sent."
	case j != nil:
		return why + ", so this request was not sent. Every service restarts with it; try again in a few minutes."
	}
	return "nestbox's background process is not running, so this request was not sent: " + why + "."
}

// dialFailed names why the socket could not be reached.
func (r relay) dialFailed(err error) result {
	switch {
	case errors.Is(err, fs.ErrPermission):
		return failed(codeOtherUser, "nestbox's background process belongs to another user, so this request was not sent.")
	case errors.Is(err, api.ErrNoWarden):
		if away := fsx.AwayDir(r.lay); away != nil {
			return failed(codeNoWarden, "nestbox's background process is not running, so this request was not sent: "+away.Error()+". It starts by itself once that place is back.")
		}
		if _, serr := os.Stat(r.lay.Data); serr != nil {
			return failed(codeNotInstall, "nestbox is not installed on this host, so this request was not sent.")
		}
		if why := r.notSent(); why != "" {
			return failed(codeNoWarden, why)
		}
		return failed(codeNoWarden, "nestbox's background process is not running, so this request was not sent. It is "+
			"started again by itself; try again in a moment.")
	}
	return failed(codeNoWarden, "nestbox's background process cannot be reached: "+err.Error()+".")
}

// cid makes the correlation id of a call.
func (r relay) cid() string { return logx.NewCID(r.clk.Now()) }

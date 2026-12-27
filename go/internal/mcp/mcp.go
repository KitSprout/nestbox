// Package mcp is `nestbox mcp`, the tool process Claude Code starts under a
// service's session: a JSON-RPC 2.0 server on standard input and output,
// written by hand. It lists the session tools the warden gives it, or while
// there is none those of the declarations compiled into the executable, by the
// session's role, and relays each call to the warden on the local socket.
//
// Claude Code does not retry a tool process that failed for 15 minutes, in
// any session of the same configuration folder, so this process never
// fails: it answers the handshake whether or not the warden is there, says in
// the result of each call it cannot relay why, and ends with 0 when its input
// ends or its context does.
package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"sync"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/clock"
	"nestbox/internal/decl"
	"nestbox/internal/extension"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
)

// Env is what Run needs of its process.
type Env struct {
	Decls   []*decl.Decl // every declaration of the program
	Layout  layout.Layout
	Role    string // NESTBOX_ROLE: RoleEntry, RoleFolder, or RoleHand where it is not set
	Version string // nestbox's version, for the handshake
	Clock   clock.Clock
	Stdin   io.Reader
	Stdout  io.Writer
	Stderr  io.Writer // nil: discarded
	PID     int       // this process, for the trace
	// Folders are the short names of the listed folders, for the commands of
	// extensions that take one; nil: not known.
	Folders func() []string
}

// protocolVersions are the MCP versions this server knows, oldest first: the
// handshake is answered with the client's when it is one of them, else with
// the newest.
var protocolVersions = []string{"2024-11-05", "2025-03-26", "2025-06-18", "2025-11-25"}

func protocolFor(asked string) string {
	if slices.Contains(protocolVersions, asked) {
		return asked
	}
	return protocolVersions[len(protocolVersions)-1]
}

// maxLine bounds one message on standard input; a longer line is answered as
// an invalid request and skipped.
const maxLine = 16 << 20

// JSON-RPC 2.0 error codes.
const (
	codeParse          = -32700
	codeInvalidRequest = -32600
	codeNoMethod       = -32601
	codeInvalidParams  = -32602
	codeInternal       = -32603
)

// Run serves until the input ends or ctx ends, and returns 0 whatever
// happened: any other exit code would only make Claude Code count the tool
// process as failed. Calls still waiting for the warden when the input ends
// are waited for, until ctx ends; a program of an extension still running a
// moment later is ended.
func Run(ctx context.Context, env Env) (code int) {
	errw := env.Stderr
	if errw == nil {
		errw = io.Discard
	}
	if env.Clock == nil {
		env.Clock = clock.Real()
	}
	defer func() {
		if r := recover(); r != nil {
			fmt.Fprintf(errw, "nestbox mcp: internal error: %v\n", r)
		}
		code = 0
	}()
	s := &server{env: env, errw: errw, relay: relay{lay: env.Layout, clk: env.Clock}, tools: decl.ToolsAt(env.Decls, placeOf(env.Role)),
		running: map[string]context.CancelFunc{}}
	watching, stop := context.WithCancel(ctx)
	defer stop()
	first := make(chan struct{})
	go s.follow(watching, first)
	t := env.Clock.NewTimer(firstListWait)
	select {
	case <-first:
	case <-t.C():
	}
	t.Stop()
	s.toolsMu.Lock()
	s.given = true
	s.toolsMu.Unlock()

	lines := make(chan []byte)
	ended := make(chan struct{})
	defer close(ended)
	go read(env.Stdin, lines, ended)
	for {
		select {
		case line, ok := <-lines:
			if !ok {
				t := s.env.Clock.AfterFunc(extension.StopGrace, s.endAll)
				defer t.Stop()
				s.wg.Wait()
				return 0
			}
			s.handle(ctx, line)
		case <-ctx.Done():
			// Claude Code ends the server with a signal: the extensions'
			// programs run in groups of their own and would outlive it.
			s.endAll()
			done := make(chan struct{})
			go func() { s.wg.Wait(); close(done) }()
			t := s.env.Clock.NewTimer(2 * extension.StopGrace)
			defer t.Stop()
			select {
			case <-done:
			case <-t.C():
			}
			return 0
		}
	}
}

type server struct {
	env   Env
	errw  io.Writer
	relay relay

	toolsMu sync.Mutex
	given   bool              // Claude Code may have a list: it is told of another
	tools   []decl.ListedTool // the warden's last list, before the first the declarations'

	outMu sync.Mutex // replies go out one at a time
	wg    sync.WaitGroup

	runMu   sync.Mutex
	running map[string]context.CancelFunc // the extensions' calls, by request id
	ended   bool                          // the input ended
}

// read sends each line of the input to lines, nil for a line over maxLine,
// and closes it at the end of the input or once Run has ended.
func read(in io.Reader, lines chan<- []byte, ended <-chan struct{}) {
	defer close(lines)
	if in == nil {
		return
	}
	r := bufio.NewReaderSize(in, 64<<10)
	for {
		line, tooLong, err := readLine(r)
		if tooLong || len(line) > 0 {
			if tooLong {
				line = nil
			}
			select {
			case lines <- line:
			case <-ended:
				return
			}
		}
		if err != nil {
			return
		}
	}
}

// readLine reads up to and including the next newline, or to the end of the
// input; a line longer than maxLine is skipped whole and reported tooLong.
func readLine(r *bufio.Reader) (line []byte, tooLong bool, err error) {
	for {
		frag, err := r.ReadSlice('\n')
		if !tooLong && len(line)+len(frag) <= maxLine {
			line = append(line, frag...)
		} else {
			tooLong, line = true, nil
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			return line, tooLong, err
		}
	}
}

type message struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

var nullID = json.RawMessage("null")

func (s *server) write(r response) {
	r.JSONRPC = "2.0"
	b, err := json.Marshal(r)
	if err != nil {
		b, _ = json.Marshal(response{JSONRPC: "2.0", ID: r.ID, Error: &rpcError{codeInternal, "nestbox mcp: could not write the reply"}})
	}
	s.outMu.Lock()
	defer s.outMu.Unlock()
	_, _ = s.env.Stdout.Write(append(b, '\n'))
}

func (s *server) reply(id json.RawMessage, result any) { s.write(response{ID: id, Result: result}) }

func (s *server) fail(id json.RawMessage, code int, text string) {
	s.write(response{ID: id, Error: &rpcError{code, text}})
}

// handle answers one line by its method. A notification, and a message that
// is no request, is not answered. An unknown method, the discovery probe
// Claude Code sends before the handshake among them, is "method not found".
func (s *server) handle(ctx context.Context, line []byte) {
	if line == nil {
		s.fail(nullID, codeInvalidRequest, "message too long")
		return
	}
	line = bytes.TrimSpace(line)
	if len(line) == 0 {
		return
	}
	if line[0] == '[' {
		s.fail(nullID, codeInvalidRequest, "batch requests are not supported")
		return
	}
	var m message
	if err := json.Unmarshal(line, &m); err != nil {
		s.fail(nullID, codeParse, "could not parse the JSON")
		return
	}
	if m.Method == "notifications/cancelled" {
		s.cancelled(m.Params)
		return
	}
	if m.Method == "" || len(m.ID) == 0 || bytes.Equal(m.ID, nullID) {
		return
	}
	switch m.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(m.Params, &p)
		s.reply(m.ID, map[string]any{
			"protocolVersion": protocolFor(p.ProtocolVersion),
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": true}},
			"serverInfo":      map[string]any{"name": "nestbox", "version": s.env.Version},
		})
	case "ping":
		s.reply(m.ID, struct{}{})
	case "tools/list":
		s.toolsMu.Lock()
		tools := s.tools
		s.toolsMu.Unlock()
		s.reply(m.ID, map[string]any{"tools": tools})
	case "tools/call":
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.call(ctx, m)
		}()
	default:
		s.fail(m.ID, codeNoMethod, "nestbox mcp has no such method: "+m.Method)
	}
}

// call relays one tools/call and answers with the result as text alone: Claude is
// given the structured form in its place where there is one, at several times the
// size.
func (s *server) call(ctx context.Context, m message) {
	defer func() {
		if r := recover(); r != nil {
			fmt.Fprintf(s.errw, "nestbox mcp: internal error: %v\n", r)
			s.fail(m.ID, codeInternal, "nestbox mcp internal error")
		}
	}()
	var p struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(m.Params, &p); err != nil || p.Name == "" {
		s.fail(m.ID, codeInvalidParams, "tools/call needs a tool name")
		return
	}
	start := s.env.Clock.Now()
	cid := s.relay.cid()
	var res result
	if isExtensionTool(p.Name) {
		ectx, end := s.begin(ctx, m.ID)
		res = s.callExtension(ectx, cid, p.Name, p.Arguments)
		gone := ectx.Err() != nil
		end()
		if gone { // cancelled: no answer is waited for
			s.trace(start, cid, p.Name, res)
			return
		}
	} else {
		res = s.relay.call(ctx, cid, p.Name, p.Arguments)
	}
	out := map[string]any{"content": []map[string]string{{"type": "text", "text": res.text}}, "isError": res.isError}
	s.reply(m.ID, out)
	s.trace(start, cid, p.Name, res)
}

// trace appends the call's line to the tool trace: names, ids and times
// only. A line that cannot be written does not matter to the call.
func (s *server) trace(start time.Time, cid, tool string, res result) {
	tr := logx.Trace{T: start, Tool: tool, PID: s.env.PID, CID: cid, PV: api.PluginProtocol, Outcome: logx.Sent,
		Dur: s.env.Clock.Now().Sub(start)}
	if res.isError {
		tr.Outcome, tr.Code = logx.Failed, res.code
		if res.code == api.CodeNotAllowed || res.code == api.CodePluginProtocol {
			tr.Outcome = logx.Refused
		}
	}
	_ = logx.AppendTrace(s.env.Layout.ToolTrace(start), tr)
}

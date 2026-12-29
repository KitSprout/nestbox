package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/cli/console"
	"nestbox/internal/clocktest"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/extension"
)

// safeBuffer is a buffer the prompt's reader may look into while the command
// writes to it.
type safeBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *safeBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *safeBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

var promptCode = regexp.MustCompile(`\[y/N\] `)

// typist is a terminal's input: each read gives the next line.
type typist struct {
	out   *safeBuffer
	err   *safeBuffer
	lines []func(code string) string
	next  int
}

func (t *typist) Read(p []byte) (int, error) {
	if t.next >= len(t.lines) {
		return 0, io.EOF
	}
	line := t.lines[t.next]("")
	t.next++
	return copy(p, line), nil
}

// say is a typed line; right is yes, wrong an answer that is not yes, each
// with a newline.
func say(s string) func(string) string { return func(string) string { return s + "\n" } }
func right(string) string              { return "y\n" }
func wrong(string) string              { return "n\n" }
func noNewline(string) string          { return "y" }

// warden is a real warden of the test harness, reached the way the socket
// reaches it, with the failures of a socket on demand.
type warden struct {
	t      *testing.T
	h      *coretest.Harness
	sample *coretest.Sample
	caller func(tty bool, op string, args any) api.Response

	calls []api.Request
	down  error          // every call fails with it
	lose  map[string]int // an op: how many replies are lost after the warden handled the request
	skip  map[string]int // an op: how many requests are not sent
}

func newWarden(t *testing.T) *warden {
	t.Helper()
	s := coretest.NewSample()
	h := coretest.New(t, coretest.Options{}, s, updating)
	w := &warden{t: t, h: h, sample: s, lose: map[string]int{}, skip: map[string]int{}}
	w.caller = func(tty bool, op string, args any) api.Response { return h.Call(coretest.Terminal(), tty, op, args) }
	return w
}

// asSession makes the commands run by a session's shell.
func (w *warden) asSession() {
	w.caller = func(tty bool, op string, args any) api.Response { return w.h.Call(coretest.Other(), tty, op, args) }
}

func (w *warden) Call(req api.Request) (api.Response, error) {
	if req.Op == extension.OpList && w.down == nil {
		// Whether a word is an extension's is asked before it is an unknown one, which
		// counts as no request of the command's; there is none here.
		return api.Reply(extension.Listing{Rows: []extension.Listed{}})
	}
	w.calls = append(w.calls, req)
	if w.down != nil {
		return api.Response{}, w.down
	}
	if w.skip[req.Op] > 0 {
		w.skip[req.Op]--
		return api.Response{}, errors.Join(api.ErrNotSent, errors.New("broken pipe"))
	}
	var args any
	if len(req.Args) > 0 {
		args = req.Args
	}
	resp := w.caller(req.TTY, req.Op, args)
	if w.lose[req.Op] > 0 {
		w.lose[req.Op]--
		return api.Response{}, errors.New("reading the reply: connection reset")
	}
	return resp, nil
}

func (w *warden) callsOf(op string) int {
	n := 0
	for _, c := range w.calls {
		if c.Op == op {
			n++
		}
	}
	return n
}

type result struct {
	code     int
	out, err string
}

// run runs a command of the line as a terminal user would, typing the lines.
func (w *warden) run(terminal bool, typed []func(string) string, args ...string) result {
	w.t.Helper()
	return runWith(w.t, w, w.h.W.Declarations(), terminal, typed, nil, args...)
}

func runWith(t *testing.T, c console.Client, decls []*decl.Decl, terminal bool, typed []func(string) string,
	sig chan os.Signal, args ...string) result {
	t.Helper()
	var out, errOut safeBuffer
	env := console.Env{Decls: decls, Client: coretest.Wire(decls, c), Stdin: &typist{out: &out, err: &errOut, lines: typed}, Stdout: &out, Stderr: &errOut,
		Terminal: terminal, Zone: time.UTC}
	clk, stop := clocktest.Pumped()
	defer stop()
	env.Clock = clk
	if sig != nil {
		env.Signals = func() (<-chan os.Signal, func()) { return sig, func() {} }
	}
	code := Run(env, args)
	return result{code, out.String(), errOut.String()}
}

func contains(t *testing.T, what, got string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(got, w) {
			t.Errorf("%s %q lacks %q", what, got, w)
		}
	}
}

func lacks(t *testing.T, what, got string, not ...string) {
	t.Helper()
	for _, w := range not {
		if strings.Contains(got, w) {
			t.Errorf("%s %q has %q", what, got, w)
		}
	}
}

// pendingChange has the sample module propose a change as a terminal user
// would, and returns its id.
func (w *warden) pendingChange(target, value string) string {
	w.t.Helper()
	resp := w.h.Call(coretest.Terminal(), true, "sample_set", coretest.SampleArgs{Target: target, Value: value})
	var p struct {
		ID    string `json:"id"`
		State string `json:"state"`
	}
	w.h.Decode(resp, &p)
	if p.State != "pending" {
		w.t.Fatalf("the change is %q: %+v", p.State, resp)
	}
	return p.ID
}

func (w *warden) stateOf(id string) string {
	w.t.Helper()
	var s struct {
		State string `json:"state"`
	}
	w.h.Decode(w.h.Call(coretest.Terminal(), false, "changes_status", map[string]string{"id": id}), &s)
	return s.State
}

// updating is the command update as the program declares it, with nothing behind it.
var updating = coretest.Declaring{Module: "updating", Answers: map[string]any{"update_run": map[string]string{"text": "Nothing to check."}}, Decls: func(d *decl.Decl) {
	d.Op(decl.Op{Name: "update_run", Kind: decl.Action, Unattended: true, Args: struct{}{}, Reply: struct{}{}, Doc: "Update."})
	d.Noun("update", "Updating.")
	d.Command(decl.Command{Name: "update", JSON: api.UpdateResult{}, Schema: 4, TextOfReply: true, NoFields: true, Brief: "update", Help: "Update.",
		Synopsis: "nestbox update", Kind: decl.CommandAction, Op: "update_run", Group: "update", Examples: []decl.Example{{Line: "nestbox update", Doc: "Update."}},
		Render: func(reply json.RawMessage, out decl.Out) error {
			var r struct {
				Text string `json:"text"`
			}
			err := json.Unmarshal(reply, &r)
			out.Line(0, 2, r.Text)
			return err
		}})
}}

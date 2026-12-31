package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// command is one program to start. Without Env it inherits its starter's:
// in a session, that session's.
type command struct {
	Args  []string `json:"args"`
	Env   []string `json:"env,omitempty"`
	Stdin string   `json:"stdin,omitempty"`
}

// sample is what one run gave: its time from the start of the process to its
// end, as whoever started it waits for it.
type sample struct {
	MS   float64 `json:"ms"`
	Exit int     `json:"exit"` // -1: it did not start
	Out  string  `json:"out"`
	Err  string  `json:"err"`
}

func run(ctx context.Context, c command) sample {
	cmd := exec.CommandContext(ctx, c.Args[0], c.Args[1:]...)
	cmd.Env = c.Env
	cmd.Stdin = strings.NewReader(c.Stdin)
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	start := time.Now()
	err := cmd.Run()
	s := sample{MS: float64(time.Since(start).Nanoseconds()) / 1e6, Out: out.String(), Err: errOut.String()}
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			s.Err += err.Error()
		}
		s.Exit = -1
		if cmd.ProcessState != nil {
			s.Exit = cmd.ProcessState.ExitCode()
		}
	}
	return s
}

// The warden takes a hook or a tool call only from a process of a session it
// knows, so those are started by a runner inside each host's session. It
// connects here and runs one command at a time as it is told.
type hub struct{ l net.Listener }

func listen(socket string) (*hub, error) {
	l, err := net.Listen("unix", socket)
	return &hub{l}, err
}

func (h *hub) close() { h.l.Close() }

type runner struct {
	side string
	conn net.Conn
	in   *json.Decoder
}

func (h *hub) accept() (*runner, error) {
	conn, err := h.l.Accept()
	if err != nil {
		return nil, err
	}
	r := &runner{conn: conn, in: json.NewDecoder(bufio.NewReader(conn))}
	if err := r.in.Decode(&r.side); err != nil {
		conn.Close()
		return nil, err
	}
	return r, nil
}

func (r *runner) close() { r.conn.Close() }

func (r *runner) run(ctx context.Context, c command) (sample, error) {
	var s sample
	// A cancelled run closes the connection, which ends the wait below and
	// the runner in the session.
	defer context.AfterFunc(ctx, func() { r.conn.Close() })()
	if err := json.NewEncoder(r.conn).Encode(c); err != nil {
		return s, err
	}
	return s, r.in.Decode(&s)
}

// serve is the runner's own side of the connection, until it closes.
func serve(socket, side string) error {
	conn, err := net.Dial("unix", socket)
	if err != nil {
		return err
	}
	defer conn.Close()
	out := json.NewEncoder(conn)
	if err := out.Encode(side); err != nil {
		return err
	}
	in := json.NewDecoder(bufio.NewReader(conn))
	for {
		var c command
		if in.Decode(&c) != nil {
			return nil
		}
		if err := out.Encode(run(context.Background(), c)); err != nil {
			return err
		}
	}
}

// job is one case on one side, by their places in their lists.
type job struct{ c, side, runs int }

// rounds is the order of all runs: every round has each job once while it
// still has runs left, shuffled, so what the machine does meanwhile meets
// every case and every side alike.
func rounds(jobs []job) [][]job {
	var out [][]job
	for i := 0; ; i++ {
		var round []job
		for _, j := range jobs {
			if i < j.runs {
				round = append(round, j)
			}
		}
		if len(round) == 0 {
			return out
		}
		rand.Shuffle(len(round), func(a, b int) { round[a], round[b] = round[b], round[a] })
		out = append(out, round)
	}
}

// takenHooks counts the hooks a host's trace lines say the warden took. A
// hook it refused, or that found no warden, ends well too, and its time is
// then not the one asked for. Hooks from before the measuring began do not
// count: the session's own may have found the warden still starting.
func takenHooks(dir string, begun time.Time) (int, error) {
	files, err := filepath.Glob(filepath.Join(dir, "hooks-*.jsonl"))
	if err != nil {
		return 0, err
	}
	n, other := 0, map[string]int{}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			return 0, err
		}
		for line := range bytes.Lines(b) {
			var t struct {
				T                    time.Time
				Event, Outcome, Code string
			}
			if err := json.Unmarshal(line, &t); err != nil {
				return 0, fmt.Errorf("%s: %w", f, err)
			}
			switch {
			case t.Event == "SelfTest", t.T.Before(begun.Truncate(time.Millisecond)):
			case t.Outcome == "sent":
				n++
			default:
				other[t.Outcome+" ("+t.Code+")"]++
			}
		}
	}
	for what, times := range other {
		return n, fmt.Errorf("%d hooks were not taken by the warden: %s", times, what)
	}
	return n, nil
}

// absent says whether what was wrong with a case's trial on the old side
// means that version does not have it: a command, a tool or a hook it does
// not know. Anything else is a failure of the measuring.
func absent(wrong string) bool {
	return strings.HasPrefix(wrong, "exit 2 ") || strings.Contains(wrong, "has no tool") ||
		strings.Contains(wrong, "There is no tool") || strings.Contains(wrong, "the plugin has no such hook")
}

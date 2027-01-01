package coretest

import (
	"errors"
	"slices"
	"sync"
	"testing"

	"nestbox/internal/core/serverholder"
	"nestbox/internal/ipc"
)

// FakeHolder stands in for a holder of folders' servers beside the keeper, as Claude
// Code's own service may be one day. It takes what the interface has and nothing else:
// it knows no hold, no desired state and no disabled folder. What it is asked it does at
// once and tells of it, unless it is Slow; a server's process is a pid of its own.
type FakeHolder struct {
	T testing.TB
	// PID is the parent of its servers.
	PID int
	// Slow has it do nothing until Do.
	Slow bool
	// NoOutput has it refuse every question for output.
	NoOutput bool

	mu      sync.Mutex
	folders []string
	tell    func(ipc.ServiceProc)
	asked   []string // "start work", in order
	todo    []func()
	servers map[string]*fakeServer
	nextPID int
}

type fakeServer struct {
	spec  ipc.LaunchSpec
	state ipc.ServiceProc
	out   serverholder.Output
}

// NewFakeHolder is a holder of the servers of folders, none of which runs. Its process
// numbers are such as no system gives, since tests ask for real processes beside them.
func NewFakeHolder(t testing.TB, folders ...string) *FakeHolder {
	return &FakeHolder{T: t, PID: 5_000_700, folders: folders, servers: map[string]*fakeServer{}, nextPID: 5_007_000}
}

var _ serverholder.Other = (*FakeHolder)(nil)

func (h *FakeHolder) Holds(folder string) bool { return slices.Contains(h.folders, folder) }

func (h *FakeHolder) Parent() int { return h.PID }

// Connect gives the servers it had for the warden before.
func (h *FakeHolder) Connect(tell func(ipc.ServiceProc)) []serverholder.Held {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.tell = tell
	var out []serverholder.Held
	for _, folder := range h.folders {
		if s := h.servers[folder]; s != nil {
			out = append(out, serverholder.Held{Spec: s.spec, State: s.state})
		}
	}
	return out
}

func (h *FakeHolder) Start(spec ipc.LaunchSpec) {
	h.ask("start", spec.Name, func() {
		if s := h.servers[spec.Name]; s == nil || s.state.State != ipc.StateRunning {
			h.run(spec)
		}
	})
}

func (h *FakeHolder) Stop(folder string) {
	h.ask("stop", folder, func() {
		if s := h.servers[folder]; s != nil && s.state.State != ipc.StateStopped {
			h.end(s, ipc.StateStopped, 0, true)
		}
	})
}

func (h *FakeHolder) Restart(spec ipc.LaunchSpec) {
	h.ask("restart", spec.Name, func() {
		if s := h.servers[spec.Name]; s != nil {
			h.end(s, ipc.StateExited, 0, true)
		}
		h.run(spec)
	})
}

func (h *FakeHolder) Output(folder string, done func(serverholder.Output)) {
	h.mu.Lock()
	s, refuse := h.servers[folder], h.NoOutput
	h.mu.Unlock()
	if s == nil || refuse {
		done(serverholder.Output{Err: errors.New("no output")})
		return
	}
	done(s.out)
}

// ask notes a request and does it, at once or with Do.
func (h *FakeHolder) ask(what, folder string, do func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.Holds(folder) {
		h.T.Errorf("the holder was asked to %s %q, whose server is not its", what, folder)
		return
	}
	h.asked = append(h.asked, what+" "+folder)
	if h.Slow {
		h.todo = append(h.todo, do)
		return
	}
	do()
}

// Do carries out what a slow holder was asked so far.
func (h *FakeHolder) Do() {
	h.mu.Lock()
	defer h.mu.Unlock()
	todo := h.todo
	h.todo = nil
	for _, do := range todo {
		do()
	}
}

// run starts a server and end ends one; the lock is held.
func (h *FakeHolder) run(spec ipc.LaunchSpec) {
	h.nextPID++
	s := h.servers[spec.Name]
	if s == nil {
		s = &fakeServer{}
		h.servers[spec.Name] = s
	}
	s.spec = spec
	s.state = ipc.ServiceProc{Service: spec.Service, State: ipc.StateRunning, PID: h.nextPID, PGID: h.nextPID,
		SpecID: spec.SpecID, Restarts: s.state.Restarts}
	s.out.Runs = append(s.out.Runs, ipc.OutputRun{PID: h.nextPID, Stdout: len(s.out.Stdout), Stderr: len(s.out.Stderr)})
	h.tell(s.state)
}

func (h *FakeHolder) end(s *fakeServer, state string, code int, asked bool) {
	s.state.State, s.state.PID, s.state.PGID, s.state.ExitCode, s.state.Asked = state, 0, 0, &code, asked
	h.tell(s.state)
}

// Exit ends the folder's server by itself; the holder starts it again.
func (h *FakeHolder) Exit(folder string, code int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	s := h.servers[folder]
	h.end(s, ipc.StateExited, code, false)
	s.state.Restarts++
	h.run(s.spec)
}

// Fails ends the folder's server by itself; the holder starts it again after a while, with
// Again, unless it is stopped before.
func (h *FakeHolder) Fails(folder string, code int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.end(h.servers[folder], ipc.StateExited, code, false)
	h.end(h.servers[folder], ipc.StateBackoff, code, false)
}

// Again starts the server that Fails ended, and reports whether it was still to be.
func (h *FakeHolder) Again(folder string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	s := h.servers[folder]
	if s.state.State != ipc.StateBackoff {
		return false
	}
	s.state.Restarts++
	h.run(s.spec)
	return true
}

// Ends has the folder's server stopped by somebody else; the holder leaves it so.
func (h *FakeHolder) Ends(folder string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.end(h.servers[folder], ipc.StateStopped, 0, false)
}

// Prints adds to what the folder's server printed.
func (h *FakeHolder) Prints(folder, stdout string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.servers[folder].out.Stdout = append(h.servers[folder].out.Stdout, stdout...)
}

// Asked lists what the holder was asked since the last call, as "start work".
func (h *FakeHolder) Asked() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := h.asked
	h.asked = nil
	return out
}

// Runs is the pid of the folder's running server, 0 when none runs, and the spec it was
// started from.
func (h *FakeHolder) Runs(folder string) (int, ipc.LaunchSpec) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if s := h.servers[folder]; s != nil {
		return s.state.PID, s.spec
	}
	return 0, ipc.LaunchSpec{}
}

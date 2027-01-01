// Package serverholder is the one place that says who holds the server of each
// folder, Claude Code's Remote Control server, the entry's among them, and through
// which it is asked about and ordered. Whatever depends on a folder's server asks
// Servers and does not know the holder. Today the keeper holds every one of them;
// Claude Code may come to do it itself for some.
//
// The warden keeps the holds of the services and decides by them, whoever the holder
// is, and asks a holder only to start and to stop. What belongs to the keeper alone is
// not here: a switch of versions, the trial of a version. A service that is no folder's
// is the keeper's too; Desk passes on what the core orders of it.
package serverholder

import (
	"nestbox/internal/ipc"
)

// Holder is who holds the servers of folders. It is asked from the warden's loop and
// must not block it. To ask for what is already so is no error and does nothing.
type Holder interface {
	// Start has the server started from spec: its program, its environment and, among
	// its options, its settings file.
	Start(spec ipc.LaunchSpec)
	// Stop has it end as a normal stop does, so that its sessions can go on later. It
	// is not started again until that is asked for.
	Stop(folder string)
	// Restart has the running server replaced by one started from spec.
	Restart(spec ipc.LaunchSpec)
	// Output gives done what the server printed, once, from any goroutine; Err says in
	// it that it cannot be had.
	Output(folder string, done func(Output))
	// Parent is the process whose children the servers are, 0 when that is not known. A
	// child of it that is no known server is one just started. Any goroutine may ask.
	Parent() int
}

// Other is a holder beside the keeper. The keeper tells the warden of its services in
// messages of its own and starts them by the desired state it is given; another one
// tells by itself, and the warden asks it for each start and stop (Desk.Want).
//
// A server that ends by itself, or whose start came to nothing, it tells as exited or
// backoff and starts it again itself, unless it is asked to stop it before. One told as
// stopped runs only once it is asked for, and each stop of one that ran is told so.
type Other interface {
	Holder
	// Holds says whether the server of this folder is its, the same for the warden's
	// whole life.
	Holds(folder string) bool
	// Connect gives the servers it holds now. From then on it calls tell with each
	// change of one, from any goroutine.
	Connect(tell func(ipc.ServiceProc)) []Held
}

// Held is a server that a holder has already as the warden starts: the spec that it
// was started from and its state.
type Held struct {
	Spec  ipc.LaunchSpec
	State ipc.ServiceProc
}

// Output is what the recent runs of a server printed, and where each run begins in it.
type Output struct {
	Stdout, Stderr []byte
	Runs           []ipc.OutputRun
	// Err says why there is none.
	Err error
}

func (o Output) message() ipc.Message {
	return ipc.Message{Stdout: o.Stdout, Stderr: o.Stderr, Runs: o.Runs}
}

// Run is what the run of pid printed.
func (o Output) Run(pid int) []byte { return ipc.RunOutput(o.message(), pid) }

// End is the end of what the last run printed, in a few lines.
func (o Output) End() string { return ipc.OutputEnd(o.message(), 0) }

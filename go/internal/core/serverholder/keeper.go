package serverholder

import (
	"errors"

	"nestbox/internal/ipc"
	"nestbox/internal/logx"
)

// Keeper is the keeper as the holder of the folders' servers. It has the launch specs
// from the desired state it is given, so a request names the server alone.
type Keeper struct {
	// Send sends a message to the keeper; done, when not nil, gets its answer. A
	// refusal that nobody waits for is logged where it arrives.
	Send func(m ipc.Message, done func(ipc.Message))
	// PID is the keeper's process, 0 when it is not known.
	PID int
	// Before is called before the keeper is asked to start a service; nil: nothing.
	Before func(of ipc.Service)
}

func (k Keeper) Start(spec ipc.LaunchSpec) {
	if k.Before != nil {
		k.Before(spec.Service)
	}
	k.Send(ipc.Message{Type: ipc.TypeStart, Service: spec.Service}, nil)
}

func (k Keeper) Stop(folder string) { k.stop(ipc.Folder(folder)) }

func (k Keeper) stop(of ipc.Service) {
	k.Send(ipc.Message{Type: ipc.TypeStop, Service: of, Mode: ipc.StopGraceful}, nil)
}

func (k Keeper) Restart(spec ipc.LaunchSpec) { k.restart(spec.Service) }

func (k Keeper) restart(of ipc.Service) {
	k.Send(ipc.Message{Type: ipc.TypeRestart, Service: of}, nil)
}

func (k Keeper) Output(folder string, done func(Output)) { k.output(ipc.Folder(folder), done) }

func (k Keeper) output(of ipc.Service, done func(Output)) {
	k.Send(ipc.Message{Type: ipc.TypeGetOutput, Service: of}, func(a ipc.Message) {
		out := Output{Stdout: a.Stdout, Stderr: a.Stderr, Runs: a.Runs}
		if a.Refused() {
			out.Err = logx.Code(errors.New(a.Error), a.Code)
		}
		done(out)
	})
}

func (k Keeper) Parent() int { return k.PID }

var _ Holder = Keeper{}

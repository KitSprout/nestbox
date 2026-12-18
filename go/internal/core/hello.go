package core

import (
	"context"
	"time"

	"nestbox/internal/logx"
)

// helloGateTimeout bounds each check that runs before the warden's hello: it
// is well under the time a warden on trial has to say hello.
const helloGateTimeout = 20 * time.Second

type helloGate struct {
	module string
	name   string
	check  func(context.Context) error
	after  func(error)
}

// helloState is where the checks before the hello stand.
type helloState struct {
	started  bool
	pending  int
	failed   bool
	resolved bool
}

// onTrial says whether the warden is on trial: the keeper's hello names a
// known-good warden of another version.
func (w *Warden) onTrial() bool {
	k := w.facts.Keeper()
	return k.KnownGoodWarden != "" && k.KnownGoodWarden != w.o.Version
}

// sayHelloAfterGates sends hello at once when no check was registered, else
// once every check has ended.
func (w *Warden) sayHelloAfterGates() {
	if len(w.gates) == 0 {
		w.sayHello()
		return
	}
	w.hello = helloState{started: true, pending: len(w.gates)}
	for _, g := range w.gates {
		w.work("hello_gate."+g.name, helloGateTimeout, func(ctx context.Context) (any, error) { return nil, g.check(ctx) },
			func(_ any, err error) {
				w.hello.pending--
				if err != nil {
					w.hello.failed = true
					w.log.WarnErr("core.hello", logx.Code(err, "hello_gate_failed"),
						"a check before the hello failed", "check", g.name, "module", g.module)
				}
				if g.after != nil {
					g.after(err)
				}
				w.helloIfReady()
			})
	}
}

// helloIfReady says hello when the checks have ended and either none failed or
// the warden is not on trial. A failed warden waits for the keeper's hello to
// know whether it is.
func (w *Warden) helloIfReady() {
	h := &w.hello
	if !h.started || h.resolved || h.pending > 0 {
		return
	}
	if h.failed {
		if !w.keeper.helloSeen {
			return
		}
		if w.onTrial() {
			h.resolved = true
			w.log.Warn("core.hello", "hello_withheld", "the warden is on trial and a check before the hello failed; no hello is sent")
			return
		}
	}
	h.resolved = true
	w.sayHello()
}
